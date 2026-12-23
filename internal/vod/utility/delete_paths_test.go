package vods_utility

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/config"
)

func TestResolveDeleteTargets(t *testing.T) {
	videosDir := t.TempDir()
	tempDir := t.TempDir()
	outsideDir := t.TempDir()
	env := config.EnvConfig{VideosDir: videosDir, TempDir: tempDir}

	validVOD := func() *ent.Vod {
		return &ent.Vod{
			FolderName:           "folder",
			VideoPath:            filepath.Join(videosDir, "channel", "folder", "video.mp4"),
			WebThumbnailPath:     filepath.Join(videosDir, "channel", "folder", "web.jpg"),
			TmpVideoDownloadPath: filepath.Join(tempDir, "download.mp4"),
		}
	}

	t.Run("valid targets", func(t *testing.T) {
		targets, err := resolveDeleteTargets(validVOD(), env)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(videosDir, "channel", "folder"), targets.videoDirectory)
		require.Equal(t, []string{filepath.Join(tempDir, "download.mp4")}, targets.tempFiles)
	})

	t.Run("nested folder template", func(t *testing.T) {
		v := validVOD()
		v.FolderName = filepath.Join("2024", "06")
		v.VideoPath = filepath.Join(videosDir, "channel", "2024", "06", "video.mp4")
		targets, err := resolveDeleteTargets(v, env)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(videosDir, "channel", "2024", "06"), targets.videoDirectory)
	})

	t.Run("HLS path is validated", func(t *testing.T) {
		v := validVOD()
		v.VideoHlsPath = filepath.Join(videosDir, "channel", "folder", "hls")
		targets, err := resolveDeleteTargets(v, env)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(videosDir, "channel", "folder"), targets.videoDirectory)
	})

	invalidCases := []struct {
		name   string
		mutate func(v *ent.Vod)
	}{
		{
			name: "empty folder name",
			mutate: func(v *ent.Vod) {
				v.FolderName = ""
			},
		},
		{
			name: "video path outside videos dir",
			mutate: func(v *ent.Vod) {
				v.VideoPath = filepath.Join(outsideDir, "canary", "video.mp4")
			},
		},
		{
			name: "video path directly in videos root",
			mutate: func(v *ent.Vod) {
				v.FolderName = "folder"
				v.VideoPath = filepath.Join(videosDir, "video.mp4")
			},
		},
		{
			name: "folder name mismatch",
			mutate: func(v *ent.Vod) {
				v.FolderName = "other-folder"
			},
		},
		{
			name: "traversal in folder name",
			mutate: func(v *ent.Vod) {
				v.FolderName = filepath.Join("..", "channel", "folder")
			},
		},
		{
			name: "temp file outside temp dir",
			mutate: func(v *ent.Vod) {
				v.TmpVideoDownloadPath = filepath.Join(videosDir, "channel", "folder", "download.mp4")
			},
		},
		{
			name: "temp HLS directory outside temp dir",
			mutate: func(v *ent.Vod) {
				v.TmpVideoHlsPath = filepath.Join(outsideDir, "hls")
			},
		},
		{
			name: "url video path",
			mutate: func(v *ent.Vod) {
				v.VideoPath = "http://127.0.0.1:8080/snapshot.png"
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			v := validVOD()
			tc.mutate(v)
			_, err := resolveDeleteTargets(v, env)
			require.Error(t, err)
		})
	}
}
