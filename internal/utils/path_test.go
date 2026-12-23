package utils

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidatePathWithinRoots(t *testing.T) {
	root := t.TempDir()
	otherRoot := t.TempDir()
	outside := t.TempDir()

	linkToOutside := filepath.Join(root, "link-outside")
	require.NoError(t, os.Symlink(outside, linkToOutside))

	linkToInside := filepath.Join(root, "link-inside")
	require.NoError(t, os.Symlink(root, linkToInside))

	danglingLink := filepath.Join(root, "dangling")
	require.NoError(t, os.Symlink(filepath.Join(outside, "missing"), danglingLink))

	tests := []struct {
		name    string
		path    string
		roots   []string
		wantErr bool
	}{
		{
			name:  "file inside root",
			path:  filepath.Join(root, "channel", "folder", "video.mp4"),
			roots: []string{root},
		},
		{
			name:  "nested nonexistent path inside root",
			path:  filepath.Join(root, "channel", "folder", "thumbnail.jpg"),
			roots: []string{root},
		},
		{
			name:  "symlink inside root to inside root",
			path:  filepath.Join(linkToInside, "folder", "video.mp4"),
			roots: []string{root},
		},
		{
			name:  "second allowed root",
			path:  filepath.Join(otherRoot, "temp.mp4"),
			roots: []string{root, otherRoot},
		},
		{
			name:    "empty path",
			path:    "",
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "http url",
			path:    "http://127.0.0.1:8080/snapshot.png",
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "file url",
			path:    "file://" + filepath.Join(root, "video.mp4"),
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "concat protocol path",
			path:    "concat:" + filepath.Join(root, "a.mp4"),
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "outside absolute path",
			path:    filepath.Join(outside, "video.mp4"),
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "lexical traversal",
			path:    filepath.Join(root, "..", filepath.Base(outside), "video.mp4"),
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "sibling prefix",
			path:    root + "-evil/video.mp4",
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "root itself",
			path:    root,
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "symlink escaping root",
			path:    filepath.Join(linkToOutside, "video.mp4"),
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "symlink with parent component",
			path:    root + "/link-outside/../video.mp4",
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "dangling symlink escaping root",
			path:    danglingLink,
			roots:   []string{root},
			wantErr: true,
		},
		{
			name:    "no configured roots",
			path:    filepath.Join(root, "video.mp4"),
			roots:   nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePathWithinRoots(tt.path, tt.roots...)
			if tt.wantErr {
				require.Error(t, err)
				require.True(t, errors.Is(err, ErrInvalidPath))
				return
			}
			require.NoError(t, err)
		})
	}
}
