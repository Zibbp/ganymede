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
		targets.tempFiles = append(targets.tempFiles, path)
	}

	if v.TmpVideoHlsPath != "" {
		if err := utils.ValidatePathWithinRoots(v.TmpVideoHlsPath, env.TempDir); err != nil {
			return targets, fmt.Errorf("refusing to delete temp HLS directory outside temp directory: %w", err)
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
