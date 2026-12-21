package live

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests/pgtest"
)

func TestShouldStartLiveArchiveUsesChannelPlatform(t *testing.T) {
	ctx := t.Context()
	store := database.NewDatabase(ctx, database.DatabaseConnectionInput{DBString: pgtest.ConnectionString(t), IsWorker: true})
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	channel := store.Client.Channel.Create().
		SetName("eerie").
		SetExtID(platform.KickChannelExtID(1)).
		SetDisplayName("eerie").
		SetImagePath("").
		SetPlatform(utils.PlatformKick).
		SaveX(ctx)
	lwc := store.Client.Live.Create().SetChannel(channel).SetWatchLive(true).SaveX(ctx)
	lwc.Edges.Channel = channel

	twitch := &resumeTestPlatform{live: true}
	kick := &resumeTestPlatform{}
	service := &Service{
		Store:          store,
		PlatformTwitch: twitch,
		Platforms:      platform.NewRegistry(map[utils.VideoPlatform]platform.Platform{utils.PlatformKick: kick}),
	}
	stream := platform.LiveStreamInfo{ID: "100"}

	// Kick is always verified, since its API reports ended streams as live.
	start, err := service.shouldStartLiveArchive(ctx, lwc, stream)
	require.NoError(t, err)
	require.False(t, start)

	kick.live = true
	start, err = service.shouldStartLiveArchive(ctx, lwc, stream)
	require.NoError(t, err)
	require.True(t, start)

	createVod := func(videoPlatform utils.VideoPlatform) {
		store.Client.Vod.Create().
			SetChannel(channel).
			SetExtID(stream.ID).
			SetExtStreamID(stream.ID).
			SetPlatform(videoPlatform).
			SetType(utils.Live).
			SetTitle("Test live archive").
			SetStatus(utils.ArchiveRunning).
			SetWebThumbnailPath("").
			SetVideoPath("").
			SaveX(ctx)
	}

	createVod(utils.PlatformTwitch)
	start, err = service.shouldStartLiveArchive(ctx, lwc, stream)
	require.NoError(t, err)
	require.True(t, start, "a Twitch stream with the same ID is a different stream")

	createVod(utils.PlatformKick)
	start, err = service.shouldStartLiveArchive(ctx, lwc, stream)
	require.NoError(t, err)
	require.False(t, start, "the Kick capture is already running")

	require.Zero(t, twitch.liveCalls)
}
