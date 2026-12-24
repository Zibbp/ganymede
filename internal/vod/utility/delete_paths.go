package vods_utility

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
)

type deleteTargets struct {
	videoDirectory   string
	tempFiles        []string
	tempHLSDirectory string
}

// resolveDeleteTargets validates every path that DeleteVod would remove before
// any filesystem mutation occurs.
func resolveDeleteTargets(v *ent.Vod, env config.EnvConfig) (deleteTargets, error) {
	var targets deleteTargets

	if v.FolderName == "" {
		return targets, fmt.Errorf("video folder_name is empty, refusing to delete files")
	}

	videoPath := v.VideoPath
	if v.VideoHlsPath != "" {
		videoPath = v.VideoHlsPath
	}
	if videoPath == "" {
		return targets, fmt.Errorf("video path is empty, refusing to delete files")
	}
	if err := utils.ValidatePathWithinRoots(videoPath, env.VideosDir); err != nil {
		return targets, fmt.Errorf("refusing to delete video outside videos directory: %w", err)
	}

	videoDirectory := filepath.Dir(filepath.Clean(videoPath))
	if err := utils.ValidatePathWithinRoots(videoDirectory, env.VideosDir); err != nil {
		return targets, fmt.Errorf("refusing to delete directory outside videos directory: %w", err)
	}
	if err := validateNoSymlinkRedirect(videoDirectory, env.VideosDir); err != nil {
		return targets, err
	}
	if !pathContainsFolderName(videoDirectory, v.FolderName) {
		return targets, fmt.Errorf("video folder_name not found in path, cowardly refusing to delete: %s. Delete video without deleting files then manually delete directory", videoDirectory)
	}
	targets.videoDirectory = videoDirectory

	tempFiles := []string{
		v.TmpVideoDownloadPath,
		v.TmpVideoConvertPath,
		v.TmpChatDownloadPath,
		v.TmpChatRenderPath,
		v.TmpLiveChatConvertPath,
		v.TmpLiveChatDownloadPath,
	}
	for _, path := range tempFiles {
		if path == "" {
			continue
		}
		if err := utils.ValidatePathWithinRoots(path, env.TempDir); err != nil {
			return targets, fmt.Errorf("refusing to delete temp file outside temp directory: %w", err)
		}
		if err := validateNoSymlinkRedirect(path, env.TempDir); err != nil {
			return targets, err
		}
		targets.tempFiles = append(targets.tempFiles, path)
	}

	if v.TmpVideoHlsPath != "" {
		if err := utils.ValidatePathWithinRoots(v.TmpVideoHlsPath, env.TempDir); err != nil {
			return targets, fmt.Errorf("refusing to delete temp HLS directory outside temp directory: %w", err)
		}
		if err := validateNoSymlinkRedirect(v.TmpVideoHlsPath, env.TempDir); err != nil {
			return targets, err
		}
		targets.tempHLSDirectory = v.TmpVideoHlsPath
	}

	return targets, nil
}

func pathContainsFolderName(path, folderName string) bool {
	cleanFolder := filepath.Clean(folderName)
	if cleanFolder == "." || cleanFolder == ".." || filepath.IsAbs(cleanFolder) ||
		strings.HasPrefix(cleanFolder, ".."+string(os.PathSeparator)) {
		return false
	}
	cleanPath := filepath.Clean(path)
	return cleanPath == cleanFolder || strings.HasSuffix(cleanPath, string(os.PathSeparator)+cleanFolder)
}

func relativeWithinRoot(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func validateNoSymlinkRedirect(path, root string) error {
	absPath, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("resolve delete target %q: %w", path, err)
	}
	absRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return fmt.Errorf("resolve delete root %q: %w", root, err)
	}
	resolvedRoot, err := utils.ResolvePathWithinRoots(absRoot, string(filepath.Separator))
	if err != nil {
		return fmt.Errorf("%w: cannot resolve delete root %q: %v", utils.ErrInvalidPath, root, err)
	}
	rel, ok := relativeWithinRoot(absRoot, absPath)
	if !ok {
		rel, ok = relativeWithinRoot(resolvedRoot, absPath)
	}
	if !ok {
		return fmt.Errorf("%w: refusing to delete path outside root: %s", utils.ErrInvalidPath, path)
	}
	resolvedPath, err := utils.ResolvePathWithinRoots(absPath, absRoot, resolvedRoot)
	if err != nil {
		return fmt.Errorf("%w: cannot resolve delete target %q: %v", utils.ErrInvalidPath, path, err)
	}
	expected := filepath.Join(resolvedRoot, rel)
	if filepath.Clean(expected) != filepath.Clean(resolvedPath) {
		return fmt.Errorf("%w: refusing to delete %q because symlinks redirect it to %q", utils.ErrInvalidPath, path, resolvedPath)
	}
	return nil
}
