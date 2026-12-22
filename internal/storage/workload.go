package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	entVod "github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
)

// Conversion output is estimated at 110% of its input. A stream copy is about
// as large as its input; the margin covers container differences and capture
// growth between two readings.
const (
	outputNumerator   = 11
	outputDenominator = 10
)

// Capture is a running live capture that has not been told to stop.
type Capture struct {
	JobID           int64
	QueueID         uuid.UUID
	SizeBytes       int64 // Captured media in the temp directory.
	ConversionBytes int64 // Estimated conversion output; 0 when the capture is kept as HLS.
}

// Conversion is an accepted archive that is converted or, when a live capture is
// kept as HLS, only moved. It stays listed without remaining output until the
// video is moved, because only then its space is freed.
type Conversion struct {
	QueueID        uuid.UUID
	RemainingBytes int64 // Estimated output that is still to be written.
	Running        bool  // Converting or being moved.
}

// Workload is the accepted work that still needs temp-directory space.
type Workload struct {
	Captures    []Capture
	Conversions []Conversion
}

// ReservedBytes is the space accepted work still needs: the remaining output of
// every conversion plus the largest conversion among the running captures.
func (w Workload) ReservedBytes() int64 {
	var reserved, largest int64
	for _, c := range w.Conversions {
		reserved += c.RemainingBytes
	}
	for _, c := range w.Captures {
		largest = max(largest, c.ConversionBytes)
	}
	return reserved + largest
}

// ConversionFits reports whether the conversion of a queue item can start next
// to the running conversions, and the space that takes. Nothing waits when the
// check is disabled or free space is unknown.
func (s Status) ConversionFits(queueID uuid.UUID) (required int64, fits bool) {
	if s.State == StateDisabled || s.State == StateUnknown {
		return 0, true
	}
	var own, running int64
	for _, c := range s.Workload.Conversions {
		switch {
		case c.QueueID == queueID:
			own = c.RemainingBytes
		case c.Running:
			running += c.RemainingBytes
		}
	}
	if own == 0 {
		return 0, true
	}
	return own + running, s.FreeBytes >= own+running
}

// conversionsFreeSpace reports whether the running conversions, or the next one
// when none runs, fit and leave half of the critical threshold as a buffer. They
// free the space of their source, so no further capture has to be stopped.
func (s Status) conversionsFreeSpace() bool {
	var remaining, next int64
	running, waiting := false, false
	for _, c := range s.Workload.Conversions {
		if c.Running {
			remaining += c.RemainingBytes
			running = true
		} else if !waiting || c.RemainingBytes < next {
			next = c.RemainingBytes
			waiting = true
		}
	}
	if !running {
		remaining = next
	}
	return (running || waiting) && s.FreeBytes-remaining >= s.CriticalBytes/2
}

// CaptureToStop picks the largest capture whose conversion can start next to
// the running conversions, or the smallest capture when none fits. It picks none
// while conversions are about to free space.
func (s Status) CaptureToStop() (Capture, bool) {
	if s.conversionsFreeSpace() {
		return Capture{}, false
	}

	available := s.FreeBytes
	for _, c := range s.Workload.Conversions {
		if c.Running {
			available -= c.RemainingBytes
		}
	}

	var largestFitting, smallest *Capture
	for i := range s.Workload.Captures {
		c := &s.Workload.Captures[i]
		fits := c.ConversionBytes == 0 || c.ConversionBytes <= available
		if fits && (largestFitting == nil || c.SizeBytes > largestFitting.SizeBytes) {
			largestFitting = c
		}
		if smallest == nil || c.SizeBytes < smallest.SizeBytes {
			smallest = c
		}
	}
	switch {
	case largestFitting != nil:
		return *largestFitting, true
	case smallest != nil:
		return *smallest, true
	default:
		return Capture{}, false
	}
}

// JobLister lists River jobs.
type JobLister interface {
	JobList(ctx context.Context, params *river.JobListParams) (*river.JobListResult, error)
}

// collectWorkload finds the archives that still need temp space and measures
// their files.
func collectWorkload(ctx context.Context, client *ent.Client, jobs JobLister) (Workload, error) {
	var workload Workload

	videos, err := client.Vod.Query().
		Where(entVod.StatusIn(utils.ArchiveRunning, utils.ArchiveFinalizing), entVod.HasQueue()).
		WithQueue().
		All(ctx)
	if err != nil {
		return workload, fmt.Errorf("query active archives: %w", err)
	}
	// Read after the archives so a capture that ends in between counts as a
	// pending conversion.
	captureJobs, err := runningCaptureJobs(ctx, jobs)
	if err != nil {
		return workload, err
	}

	saveAsHls := config.Get().Archive.SaveAsHls
	for _, video := range videos {
		queue := video.Edges.Queue
		if queue.TaskVideoMove == utils.Success {
			continue
		}
		if video.Status == utils.ArchiveRunning {
			if !queue.LiveArchive {
				// The final size of a running download is unknown.
				continue
			}
			if jobID, ok := captureJobs[queue.ID]; ok {
				capture := Capture{JobID: jobID, QueueID: queue.ID, SizeBytes: sizeOnDisk(video.TmpVideoHlsPath)}
				if video.VideoHlsPath == "" {
					capture.ConversionBytes = estimatedOutput(capture.SizeBytes)
				}
				workload.Captures = append(workload.Captures, capture)
				continue
			}
			// The capture was told to stop or its worker is gone.
		}
		conversion := Conversion{QueueID: queue.ID, Running: true}
		if queue.TaskVideoConvert != utils.Success {
			conversion.RemainingBytes = remainingOutput(video, queue, saveAsHls)
			conversion.Running = queue.TaskVideoConvert == utils.Running
		}
		workload.Conversions = append(workload.Conversions, conversion)
	}
	return workload, nil
}

