package archive_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/archive"
	"github.com/zibbp/ganymede/internal/channel"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests/pgtest"
)

type endedKickStream struct {
	platform.Platform
	checked string
}

func (p *endedKickStream) GetLiveStream(context.Context, string) (*platform.LiveStreamInfo, error) {
	return &platform.LiveStreamInfo{ID: "42"}, nil
}

func (p *endedKickStream) CheckIfStreamIsLive(_ context.Context, slug string) (bool, error) {
	p.checked = slug
	return false, nil
}

func TestKickManualArchiveRejectsEndedStream(t *testing.T) {
	ctx := t.Context()
	store := database.NewDatabase(ctx, database.DatabaseConnectionInput{DBString: pgtest.ConnectionString(t), IsWorker: true})
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	ch := store.Client.Channel.Create().SetName("test_kick").SetExtLogin("test").SetDisplayName("test").SetExtID("kick:1").SetPlatform(utils.PlatformKick).SetImagePath("").SaveX(ctx)
	kick := &endedKickStream{}
	svc := archive.Service{ChannelService: &channel.Service{Store: store}, Platforms: platform.NewRegistry(map[utils.VideoPlatform]platform.Platform{utils.PlatformKick: kick})}
	for _, id := range []string{"", "41"} {
		kick.checked = ""
		_, err := svc.ArchiveLivestream(ctx, archive.ArchiveVideoInput{ChannelId: ch.ID, VerifiedLiveStreamID: id})
		require.ErrorIs(t, err, platform.ErrorNoStreamsFound{})
		require.Equal(t, "test", kick.checked)
	}
	require.Zero(t, store.Client.Vod.Query().CountX(ctx))
	require.Zero(t, store.Client.Queue.Query().CountX(ctx))
}
