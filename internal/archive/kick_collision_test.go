package archive_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/archive"
	"github.com/zibbp/ganymede/internal/channel"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests"
)

type stubTwitchVideoPlatform struct {
	platform.Platform
	video *platform.VideoInfo
}

func (s stubTwitchVideoPlatform) GetVideo(ctx context.Context, id string, withChapters bool, withMutedSegments bool) (*platform.VideoInfo, error) {
	return s.video, nil
}

func TestArchiveVideoRejectsSameNameKickChannel(t *testing.T) {
	app, err := tests.Setup(t)
	require.NoError(t, err)
	ctx := context.Background()

	_, err = app.ChannelService.CreateChannel(channel.Channel{
		ExtID:       "kick:999001",
		Name:        "collision_vod",
		DisplayName: "Collision VOD",
		ImagePath:   "/tmp/collision_vod/profile.png",
		Platform:    utils.PlatformKick,
	})
	require.NoError(t, err)

	app.ArchiveService.PlatformTwitch = stubTwitchVideoPlatform{
		video: &platform.VideoInfo{
			ID:           "tw-video-collision",
			UserLogin:    "collision_vod",
			Title:        "Collision video",
			Type:         "archive",
			ThumbnailURL: "https://example.com/thumb.jpg",
			CreatedAt:    time.Now().UTC(),
		},
	}

	_, err = app.ArchiveService.ArchiveVideo(ctx, archive.ArchiveVideoInput{
		VideoId: "tw-video-collision",
		Quality: utils.R720,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), `channel name "collision_vod" is used by a Kick channel`)
	require.Contains(t, err.Error(), "add the Twitch channel before the Kick channel with the same name")

	count, err := app.Database.Client.Vod.Query().Where(vod.ExtID("tw-video-collision")).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, count)
}
