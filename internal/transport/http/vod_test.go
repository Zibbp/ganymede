package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/ent/predicate"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/internal/vod"
)

type searchVodServiceStub struct {
	VodService
	search func([]predicate.Vod) (vod.Pagination, error)
}

func (s searchVodServiceStub) SearchVods(_ context.Context, _, _ int, _ []utils.VodType, predicates []predicate.Vod, _ utils.VideoSort, _ utils.SortOrder) (vod.Pagination, error) {
	return s.search(predicates)
}

type paginationVodServiceStub struct {
	VodService
	called bool
	query  string
	sortBy utils.VideoSort
	order  utils.SortOrder
	limit  int
	offset int
}

func (s *paginationVodServiceStub) GetVodsPagination(_ echo.Context, limit int, offset int, _ uuid.UUID, _ []utils.VodType, _ uuid.UUID, _ []utils.ArchiveStatus, query string, sortBy utils.VideoSort, sortOrder utils.SortOrder) (vod.Pagination, error) {
	s.called = true
	s.query = query
	s.sortBy = sortBy
	s.order = sortOrder
	s.limit = limit
	s.offset = offset
	return vod.Pagination{Limit: limit, Offset: offset}, nil
}

type ffprobeVodServiceStub struct {
	VodService
	video  *ent.Vod
	called bool
}

func (s *ffprobeVodServiceStub) GetVod(context.Context, uuid.UUID, bool, bool, bool, bool) (*ent.Vod, error) {
	s.called = true
	return s.video, nil
}

func TestGetFFprobeRejectsUntrustedVideoPath(t *testing.T) {
	t.Setenv("VIDEOS_DIR", t.TempDir())
	t.Setenv("TEMP_DIR", t.TempDir())
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")

	stub := &ffprobeVodServiceStub{
		video: &ent.Vod{
			ID:        uuid.New(),
			VideoPath: "http://127.0.0.1:8080/snapshot.png",
		},
	}
	e := echo.New()
	h := Handler{Service: Services{VodService: stub}}
	vodID := uuid.NewString()
	req := httptest.NewRequest(http.MethodPost, "/vod/"+vodID+"/ffprobe", nil)
	rec := httptest.NewRecorder()
	ctx := e.NewContext(req, rec)
	ctx.SetParamNames("id")
	ctx.SetParamValues(vodID)
	require.NoError(t, h.GetFFprobe(ctx))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.True(t, stub.called)
	require.Contains(t, rec.Body.String(), "invalid path")
}

func TestGetVodsPaginationPassesSearchAndAdminSort(t *testing.T) {
	stub := &paginationVodServiceStub{}
	e := echo.New()
	h := Handler{Service: Services{VodService: stub}}
	req := httptest.NewRequest(http.MethodGet, "/vod/paginate?limit=25&offset=50&q=archive&sort_by=channel&order=asc", nil)
	rec := httptest.NewRecorder()
	require.NoError(t, h.GetVodsPagination(e.NewContext(req, rec)))
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, stub.called)
	require.Equal(t, "archive", stub.query)
	require.Equal(t, utils.SortChannel, stub.sortBy)
	require.Equal(t, utils.SortOrderAsc, stub.order)
	require.Equal(t, 25, stub.limit)
	require.Equal(t, 50, stub.offset)

	invalidReq := httptest.NewRequest(http.MethodGet, "/vod/paginate?limit=25&offset=0&sort_by=unknown", nil)
	invalidRec := httptest.NewRecorder()
	require.NoError(t, h.GetVodsPagination(e.NewContext(invalidReq, invalidRec)))
	require.Equal(t, http.StatusBadRequest, invalidRec.Code)
}

func TestSearchVodsNotes(t *testing.T) {
	t.Parallel()

	for _, fields := range []string{"notes", "title,notes"} {
		t.Run(fields, func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			e.Validator = &utils.CustomValidator{Validator: validator.New()}
			called := false
			h := Handler{Service: Services{VodService: searchVodServiceStub{
				search: func(predicates []predicate.Vod) (vod.Pagination, error) {
					called = true
					require.Len(t, predicates, len(strings.Split(fields, ",")))
					selector := sql.Dialect(dialect.Postgres).Select().From(sql.Table("vods"))
					for _, p := range predicates {
						p(selector)
					}
					query, args := selector.Query()
					require.Contains(t, query, `"notes" ILIKE`)
					require.Contains(t, args, "%kept for tutorial%")
					if fields == "notes" {
						require.NotContains(t, query, `"title"`)
					} else {
						require.Contains(t, query, `"title" ILIKE`)
					}
					return vod.Pagination{}, nil
				},
			}}}
			req := httptest.NewRequest(http.MethodGet, "/vod/search?q=kept+for+tutorial&fields="+fields+"&limit=10&offset=0", nil)
			rec := httptest.NewRecorder()
			require.NoError(t, h.SearchVods(e.NewContext(req, rec)))
			require.Equal(t, http.StatusOK, rec.Code)
			require.True(t, called)
		})
	}
}

func TestGenerateThumbnailsVTTEscapesImagePath(t *testing.T) {
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")
	t.Setenv("CDN_URL", "https://cdn.example.com")

	metadata := SpriteMetadata{
		Duration:       60,
		SpriteImages:   []string{"/videos/channel/my folder/sprite#001.jpg"},
		SpriteInterval: 60,
		SpriteRows:     1,
		SpriteColumns:  1,
		SpriteHeight:   124,
		SpriteWidth:    220,
	}

	vtt, err := GenerateThumbnailsVTT(metadata)
	if err != nil {
		t.Fatalf("GenerateThumbnailsVTT() unexpected error: %v", err)
	}

	expectedURL := "https://cdn.example.com/videos/channel/my%20folder/sprite%23001.jpg#xywh=0,0,220,124"
	if !strings.Contains(vtt, expectedURL) {
		t.Fatalf("expected escaped URL in VTT.\nexpected contains: %q\nactual: %q", expectedURL, vtt)
	}
}

func TestGenerateThumbnailsVTTRootsRelativeSpritePaths(t *testing.T) {
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")

	metadata := SpriteMetadata{
		Duration:       60,
		SpriteImages:   []string{"dev/videos/channel/sprites/sprite-000.jpg"},
		SpriteInterval: 60,
		SpriteRows:     1,
		SpriteColumns:  1,
		SpriteHeight:   124,
		SpriteWidth:    220,
	}

	t.Run("without CDN_URL", func(t *testing.T) {
		t.Setenv("CDN_URL", "")
		vtt, err := GenerateThumbnailsVTT(metadata)
		require.NoError(t, err)
		require.Contains(t, vtt, "\n/dev/videos/channel/sprites/sprite-000.jpg#xywh=0,0,220,124\n")
	})

	t.Run("with CDN_URL", func(t *testing.T) {
		t.Setenv("CDN_URL", "http://localhost:4000/")
		vtt, err := GenerateThumbnailsVTT(metadata)
		require.NoError(t, err)
		require.Contains(t, vtt, "\nhttp://localhost:4000/dev/videos/channel/sprites/sprite-000.jpg#xywh=0,0,220,124\n")
	})
}