// runningCaptureJobs maps queue items to their live capture job. A canceled job
// keeps running until its media is finalized and is left out.
func runningCaptureJobs(ctx context.Context, jobs JobLister) (map[uuid.UUID]int64, error) {
	params := river.NewJobListParams().States(rivertype.JobStateRunning).
		Kinds(string(utils.TaskDownloadLiveVideo)).First(10_000)
	result, err := jobs.JobList(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("list live capture jobs: %w", err)
	}

	running := make(map[uuid.UUID]int64, len(result.Jobs))
	for _, job := range result.Jobs {
		var metadata struct {
			CancelAttemptedAt time.Time `json:"cancel_attempted_at"`
		}
		if err := json.Unmarshal(job.Metadata, &metadata); err != nil {
			return nil, fmt.Errorf("decode live capture job %d metadata: %w", job.ID, err)
		}
		if !metadata.CancelAttemptedAt.IsZero() {
			continue
		}
		var args struct {
			Input struct {
				QueueID uuid.UUID `json:"queue_id"`
			} `json:"input"`
		}
		if err := json.Unmarshal(job.EncodedArgs, &args); err != nil {
			return nil, fmt.Errorf("decode live capture job %d args: %w", job.ID, err)
		}
		running[args.Input.QueueID] = job.ID
	}
	return running, nil
}

// remainingOutput estimates the bytes the conversion of an archive still has to
// write. Output of an earlier attempt only counts while the conversion runs.
func remainingOutput(video *ent.Vod, queue *ent.Queue, saveAsHls bool) int64 {
	converting := queue.TaskVideoConvert == utils.Running

	if queue.LiveArchive {
		// An HLS archive is moved as is, and a finished export is reused.
		if video.VideoHlsPath != "" || sizeOnDisk(video.TmpVideoConvertPath) > 0 {
			return 0
		}
		remaining := estimatedOutput(sizeOnDisk(video.TmpVideoHlsPath))
		if converting {
			partial, _ := partialExportSize(video.TmpVideoConvertPath)
			remaining -= partial
		}
		return max(remaining, 0)
	}

	output := estimatedOutput(sizeOnDisk(video.TmpVideoDownloadPath))
	remainingMP4 := output
	if converting {
		if partial, found := partialExportSize(video.TmpVideoConvertPath); found {
			remainingMP4 -= partial
		} else if sizeOnDisk(video.TmpVideoConvertPath) > 0 {
			remainingMP4 = 0
		}
	}
	var remainingHLS int64
	if saveAsHls {
		// The HLS copy is written after the MP4, while the source still exists.
		remainingHLS = output - sizeOnDisk(video.TmpVideoHlsPath)
	}
	return max(remainingMP4, 0) + max(remainingHLS, 0)
}

func estimatedOutput(inputBytes int64) int64 {
	return (inputBytes*outputNumerator + outputDenominator - 1) / outputDenominator
}

// partialExportSize returns the size of the newest "<dest>.tmp-*" file, which an
// MP4 export writes before it is renamed. A crash can leave older ones behind.
func partialExportSize(dest string) (size int64, found bool) {
	if dest == "" {
		return 0, false
	}
	var newest time.Time
	for _, info := range listFiles(filepath.Dir(dest)) {
		if strings.HasPrefix(info.Name(), filepath.Base(dest)+".tmp-") && (!found || info.ModTime().After(newest)) {
			size, newest, found = info.Size(), info.ModTime(), true
		}
	}
	return size, found
}

// sizeOnDisk returns the size of a file or a flat segment directory, 0 when it
// is missing.
func sizeOnDisk(path string) int64 {
	if path == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil {
		logSizeError(path, err)
		return 0
	}
	if !info.IsDir() {
		return info.Size()
	}
	var size int64
	for _, file := range listFiles(path) {
		size += file.Size()
	}
	return size
}

// listFiles returns the files in a directory. FFmpeg renames segments while they
// are listed, so files that disappear are skipped.
func listFiles(dir string) []fs.FileInfo {
	entries, err := os.ReadDir(dir)
	if err != nil {
		logSizeError(dir, err)
	}
	files := make([]fs.FileInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			logSizeError(filepath.Join(dir, entry.Name()), err)
			continue
		}
		files = append(files, info)
	}
	return files
}

func logSizeError(path string, err error) {
	if !errors.Is(err, fs.ErrNotExist) {
		log.Warn().Err(err).Str("path", path).Msg("failed to read size for the temp storage reserve")
	}
}
