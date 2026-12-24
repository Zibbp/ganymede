package vod_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/utils"
	vods "github.com/zibbp/ganymede/internal/vod"
	"github.com/zibbp/ganymede/tests/pgtest"
)

func TestGetVodsPaginationSearchAndAdminSorting(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	store := &database.Database{SQLDB: db, Client: client}

	channelA := client.Channel.Create().SetName("channel_a").SetDisplayName("Alpha").SetImagePath("").SaveX(ctx)
	channelB := client.Channel.Create().SetName("channel_b").SetDisplayName("Beta").SetImagePath("").SaveX(ctx)
	v1 := client.Vod.Create().
		SetChannel(channelB).
		SetExtID("ext-old").
		SetTitle("Zulu").
		SetWebThumbnailPath("").
		SetVideoPath("").
		SetStreamedAt(time.Now().Add(-48 * time.Hour)).
		SetStorageSizeBytes(300).
		SetLocked(false).
		SaveX(ctx)
	v2 := client.Vod.Create().
		SetChannel(channelA).
		SetExtID("ext-new").
		SetTitle("Alpha Tutorial").
		SetWebThumbnailPath("").
		SetVideoPath("").
		SetStreamedAt(time.Now()).
		SetStorageSizeBytes(100).
		SetLocked(true).
		SaveX(ctx)

	service := vods.NewService(store, nil, nil)
	c := echo.New().NewContext(httptest.NewRequest("GET", "/", nil), httptest.NewRecorder())

	t.Run("search title case-insensitively", func(t *testing.T) {
		result, err := service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, "tutorial", utils.SortTitle, utils.SortOrderAsc)
		require.NoError(t, err)
		require.Equal(t, 1, result.TotalCount)
		require.Len(t, result.Data, 1)
		require.Equal(t, v2.ID, result.Data[0].ID)
	})

	t.Run("search exact older vod uuid", func(t *testing.T) {
		result, err := service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, v1.ID.String(), utils.SortCreated, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Equal(t, 1, result.TotalCount)
		require.Len(t, result.Data, 1)
		require.Equal(t, v1.ID, result.Data[0].ID)
	})

	t.Run("search partial uuid, channel uuid, and streamed date", func(t *testing.T) {
		result, err := service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, v1.ID.String()[:8], utils.SortDate, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Equal(t, 1, result.TotalCount)
		require.Equal(t, v1.ID, result.Data[0].ID)

		result, err = service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, channelA.ID.String()[:8], utils.SortDate, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Equal(t, 1, result.TotalCount)
		require.Equal(t, v2.ID, result.Data[0].ID)

		result, err = service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, v2.StreamedAt.UTC().Format("2006-01-02"), utils.SortDate, utils.SortOrderDesc)
		require.NoError(t, err)
		require.GreaterOrEqual(t, result.TotalCount, 1)
		found := false
		for _, item := range result.Data {
			if item.ID == v2.ID {
				found = true
				break
			}
		}
		require.True(t, found)
	})

	t.Run("literal wildcard search does not match everything", func(t *testing.T) {
		result, err := service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, "%", utils.SortDate, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Zero(t, result.TotalCount)
	})

	t.Run("search channel name and external id", func(t *testing.T) {
		result, err := service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, "ext-new", utils.SortDate, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Equal(t, 1, result.TotalCount)
		require.Equal(t, v2.ID, result.Data[0].ID)

		result, err = service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, "channel_a", utils.SortDate, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Equal(t, 1, result.TotalCount)
		require.Equal(t, v2.ID, result.Data[0].ID)
	})

	t.Run("admin sort fields", func(t *testing.T) {
		result, err := service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, "", utils.SortChannel, utils.SortOrderAsc)
		require.NoError(t, err)
		require.Len(t, result.Data, 2)
		require.Equal(t, v2.ID, result.Data[0].ID)
		require.Equal(t, v1.ID, result.Data[1].ID)

		result, err = service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, "", utils.SortStorageSize, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Equal(t, v1.ID, result.Data[0].ID)

		result, err = service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, "", utils.SortLocked, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Equal(t, v2.ID, result.Data[0].ID)

		result, err = service.GetVodsPagination(c, 10, 0, uuid.Nil, nil, uuid.Nil, nil, "", utils.SortTitle, utils.SortOrderDesc)
		require.NoError(t, err)
		require.Equal(t, v1.ID, result.Data[0].ID)
	})
}
