package vod

import (
	"fmt"

	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
)

// validateVodPaths restricts all persisted VOD paths to the configured media
// directories. Empty optional fields are allowed.
func validateVodPaths(vodDto Vod) error {
	finalPaths := []struct {
		name  string
		value string
	}{
		{name: "thumbnail_path", value: vodDto.ThumbnailPath},
		{name: "web_thumbnail_path", value: vodDto.WebThumbnailPath},
		{name: "video_path", value: vodDto.VideoPath},
		{name: "video_hls_path", value: vodDto.VideoHLSPath},
		{name: "chat_path", value: vodDto.ChatPath},
		{name: "live_chat_path", value: vodDto.LiveChatPath},
		{name: "live_chat_convert_path", value: vodDto.LiveChatConvertPath},
		{name: "chat_video_path", value: vodDto.ChatVideoPath},
		{name: "info_path", value: vodDto.InfoPath},
		{name: "caption_path", value: vodDto.CaptionPath},
	}

	tempPaths := []struct {
		name  string
		value string
	}{
		{name: "tmp_video_download_path", value: vodDto.TmpVideoDownloadPath},
		{name: "tmp_video_convert_path", value: vodDto.TmpVideoConvertPath},
		{name: "tmp_chat_download_path", value: vodDto.TmpChatDownloadPath},
		{name: "tmp_live_chat_download_path", value: vodDto.TmpLiveChatDownloadPath},
		{name: "tmp_live_chat_convert_path", value: vodDto.TmpLiveChatConvertPath},
		{name: "tmp_chat_render_path", value: vodDto.TmpChatRenderPath},
		{name: "tmp_video_hls_path", value: vodDto.TmpVideoHLSPath},
	}

	hasPaths := false
	for _, field := range finalPaths {
		if field.value != "" {
			hasPaths = true
			break
		}
	}
	if !hasPaths {
		for _, field := range tempPaths {
			if field.value != "" {
				hasPaths = true
				break
			}
		}
	}
	if !hasPaths {
		return nil
	}

	env := config.GetEnvConfig()
	for _, field := range finalPaths {
		if field.value == "" {
			continue
		}
		if err := utils.ValidatePathWithinRoots(field.value, env.VideosDir); err != nil {
			return fmt.Errorf("%s: %w", field.name, err)
		}
	}
	for _, field := range tempPaths {
		if field.value == "" {
			continue
		}
		if err := utils.ValidatePathWithinRoots(field.value, env.TempDir); err != nil {
			return fmt.Errorf("%s: %w", field.name, err)
		}
	}

	return nil
}
