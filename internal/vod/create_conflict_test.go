package vod_test

import (
	"errors"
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

	for _, roots := range [][2]string{
		{
			filepath.Join(videosDir, "channel_a", "shared-root"),
			filepath.Join(videosDir, "channel_a", "shared-root"),
		},
		{
			filepath.Join(videosDir, "channel_a", "nested-parent"),
			filepath.Join(videosDir, "channel_a", "nested-parent", "nested-child"),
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
