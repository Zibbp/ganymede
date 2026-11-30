package live

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests/pgtest"
)

type resumeTestPlatform struct {
	platform.Platform
	live      bool
	liveCalls int
}

func (p *resumeTestPlatform) CheckIfStreamIsLive(context.Context, string) (bool, error) {
	p.liveCalls++
	return p.live, nil
}

func TestShouldStartLiveArchive(t *testing.T) {
	ctx := t.Context()
	store := database.NewDatabase(ctx, database.DatabaseConnectionInput{DBString: pgtest.ConnectionString(t), IsWorker: true})
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	service := &Service{Store: store}
	channel := store.Client.Channel.Create().
		SetName("eerie").
		SetExtID("23161357").
		SetDisplayName("eerie").
		SetImagePath("").
		SaveX(ctx)
	lwc := store.Client.Live.Create().
		SetChannel(channel).
		SetWatchLive(true).
		SaveX(ctx)
	lwc.Edges.Channel = channel

	createArchive := func(streamID string, status utils.ArchiveStatus) *ent.Vod {
		return store.Client.Vod.Create().
			SetChannel(channel).
			SetExtID(streamID).
			SetExtStreamID(streamID).
			SetPlatform(utils.PlatformTwitch).
			SetType(utils.Live).
			SetTitle("Test live archive").
			SetStatus(status).
			SetWebThumbnailPath("").
			SetVideoPath("").
			SaveX(ctx)
	}

	tests := []struct {
		name          string
		statuses      []utils.ArchiveStatus
		streamLive    bool
		wantStart     bool
		wantLiveCalls int
	}{
		{
			name:          "resume finalizing archive while live",
			statuses:      []utils.ArchiveStatus{utils.ArchiveFinalizing},
			streamLive:    true,
			wantStart:     true,
			wantLiveCalls: 1,
		},
		{
			name:          "resume completed archive while live",
			statuses:      []utils.ArchiveStatus{utils.ArchiveCompleted},
			streamLive:    true,
			wantStart:     true,
			wantLiveCalls: 1,
		},
		{
			name:          "resume failed archive while live",
			statuses:      []utils.ArchiveStatus{utils.ArchiveFailed},
			streamLive:    true,
			wantStart:     true,
			wantLiveCalls: 1,
		},
		{
			name:          "skip completed archive after stream ended",
			statuses:      []utils.ArchiveStatus{utils.ArchiveCompleted},
			streamLive:    false,
			wantStart:     false,
			wantLiveCalls: 1,
		},
		{
			name:          "skip finalizing archive after stream ended",
			statuses:      []utils.ArchiveStatus{utils.ArchiveFinalizing},
			streamLive:    false,
			wantStart:     false,
			wantLiveCalls: 1,
		},
		{
			name:          "skip failed archive after stream ended",
			statuses:      []utils.ArchiveStatus{utils.ArchiveFailed},
			streamLive:    false,
			wantStart:     false,
			wantLiveCalls: 1,
		},
		{
			name:          "skip running capture",
			statuses:      []utils.ArchiveStatus{utils.ArchiveRunning},
			streamLive:    true,
			wantStart:     false,
			wantLiveCalls: 0,
		},
		{
			name:          "skip queued capture",
			statuses:      []utils.ArchiveStatus{utils.ArchiveQueued},
			streamLive:    true,
			wantStart:     false,
			wantLiveCalls: 0,
		},
		{
			name:          "skip when any capture is active",
			statuses:      []utils.ArchiveStatus{utils.ArchiveCompleted, utils.ArchiveRunning},
			streamLive:    true,
			wantStart:     false,
			wantLiveCalls: 0,
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			streamID := fmt.Sprintf("stream-%d", i)
			for _, status := range tt.statuses {
				createArchive(streamID, status)
			}
			fake := &resumeTestPlatform{live: tt.streamLive}
			service.PlatformTwitch = fake

			start, err := service.shouldStartLiveArchive(ctx, lwc, platform.LiveStreamInfo{ID: streamID})
			require.NoError(t, err)
			require.Equal(t, tt.wantStart, start)
			require.Equal(t, tt.wantLiveCalls, fake.liveCalls)
		})
	}
}
