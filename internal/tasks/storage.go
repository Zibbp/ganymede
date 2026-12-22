package tasks

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/notification"
	"github.com/zibbp/ganymede/internal/storage"
	tasks_shared "github.com/zibbp/ganymede/internal/tasks/shared"
	"github.com/zibbp/ganymede/internal/utils"
)

// /////////////////
// Storage watchdog //
// //////////////////

const TaskStorageWatchdog = "storage_watchdog"

type StorageWatchdogArgs struct{}

func (StorageWatchdogArgs) Kind() string { return TaskStorageWatchdog }

func (w StorageWatchdogArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 1,
		Queue:       "default",
	}
}

func (w *StorageWatchdogWorker) Timeout(job *river.Job[StorageWatchdogArgs]) time.Duration {
	return 1 * time.Minute
}

// StorageWatchdogWorker watches temp-directory free space. It notifies once
// per state change and stops at most one live capture per pass while space is critical.
type StorageWatchdogWorker struct {
	river.WorkerDefaults[StorageWatchdogArgs]

	mu       sync.Mutex
	lastSeen storage.State
}

func storageCheckerFromContext(ctx context.Context) (storage.Checker, error) {
	checker, exists := ctx.Value(tasks_shared.StorageCheckerKey).(storage.Checker)
	if !exists || checker == nil {
		return nil, fmt.Errorf("storage checker not found in context")
	}
	return checker, nil
}

func (w *StorageWatchdogWorker) Work(ctx context.Context, job *river.Job[StorageWatchdogArgs]) error {
	logger := log.With().Str("task", job.Kind).Logger()

	checker, err := storageCheckerFromContext(ctx)
	if err != nil {
		return err
	}
	status, _ := checker.Refresh(ctx)

	w.mu.Lock()
	previous := w.lastSeen
	w.lastSeen = lastSeenUpdate(previous, status.State)
	w.mu.Unlock()

	// Stop at most one capture on every pass while space is critical. A failed
	// cancel or a newly started capture is caught on the next run.
	if status.State == storage.StateCritical {
		if err := stopLiveCapture(ctx, river.ClientFromContext[pgx.Tx](ctx), logger, status); err != nil {
			logger.Error().Err(err).Msg("error stopping live capture for critical storage state")
		}
	}

	if status.State == previous {
		return nil
	}

	if !storageWatchdogAction(previous, status.State) {
		return nil
	}

	switch status.State {
	case storage.StateWarning:
		logger.Warn().Int64("free_bytes", status.FreeBytes).Int64("reserved_bytes", status.Workload.ReservedBytes()).Msg("temp directory low on space; new archives are paused")
		w.sendWarning(ctx, fmt.Sprintf("temp directory is low on space (%s); new archives are paused until space is available", status.SpaceSummary()), status)
	case storage.StateCritical:
		logger.Error().Int64("free_bytes", status.FreeBytes).Int64("reserved_bytes", status.Workload.ReservedBytes()).Msg("temp directory critically low on space; stopping live captures one at a time and pausing new archives")
		w.sendWarning(ctx, fmt.Sprintf("temp directory is critically low on space (%s); live captures are stopped one at a time, video conversions wait until they fit, and new archives are paused", status.SpaceSummary()), status)
	case storage.StateOK:
		logger.Info().Msg("temp directory storage recovered; new archives can start")
		w.sendWarning(ctx, "temp directory storage has recovered; new archives can start", status)
	}

	return nil
}

// storageWatchdogAction returns whether a state change should notify.
func storageWatchdogAction(previous, current storage.State) bool {
	switch current {
	case storage.StateWarning, storage.StateCritical:
		return true
	case storage.StateOK:
		return previous == storage.StateWarning || previous == storage.StateCritical
	}
	return false
}

// lastSeenUpdate returns the state to remember. Unknown readings keep the
// last known state so a later recovery still notifies.
func lastSeenUpdate(previous, current storage.State) storage.State {
	if current == storage.StateUnknown {
		return previous
	}
	return current
}

