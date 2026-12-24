package vods_utility

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
)

// VodPathSet is the filesystem path set associated with a VOD. It is shared by
// the VOD service and worker tasks so both validate paths consistently.
type VodPathSet struct {
	FolderName string

	ThumbnailPath       string
	WebThumbnailPath    string
	VideoPath           string
	VideoHLSPath        string
	ChatPath            string
	LiveChatPath        string
	LiveChatConvertPath string
	ChatVideoPath       string
	InfoPath            string
	CaptionPath         string

	TmpVideoDownloadPath    string
	TmpVideoConvertPath     string
	TmpChatDownloadPath     string
	TmpLiveChatDownloadPath string
	TmpLiveChatConvertPath  string
	TmpChatRenderPath       string
	TmpVideoHLSPath         string
}

// Canonicalize normalizes every nonempty path while preserving empty optional
// fields. Persisted paths and conflict checks must use the same form.
func (p VodPathSet) Canonicalize() VodPathSet {
	clean := func(value string) string {
		if value == "" {
			return ""
		}
		return filepath.Clean(value)
	}
	if p.FolderName != "" {
		p.FolderName = filepath.Clean(p.FolderName)
	}
	p.ThumbnailPath = clean(p.ThumbnailPath)
	p.WebThumbnailPath = clean(p.WebThumbnailPath)
	p.VideoPath = clean(p.VideoPath)
	p.VideoHLSPath = clean(p.VideoHLSPath)
	p.ChatPath = clean(p.ChatPath)
	p.LiveChatPath = clean(p.LiveChatPath)
	p.LiveChatConvertPath = clean(p.LiveChatConvertPath)
	p.ChatVideoPath = clean(p.ChatVideoPath)
	p.InfoPath = clean(p.InfoPath)
	p.CaptionPath = clean(p.CaptionPath)
	p.TmpVideoDownloadPath = clean(p.TmpVideoDownloadPath)
	p.TmpVideoConvertPath = clean(p.TmpVideoConvertPath)
	p.TmpChatDownloadPath = clean(p.TmpChatDownloadPath)
	p.TmpLiveChatDownloadPath = clean(p.TmpLiveChatDownloadPath)
	p.TmpLiveChatConvertPath = clean(p.TmpLiveChatConvertPath)
	p.TmpChatRenderPath = clean(p.TmpChatRenderPath)
	p.TmpVideoHLSPath = clean(p.TmpVideoHLSPath)
	return p
}

// LockArchivePath serializes concurrent create/update operations that claim
// overlapping archive directories using transaction-scoped advisory locks.
// Locks are taken for every path prefix below VIDEOS_DIR in shallow-to-deep
// order so overlapping roots contend on their shared prefixes.
func LockArchivePath(ctx context.Context, tx *sql.Tx, p VodPathSet) error {
	if !p.HasAnyPaths() {
		return nil
	}
	root, err := p.ArchiveRoot()
	if err != nil {
		return err
	}
	root = filepath.Clean(root)
	env := config.GetEnvConfig()
	lockPathSet := make(map[string]struct{})
	addPrefixes := func(base, target string) {
		rel, err := filepath.Rel(base, target)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return
		}
		current := base
		for _, component := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
			if component == "" || component == "." {
				continue
			}
			current = filepath.Join(current, component)
			lockPathSet[current] = struct{}{}
		}
	}
	if strings.TrimSpace(env.VideosDir) != "" {
		absRoot, absErr := filepath.Abs(root)
		absVideos, videosErr := filepath.Abs(filepath.Clean(env.VideosDir))
		if absErr != nil || videosErr != nil {
			return fmt.Errorf("resolve archive lock path: %v", errors.Join(absErr, videosErr))
		}
		addPrefixes(absVideos, absRoot)
		resolvedVideos, videosErr := utils.ResolvePathWithinRoots(absVideos, string(filepath.Separator))
		resolvedRoot, rootErr := utils.ResolvePathWithinRoots(absRoot, env.VideosDir)
		if videosErr != nil || rootErr != nil {
			return fmt.Errorf("resolve archive lock symlink path: %v", errors.Join(videosErr, rootErr))
		}
		addPrefixes(resolvedVideos, resolvedRoot)
	}
	if len(lockPathSet) == 0 {
		lockPathSet[root] = struct{}{}
	}
	lockPaths := make([]string, 0, len(lockPathSet))
	for lockPath := range lockPathSet {
		lockPaths = append(lockPaths, lockPath)
	}
	sort.Strings(lockPaths)
	for _, lockPath := range lockPaths {
		h := fnv.New64a()
		_, _ = h.Write([]byte(lockPath))
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", int64(h.Sum64())); err != nil {
			return fmt.Errorf("lock archive path: %w", err)
		}
	}
	return nil
}

