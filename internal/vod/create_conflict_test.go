package vod_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/utils"
	vods "github.com/zibbp/ganymede/internal/vod"
	vods_utility "github.com/zibbp/ganymede/internal/vod/utility"
	"github.com/zibbp/ganymede/tests/pgtest"
)

func TestCreateVodSerializesOverlappingArchiveRoots(t *testing.T) {
	ctx := t.Context()
	videosDir := t.TempDir()
	tempDir := t.TempDir()
	t.Setenv("VIDEOS_DIR", videosDir)
	t.Setenv("TEMP_DIR", tempDir)
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")

	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	store := &database.Database{SQLDB: db, Client: client}
	service := vods.NewService(store, nil, nil)

	channelA := client.Channel.Create().SetName("channel_a").SetDisplayName("A").SetImagePath("").SaveX(ctx)
	channelB := client.Channel.Create().SetName("channel_b").SetDisplayName("B").SetImagePath("").SaveX(ctx)

	symlinkTargetRoot := filepath.Join(videosDir, "channel_b", "real", "folder")
	require.NoError(t, os.MkdirAll(symlinkTargetRoot, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(videosDir, "channel_a"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(videosDir, "channel_b", "real"), filepath.Join(videosDir, "channel_a", "alias")))

	for _, roots := range [][2]string{
		{
			filepath.Join(videosDir, "channel_a", "shared-root"),
			filepath.Join(videosDir, "channel_a", "shared-root"),
		},
		{
			filepath.Join(videosDir, "channel_a", "nested-parent"),
			filepath.Join(videosDir, "channel_a", "nested-parent", "nested-child"),
		},
		{
			filepath.Join(videosDir, "channel_a", "alias", "folder"),
			filepath.Join(videosDir, "channel_b", "real", "folder"),
		},
	} {
		rootA, rootB := roots[0], roots[1]
		makeVod := func(channelID uuid.UUID, root, name string) vods.Vod {
			return vods.Vod{
				ID:               uuid.New(),
				ExtID:            name,
				Platform:         utils.PlatformTwitch,
				Type:             utils.Archive,
				Title:            name,
				WebThumbnailPath: filepath.Join(root, name+"-web.jpg"),
				VideoPath:        filepath.Join(root, name+".mp4"),
			}
		}
		dtoA := makeVod(channelA.ID, rootA, "a-"+uuid.NewString())
		dtoB := makeVod(channelB.ID, rootB, "b-"+uuid.NewString())

		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, errs[0] = service.CreateVod(dtoA, channelA.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, errs[1] = service.CreateVod(dtoB, channelB.ID)
		}()
		close(start)
		wg.Wait()

		successes := 0
		conflicts := 0
		for _, err := range errs {
			if err == nil {
				successes++
				continue
			}
			if errors.Is(err, utils.ErrInvalidPath) {
				conflicts++
			}
		}
		require.Equal(t, 1, successes, "errors: %v", errs)
		require.Equal(t, 1, conflicts, "errors: %v", errs)
	}
}

func TestCreateVodRejectsSymlinkAliasedArchiveRoot(t *testing.T) {
	ctx := t.Context()
	videosDir := t.TempDir()
	tempDir := t.TempDir()
	t.Setenv("VIDEOS_DIR", videosDir)
	t.Setenv("TEMP_DIR", tempDir)
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")

	realRoot := filepath.Join(videosDir, "channel", "real", "folder")
	require.NoError(t, os.MkdirAll(realRoot, 0o755))
	aliasRoot := filepath.Join(videosDir, "channel", "alias")
	require.NoError(t, os.Symlink(filepath.Join(videosDir, "channel", "real"), aliasRoot))

	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	store := &database.Database{SQLDB: db, Client: client}
	service := vods.NewService(store, nil, nil)
	channelA := client.Channel.Create().SetName("channel_a").SetDisplayName("A").SetImagePath("").SaveX(ctx)
	channelB := client.Channel.Create().SetName("channel_b").SetDisplayName("B").SetImagePath("").SaveX(ctx)

	newVod := func(channelID uuid.UUID, root, name string) vods.Vod {
		return vods.Vod{
			ID:               uuid.New(),
			ExtID:            name,
			Platform:         utils.PlatformTwitch,
			Type:             utils.Archive,
			Title:            name,
			WebThumbnailPath: filepath.Join(root, name+"-web.jpg"),
			VideoPath:        filepath.Join(root, name+".mp4"),
		}
	}
	_, err := service.CreateVod(newVod(channelA.ID, realRoot, "a"), channelA.ID)
	require.NoError(t, err)

	_, err = service.CreateVod(newVod(channelB.ID, filepath.Join(aliasRoot, "folder"), "b"), channelB.ID)
	require.Error(t, err)
	require.ErrorIs(t, err, utils.ErrInvalidPath)
}

func TestDeleteVodRefusesSymlinkRedirectedDirectory(t *testing.T) {
	ctx := t.Context()
	videosDir := t.TempDir()
	tempDir := t.TempDir()
	t.Setenv("VIDEOS_DIR", videosDir)
	t.Setenv("TEMP_DIR", tempDir)
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")

	realRoot := filepath.Join(videosDir, "channel", "real", "folder")
	require.NoError(t, os.MkdirAll(realRoot, 0o755))
	videoFile := filepath.Join(realRoot, "video.mp4")
	require.NoError(t, os.WriteFile(videoFile, []byte("media"), 0o644))
	aliasRoot := filepath.Join(videosDir, "channel", "alias")
	require.NoError(t, os.Symlink(filepath.Join(videosDir, "channel", "real"), aliasRoot))

	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	store := &database.Database{SQLDB: db, Client: client}
	channel := client.Channel.Create().SetName("channel").SetDisplayName("Channel").SetImagePath("").SaveX(ctx)
	aliasVideoPath := filepath.Join(aliasRoot, "folder", "video.mp4")
	v := client.Vod.Create().
		SetChannel(channel).
		SetExtID("alias").
		SetTitle("Alias").
		SetWebThumbnailPath(filepath.Join(aliasRoot, "folder", "web.jpg")).
		SetVideoPath(aliasVideoPath).
		SetFolderName("folder").
		SaveX(ctx)

	err := vods_utility.DeleteVod(ctx, store, v.ID, true)
	require.Error(t, err)
	require.ErrorIs(t, err, utils.ErrInvalidPath)
	_, statErr := os.Stat(videoFile)
	require.NoError(t, statErr, "alias deletion must not remove the real archive files")
	_, queryErr := client.Vod.Get(ctx, v.ID)
	require.NoError(t, queryErr, "vod row must remain after refused file deletion")
}

func TestCreateVodRejectsLegacyFinalArtifactPathInNewArchiveRoot(t *testing.T) {
	ctx := t.Context()
	videosDir := t.TempDir()
	tempDir := t.TempDir()
	t.Setenv("VIDEOS_DIR", videosDir)
	t.Setenv("TEMP_DIR", tempDir)
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")
	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	store := &database.Database{SQLDB: db, Client: client}
	service := vods.NewService(store, nil, nil)

	channelA := client.Channel.Create().SetName("channel_a").SetDisplayName("A").SetImagePath("").SaveX(ctx)
	channelB := client.Channel.Create().SetName("channel_b").SetDisplayName("B").SetImagePath("").SaveX(ctx)
	client.Vod.Create().
		SetChannel(channelA).
		SetExtID("legacy").
		SetTitle("Legacy").
		SetWebThumbnailPath(filepath.Join(videosDir, "channel", "A", "web.jpg")).
		SetVideoPath(filepath.Join(videosDir, "channel", "A", "video.mp4")).
		SetChatPath(filepath.Join(videosDir, "channel", "B", "chat.json")).
		SetFolderName("A").
		SaveX(ctx)

	_, err := service.CreateVod(vods.Vod{
		ID:               uuid.New(),
		ExtID:            "new",
		Platform:         utils.PlatformTwitch,
		Type:             utils.Archive,
		Title:            "New",
		WebThumbnailPath: filepath.Join(videosDir, "channel", "B", "new-web.jpg"),
		VideoPath:        filepath.Join(videosDir, "channel", "B", "new.mp4"),
	}, channelB.ID)
	require.Error(t, err)
	require.ErrorIs(t, err, utils.ErrInvalidPath)
}

func TestDeleteVodAcceptsResolvedPathUnderSymlinkedVideosRoot(t *testing.T) {
	ctx := t.Context()
	realVideosDir := t.TempDir()
	aliasVideosDir := filepath.Join(t.TempDir(), "videos-link")
	require.NoError(t, os.Symlink(realVideosDir, aliasVideosDir))
	tempDir := t.TempDir()
	t.Setenv("VIDEOS_DIR", aliasVideosDir)
	t.Setenv("TEMP_DIR", tempDir)
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")

	archiveDir := filepath.Join(realVideosDir, "channel", "folder")
	require.NoError(t, os.MkdirAll(archiveDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(archiveDir, "video.mp4"), []byte("media"), 0o644))

	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	store := &database.Database{SQLDB: db, Client: client}
	channel := client.Channel.Create().SetName("channel").SetDisplayName("Channel").SetImagePath("").SaveX(ctx)
	v := client.Vod.Create().
		SetChannel(channel).
		SetExtID("resolved-root").
		SetTitle("Resolved Root").
		SetWebThumbnailPath(filepath.Join(archiveDir, "web.jpg")).
		SetVideoPath(filepath.Join(archiveDir, "video.mp4")).
		SetFolderName("folder").
		SaveX(ctx)

	require.NoError(t, vods_utility.DeleteVod(ctx, store, v.ID, true))
	_, err := os.Stat(archiveDir)
	require.True(t, os.IsNotExist(err), "resolved archive directory should be deleted")
}
