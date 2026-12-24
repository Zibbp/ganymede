package vods_utility

import (
	"os"
	"path/filepath"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/tests/pgtest"
)

func TestDeleteVodRefusesUnsafePaths(t *testing.T) {
	videosDir := t.TempDir()
	tempDir := t.TempDir()
	outsideDir := t.TempDir()
	t.Setenv("VIDEOS_DIR", videosDir)
	t.Setenv("TEMP_DIR", tempDir)
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")

	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(t.Context()))
	store := &database.Database{SQLDB: db, Client: client}

	channel, err := client.Channel.Create().
		SetName("security-channel").
		SetDisplayName("Security Channel").
		SetImagePath(filepath.Join(videosDir, "security-channel", "profile.png")).
		Save(t.Context())
	require.NoError(t, err)

	canaryDir := filepath.Join(outsideDir, "canary")
	require.NoError(t, os.MkdirAll(canaryDir, 0o755))
	canaryFile := filepath.Join(canaryDir, "keep.txt")
	require.NoError(t, os.WriteFile(canaryFile, []byte("keep"), 0o644))

	rootCanary := filepath.Join(videosDir, "keep-root.txt")
	require.NoError(t, os.WriteFile(rootCanary, []byte("keep"), 0o644))

	createVOD := func(t *testing.T, folderName, videoPath string) *ent.Vod {
		t.Helper()
		v, err := client.Vod.Create().
			SetChannel(channel).
			SetExtID(filepath.Base(videoPath) + "-" + folderName).
			SetTitle("Security Test").
			SetWebThumbnailPath(filepath.Join(videosDir, "web.jpg")).
			SetVideoPath(videoPath).
			SetFolderName(folderName).
			Save(t.Context())
		require.NoError(t, err)
		return v
	}

	requireVodRemains := func(t *testing.T, id uuid.UUID) {
		t.Helper()
		_, err := client.Vod.Get(t.Context(), id)
		require.NoError(t, err)
	}

	t.Run("empty folder name", func(t *testing.T) {
		v := createVOD(t, "", filepath.Join(canaryDir, "video.mp4"))
		err := DeleteVod(t.Context(), store, v.ID, true)
		require.Error(t, err)
		require.FileExists(t, canaryFile)
		requireVodRemains(t, v.ID)
	})

	t.Run("outside videos directory", func(t *testing.T) {
		v := createVOD(t, "canary", filepath.Join(canaryDir, "video.mp4"))
		err := DeleteVod(t.Context(), store, v.ID, true)
		require.Error(t, err)
		require.FileExists(t, canaryFile)
		requireVodRemains(t, v.ID)
	})

	t.Run("videos root directory", func(t *testing.T) {
		v := createVOD(t, "keep-root.txt", filepath.Join(videosDir, "video.mp4"))
		err := DeleteVod(t.Context(), store, v.ID, true)
		require.Error(t, err)
		require.FileExists(t, rootCanary)
		requireVodRemains(t, v.ID)
	})

	t.Run("valid vod directory", func(t *testing.T) {
		vodDir := filepath.Join(videosDir, "security-channel", "folder")
		require.NoError(t, os.MkdirAll(vodDir, 0o755))
		vodFile := filepath.Join(vodDir, "video.mp4")
		require.NoError(t, os.WriteFile(vodFile, []byte("video"), 0o644))

		v := createVOD(t, "folder", vodFile)
		require.NoError(t, DeleteVod(t.Context(), store, v.ID, true))
		require.NoDirExists(t, vodDir)
		_, err := client.Vod.Get(t.Context(), v.ID)
		require.Error(t, err)
	})
}
