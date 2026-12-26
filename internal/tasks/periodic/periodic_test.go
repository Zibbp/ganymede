package tasks_periodic

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/tasks"
	tasks_client "github.com/zibbp/ganymede/internal/tasks/client"
	tasks_shared "github.com/zibbp/ganymede/internal/tasks/shared"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests/pgtest"
)

func TestCheckChannelsForNewVideosEnqueuesOneJobPerChannel(t *testing.T) {
	ctx := t.Context()
	store := database.NewDatabase(ctx, database.DatabaseConnectionInput{DBString: pgtest.ConnectionString(t), IsWorker: true})
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	createChannel := func(name string, platform utils.VideoPlatform, watchVod bool) {
		channel := store.Client.Channel.Create().
			SetName(name).
			SetExtID(name + "-ext").
			SetDisplayName(name).
			SetImagePath("").
			SetPlatform(platform).
			SaveX(ctx)
		store.Client.Live.Create().
			SetChannel(channel).
			SetWatchVod(watchVod).
			SaveX(ctx)
	}
	createChannel("eligible", utils.PlatformTwitch, true)
	createChannel("eligible-two", utils.PlatformTwitch, true)
	createChannel("vod-watch-disabled", utils.PlatformTwitch, false)
	createChannel("kick-channel", utils.PlatformKick, true)

	enqueuer, err := tasks_client.NewRiverClient(tasks_client.RiverClientInput{Database: store})
	require.NoError(t, err)
	workerCtx := context.WithValue(ctx, tasks_shared.StoreKey, store)
	workerCtx = context.WithValue(workerCtx, tasks_shared.EnqueuerKey, enqueuer)
	job := &river.Job[CheckChannelsForNewVideosArgs]{
		JobRow: &rivertype.JobRow{ID: 1, Kind: CheckChannelsForNewVideosArgs{}.Kind()},
	}

	// A repeated dispatch while child jobs are still active must not duplicate them.
	require.NoError(t, CheckChannelsForNewVideosWorker{}.Work(workerCtx, job))
	require.NoError(t, CheckChannelsForNewVideosWorker{}.Work(workerCtx, job))

	rows, err := store.SQLDB.QueryContext(ctx, `SELECT args FROM river_job WHERE kind = $1`, tasks.TaskCheckChannelForNewVideos)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	seen := make(map[string]struct{})
	rowCount := 0
	for rows.Next() {
		rowCount++
		var raw []byte
		require.NoError(t, rows.Scan(&raw))
		var args CheckChannelForNewVideosArgs
		require.NoError(t, json.Unmarshal(raw, &args))
		require.NotEqual(t, uuid.Nil, args.LiveID)
		liveID := args.LiveID.String()
		_, duplicate := seen[liveID]
		require.False(t, duplicate, "duplicate active job for watched channel %s", liveID)
		seen[liveID] = struct{}{}
	}
	require.NoError(t, rows.Err())
	require.Equal(t, 2, rowCount)
	require.Len(t, seen, 2)
}
