// Package storage reports how much free space is left in the temp directory.
package storage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
)

// State describes whether new archives may start.
type State string

const (
	StateOK       State = "ok"
	StateWarning  State = "warning"  // New archives are paused.
	StateCritical State = "critical" // New archives are paused and live captures are stopped one at a time.
	StateDisabled State = "disabled" // The storage check is turned off.
	StateUnknown  State = "unknown"  // Free space could not be read.
)

// Status is a snapshot of temp-directory free space.
type Status struct {
	State      State
	FreeBytes  int64
	TotalBytes int64
	// The configured critical threshold, without the reserve.
	CriticalBytes int64
	Workload      Workload // Empty when the check is disabled.
	// Set when free space could not be read; State is StateUnknown then.
	Err error
}

// ErrLowSpace is returned when new archives must not start.
var ErrLowSpace = errors.New("not enough free space in the temp directory to start new archives")

// Thresholds in bytes.
type Thresholds struct {
	WarningBytes  int64
	CriticalBytes int64
}

// Checker reports temp-directory free space.
type Checker interface {
	// Check may return a cached reading.
	Check(ctx context.Context) (Status, error)
	// Refresh takes a new reading. It can take longer than Check.
	Refresh(ctx context.Context) (Status, error)
}

const (
	cacheTTL     = 30 * time.Second
	probeTimeout = 5 * time.Second
	// Background jobs can wait longer for large directories on slow mounts.
	refreshTimeout = 20 * time.Second
	// Bounds the database queries of one reading.
	workloadTimeout = time.Minute
	// Oldest reading served while a probe is stuck. Older readings turn
	// unknown so a stale critical value cannot block archives forever.
	readingMaxAge = 5 * time.Minute
)

// probeFunc reads free and total bytes for a path. Swappable in tests.
type probeFunc func(path string) (free int64, total int64, err error)

// workloadFunc collects the accepted work that still needs temp space.
type workloadFunc func(ctx context.Context) (Workload, error)

// probeResult is a raw reading. Only readings are cached so settings changes
// apply on the next call.
type probeResult struct {
	free     int64
	total    int64
	workload *Workload // nil when the check was disabled during the reading.
	err      error
}

// Service checks TEMP_DIR free space against the configured thresholds. The
// space that accepted work still needs is added to the critical threshold.
type Service struct {
	tempDir        string
	probe          probeFunc
	workload       workloadFunc
	cacheTTL       time.Duration
	probeTimeout   time.Duration
	refreshTimeout time.Duration

	mu        sync.Mutex
	readings  probeResult
	probedAt  time.Time
	probeDone chan struct{} // Closed when the running probe ends; nil when none runs.
}

// NewService returns a checker for the configured temp directory.
func NewService(client *ent.Client, jobs JobLister) *Service {
	s := newService(config.GetEnvConfig().TempDir, cacheTTL, defaultProbe)
	s.workload = func(ctx context.Context) (Workload, error) { return collectWorkload(ctx, client, jobs) }
	return s
}

func newService(tempDir string, ttl time.Duration, probe probeFunc) *Service {
	return &Service{tempDir: tempDir, probe: probe, cacheTTL: ttl, probeTimeout: probeTimeout, refreshTimeout: refreshTimeout}
}

func defaultProbe(path string) (int64, int64, error) {
	free, err := utils.GetFreeSpaceOfDirectory(path)
	if err != nil {
		return 0, 0, err
	}
	total, err := utils.GetTotalSpaceOfDirectory(path)
	if err != nil {
		return 0, 0, err
	}
	return free, total, nil
}

// Check returns the current status. Stats are still reported when the check
// is disabled. If free space cannot be read, nothing is blocked.
func (s *Service) Check(ctx context.Context) (Status, error) {
	s.mu.Lock()
	// While a probe is running, use the last known readings.
	if s.probeDone != nil || s.cachedLocked() {
		s.mu.Unlock()
		return s.lastStatus(), nil
	}
	done := s.startProbeLocked(ctx)
	s.mu.Unlock()

	// If the probe is stuck (e.g. an NFS mount that never answers), don't block
	// callers on it; the goroutine caches when it finishes.
	waitForProbe(ctx, done, s.probeTimeout)
	return s.lastStatus(), nil
}

// Refresh returns a status that was read after the call. It falls back to the
// last known readings like Check when the probe is stuck.
func (s *Service) Refresh(ctx context.Context) (Status, error) {
	for {
		s.mu.Lock()
		running := s.probeDone
		if running == nil {
			done := s.startProbeLocked(ctx)
			s.mu.Unlock()
			waitForProbe(ctx, done, s.refreshTimeout)
			return s.lastStatus(), nil
		}
		s.mu.Unlock()
		if !waitForProbe(ctx, running, s.refreshTimeout) {
			return s.lastStatus(), nil
		}
	}
}

