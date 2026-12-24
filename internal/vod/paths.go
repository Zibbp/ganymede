package vod

import (
	"github.com/zibbp/ganymede/internal/config"
	vods_utility "github.com/zibbp/ganymede/internal/vod/utility"
)

// validateVodPaths restricts all persisted VOD paths to the configured media
// directories and to the VOD's own archive directory. Empty optional fields
// are allowed.
func validateVodPaths(vodDto Vod) error {
	p := vodPathSet(vodDto)
	if !p.HasAnyPaths() {
		return nil
	}
	return vods_utility.ValidateVodPathSet(p, config.GetEnvConfig())
}

func vodPathSet(vodDto Vod) vods_utility.VodPathSet {
	return vods_utility.VodPathSet{
		FolderName:              vodDto.FolderName,
		ThumbnailPath:           vodDto.ThumbnailPath,
		WebThumbnailPath:        vodDto.WebThumbnailPath,
		VideoPath:               vodDto.VideoPath,
		VideoHLSPath:            vodDto.VideoHLSPath,
		ChatPath:                vodDto.ChatPath,
		LiveChatPath:            vodDto.LiveChatPath,
		LiveChatConvertPath:     vodDto.LiveChatConvertPath,
		ChatVideoPath:           vodDto.ChatVideoPath,
		InfoPath:                vodDto.InfoPath,
		CaptionPath:             vodDto.CaptionPath,
		TmpVideoDownloadPath:    vodDto.TmpVideoDownloadPath,
		TmpVideoConvertPath:     vodDto.TmpVideoConvertPath,
		TmpChatDownloadPath:     vodDto.TmpChatDownloadPath,
		TmpLiveChatDownloadPath: vodDto.TmpLiveChatDownloadPath,
		TmpLiveChatConvertPath:  vodDto.TmpLiveChatConvertPath,
		TmpChatRenderPath:       vodDto.TmpChatRenderPath,
		TmpVideoHLSPath:         vodDto.TmpVideoHLSPath,
	}
}
