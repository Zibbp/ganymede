package http_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	internalHttp "github.com/zibbp/ganymede/internal/transport/http"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests"
)

func TestVodAndChannelPathValidationHTTP(t *testing.T) {
	e, err := tests.SetupHTTP(t)
	require.NoError(t, err)
	loginAdmin(t, e)

	videosDir := os.Getenv("VIDEOS_DIR")
	require.NotEmpty(t, videosDir)
	outsideDir := t.TempDir()

	channel := e.POST("/channel").
		WithJSON(map[string]any{
			"name":         "security_test_channel",
			"display_name": "Security Test Channel",
			"image_path":   filepath.Join(videosDir, "security_test_channel", "profile.png"),
		}).
		Expect().
		Status(http.StatusOK).
		JSON().Object()
	channelID := channel.Path("$.data.id").String().Raw()
	require.NotEmpty(t, channelID)

	channelUpdateBase := map[string]any{
		"name":         "security_test_channel",
		"display_name": "Security Test Channel",
		"image_path":   filepath.Join(videosDir, "security_test_channel", "profile.png"),
	}

	t.Run("negative retention days rejected", func(t *testing.T) {
		body := map[string]any{
			"name":           channelUpdateBase["name"],
			"display_name":   channelUpdateBase["display_name"],
			"image_path":     channelUpdateBase["image_path"],
			"retention":      true,
			"retention_days": -1,
		}
		e.PUT("/channel/" + channelID).
			WithJSON(body).
			Expect().
			Status(http.StatusBadRequest)
	})

	t.Run("zero retention days rejected when enabled", func(t *testing.T) {
		body := map[string]any{
			"name":           channelUpdateBase["name"],
			"display_name":   channelUpdateBase["display_name"],
			"image_path":     channelUpdateBase["image_path"],
			"retention":      true,
			"retention_days": 0,
		}
		e.PUT("/channel/" + channelID).
			WithJSON(body).
			Expect().
			Status(http.StatusBadRequest)
	})

	t.Run("valid retention days accepted", func(t *testing.T) {
		body := map[string]any{
			"name":           channelUpdateBase["name"],
			"display_name":   channelUpdateBase["display_name"],
			"image_path":     channelUpdateBase["image_path"],
			"retention":      true,
			"retention_days": 1,
		}
		e.PUT("/channel/" + channelID).
			WithJSON(body).
			Expect().
			Status(http.StatusOK)
	})

	makeVodRequest := func(extID, videoPath string) internalHttp.CreateVodRequest {
		return internalHttp.CreateVodRequest{
			ChannelID:        channelID,
			ExtID:            extID,
			Platform:         utils.PlatformTwitch,
			Type:             utils.Archive,
			Title:            "Security Test",
			Duration:         10,
			Views:            1,
			Status:           utils.ArchiveCompleted,
			WebThumbnailPath: filepath.Join(videosDir, "security_test_channel", extID, extID+"-web.jpg"),
			VideoPath:        videoPath,
			StreamedAt:       time.Now().Format(time.RFC3339),
		}
	}

	t.Run("url video path rejected", func(t *testing.T) {
		req := makeVodRequest("url-vod", "http://127.0.0.1:8080/snapshot.png")
		e.POST("/vod").
			WithJSON(req).
			Expect().
			Status(http.StatusBadRequest)
	})

	t.Run("outside video path rejected", func(t *testing.T) {
		req := makeVodRequest("outside-vod", filepath.Join(outsideDir, "video.mp4"))
		e.POST("/vod").
			WithJSON(req).
			Expect().
			Status(http.StatusBadRequest)
	})

	t.Run("valid vod paths accepted and invalid update rejected", func(t *testing.T) {
		req := makeVodRequest("valid-vod", filepath.Join(videosDir, "security_test_channel", "valid-vod", "valid-vod.mp4"))
		created := e.POST("/vod").
			WithJSON(req).
			Expect().
			Status(http.StatusOK).
			JSON().Object()
		vodID := created.Path("$.data.id").String().Raw()
		require.NotEmpty(t, vodID)
		require.Equal(t, "valid-vod", created.Path("$.data.folder_name").String().Raw())

		badUpdate := req
		badUpdate.ExtID = "valid-vod-updated"
		badUpdate.VideoPath = "http://127.0.0.1:8080/snapshot.png"
		e.PUT("/vod/" + vodID).
			WithJSON(badUpdate).
			Expect().
			Status(http.StatusBadRequest)

		// Paths may not be reparented to a different archive directory.
		movedUpdate := req
		movedUpdate.ExtID = "valid-vod-updated"
		movedUpdate.VideoPath = filepath.Join(videosDir, "security_test_channel", "moved", "valid-vod.mp4")
		movedUpdate.WebThumbnailPath = filepath.Join(videosDir, "security_test_channel", "moved", "valid-vod-web.jpg")
		e.PUT("/vod/" + vodID).
			WithJSON(movedUpdate).
			Expect().
			Status(http.StatusBadRequest)

		// Another VOD cannot claim an archive directory nested under this one.
		nested := makeVodRequest("nested-vod", filepath.Join(videosDir, "security_test_channel", "valid-vod", "nested", "nested-vod.mp4"))
		nested.WebThumbnailPath = filepath.Join(videosDir, "security_test_channel", "valid-vod", "nested", "nested-vod-web.jpg")
		e.POST("/vod").
			WithJSON(nested).
			Expect().
			Status(http.StatusBadRequest)
	})

	t.Run("http imported vod populates folder name for file deletion", func(t *testing.T) {
		archiveDir := filepath.Join(videosDir, "security_test_channel", "delete-vod")
		require.NoError(t, os.MkdirAll(archiveDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(archiveDir, "delete-vod.mp4"), []byte("media"), 0o644))
		req := makeVodRequest("delete-vod", filepath.Join(archiveDir, "delete-vod.mp4"))
		created := e.POST("/vod").
			WithJSON(req).
			Expect().
			Status(http.StatusOK).
			JSON().Object()
		vodID := created.Path("$.data.id").String().Raw()
		require.Equal(t, "delete-vod", created.Path("$.data.folder_name").String().Raw())

		e.DELETE("/vod/"+vodID).
			WithQuery("delete_files", "true").
			Expect().
			Status(http.StatusOK)
		_, err := os.Stat(archiveDir)
		require.True(t, os.IsNotExist(err), "archive directory should be deleted")
	})
}
