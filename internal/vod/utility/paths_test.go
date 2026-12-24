package vods_utility

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
)

func TestValidateVodPathSet(t *testing.T) {
	videosDir := t.TempDir()
	tempDir := t.TempDir()
	outsideDir := t.TempDir()
	env := config.EnvConfig{VideosDir: videosDir, TempDir: tempDir}

	valid := VodPathSet{
		FolderName:           "folder",
		VideoPath:            filepath.Join(videosDir, "channel", "folder", "video.mp4"),
		WebThumbnailPath:     filepath.Join(videosDir, "channel", "folder", "web.jpg"),
		ChatPath:             filepath.Join(videosDir, "channel", "folder", "chat.json"),
		TmpVideoDownloadPath: filepath.Join(tempDir, "video.mp4"),
	}
	require.NoError(t, ValidateVodPathSet(valid, env))

	t.Run("empty path set is allowed", func(t *testing.T) {
		require.NoError(t, ValidateVodPathSet(VodPathSet{}, env))
	})

	t.Run("shared archive root rejected", func(t *testing.T) {
		p := valid
		p.WebThumbnailPath = filepath.Join(videosDir, "channel", "other", "web.jpg")
		err := ValidateVodPathSet(p, env)
		require.Error(t, err)
		require.ErrorIs(t, err, utils.ErrInvalidPath)
	})

	t.Run("shared parent directory rejected", func(t *testing.T) {
		p := VodPathSet{
			VideoPath:        filepath.Join(videosDir, "channel", "video.mp4"),
			WebThumbnailPath: filepath.Join(videosDir, "channel", "web.jpg"),
		}
		err := ValidateVodPathSet(p, env)
		require.Error(t, err)
		require.ErrorIs(t, err, utils.ErrInvalidPath)
	})

	t.Run("folder name must match archive directory", func(t *testing.T) {
		p := valid
		p.FolderName = "different-folder"
		err := ValidateVodPathSet(p, env)
		require.Error(t, err)
		require.ErrorIs(t, err, utils.ErrInvalidPath)
	})

	t.Run("nested folder template accepted", func(t *testing.T) {
		p := VodPathSet{
			FolderName:       filepath.Join("2026", "07"),
			VideoPath:        filepath.Join(videosDir, "channel", "2026", "07", "video.mp4"),
			WebThumbnailPath: filepath.Join(videosDir, "channel", "2026", "07", "web.jpg"),
		}
		require.NoError(t, ValidateVodPathSet(p, env))
	})

	t.Run("HLS directory defines archive root", func(t *testing.T) {
		p := VodPathSet{
			FolderName:    "folder",
			VideoHLSPath:  filepath.Join(videosDir, "channel", "folder", "video_hls"),
			VideoPath:     filepath.Join(videosDir, "channel", "folder", "video_hls", "index.m3u8"),
			ThumbnailPath: filepath.Join(videosDir, "channel", "folder", "thumb.jpg"),
		}
		require.NoError(t, ValidateVodPathSet(p, env))
		p.VideoPath = filepath.Join(videosDir, "channel", "other", "video_hls", "index.m3u8")
		require.Error(t, ValidateVodPathSet(p, env))
	})

	t.Run("HLS playlist without explicit directory uses parent archive root", func(t *testing.T) {
		p := VodPathSet{
			VideoPath:     filepath.Join(videosDir, "channel", "folder", "video-video_hls", "index.m3u8"),
			ThumbnailPath: filepath.Join(videosDir, "channel", "folder", "thumb.jpg"),
		}
		require.NoError(t, ValidateVodPathSet(p, env))
		p.ThumbnailPath = filepath.Join(videosDir, "channel", "other", "thumb.jpg")
		require.Error(t, ValidateVodPathSet(p, env))
	})

	t.Run("outside and temp escapes rejected", func(t *testing.T) {
		p := valid
		p.VideoPath = filepath.Join(outsideDir, "channel", "folder", "video.mp4")
		require.Error(t, ValidateVodPathSet(p, env))

		p = valid
		p.TmpVideoDownloadPath = filepath.Join(videosDir, "channel", "folder", "video.mp4")
		require.Error(t, ValidateVodPathSet(p, env))
	})
}