// LockVodChannelRow serializes VOD writes with archive jobs that lock the
// channel row before creating a VOD. Callers must acquire this before any
// archive-path advisory lock to keep lock ordering consistent.
func LockVodChannelRow(ctx context.Context, tx *sql.Tx, channelID uuid.UUID) error {
	if channelID == uuid.Nil {
		return nil
	}
	var locked uuid.UUID
	if err := tx.QueryRowContext(ctx, "SELECT id FROM channels WHERE id = $1 FOR UPDATE", channelID).Scan(&locked); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("channel does not exist")
		}
		return fmt.Errorf("lock channel for vod write: %w", err)
	}
	return nil
}

// VodPathSetFromEntity builds a path set from a persisted VOD.
func VodPathSetFromEntity(v *ent.Vod) VodPathSet {
	return VodPathSet{
		FolderName:              v.FolderName,
		ThumbnailPath:           v.ThumbnailPath,
		WebThumbnailPath:        v.WebThumbnailPath,
		VideoPath:               v.VideoPath,
		VideoHLSPath:            v.VideoHlsPath,
		ChatPath:                v.ChatPath,
		LiveChatPath:            v.LiveChatPath,
		LiveChatConvertPath:     v.LiveChatConvertPath,
		ChatVideoPath:           v.ChatVideoPath,
		InfoPath:                v.InfoPath,
		CaptionPath:             v.CaptionPath,
		TmpVideoDownloadPath:    v.TmpVideoDownloadPath,
		TmpVideoConvertPath:     v.TmpVideoConvertPath,
		TmpChatDownloadPath:     v.TmpChatDownloadPath,
		TmpLiveChatDownloadPath: v.TmpLiveChatDownloadPath,
		TmpLiveChatConvertPath:  v.TmpLiveChatConvertPath,
		TmpChatRenderPath:       v.TmpChatRenderPath,
		TmpVideoHLSPath:         v.TmpVideoHlsPath,
	}
}

type namedPath struct {
	name  string
	value string
}

func (p VodPathSet) finalPaths() []namedPath {
	return []namedPath{
		{name: "thumbnail_path", value: p.ThumbnailPath},
		{name: "web_thumbnail_path", value: p.WebThumbnailPath},
		{name: "video_path", value: p.VideoPath},
		{name: "video_hls_path", value: p.VideoHLSPath},
		{name: "chat_path", value: p.ChatPath},
		{name: "live_chat_path", value: p.LiveChatPath},
		{name: "live_chat_convert_path", value: p.LiveChatConvertPath},
		{name: "chat_video_path", value: p.ChatVideoPath},
		{name: "info_path", value: p.InfoPath},
		{name: "caption_path", value: p.CaptionPath},
	}
}

func (p VodPathSet) tempPaths() []namedPath {
	return []namedPath{
		{name: "tmp_video_download_path", value: p.TmpVideoDownloadPath},
		{name: "tmp_video_convert_path", value: p.TmpVideoConvertPath},
		{name: "tmp_chat_download_path", value: p.TmpChatDownloadPath},
		{name: "tmp_live_chat_download_path", value: p.TmpLiveChatDownloadPath},
		{name: "tmp_live_chat_convert_path", value: p.TmpLiveChatConvertPath},
		{name: "tmp_chat_render_path", value: p.TmpChatRenderPath},
		{name: "tmp_video_hls_path", value: p.TmpVideoHLSPath},
	}
}

