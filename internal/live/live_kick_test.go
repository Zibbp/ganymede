package live

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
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

type pollingProvider struct {
	platform.Platform
	release chan struct{}
	err     error
}

func (p *pollingProvider) GetLiveStreams(context.Context, []string) ([]platform.LiveStreamInfo, error) {
	return nil, p.err
}

func (p *pollingProvider) GetLiveStream(ctx context.Context, _ string) (*platform.LiveStreamInfo, error) {
	select {
	case <-p.release:
		return nil, platform.ErrorNoStreamsFound{}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestKickIndependentPolling(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := database.NewDatabase(ctx, database.DatabaseConnectionInput{DBString: pgtest.ConnectionString(t), IsWorker: true})
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	twitch := &pollingProvider{}
	kick := &pollingProvider{release: make(chan struct{})}
	svc := Service{Store: store, PlatformTwitch: twitch, Platforms: platform.NewRegistry(map[utils.VideoPlatform]platform.Platform{utils.PlatformKick: kick})}
	var watches []*ent.Live
	for _, provider := range []utils.VideoPlatform{utils.PlatformTwitch, utils.PlatformKick} {
		name := string(provider)
		ch := store.Client.Channel.Create().SetName(name).SetExtID(name).SetDisplayName(name).SetPlatform(provider).SetImagePath("").SaveX(ctx)
		settings := Live{ID: ch.ID, WatchLive: true, WatchVod: true, WatchClips: true, RenderChat: true, Resolution: "best"}
		watch, err := svc.AddLiveWatchedChannel(ctx, settings)
		require.NoError(t, err)
		settings.ID = watch.ID
		updated, err := svc.UpdateLiveWatchedChannel(ctx, settings)
		require.NoError(t, err)
		for _, watch := range []*ent.Live{watch, updated} {
			require.Equal(t, provider == utils.PlatformTwitch, watch.WatchVod)
			require.Equal(t, provider == utils.PlatformTwitch, watch.WatchClips)
			require.Equal(t, provider == utils.PlatformTwitch, watch.RenderChat)

		}
		watches = append(watches, watch)
	}
	store.Client.Live.Update().SetIsLive(true).SaveX(ctx)
	done := make(chan error, 1)
	go func() { done <- svc.Check(ctx) }()
	// Twitch must finish processing its result while Kick is blocked.
	processed := assert.Eventually(t, func() bool {
		watch, err := store.Client.Live.Get(ctx, watches[0].ID)
		return err == nil && !watch.IsLive
	}, 5*time.Second, 20*time.Millisecond)
	close(kick.release)
	require.NoError(t, <-done)
	require.True(t, processed)
	store.Client.Live.Update().SetIsLive(true).SaveX(ctx)
	twitch.err = errors.New("Twitch unavailable")
	require.ErrorContains(t, svc.Check(ctx), twitch.err.Error())
	require.True(t, store.Client.Live.GetX(ctx, watches[0].ID).IsLive)
	require.False(t, store.Client.Live.GetX(ctx, watches[1].ID).IsLive)
}
