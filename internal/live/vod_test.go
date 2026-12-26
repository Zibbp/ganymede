package live

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests/pgtest"
)

type vodWatchTestPlatform struct {
	platform.Platform

	mu              sync.Mutex
	videosByChannel map[string][]platform.VideoInfo
	detailsByID     map[string]*platform.VideoInfo
	getVideosCalls  map[string]int
	getVideosCtxErr map[string]error
	getVideoCalls   int
}

func (p *vodWatchTestPlatform) GetVideos(ctx context.Context, channelID string, _ platform.VideoType, _ bool, _ bool) ([]platform.VideoInfo, error) {
	p.mu.Lock()
	p.getVideosCalls[channelID]++
	p.mu.Unlock()

	if err := ctx.Err(); err != nil {
		p.mu.Lock()
		p.getVideosCtxErr[channelID] = err
		p.mu.Unlock()
		return nil, err
	}
	return p.videosByChannel[channelID], nil
}

func (p *vodWatchTestPlatform) GetVideo(ctx context.Context, id string, _ bool, _ bool) (*platform.VideoInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()
	p.getVideoCalls++
	detail := p.detailsByID[id]
	p.mu.Unlock()
	if detail != nil {
		return detail, nil
	}

	<-ctx.Done()
	return nil, ctx.Err()
}

func TestCheckVodWatchedChannelsSkipsOldVideosBeforeFetchingDetails(t *testing.T) {
	ctx := t.Context()
	store := database.NewDatabase(ctx, database.DatabaseConnectionInput{DBString: pgtest.ConnectionString(t), IsWorker: true})
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	createWatch := func(name string) {
		channel := store.Client.Channel.Create().
			SetName(name).
			SetExtID(name + "-ext").
			SetDisplayName(name).
			SetImagePath("").
			SetPlatform(utils.PlatformTwitch).
			SaveX(ctx)
		store.Client.Live.Create().
			SetChannel(channel).
			SetWatchVod(true).
			SetDownloadArchives(true).
			SetVideoAge(2).
			SaveX(ctx)
	}
	createWatch("old-videos")
	createWatch("healthy")

	titleChannel := store.Client.Channel.Create().
		SetName("title-filtered").
		SetExtID("title-filtered-ext").
		SetDisplayName("title-filtered").
		SetImagePath("").
		SetPlatform(utils.PlatformTwitch).
		SaveX(ctx)
	titleWatch := store.Client.Live.Create().
		SetChannel(titleChannel).
		SetWatchVod(true).
		SetDownloadArchives(true).
		SetVideoAge(0).
		SaveX(ctx)
	store.Client.LiveTitleRegex.Create().
		SetNegative(false).
		SetRegex("keep").
		SetApplyToVideos(true).
		SetLive(titleWatch).
		SaveX(ctx)

	zeroTimestampChannel := store.Client.Channel.Create().
		SetName("zero-timestamp").
		SetExtID("zero-timestamp-ext").
		SetDisplayName("zero-timestamp").
		SetImagePath("").
		SetPlatform(utils.PlatformTwitch).
		SaveX(ctx)
	zeroTimestampWatch := store.Client.Live.Create().
		SetChannel(zeroTimestampChannel).
		SetWatchVod(true).
		SetDownloadArchives(true).
		SetVideoAge(2).
		SetBlacklistCategories(true).
		SaveX(ctx)
	store.Client.LiveCategory.Create().
		SetName("Excluded").
		SetLive(zeroTimestampWatch).
		SaveX(ctx)

	oldVideos := make([]platform.VideoInfo, 120)
	for i := range oldVideos {
		oldVideos[i] = platform.VideoInfo{
			ID:        fmt.Sprintf("old-%d", i),
			Title:     "old video",
			CreatedAt: time.Now().AddDate(0, 0, -10),
		}
	}
	fake := &vodWatchTestPlatform{
		videosByChannel: map[string][]platform.VideoInfo{
			"old-videos-ext": oldVideos,
			"title-filtered-ext": {
				{ID: "filtered", Title: "skip me", CreatedAt: time.Now()},
			},
			"zero-timestamp-ext": {
				{ID: "missing-list-timestamp", Title: "recent detail"},
			},
		},
		detailsByID: map[string]*platform.VideoInfo{
			"missing-list-timestamp": {
				ID:        "missing-list-timestamp",
				CreatedAt: time.Now().Add(-time.Hour),
				Category:  stringPtr("Excluded"),
			},
		},
		getVideosCalls:  map[string]int{},
		getVideosCtxErr: map[string]error{},
	}
	service := &Service{Store: store, PlatformTwitch: fake}

	checkCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	require.NoError(t, service.CheckVodWatchedChannels(checkCtx, zerolog.Nop()))

	require.Equal(t, 1, fake.getVideoCalls, "only the zero-timestamp fallback should trigger a per-video API call")
	require.Equal(t, 1, fake.getVideosCalls["old-videos-ext"])
	require.Equal(t, 1, fake.getVideosCalls["title-filtered-ext"])
	require.Equal(t, 1, fake.getVideosCalls["zero-timestamp-ext"])
	require.Equal(t, 1, fake.getVideosCalls["healthy-ext"], "remaining watched channels must still be checked")
	require.Empty(t, fake.getVideosCtxErr)
}

func stringPtr(value string) *string {
	return &value
}
