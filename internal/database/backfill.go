package database

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zibbp/ganymede/ent"
	entVod "github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/utils"
)

// backfillVodMetadata normalizes legacy path rows for reliable conflict checks
// and derives archive folder names for HTTP-imported VODs that lack them.
func backfillVodMetadata(ctx context.Context, client *ent.Client) error {
	const batchSize = 500
	offset := 0
	for {
		videos, err := client.Vod.Query().
			WithChannel().
			Order(ent.Asc(entVod.FieldID)).
			Limit(batchSize).
			Offset(offset).
			All(ctx)
		if err != nil {
			return fmt.Errorf("query vods for metadata backfill: %w", err)
		}
		if len(videos) == 0 {
			return nil
		}
		for _, v := range videos {
			update := client.Vod.UpdateOneID(v.ID)
			changed := false
			clean := func(value string) string {
				if value == "" {
					return ""
				}
				return filepath.Clean(value)
			}
			set := func(current, cleaned string, apply func(string) *ent.VodUpdateOne) {
				if current == cleaned {
					return
				}
				update = apply(cleaned)
				changed = true
			}
			set(v.ThumbnailPath, clean(v.ThumbnailPath), update.SetThumbnailPath)
			set(v.WebThumbnailPath, clean(v.WebThumbnailPath), update.SetWebThumbnailPath)
			set(v.VideoPath, clean(v.VideoPath), update.SetVideoPath)
			set(v.VideoHlsPath, clean(v.VideoHlsPath), update.SetVideoHlsPath)
			set(v.ChatPath, clean(v.ChatPath), update.SetChatPath)
			set(v.LiveChatPath, clean(v.LiveChatPath), update.SetLiveChatPath)
			set(v.LiveChatConvertPath, clean(v.LiveChatConvertPath), update.SetLiveChatConvertPath)
			set(v.ChatVideoPath, clean(v.ChatVideoPath), update.SetChatVideoPath)
			set(v.InfoPath, clean(v.InfoPath), update.SetInfoPath)
			set(v.CaptionPath, clean(v.CaptionPath), update.SetCaptionPath)
			set(v.TmpVideoDownloadPath, clean(v.TmpVideoDownloadPath), update.SetTmpVideoDownloadPath)
			set(v.TmpVideoConvertPath, clean(v.TmpVideoConvertPath), update.SetTmpVideoConvertPath)
			set(v.TmpChatDownloadPath, clean(v.TmpChatDownloadPath), update.SetTmpChatDownloadPath)
			set(v.TmpLiveChatDownloadPath, clean(v.TmpLiveChatDownloadPath), update.SetTmpLiveChatDownloadPath)
			set(v.TmpLiveChatConvertPath, clean(v.TmpLiveChatConvertPath), update.SetTmpLiveChatConvertPath)
			set(v.TmpChatRenderPath, clean(v.TmpChatRenderPath), update.SetTmpChatRenderPath)
			set(v.TmpVideoHlsPath, clean(v.TmpVideoHlsPath), update.SetTmpVideoHlsPath)

			if v.FolderName != "" {
				cleanedFolderName := clean(v.FolderName)
				if cleanedFolderName != v.FolderName {
					update = update.SetFolderName(cleanedFolderName)
					changed = true
				}
			}
			if v.FolderName == "" {
				videoPath := clean(v.VideoPath)
				videoHLS := clean(v.VideoHlsPath)
				root := ""
				switch {
				case videoHLS != "":
					root = filepath.Dir(videoHLS)
				case videoPath != "":
					dir := filepath.Dir(videoPath)
					if filepath.Ext(videoPath) == ".m3u8" && strings.HasSuffix(filepath.Base(dir), "-video_hls") {
						root = filepath.Dir(dir)
					} else {
						root = dir
					}
				}
				if root != "" {
					folderName := ""
					videosDirCandidates := []string{}
					if v.Edges.Channel != nil && v.Edges.Channel.ImagePath != "" {
						videosDirCandidates = append(videosDirCandidates, filepath.Dir(filepath.Dir(filepath.Clean(v.Edges.Channel.ImagePath))))
					}
					if configuredVideosDir := os.Getenv("VIDEOS_DIR"); configuredVideosDir != "" {
						videosDirCandidates = append(videosDirCandidates, configuredVideosDir)
					}
					for _, videosDir := range videosDirCandidates {
						if derived, deriveErr := utils.ArchiveFolderNameFromRoot(root, videosDir); deriveErr == nil {
							folderName = derived
							break
						}
					}
					if folderName == "" {
						base := filepath.Base(root)
						if base != "" && base != "." && base != string(filepath.Separator) {
							folderName = base
						}
					}
					if folderName != "" {
						update = update.SetFolderName(folderName)
						changed = true
					}
				}
			}
			if changed {
				if _, err := update.Save(ctx); err != nil {
					return fmt.Errorf("backfill vod %s metadata: %w", v.ID, err)
				}
			}
		}
		offset += len(videos)
	}
}
