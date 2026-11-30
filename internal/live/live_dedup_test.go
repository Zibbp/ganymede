package live

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests/pgtest"
)

func TestStreamArchives(t *testing.T) {
	ctx := t.Context()
	store := database.NewDatabase(ctx, database.DatabaseConnectionInput{DBString: pgtest.ConnectionString(t), IsWorker: true})
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	service := &Service{Store: store}
	channel := store.Client.Channel.Create().SetName("eerie").SetDisplayName("eerie").SetImagePath("").SaveX(ctx)

	createVod := func(streamID string, videoPlatform utils.VideoPlatform, status utils.ArchiveStatus) *ent.Vod {
		return store.Client.Vod.Create().
			SetChannel(channel).
			SetExtID(streamID).
			SetExtStreamID(streamID).
			SetPlatform(videoPlatform).
			SetType(utils.Live).
			SetTitle("Test live archive").
			SetStatus(status).
			SetWebThumbnailPath("").
			SetVideoPath("").
			SaveX(ctx)
	}

	vod := createVod("318416374626", utils.PlatformTwitch, utils.ArchiveFinalizing)
	archives, err := service.streamArchives(ctx, channel.ID, utils.PlatformTwitch, "318416374626")
	require.NoError(t, err)
	require.Len(t, archives, 1)
	require.Equal(t, vod.ID, archives[0].ID)

	createVod("other-stream", utils.PlatformTwitch, utils.ArchiveQueued)
	archives, err = service.streamArchives(ctx, channel.ID, utils.PlatformTwitch, "other-stream")
	require.NoError(t, err)
	require.Len(t, archives, 1)

	archives, err = service.streamArchives(ctx, channel.ID, utils.PlatformTwitch, "unknown-stream")
	require.NoError(t, err)
	require.Empty(t, archives, "a new broadcast has a different stream ID")

	archives, err = service.streamArchives(ctx, channel.ID, utils.PlatformTwitch, "")
	require.NoError(t, err)
	require.Empty(t, archives)

	createVod("youtube-stream", utils.PlatformYoutube, utils.ArchiveRunning)
	archives, err = service.streamArchives(ctx, channel.ID, utils.PlatformYoutube, "youtube-stream")
	require.NoError(t, err)
	require.Len(t, archives, 1)
	archives, err = service.streamArchives(ctx, channel.ID, utils.PlatformTwitch, "youtube-stream")
	require.NoError(t, err)
	require.Empty(t, archives, "stream identity includes the platform")
}

func TestShouldResumeArchive(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statuses   []utils.ArchiveStatus
		streamLive bool
		want       bool
	}{
		{name: "no archive", streamLive: true, want: false},
		{name: "queued capture", statuses: []utils.ArchiveStatus{utils.ArchiveQueued}, streamLive: true, want: false},
		{name: "running capture", statuses: []utils.ArchiveStatus{utils.ArchiveRunning}, streamLive: true, want: false},
		{name: "finalizing while live", statuses: []utils.ArchiveStatus{utils.ArchiveFinalizing}, streamLive: true, want: true},
		{name: "completed while live", statuses: []utils.ArchiveStatus{utils.ArchiveCompleted}, streamLive: true, want: true},
		{name: "failed while live", statuses: []utils.ArchiveStatus{utils.ArchiveFailed}, streamLive: true, want: true},
		{name: "completed after stream ended", statuses: []utils.ArchiveStatus{utils.ArchiveCompleted}, streamLive: false, want: false},
		{name: "failed after stream ended", statuses: []utils.ArchiveStatus{utils.ArchiveFailed}, streamLive: false, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			archives := make([]*ent.Vod, 0, len(tt.statuses))
			for _, status := range tt.statuses {
				archives = append(archives, &ent.Vod{Status: status})
			}
			require.Equal(t, tt.want, shouldResumeArchive(archives, tt.streamLive))
		})
	}
}

func TestHasActiveCapture(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		statuses []utils.ArchiveStatus
		want     bool
	}{
		{name: "queued", statuses: []utils.ArchiveStatus{utils.ArchiveQueued}, want: true},
		{name: "running", statuses: []utils.ArchiveStatus{utils.ArchiveRunning}, want: true},
		{name: "finalizing", statuses: []utils.ArchiveStatus{utils.ArchiveFinalizing}, want: false},
		{name: "completed", statuses: []utils.ArchiveStatus{utils.ArchiveCompleted}, want: false},
		{name: "failed", statuses: []utils.ArchiveStatus{utils.ArchiveFailed}, want: false},
		{name: "mixed", statuses: []utils.ArchiveStatus{utils.ArchiveCompleted, utils.ArchiveRunning}, want: true},
		{name: "none", statuses: nil, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			archives := make([]*ent.Vod, 0, len(tt.statuses))
			for _, status := range tt.statuses {
				archives = append(archives, &ent.Vod{Status: status})
			}
			require.Equal(t, tt.want, hasActiveCapture(archives))
		})
	}
}
