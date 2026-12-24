package database

import (
	"path/filepath"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/tests/pgtest"
)

func TestBackfillVodMetadataCanonicalizesAndDerivesFolderName(t *testing.T) {
	ctx := t.Context()
	videosDir := t.TempDir()
	t.Setenv("VIDEOS_DIR", videosDir)
	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))

	channel := client.Channel.Create().
		SetName("channel").
		SetDisplayName("Channel").
		SetImagePath(filepath.Join(videosDir, "channel", "profile.png")).
		SaveX(ctx)

	uncleanVideoPath := videosDir + "//channel//2024//06//folder//video.mp4"
	v := client.Vod.Create().
		SetChannel(channel).
		SetExtID("imported").
		SetTitle("Imported").
		SetWebThumbnailPath(videosDir + "//channel//2024//06//folder//web.jpg").
		SetVideoPath(uncleanVideoPath).
		SaveX(ctx)

	require.NoError(t, backfillVodMetadata(ctx, client))

	updated := client.Vod.GetX(ctx, v.ID)
	require.Equal(t, filepath.Join(videosDir, "channel", "2024", "06", "folder", "video.mp4"), updated.VideoPath)
	require.Equal(t, filepath.Join(videosDir, "channel", "2024", "06", "folder", "web.jpg"), updated.WebThumbnailPath)
	require.Equal(t, filepath.Join("2024", "06", "folder"), updated.FolderName)
}

func TestTempDirMigrateSkipsNewestImportWithEmptyTempPaths(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	store := &Database{SQLDB: db, Client: client}

	channel := client.Channel.Create().SetName("channel").SetDisplayName("Channel").SetImagePath("").SaveX(ctx)
	oldTempRoot := filepath.Join(t.TempDir(), "old-temp")
	newTempRoot := filepath.Join(t.TempDir(), "new-temp")

	olderID := uuid.New()
	older := client.Vod.Create().
		SetID(olderID).
		SetChannel(channel).
		SetExtID("older").
		SetTitle("Older").
		SetWebThumbnailPath("").
		SetVideoPath("").
		SetTmpVideoDownloadPath(filepath.Join(oldTempRoot, olderID.String(), "video.mp4")).
		SetCreatedAt(time.Now().Add(-time.Hour)).
		SaveX(ctx)
	_ = client.Vod.Create().
		SetChannel(channel).
		SetExtID("imported").
		SetTitle("Imported").
		SetWebThumbnailPath("").
		SetVideoPath("").
		SetCreatedAt(time.Now()).
		SaveX(ctx)

	require.NoError(t, store.TempDirMigrate(ctx, newTempRoot))

	updated := client.Vod.GetX(ctx, older.ID)
	require.Equal(t, filepath.Join(newTempRoot, olderID.String(), "video.mp4"), updated.TmpVideoDownloadPath)
}