// sendWarning dispatches through the generic system-warning trigger. It runs
// in the background so slow webhooks don't stall the watchdog.
func (w *StorageWatchdogWorker) sendWarning(ctx context.Context, message string, status storage.Status) {
	notifSvc, err := NotificationServiceFromContext(ctx)
	if err != nil {
		return
	}
	go func() {
		// No deadline here; each destination gets its own budget.
		warnCtx := context.WithoutCancel(ctx)
		defer func() {
			if r := recover(); r != nil {
				log.Error().Interface("panic", r).Msg("panic in notification")
			}
		}()
		notifSvc.SendSystemWarning(warnCtx, notification.SystemWarning{
			Message: message,
			Variables: map[string]interface{}{
				"storage_state":              string(status.State),
				"temp_directory_free_space":  fmt.Sprintf("%.1fGiB", float64(status.FreeBytes)/(1024*1024*1024)),
				"temp_directory_total_space": fmt.Sprintf("%.1fGiB", float64(status.TotalBytes)/(1024*1024*1024)),
			},
		})
	}()
}

// stopLiveCapture cancels at most one running live video download job. The live
// worker saves the partial video and finishes the archive itself.
func stopLiveCapture(ctx context.Context, riverClient *river.Client[pgx.Tx], logger zerolog.Logger, status storage.Status) error {
	capture, ok := status.CaptureToStop()
	if !ok {
		return nil
	}

	// Re-read the job so a capture that ended or was stopped since the reading
	// is not canceled again.
	job, err := riverClient.JobGet(ctx, capture.JobID)
	if err != nil {
		if errors.Is(err, rivertype.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("get live capture job %d: %w", capture.JobID, err)
	}
	cancelAttemptedAt, err := archiveJobCancellationAttemptedAt(job)
	if err != nil {
		return err
	}
	if job.State != rivertype.JobStateRunning || !cancelAttemptedAt.IsZero() {
		return nil
	}

	if _, err := riverClient.JobCancel(ctx, capture.JobID); err != nil {
		return fmt.Errorf("cancel live capture job %d: %w", capture.JobID, err)
	}
	logger.Warn().
		Int64("job_id", capture.JobID).
		Str("queue_id", capture.QueueID.String()).
		Str("capture_size", storage.FormatGiB(capture.SizeBytes)).
		Str("space", status.SpaceSummary()).
		Msg("stopping live capture due to critical temp storage")
	return nil
}

// ///////////////////////////////
// Temp space for conversions //
// ///////////////////////////////

const conversionWaitInterval = time.Minute

// conversionStart keeps two conversions from claiming the same free space: the
// next check must see the running status set by the previous one.
var conversionStart sync.Mutex

// startVideoConversion marks the conversion of a queue item as running once its
// output fits into the temp directory next to the running conversions. Until
// then the job is snoozed and the archive stays finalizing.
func startVideoConversion(ctx context.Context, client *ent.Client, queueID uuid.UUID) error {
	conversionStart.Lock()
	defer conversionStart.Unlock()

	if checker, err := storageCheckerFromContext(ctx); err == nil {
		// A job that is retried after a crash can still be marked as running,
		// but its earlier output is not reused.
		if err := setQueueStatus(ctx, client, QueueStatusInput{Status: utils.Pending, QueueId: queueID, Task: utils.TaskPostProcessVideo}); err != nil {
			return err
		}
		status, _ := checker.Refresh(ctx)
		if required, fits := status.ConversionFits(queueID); !fits {
			log.Warn().
				Str("queue_id", queueID.String()).
				Str("free", storage.FormatGiB(status.FreeBytes)).
				Str("required", storage.FormatGiB(required)).
				Str("retry_in", conversionWaitInterval.String()).
				Msg("not enough free space in the temp directory for the video conversion; waiting")
			return river.JobSnooze(conversionWaitInterval)
		}
	}
	return setQueueStatus(ctx, client, QueueStatusInput{Status: utils.Running, QueueId: queueID, Task: utils.TaskPostProcessVideo})
}