// cachedLocked reports whether the last readings can be served. Readings taken
// while the check was disabled lack the workload. Callers must hold mu.
func (s *Service) cachedLocked() bool {
	if s.readings.err != nil || time.Since(s.probedAt) >= s.cacheTTL {
		return false
	}
	return s.readings.workload != nil || s.workload == nil || !config.Get().Archive.StorageCheckEnabled
}

// startProbeLocked takes a new reading in the background. Callers must hold mu,
// and no other probe may be running.
func (s *Service) startProbeLocked(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	s.probeDone = done
	probe := s.probe
	go func() {
		result := s.read(context.WithoutCancel(ctx), probe)

		s.mu.Lock()
		s.readings = result
		s.probedAt = time.Now()
		s.probeDone = nil
		s.mu.Unlock()

		close(done)
	}()
	return done
}

func (s *Service) read(ctx context.Context, probe probeFunc) probeResult {
	var result probeResult
	// Measure the workload first: output written in between is then counted
	// twice instead of being missed.
	if s.workload != nil && config.Get().Archive.StorageCheckEnabled {
		ctx, cancel := context.WithTimeout(ctx, workloadTimeout)
		defer cancel()
		workload, err := s.workload(ctx)
		if err != nil {
			return probeResult{err: fmt.Errorf("collect temp storage workload: %w", err)}
		}
		result.workload = &workload
	}
	result.free, result.total, result.err = probe(s.tempDir)
	return result
}

// waitForProbe reports whether the probe finished before the timeout and before
// the caller gave up.
func waitForProbe(ctx context.Context, done <-chan struct{}, timeout time.Duration) bool {
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	case <-ctx.Done():
		return false
	}
}

func (s *Service) lastStatus() Status {
	s.mu.Lock()
	result, ok := s.lastReadingsLocked()
	s.mu.Unlock()
	if !ok {
		return Status{State: StateUnknown}
	}
	return statusFromReadings(result)
}

// lastReadingsLocked returns the last stored readings. Callers must hold mu.
func (s *Service) lastReadingsLocked() (probeResult, bool) {
	if s.probedAt.IsZero() || time.Since(s.probedAt) > readingMaxAge {
		return probeResult{}, false
	}
	return s.readings, true
}

// statusFromReadings computes the state from the current settings so config
// changes apply immediately.
func statusFromReadings(r probeResult) Status {
	if r.err != nil {
		return Status{State: StateUnknown, Err: r.err}
	}
	cfg := config.Get()
	if !cfg.Archive.StorageCheckEnabled {
		return Status{State: StateDisabled, FreeBytes: r.free, TotalBytes: r.total}
	}

	t := thresholdsFromConfig()
	status := Status{State: StateOK, FreeBytes: r.free, TotalBytes: r.total, CriticalBytes: t.CriticalBytes}
	if r.workload != nil {
		status.Workload = *r.workload
	}
	// The reserve does not raise the warning threshold, so a long capture does not
	// keep other streams from starting while there is enough space.
	switch {
	case r.free-status.Workload.ReservedBytes() <= t.CriticalBytes:
		status.State = StateCritical
	case r.free <= t.WarningBytes:
		status.State = StateWarning
	}
	return status
}

func thresholdsFromConfig() Thresholds {
	cfg := config.Get()
	GB := int64(1024 * 1024 * 1024)
	warning := int64(cfg.Archive.TempDirWarningThresholdGB) * GB
	critical := int64(cfg.Archive.TempDirCriticalThresholdGB) * GB
	// Critical must never be above warning.
	if critical > warning {
		critical = warning
	}
	return Thresholds{WarningBytes: warning, CriticalBytes: critical}
}

// Gate blocks new archives when the temp directory is low on space.
func Gate(ctx context.Context, checker Checker) error {
	if checker == nil {
		return nil
	}
	status, _ := checker.Check(ctx)
	switch status.State {
	case StateWarning, StateCritical:
		return fmt.Errorf("%w: %s (state %s)", ErrLowSpace, status.SpaceSummary(), status.State)
	default:
		return nil
	}
}

// SpaceSummary describes the free and the reserved space for messages.
func (s Status) SpaceSummary() string {
	return fmt.Sprintf("%s free, %s reserved for video conversions", FormatGiB(s.FreeBytes), FormatGiB(s.Workload.ReservedBytes()))
}

// FormatGiB renders a byte count for messages.
func FormatGiB(bytes int64) string {
	return fmt.Sprintf("%.1fGiB", float64(bytes)/(1024*1024*1024))
}
