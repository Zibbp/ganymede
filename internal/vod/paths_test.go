package vod

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/utils"
)

func TestValidateVodPathsRejectsUntrustedPaths(t *testing.T) {
	videosDir := t.TempDir()
	tempDir := t.TempDir()
	outsideDir := t.TempDir()

	t.Setenv("VIDEOS_DIR", videosDir)
	t.Setenv("TEMP_DIR", tempDir)
	t.Setenv("TWITCH_CLIENT_ID", "test")
	t.Setenv("TWITCH_CLIENT_SECRET", "test")

	valid := Vod{
		VideoPath:            filepath.Join(videosDir, "channel", "folder", "video.mp4"),
		WebThumbnailPath:     filepath.Join(videosDir, "channel", "folder", "web.jpg"),
		ThumbnailPath:        filepath.Join(videosDir, "channel", "folder", "thumb.jpg"),
		ChatPath:             filepath.Join(videosDir, "channel", "folder", "chat.json"),
		TmpVideoDownloadPath: filepath.Join(tempDir, "download.mp4"),
	}

	t.Run("valid paths and empty optional fields", func(t *testing.T) {
		require.NoError(t, validateVodPaths(valid))
	})

	t.Run("optional fields may be empty", func(t *testing.T) {
		require.NoError(t, validateVodPaths(Vod{
			VideoPath:        filepath.Join(videosDir, "channel", "folder", "video.mp4"),
			WebThumbnailPath: filepath.Join(videosDir, "channel", "folder", "web.jpg"),
		}))
	})

	t.Run("paths must share the VOD archive directory", func(t *testing.T) {
		err := validateVodPaths(Vod{
			VideoPath:        filepath.Join(videosDir, "channel", "folder", "video.mp4"),
			WebThumbnailPath: filepath.Join(videosDir, "channel", "other", "web.jpg"),
		})
		require.Error(t, err)
		require.ErrorIs(t, err, utils.ErrInvalidPath)
	})

	t.Run("archive directory cannot be a shared parent directory", func(t *testing.T) {
		err := validateVodPaths(Vod{
			VideoPath:        filepath.Join(videosDir, "shared.mp4"),
			WebThumbnailPath: filepath.Join(videosDir, "shared.jpg"),
		})
		require.Error(t, err)
		require.ErrorIs(t, err, utils.ErrInvalidPath)
	})

	t.Run("folder name must be present in archive directory", func(t *testing.T) {
		err := validateVodPaths(Vod{
			FolderName:       "expected-folder",
			VideoPath:        filepath.Join(videosDir, "channel", "other", "video.mp4"),
			WebThumbnailPath: filepath.Join(videosDir, "channel", "other", "web.jpg"),
		})
		require.Error(t, err)
		require.ErrorIs(t, err, utils.ErrInvalidPath)
	})

	invalidCases := []struct {
		name string
		v    Vod
	}{
		{
			name: "url video path",
			v: Vod{
				VideoPath:        "http://127.0.0.1:8080/snapshot.png",
				WebThumbnailPath: filepath.Join(videosDir, "channel", "folder", "web.jpg"),
			},
		},
		{
			name: "video path outside videos dir",
			v: Vod{
				VideoPath:        filepath.Join(outsideDir, "channel", "folder", "video.mp4"),
				WebThumbnailPath: filepath.Join(videosDir, "channel", "folder", "web.jpg"),
			},
		},
		{
			name: "thumbnail path outside videos dir",
			v: Vod{
				VideoPath:        filepath.Join(videosDir, "channel", "folder", "video.mp4"),
				WebThumbnailPath: filepath.Join(outsideDir, "channel", "folder", "web.jpg"),
			},
		},
		{
			name: "traversal video path",
			v: Vod{
				VideoPath:        filepath.Join(videosDir, "..", "outside", "channel", "folder", "video.mp4"),
				WebThumbnailPath: filepath.Join(videosDir, "channel", "folder", "web.jpg"),
			},
		},
		{
			name: "temp path outside temp dir",
			v: Vod{
				VideoPath:            filepath.Join(videosDir, "channel", "folder", "video.mp4"),
				WebThumbnailPath:     filepath.Join(videosDir, "channel", "folder", "web.jpg"),
				TmpVideoDownloadPath: filepath.Join(videosDir, "channel", "folder", "download.mp4"),
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateVodPaths(tc.v)
			require.Error(t, err)
			require.True(t, errors.Is(err, utils.ErrInvalidPath))
		})
	}
}
