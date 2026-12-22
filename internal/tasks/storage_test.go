package tasks

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/riverqueue/river/rivertype"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/storage"
	tasks_shared "github.com/zibbp/ganymede/internal/tasks/shared"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests/pgtest"
	"golang.org/x/sys/unix"
)

func TestIsNoSpaceError(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"raw syscall error", unix.ENOSPC, true},
		{"wrapped syscall error", fmt.Errorf("convert video: %w", unix.ENOSPC), true},
		{"ffmpeg stderr text", errors.New("ffmpeg: error writing to '/data/temp/x.mp4': No space left on device"), true},
		{"unrelated error", errors.New("connection reset by peer"), false},
		{"nil error", nil, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isNoSpaceError(tc.err))
		})
	}
}

func TestStorageWatchdogAction(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		previous storage.State
		current  storage.State
		notify   bool
	}{
		{"startup ok does not notify", "", storage.StateOK, false},
		{"ok to warning notifies", storage.StateOK, storage.StateWarning, true},
		{"warning to critical notifies", storage.StateWarning, storage.StateCritical, true},
		{"ok to critical notifies", storage.StateOK, storage.StateCritical, true},
		{"warning to ok notifies recovery", storage.StateWarning, storage.StateOK, true},
		{"critical to ok notifies recovery", storage.StateCritical, storage.StateOK, true},
		{"ok to ok does not notify", storage.StateOK, storage.StateOK, false},
		{"ok to disabled does not notify", storage.StateOK, storage.StateDisabled, false},
		{"ok to unknown does not notify", storage.StateOK, storage.StateUnknown, false},
		{"disabled to ok does not notify", storage.StateDisabled, storage.StateOK, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.notify, storageWatchdogAction(tc.previous, tc.current))
		})
	}
}

func TestWarningUnknownOKSequence(t *testing.T) {
	t.Parallel()

	// An unreadable reading between warning and OK must not swallow the
	// recovery notification.
	lastSeen := storage.StateOK
	lastSeen = lastSeenUpdate(lastSeen, storage.StateWarning)
	assert.True(t, storageWatchdogAction(lastSeen, storage.StateWarning))

	lastSeen = lastSeenUpdate(lastSeen, storage.StateUnknown)
	assert.True(t, storageWatchdogAction(lastSeen, storage.StateOK), "recovery after unknown should notify")

	lastSeen = lastSeenUpdate(lastSeen, storage.StateOK)
	// A second OK is silent again.
	assert.False(t, storageWatchdogAction(lastSeen, storage.StateOK))
}

// fakeStorageChecker returns a status that tests can replace.
type fakeStorageChecker struct{ status storage.Status }

func (c *fakeStorageChecker) Check(context.Context) (storage.Status, error) { return c.status, nil }

func (c *fakeStorageChecker) Refresh(context.Context) (storage.Status, error) { return c.status, nil }

func TestStorageProtectionWithDatabase(t *testing.T) {
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, pgtest.ConnectionString(t))
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, stdlib.OpenDBFromPool(pool))))
	require.NoError(t, client.Schema.Create(ctx))
	migrator, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	require.NoError(t, err)
	_, err = migrator.Migrate(ctx, rivermigrate.DirectionUp, nil)
	require.NoError(t, err)
	riverClient, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	require.NoError(t, err)

	t.Run("watchdog stops one capture per pass", func(t *testing.T) {
		startCapture := func(size int64) storage.Capture {
			t.Helper()
			queueID := uuid.New()
			result, err := riverClient.Insert(ctx, DownloadLiveVideoArgs{Input: ArchiveVideoInput{QueueId: queueID}}, nil)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, `UPDATE river_job SET state = 'running' WHERE id = $1`, result.Job.ID)
			require.NoError(t, err)
			return storage.Capture{JobID: result.Job.ID, QueueID: queueID, SizeBytes: size, ConversionBytes: size}
		}
		large, medium, small := startCapture(40), startCapture(30), startCapture(20)
		stopped := func() []int64 {
			t.Helper()
			var ids []int64
			for _, capture := range []storage.Capture{large, medium, small} {
				job, err := riverClient.JobGet(ctx, capture.JobID)
				require.NoError(t, err)
				cancelAttemptedAt, err := archiveJobCancellationAttemptedAt(job)
				require.NoError(t, err)
				if !cancelAttemptedAt.IsZero() {
					ids = append(ids, capture.JobID)
				}
			}
			return ids
		}
		pass := func(free int64, captures ...storage.Capture) {
			t.Helper()
			status := storage.Status{State: storage.StateCritical, FreeBytes: free, Workload: storage.Workload{Captures: captures}}
			require.NoError(t, stopLiveCapture(ctx, riverClient, zerolog.Nop(), status))
		}

		pass(0)
		require.Empty(t, stopped(), "nothing is running")
		pass(35, large, medium, small)
		require.Equal(t, []int64{medium.JobID}, stopped(), "largest capture whose conversion fits")
		pass(35, large, medium, small)
		require.Equal(t, []int64{medium.JobID}, stopped(), "a stale reading does not stop another capture")
		require.NoError(t, stopLiveCapture(ctx, riverClient, zerolog.Nop(), storage.Status{
			State: storage.StateCritical, FreeBytes: 35, CriticalBytes: 10, Workload: storage.Workload{
				Captures:    []storage.Capture{large, small},
				Conversions: []storage.Conversion{{QueueID: medium.QueueID, RemainingBytes: 30}},
			},
		}))
		require.Equal(t, []int64{medium.JobID}, stopped(), "the conversion of the stopped capture frees space")
		pass(10, large, small)
		require.Equal(t, []int64{medium.JobID, small.JobID}, stopped(), "smallest capture when none fits")
	})

	t.Run("conversion waits for space", func(t *testing.T) {
		channel := client.Channel.Create().SetName("test").SetDisplayName("Test").SetImagePath("").SaveX(ctx)
		video := client.Vod.Create().SetChannel(channel).SetExtID("test").SetTitle("Test").SetWebThumbnailPath("").SetVideoPath("").
			SetStatus(utils.ArchiveFinalizing).SaveX(ctx)
		checker := &fakeStorageChecker{}
		ctx := context.WithValue(ctx, tasks_shared.StorageCheckerKey, checker)
		// A crash leaves the stage marked as running.
		queue := client.Queue.Create().SetVod(video).SetLiveArchive(true).
			SetTaskVideoDownload(utils.Success).SetTaskVideoConvert(utils.Running).SaveX(ctx)
		checker.status = storage.Status{State: storage.StateCritical, FreeBytes: 99, Workload: storage.Workload{
			Conversions: []storage.Conversion{{QueueID: queue.ID, RemainingBytes: 100}},
		}}

		var snooze *rivertype.JobSnoozeError
		require.ErrorAs(t, startVideoConversion(ctx, client, queue.ID), &snooze)
		require.Equal(t, conversionWaitInterval, snooze.Duration)
		require.Equal(t, utils.Pending, client.Queue.GetX(ctx, queue.ID).TaskVideoConvert)
		require.Equal(t, utils.ArchiveFinalizing, client.Vod.GetX(ctx, video.ID).Status)

		checker.status.FreeBytes = 100
		require.NoError(t, startVideoConversion(ctx, client, queue.ID))
		require.Equal(t, utils.Running, client.Queue.GetX(ctx, queue.ID).TaskVideoConvert)
		require.Equal(t, utils.ArchiveFinalizing, client.Vod.GetX(ctx, video.ID).Status)
	})
}