// ArchiveRoot returns the trusted archive directory implied by the VOD's media
// paths. Final artifact paths must be strictly inside this directory.
func (p VodPathSet) ArchiveRoot() (string, error) {
	switch {
	case p.VideoHLSPath != "":
		// VideoHLSPath is the HLS directory, e.g. {archiveRoot}/{fileName}-video_hls.
		return filepath.Dir(filepath.Clean(p.VideoHLSPath)), nil
	case p.VideoPath != "":
		clean := filepath.Clean(p.VideoPath)
		dir := filepath.Dir(clean)
		if filepath.Ext(clean) == ".m3u8" && strings.HasSuffix(filepath.Base(dir), "-video_hls") {
			// HLS archives keep their playlist in a child directory while
			// thumbnails and metadata live in the parent archive directory.
			return filepath.Dir(dir), nil
		}
		return dir, nil
	default:
		return "", fmt.Errorf("video_path or video_hls_path is required")
	}
}

// HasAnyPaths reports whether any final or temporary path is set.
func (p VodPathSet) HasAnyPaths() bool {
	for _, field := range p.finalPaths() {
		if field.value != "" {
			return true
		}
	}
	for _, field := range p.tempPaths() {
		if field.value != "" {
			return true
		}
	}
	return false
}

// ValidateVodPathSet verifies that final paths are inside the VOD's own
// archive directory and temp paths are inside TEMP_DIR. This prevents a VOD
// from referencing another archive's files or escaping the media roots.
func ValidateVodPathSet(p VodPathSet, env config.EnvConfig) error {
	if !p.HasAnyPaths() {
		return nil
	}
	finalPaths := p.finalPaths()
	tempPaths := p.tempPaths()

	root, err := p.ArchiveRoot()
	if err != nil {
		return fmt.Errorf("%w: %v", utils.ErrInvalidPath, err)
	}
	if err := utils.ValidatePathWithinRoots(root, env.VideosDir); err != nil {
		return fmt.Errorf("archive directory: %w", err)
	}
	if err := validateArchiveRootDepth(root, env.VideosDir); err != nil {
		return err
	}
	if p.FolderName != "" && !pathContainsFolderName(root, p.FolderName) {
		return fmt.Errorf("%w: archive directory %q does not contain folder_name %q", utils.ErrInvalidPath, root, p.FolderName)
	}

	for _, field := range finalPaths {
		if field.value == "" {
			continue
		}
		if err := utils.ValidatePathWithinRoots(field.value, env.VideosDir); err != nil {
			return fmt.Errorf("%s: %w", field.name, err)
		}
		if err := utils.ValidatePathWithinRoots(field.value, root); err != nil {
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

// validateArchiveRootDepth requires at least a channel directory and an
// archive subdirectory below VIDEOS_DIR so a VOD cannot claim a shared
// channel directory or the videos root itself.
func validateArchiveRootDepth(root, videosDir string) error {
	absRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return fmt.Errorf("%w: cannot resolve archive directory %q: %v", utils.ErrInvalidPath, root, err)
	}
	absVideos, err := filepath.Abs(filepath.Clean(videosDir))
	if err != nil {
		return fmt.Errorf("%w: cannot resolve videos directory %q: %v", utils.ErrInvalidPath, videosDir, err)
	}
	rel, err := filepath.Rel(absVideos, absRoot)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: archive directory %q must be inside the videos directory", utils.ErrInvalidPath, root)
	}
	depth := 0
	for _, component := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		if component != "" && component != "." {
			depth++
		}
	}
	if depth < 2 {
		return fmt.Errorf("%w: archive directory %q must be inside a channel and archive folder", utils.ErrInvalidPath, root)
	}
	return nil
}

// ValidateVodEntityPaths validates a persisted VOD's paths against the current
// configured media roots. Workers must call this before reading, moving,
// deleting, or writing any VOD path.
func ValidateVodEntityPaths(v *ent.Vod) error {
	p := VodPathSetFromEntity(v)
	if !p.HasAnyPaths() {
		return nil
	}
	return ValidateVodPathSet(p, config.GetEnvConfig())
}
