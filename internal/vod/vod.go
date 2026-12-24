package vod

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/riverqueue/river/rivertype"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/ent/channel"
	"github.com/zibbp/ganymede/ent/playlist"
	"github.com/zibbp/ganymede/ent/predicate"
	"github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/cache"
	"github.com/zibbp/ganymede/internal/chat"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/tasks"
	tasks_client "github.com/zibbp/ganymede/internal/tasks/client"
	"github.com/zibbp/ganymede/internal/utils"
	vods_utility "github.com/zibbp/ganymede/internal/vod/utility"
)

type Service struct {
	Store       *database.Database
	RiverClient *tasks_client.RiverClient
	Platform    platform.Platform
	Platforms   platform.Registry
}

// maxUnpaginatedVods bounds legacy endpoints that return all VODs at once.
const maxUnpaginatedVods = 5000

func NewService(store *database.Database, riverClient *tasks_client.RiverClient, platform platform.Platform) *Service {
	return &Service{Store: store, RiverClient: riverClient, Platform: platform}
}

type Vod struct {
	ID                      uuid.UUID           `json:"id"`
	ExtID                   string              `json:"ext_id"`
	ExtStreamID             string              `json:"ext_stream_id"`
	ClipExtVodID            string              `json:"clip_ext_vod_id"`
	Platform                utils.VideoPlatform `json:"platform"`
	Type                    utils.VodType       `json:"type"`
	Title                   string              `json:"title"`
	Duration                int                 `json:"duration"`
	ClipVodOffset           int                 `json:"clip_vod_offset"`
	Views                   int                 `json:"views"`
	Resolution              string              `json:"resolution"`
	Status                  utils.ArchiveStatus `json:"status"`
	ThumbnailPath           string              `json:"thumbnail_path"`
	WebThumbnailPath        string              `json:"web_thumbnail_path"`
	VideoPath               string              `json:"video_path"`
	VideoHLSPath            string              `json:"video_hls_path"`
	ChatPath                string              `json:"chat_path"`
	LiveChatPath            string              `json:"live_chat_path"`
	LiveChatConvertPath     string              `json:"live_chat_convert_path"`
	ChatVideoPath           string              `json:"chat_video_path"`
	InfoPath                string              `json:"info_path"`
	CaptionPath             string              `json:"caption_path"`
	StreamedAt              time.Time           `json:"streamed_at"`
	UpdatedAt               time.Time           `json:"updated_at"`
	CreatedAt               time.Time           `json:"created_at"`
	FolderName              string              `json:"folder_name"`
	FileName                string              `json:"file_name"`
	Locked                  bool                `json:"locked"`
	Notes                   *string             `json:"notes"`
	TmpVideoDownloadPath    string              `json:"tmp_video_download_path"`
	TmpVideoConvertPath     string              `json:"tmp_video_convert_path"`
	TmpChatDownloadPath     string              `json:"tmp_chat_download_path"`
	TmpLiveChatDownloadPath string              `json:"tmp_live_chat_download_path"`
	TmpLiveChatConvertPath  string              `json:"tmp_live_chat_convert_path"`
	TmpChatRenderPath       string              `json:"tmp_chat_render_path"`
	TmpVideoHLSPath         string              `json:"tmp_video_hls_path"`
}

type Pagination struct {
	Offset     int        `json:"offset"`
	Limit      int        `json:"limit"`
	TotalCount int        `json:"total_count"`
	Pages      int        `json:"pages"`
	Data       []*ent.Vod `json:"data"`
}

type MutedSegment struct {
	ID    string `json:"id"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

func (s *Service) CreateVod(vodDto Vod, cUUID uuid.UUID) (*ent.Vod, error) {
	var created *ent.Vod
	err := s.Store.WithTx(context.Background(), func(txClient *ent.Client, tx *sql.Tx) error {
		v, err := s.CreateVodWithClient(context.Background(), txClient, tx, vodDto, cUUID)
		if err != nil {
			return err
		}
		created = v
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *Service) CreateVodWithClient(ctx context.Context, client *ent.Client, tx *sql.Tx, vodDto Vod, cUUID uuid.UUID) (*ent.Vod, error) {
	if tx == nil {
		return nil, fmt.Errorf("creating vod requires a transaction")
	}
	if vodDto.Status == "" {
		vodDto.Status = utils.ArchiveCompleted
	}
	canonicalizeVodPaths(&vodDto)
	if err := validateVodPaths(vodDto); err != nil {
		return nil, fmt.Errorf("error creating vod: %w", err)
	}
	p := vodDtoToPathSet(vodDto)
	if vodDto.FolderName == "" && p.HasAnyPaths() {
		root, rootErr := p.ArchiveRoot()
		if rootErr != nil {
			return nil, fmt.Errorf("error creating vod: %w", rootErr)
		}
		folderName, folderErr := utils.ArchiveFolderNameFromRoot(root, config.GetEnvConfig().VideosDir)
		if folderErr != nil {
			return nil, fmt.Errorf("error creating vod: %w", folderErr)
		}
		vodDto.FolderName = folderName
		p.FolderName = folderName
	}
	if err := vods_utility.LockVodChannelRow(ctx, tx, cUUID); err != nil {
		return nil, fmt.Errorf("error creating vod: %w", err)
	}
	if err := vods_utility.LockArchivePath(ctx, tx, p); err != nil {
		return nil, fmt.Errorf("error creating vod: %w", err)
	}
	if err := checkVodPathConflicts(ctx, client, vodDto.ID, p); err != nil {
		return nil, fmt.Errorf("error creating vod: %w", err)
	}
	v, err := client.Vod.Create().SetID(vodDto.ID).SetChannelID(cUUID).SetExtID(vodDto.ExtID).SetExtStreamID(vodDto.ExtStreamID).SetPlatform(vodDto.Platform).SetType(vodDto.Type).SetTitle(vodDto.Title).SetDuration(vodDto.Duration).SetViews(vodDto.Views).SetResolution(vodDto.Resolution).SetStatus(vodDto.Status).SetThumbnailPath(vodDto.ThumbnailPath).SetWebThumbnailPath(vodDto.WebThumbnailPath).SetVideoPath(vodDto.VideoPath).SetChatPath(vodDto.ChatPath).SetChatVideoPath(vodDto.ChatVideoPath).SetInfoPath(vodDto.InfoPath).SetCaptionPath(vodDto.CaptionPath).SetStreamedAt(vodDto.StreamedAt).SetFolderName(vodDto.FolderName).SetFileName(vodDto.FileName).SetLocked(vodDto.Locked).SetNillableNotes(vodDto.Notes).SetTmpVideoDownloadPath(vodDto.TmpVideoDownloadPath).SetTmpVideoConvertPath(vodDto.TmpVideoConvertPath).SetTmpChatDownloadPath(vodDto.TmpChatDownloadPath).SetTmpLiveChatDownloadPath(vodDto.TmpLiveChatDownloadPath).SetTmpLiveChatConvertPath(vodDto.TmpLiveChatConvertPath).SetTmpChatRenderPath(vodDto.TmpChatRenderPath).SetLiveChatPath(vodDto.LiveChatPath).SetLiveChatConvertPath(vodDto.LiveChatConvertPath).SetVideoHlsPath(vodDto.VideoHLSPath).SetTmpVideoHlsPath(vodDto.TmpVideoHLSPath).SetClipVodOffset(vodDto.ClipVodOffset).SetClipExtVodID(vodDto.ClipExtVodID).Save(ctx)
	if err != nil {
		log.Debug().Err(err).Msg("error creating vod")
		if _, ok := err.(*ent.ConstraintError); ok {
			return nil, fmt.Errorf("channel does not exist")
		}
		return nil, fmt.Errorf("error creating vod: %v", err)
	}

	return v, nil
}

func (s *Service) GetVods(c echo.Context) ([]*ent.Vod, error) {
	v, err := s.Store.Client.Vod.Query().WithChannel().Order(ent.Desc(vod.FieldStreamedAt)).Limit(maxUnpaginatedVods).All(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting vods")
		return nil, fmt.Errorf("error getting vods: %v", err)
	}

	return v, nil
}

func (s *Service) GetVodsByChannel(c echo.Context, cUUID uuid.UUID) ([]*ent.Vod, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.HasChannelWith(channel.ID(cUUID))).Order(ent.Desc(vod.FieldStreamedAt)).Limit(maxUnpaginatedVods).All(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting vods by channel")
		return nil, fmt.Errorf("error getting vods by channel: %v", err)
	}

	return v, nil
}

// GetVodByExternalId gets a VOD by it's external (platform) ID. For more advanced usage use GetVod().
func (s *Service) GetVodByExternalId(ctx context.Context, externalId string) (*ent.Vod, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.ExtID(externalId)).Only(ctx)
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod")
		// if vod not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return nil, fmt.Errorf("vod not found")
		}
		return nil, fmt.Errorf("error getting vod: %v", err)
	}

	return v, nil
}

func (s *Service) GetVod(ctx context.Context, vodID uuid.UUID, withChannel bool, withChapters bool, withMutedSegments bool, withQueue bool) (*ent.Vod, error) {
	q := s.Store.Client.Vod.Query()
	q.Where(vod.ID(vodID))

	if withChannel {
		q.WithChannel()
	}
	if withChapters {
		q.WithChapters()
	}
	if withMutedSegments {
		q.WithMutedSegments()
	}
	if withQueue {
		q.WithQueue()
	}

	v, err := q.Only(ctx)
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod")
		// if vod not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return nil, fmt.Errorf("vod not found")
		}
		return nil, fmt.Errorf("error getting vod: %v", err)
	}

	return v, nil
}

func (s *Service) DeleteVod(ctx context.Context, vodID uuid.UUID, deleteFiles bool) error {
	return vods_utility.DeleteVod(ctx, s.Store, vodID, deleteFiles)
}

func (s *Service) UpdateVod(c echo.Context, vodID uuid.UUID, vodDto Vod, cUUID uuid.UUID) (*ent.Vod, error) {
	ctx := c.Request().Context()
	var updated *ent.Vod
	err := s.Store.WithTx(ctx, func(txClient *ent.Client, tx *sql.Tx) error {
		existing, err := txClient.Vod.Get(ctx, vodID)
		if err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("vod not found")
			}
			return fmt.Errorf("error updating vod: %w", err)
		}
		canonicalizeVodPaths(&vodDto)
		p := vodDtoToPathSet(vodDto)
		if existing.FolderName != "" {
			p.FolderName = filepath.Clean(existing.FolderName)
		}
		if p.HasAnyPaths() {
			env := config.GetEnvConfig()
			if err := vods_utility.ValidateVodPathSet(p, env); err != nil {
				return fmt.Errorf("error updating vod: %w", err)
			}
			if p.FolderName == "" {
				root, rootErr := p.ArchiveRoot()
				if rootErr != nil {
					return fmt.Errorf("error updating vod: %w", rootErr)
				}
				folderName, folderErr := utils.ArchiveFolderNameFromRoot(root, env.VideosDir)
				if folderErr != nil {
					return fmt.Errorf("error updating vod: %w", folderErr)
				}
				p.FolderName = folderName
				vodDto.FolderName = folderName
			}
			oldPathSet := vods_utility.VodPathSetFromEntity(existing)
			if oldRoot, oldErr := oldPathSet.ArchiveRoot(); oldErr == nil {
				newRoot, newErr := p.ArchiveRoot()
				if newErr != nil {
					return fmt.Errorf("error updating vod: %w: %v", utils.ErrInvalidPath, newErr)
				}
				if filepath.Clean(newRoot) != filepath.Clean(oldRoot) {
					return fmt.Errorf("error updating vod: %w: archive directory cannot be changed through the VOD API", utils.ErrInvalidPath)
				}
			}
			if err := vods_utility.LockVodChannelRow(ctx, tx, cUUID); err != nil {
				return fmt.Errorf("error updating vod: %w", err)
			}
			if err := vods_utility.LockArchivePath(ctx, tx, p); err != nil {
				return fmt.Errorf("error updating vod: %w", err)
			}
			if err := checkVodPathConflicts(ctx, txClient, vodID, p); err != nil {
				return fmt.Errorf("error updating vod: %w", err)
			}
		}
		update := txClient.Vod.UpdateOneID(vodID).
			SetChannelID(cUUID).
			SetExtID(vodDto.ExtID).
			SetPlatform(vodDto.Platform).
			SetType(vodDto.Type).
			SetTitle(vodDto.Title).
			SetDuration(vodDto.Duration).
			SetViews(vodDto.Views).
			SetResolution(vodDto.Resolution).
			SetStatus(vodDto.Status).
			SetThumbnailPath(vodDto.ThumbnailPath).
			SetWebThumbnailPath(vodDto.WebThumbnailPath).
			SetVideoPath(vodDto.VideoPath).
			SetChatPath(vodDto.ChatPath).
			SetChatVideoPath(vodDto.ChatVideoPath).
			SetInfoPath(vodDto.InfoPath).
			SetCaptionPath(vodDto.CaptionPath).
			SetStreamedAt(vodDto.StreamedAt).
			SetLocked(vodDto.Locked).
			SetNillableNotes(vodDto.Notes).
			SetClipVodOffset(vodDto.ClipVodOffset).
			SetClipExtVodID(vodDto.ClipExtVodID)
		if p.FolderName != "" {
			update = update.SetFolderName(p.FolderName)
		}
		v, err := update.Save(ctx)
		if err != nil {
			log.Debug().Err(err).Msg("error updating vod")
			if ent.IsNotFound(err) {
				return fmt.Errorf("vod not found")
			}
			return fmt.Errorf("error updating vod: %v", err)
		}
		updated = v
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func vodDtoToPathSet(vodDto Vod) vods_utility.VodPathSet {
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

// checkVodPathConflicts rejects attempts to reuse another VOD's archive
// directory. This protects against an Editor-supplied VOD path overwriting
// media/metadata belonging to an existing archive.
func checkVodPathConflicts(ctx context.Context, client *ent.Client, vodID uuid.UUID, p vods_utility.VodPathSet) error {
	if !p.HasAnyPaths() {
		return nil
	}
	root, err := p.ArchiveRoot()
	if err != nil {
		return err
	}
	root = filepath.Clean(root)
	env := config.GetEnvConfig()
	resolvedRoot, err := utils.ResolvePathWithinRoots(root, env.VideosDir)
	if err != nil {
		return fmt.Errorf("resolve archive directory %q: %w", root, err)
	}

	rows, err := client.Vod.Query().
		Where(
			vod.IDNEQ(vodID),
			vod.Or(
				vod.ThumbnailPathNEQ(""),
				vod.WebThumbnailPathNEQ(""),
				vod.VideoPathNEQ(""),
				vod.VideoHlsPathNEQ(""),
				vod.ChatPathNEQ(""),
				vod.LiveChatPathNEQ(""),
				vod.LiveChatConvertPathNEQ(""),
				vod.ChatVideoPathNEQ(""),
				vod.InfoPathNEQ(""),
				vod.CaptionPathNEQ(""),
			),
		).
		Select(
			vod.FieldID,
			vod.FieldThumbnailPath,
			vod.FieldWebThumbnailPath,
			vod.FieldVideoPath,
			vod.FieldVideoHlsPath,
			vod.FieldChatPath,
			vod.FieldLiveChatPath,
			vod.FieldLiveChatConvertPath,
			vod.FieldChatVideoPath,
			vod.FieldInfoPath,
			vod.FieldCaptionPath,
		).
		All(ctx)
	if err != nil {
		return fmt.Errorf("check path conflicts: %w", err)
	}
	for _, row := range rows {
		if row.VideoPath != "" || row.VideoHlsPath != "" {
			otherRoot, rootErr := (vods_utility.VodPathSet{
				VideoPath:    row.VideoPath,
				VideoHLSPath: row.VideoHlsPath,
			}).ArchiveRoot()
			if rootErr == nil {
				otherRoot = filepath.Clean(otherRoot)
				otherResolved, resolveErr := utils.ResolvePathWithinRoots(otherRoot, env.VideosDir)
				if resolveErr != nil {
					otherResolved = otherRoot
				}
				if pathsOverlap(resolvedRoot, otherResolved) || pathsOverlap(root, otherRoot) {
					return fmt.Errorf("%w: archive directory %q overlaps another VOD", utils.ErrInvalidPath, root)
				}
			}
		}
		for _, artifactPath := range []string{
			row.ThumbnailPath,
			row.WebThumbnailPath,
			row.VideoPath,
			row.VideoHlsPath,
			row.ChatPath,
			row.LiveChatPath,
			row.LiveChatConvertPath,
			row.ChatVideoPath,
			row.InfoPath,
			row.CaptionPath,
		} {
			if artifactPath == "" {
				continue
			}
			cleanArtifact := filepath.Clean(artifactPath)
			resolvedArtifact, resolveErr := utils.ResolvePathWithinRoots(cleanArtifact, env.VideosDir)
			if resolveErr != nil {
				resolvedArtifact = cleanArtifact
			}
			if pathsOverlap(resolvedRoot, resolvedArtifact) || pathsOverlap(root, cleanArtifact) {
				return fmt.Errorf("%w: archive directory %q overlaps another VOD", utils.ErrInvalidPath, root)
			}
		}
	}
	return nil
}

func pathsOverlap(a, b string) bool {
	sep := string(filepath.Separator)
	return a == b || strings.HasPrefix(a, b+sep) || strings.HasPrefix(b, a+sep)
}

func (s *Service) CheckVodExists(extID string) (bool, error) {
	_, err := s.Store.Client.Vod.Query().Where(vod.ExtID(extID)).Only(context.Background())
	if err != nil {
		log.Debug().Err(err).Msg("error checking vod exists")

		// if vod not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return false, nil
		}
		return false, fmt.Errorf("error checking vod exists: %v", err)
	}

	return true, nil
}

func (s *Service) SearchVods(ctx context.Context, limit int, offset int, types []utils.VodType, predicates []predicate.Vod, sortBy utils.VideoSort, sortOrder utils.SortOrder) (Pagination, error) {

	var pagination Pagination

	queryBuilder := s.Store.Client.Vod.Query().
		Where(vod.Or(predicates...)).
		WithChannel().
		Limit(limit).
		Offset(offset)

	if len(types) > 0 {
		queryBuilder = queryBuilder.Where(vod.TypeIn(types...))
	}

	// Apply sorting
	queryBuilder, err := applyVodSorting(queryBuilder, sortBy, sortOrder)
	if err != nil {
		log.Debug().Err(err).Msg("error applying vod sorting")
		return pagination, fmt.Errorf("error applying vod sorting: %v", err)
	}

	vods, err := queryBuilder.All(ctx)
	if err != nil {
		log.Debug().Err(err).Msg("error searching vods")
		return pagination, fmt.Errorf("error searching vods: %v", err)
	}

	countQuery := s.Store.Client.Vod.Query().Where(vod.Or(predicates...))
	if len(types) > 0 {
		countQuery = countQuery.Where(vod.TypeIn(types...))
	}

	totalCount, err := countQuery.Count(ctx)
	if err != nil {
		log.Debug().Err(err).Msg("error getting total vod count")
		return pagination, fmt.Errorf("error getting total vod count: %v", err)
	}

	pagination.TotalCount = totalCount
	pagination.Limit = limit
	pagination.Offset = offset
	pagination.Pages = int(math.Ceil(float64(totalCount) / float64(limit)))
	pagination.Data = vods

	return pagination, nil
}

func (s *Service) GetVodPlaylists(c echo.Context, vodID uuid.UUID) ([]*ent.Playlist, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.ID(vodID)).WithPlaylists().Only(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod playlists")
		return nil, fmt.Errorf("error getting vod playlists: %v", err)
	}

	return v.Edges.Playlists, nil
}

func (s *Service) GetVodsPagination(c echo.Context, limit int, offset int, channelId uuid.UUID, types []utils.VodType, playlistId uuid.UUID, statuses []utils.ArchiveStatus, query string, sortBy utils.VideoSort, sortOrder utils.SortOrder) (Pagination, error) {
	var pagination Pagination

	if channelId != uuid.Nil && playlistId != uuid.Nil {
		return pagination, fmt.Errorf("either channelid or playlistid can be specified, not both")
	}

	applyFilters := func(q *ent.VodQuery) *ent.VodQuery {
		if channelId != uuid.Nil {
			q = q.Where(vod.HasChannelWith(channel.ID(channelId)))
		}
		if playlistId != uuid.Nil {
			q = q.Where(vod.HasPlaylistsWith(playlist.ID(playlistId)))
		}
		if len(types) > 0 {
			q = q.Where(vod.TypeIn(types...))
		}
		if len(statuses) > 0 {
			q = q.Where(vod.StatusIn(statuses...))
		}
		if search := strings.TrimSpace(query); search != "" {
			predicates := []predicate.Vod{
				vod.TitleContainsFold(search),
				vod.ExtIDContainsFold(search),
				vod.HasChannelWith(channel.NameContainsFold(search)),
				vod.HasChannelWith(channel.ExtIDContainsFold(search)),
				vodTextContainsFold(vod.FieldID, search),
				vodTextContainsFold(vod.FieldStreamedAt, search),
				vod.HasChannelWith(channelTextContainsFold(channel.FieldID, search)),
			}
			if id, err := uuid.Parse(search); err == nil {
				predicates = append(predicates, vod.IDEQ(id), vod.HasChannelWith(channel.IDEQ(id)))
			}
			q = q.Where(vod.Or(predicates...))
		}
		return q
	}

	vodQuery := applyFilters(s.Store.Client.Vod.Query())

	// Apply sorting
	vodQuery, err := applyVodSorting(vodQuery, sortBy, sortOrder)
	if err != nil {
		log.Debug().Err(err).Msg("error applying vod sorting")
		return pagination, fmt.Errorf("error applying vod sorting: %v", err)
	}

	v, err := vodQuery.Limit(limit).Offset(offset).WithChannel().All(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting vods")
		return pagination, fmt.Errorf("error getting vods: %v", err)
	}

	totalCountQuery := applyFilters(s.Store.Client.Vod.Query())
	totalCount, err := totalCountQuery.Count(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting total vod count")
		return pagination, fmt.Errorf("error getting total vod count: %v", err)
	}

	pagination.Limit = limit
	pagination.Offset = offset
	pagination.TotalCount = totalCount
	pagination.Pages = int(math.Ceil(float64(totalCount) / float64(limit)))
	pagination.Data = v

	return pagination, nil
}

func (s *Service) GenerateStaticThumbnail(ctx context.Context, videoID uuid.UUID) (*rivertype.JobInsertResult, error) {
	return s.RiverClient.Client.Insert(ctx, tasks.GenerateStaticThumbnailArgs{
		VideoId: videoID.String(),
	}, nil)
}

func (s *Service) GenerateSpriteThumbnails(ctx context.Context, videoID uuid.UUID) (*rivertype.JobInsertResult, error) {
	return s.RiverClient.Client.Insert(ctx, tasks.GenerateSpriteThumbnailArgs{
		VideoId: videoID.String(),
	}, nil)
}

func (s *Service) GetVodClips(ctx context.Context, id uuid.UUID) ([]*ent.Vod, error) {
	video, err := s.Store.Client.Vod.Query().Where(vod.ID(id)).Only(ctx)
	if err != nil {
		return nil, err
	}

	clips, err := s.Store.Client.Vod.Query().Where(vod.ClipExtVodID(video.ExtID)).All(ctx)
	if err != nil {
		return nil, err
	}
	return clips, nil
}

func (s *Service) GetUserIdFromChat(c echo.Context, vodID uuid.UUID) (*int64, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.ID(vodID)).Only(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod")
		return nil, fmt.Errorf("error getting vod: %v", err)
	}
	if err := vods_utility.ValidateVodEntityPaths(v); err != nil {
		return nil, fmt.Errorf("invalid vod paths: %w", err)
	}
	data, err := utils.ReadChatFile(v.ChatPath)
	if err != nil {
		log.Debug().Err(err).Msg("error reading chat file")
		return nil, fmt.Errorf("error reading chat file: %v", err)
	}
	var chatData *chat.ChatNoEmotes
	err = json.Unmarshal(data, &chatData)
	if err != nil {
		log.Debug().Err(err).Msg("error unmarshalling chat data")
		return nil, fmt.Errorf("error unmarshalling chat data: %v", err)
	}
	// Older chat files have the streamer ID stored as a string, need to convert to an int64
	var sID int64
	switch streamerChatId := chatData.Streamer.ID.(type) {
	case string:
		sID, err = strconv.ParseInt(streamerChatId, 10, 64)
		if err != nil {
			log.Debug().Err(err).Msg("error parsing streamer chat id")
			return nil, fmt.Errorf("error parsing streamer chat id: %v", err)
		}
	case float64:
		sID = int64(streamerChatId)
	}
	if sID == 0 {
		return nil, fmt.Errorf("error getting streamer id from chat")
	}

	return &sID, nil

}

func (s *Service) GetVodChatComments(c echo.Context, vodID uuid.UUID, start float64, end float64) (*[]chat.Comment, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.ID(vodID)).Only(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod chat")
		return nil, fmt.Errorf("error getting vod chat: %v", err)
	}

	var comments []chat.Comment
	cacheData, exists := cache.Cache().Get(v.ID.String())
	if !exists {
		err = loadChatIntoCache(v)
		if err != nil {
			log.Debug().Err(err).Msg("error loading chat into cache")
			return nil, fmt.Errorf("error loading chat into cache: %v", err)
		}
		cacheData, _ = cache.Cache().Get(v.ID.String())
	}
	comments = cacheData.([]chat.Comment)

	// Reset the cache
	err = cache.Cache().Set(v.ID.String(), comments, 10*time.Minute)
	if err != nil {
		log.Debug().Err(err).Msg("error setting cache")
		return nil, fmt.Errorf("error setting cache: %v", err)
	}

	var filteredComments []chat.Comment

	// Use binary search to find the index of the first comment with an offset greater than the specified offset
	// This is much faster than iterating through the entire slice
	i := sort.Search(len(comments), func(i int) bool { return comments[i].ContentOffsetSeconds >= start })

	// Iterate through the comments starting at the index found above
	// Stop when we reach the end of the slice or the offset is greater than the specified end offset
	for i < len(comments) && comments[i].ContentOffsetSeconds <= end {
		filteredComments = append(filteredComments, comments[i])
		i++
	}

	// Cleanup
	comments = nil

	defer runtime.GC()

	return &filteredComments, nil
}

func (s *Service) GetVodChatCommentsFromChatter(c echo.Context, vodID uuid.UUID, chatterID string) (*[]chat.Comment, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.ID(vodID)).Only(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod chat")
		return nil, fmt.Errorf("error getting vod chat: %v", err)
	}

	var comments []chat.Comment
	cacheData, exists := cache.Cache().Get(v.ID.String())
	if !exists {
		err = loadChatIntoCache(v)
		if err != nil {
			log.Debug().Err(err).Msg("error loading chat into cache")
			return nil, fmt.Errorf("error loading chat into cache: %v", err)
		}
		cacheData, _ = cache.Cache().Get(v.ID.String())
	}
	comments = cacheData.([]chat.Comment)

	// Reset the cache
	err = cache.Cache().Set(v.ID.String(), comments, 10*time.Minute)
	if err != nil {
		log.Debug().Err(err).Msg("error setting cache")
		return nil, fmt.Errorf("error setting cache: %v", err)
	}

	var filteredComments []chat.Comment

	for _, comment := range comments {
		if comment.Commenter.ID == chatterID {
			filteredComments = append(filteredComments, comment)
		}
	}

	return &filteredComments, nil
}

func loadChatIntoCache(vod *ent.Vod) error {
	var chatData *chat.ChatNoEmotes
	var comments []chat.Comment

	if err := vods_utility.ValidateVodEntityPaths(vod); err != nil {
		return fmt.Errorf("invalid vod paths: %w", err)
	}
	data, err := utils.ReadChatFile(vod.ChatPath)
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod chat")
		return fmt.Errorf("error getting vod chat: %v", err)
	}
	err = json.Unmarshal(data, &chatData)
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod chat")
		return fmt.Errorf("error getting vod chat: %v", err)
	}

	comments = chatData.Comments
	chatData = nil
	runtime.GC()

	// Sort the comments by their content offset seconds
	sort.Slice(comments, func(i, j int) bool {
		return comments[i].ContentOffsetSeconds < comments[j].ContentOffsetSeconds
	})

	// Set cache
	err = cache.Cache().Set(vod.ID.String(), comments, 10*time.Minute)
	if err != nil {
		log.Debug().Err(err).Msg("error setting cache")
		return fmt.Errorf("error setting cache: %v", err)
	}

	runtime.GC()

	return nil
}

func (s *Service) GetNumberOfVodChatCommentsFromTime(c echo.Context, vodID uuid.UUID, start float64, commentCount int64) (*[]chat.Comment, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.ID(vodID)).Only(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error getting vod chat")
		return nil, fmt.Errorf("error getting vod chat: %v", err)
	}

	var comments []chat.Comment

	cacheData, exists := cache.Cache().Get(v.ID.String())
	if !exists {
		err = loadChatIntoCache(v)
		if err != nil {
			log.Debug().Err(err).Msg("error loading chat into cache")
			return nil, fmt.Errorf("error loading chat into cache: %v", err)
		}
		cacheData, _ = cache.Cache().Get(v.ID.String())
	}
	comments = cacheData.([]chat.Comment)

	// Reset the cache
	err = cache.Cache().Set(v.ID.String(), comments, 10*time.Minute)
	if err != nil {
		log.Debug().Err(err).Msg("error setting cache")
		return nil, fmt.Errorf("error setting cache: %v", err)
	}

	var filteredComments []chat.Comment

	// Use binary search to find the index of the first comment with an offset greater than the specified offset
	// This is much faster than iterating through the entire slice
	i := sort.Search(len(comments), func(i int) bool { return comments[i].ContentOffsetSeconds >= start })

	// Iterate backwards from the index found above to get the last commentCount comments before the start time
	for j := i; len(filteredComments) < int(commentCount); j-- {
		if j < 0 || j >= len(comments) {
			break
		}
		comment := comments[j]
		filteredComments = append(filteredComments, comment)
	}

	// Check if the index is less than the number of comments we want to return
	if i-int(commentCount) >= 0 {
		filteredComments = comments[i-int(commentCount) : i]
	}

	// Cleanup
	comments = nil
	defer runtime.GC()

	return &filteredComments, nil

}

func (s *Service) GetChatEmotes(ctx context.Context, vodID uuid.UUID) (*platform.Emotes, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.ID(vodID)).Only(ctx)
	if err != nil {
		return nil, err
	}
	if err := vods_utility.ValidateVodEntityPaths(v); err != nil {
		return nil, fmt.Errorf("invalid vod paths: %w", err)
	}
	data, err := utils.ReadChatFile(v.ChatPath)
	if err != nil {
		return nil, fmt.Errorf("error reading chat file: %v", err)
	}
	var chatData *chat.ChatOnlyEmotes
	err = json.Unmarshal(data, &chatData)
	if err != nil {
		return nil, fmt.Errorf("error unmarshalling chat data: %v", err)
	}

	defer runtime.GC()

	// Non-nil so an empty result serializes as [] rather than null.
	emotes := platform.Emotes{Emotes: []platform.Emote{}}

	// get streamer id from chat
	streamerId, err := getStreamerIdFromInterface(chatData.Streamer.ID)
	if err != nil {
		return nil, err
	}

	switch {
	// check if emotes are embedded in the 'emotes' struct
	case len(chatData.Emotes.FirstParty) > 0 || len(chatData.Emotes.ThirdParty) > 0:
		log.Debug().Str("video_id", v.ID.String()).Msg("chat emotes are embedded in 'emotes' struct")
		// Loop through first party emotes and add them to the emotes slice
		for _, emote := range chatData.Emotes.FirstParty {
			emotes.Emotes = append(emotes.Emotes, platform.Emote{
				ID:     emote.ID,
				Name:   fmt.Sprint(emote.Name),
				URL:    emote.Data,
				Width:  emote.Width,
				Height: emote.Height,
				Type:   "embed",
			})
		}
		// Loop through third party emotes and add them to the emotes slice
		for _, emote := range chatData.Emotes.ThirdParty {
			emotes.Emotes = append(emotes.Emotes, platform.Emote{
				ID:     emote.ID,
				Name:   fmt.Sprint(emote.Name),
				URL:    emote.Data,
				Width:  emote.Width,
				Height: emote.Height,
				Type:   "embed",
			})
		}
	case len(chatData.EmbeddedData.FirstParty) > 0 || len(chatData.EmbeddedData.ThirdParty) > 0:
		log.Debug().Str("video_id", v.ID.String()).Msg("chat emotes are embedded in 'embeddedData' struct")
		// Loop through first party emotes and add them to the emotes slice
		for _, emote := range chatData.EmbeddedData.FirstParty {
			emotes.Emotes = append(emotes.Emotes, platform.Emote{
				ID:     emote.ID,
				Name:   fmt.Sprint(emote.Name),
				URL:    emote.Data,
				Width:  emote.Width,
				Height: emote.Height,
				Type:   "embed",
			})
		}
		// Loop through third party emotes and add them to the emotes slice
		for _, emote := range chatData.EmbeddedData.ThirdParty {
			emotes.Emotes = append(emotes.Emotes, platform.Emote{
				ID:     emote.ID,
				Name:   fmt.Sprint(emote.Name),
				URL:    emote.Data,
				Width:  emote.Width,
				Height: emote.Height,
				Type:   "embed",
			})
		}
		// no embedded emotes; fetch emotes from remote providers
	case v.Platform == utils.PlatformKick:
		// Third-party providers are keyed by Twitch IDs; only Kick's own emotes apply.
		emotes.Emotes = append(emotes.Emotes, kickFallback(ctx, s, v, func(k platform.Platform, slug string) ([]platform.Emote, error) {
			return k.GetChannelEmotes(ctx, slug)
		})...)
	default:
		log.Debug().Str("video_id", v.ID.String()).Msg("chat emotes are not embedded; fetching emotes from remote providers")

		// get platform global emotes
		globalEmotes, err := s.Platform.GetGlobalEmotes(ctx)
		if err != nil {
			return nil, fmt.Errorf("error getting global emotes: %v", err)
		}
		emotes.Emotes = append(emotes.Emotes, globalEmotes...)

		// get platform channel emotes
		channelEmotes, err := s.Platform.GetChannelEmotes(ctx, streamerId)
		if err != nil {
			return nil, fmt.Errorf("error getting channel emotes: %v", err)
		}
		emotes.Emotes = append(emotes.Emotes, channelEmotes...)

		// get 7tv emotes
		sevenTVGlobalEmotes, err := chat.Get7TVGlobalEmotes(ctx)
		if err != nil {
			return nil, fmt.Errorf("error getting 7tv global emotes: %v", err)
		}
		emotes.Emotes = append(emotes.Emotes, sevenTVGlobalEmotes...)

		sevenTVChannelEmotes, err := chat.Get7TVChannelEmotes(ctx, streamerId)
		if err != nil {
			return nil, fmt.Errorf("error getting 7tv channel emotes: %v", err)
		}
		emotes.Emotes = append(emotes.Emotes, sevenTVChannelEmotes...)

		// get bttv emotes
		bttvGlobalEmotes, err := chat.GetBTTVGlobalEmotes(ctx)
		if err != nil {
			return nil, fmt.Errorf("error getting bttv global emotes: %v", err)
		}
		emotes.Emotes = append(emotes.Emotes, bttvGlobalEmotes...)

		bttvChannelEmotes, err := chat.GetBTTVChannelEmotes(ctx, streamerId)
		if err != nil {
			return nil, fmt.Errorf("error getting bttv channel emotes: %v", err)
		}
		emotes.Emotes = append(emotes.Emotes, bttvChannelEmotes...)

		// get ffz emotes
		ffzGlobalEmotes, err := chat.GetFFZGlobalEmotes(ctx)
		if err != nil {
			return nil, fmt.Errorf("error getting ffz global emotes: %v", err)
		}
		emotes.Emotes = append(emotes.Emotes, ffzGlobalEmotes...)

		ffzChannelEmotes, err := chat.GetFFZChannelEmotes(ctx, streamerId)
		if err != nil {
			return nil, fmt.Errorf("error getting ffz channel emotes: %v", err)
		}
		emotes.Emotes = append(emotes.Emotes, ffzChannelEmotes...)
	}

	chatData = nil

	defer runtime.GC()
	return &emotes, nil

}

func (s *Service) GetChatBadges(ctx context.Context, vodID uuid.UUID) (*platform.Badges, error) {
	v, err := s.Store.Client.Vod.Query().Where(vod.ID(vodID)).Only(ctx)
	if err != nil {
		return nil, fmt.Errorf("error getting vod chat emotes: %v", err)
	}
	if err := vods_utility.ValidateVodEntityPaths(v); err != nil {
		return nil, fmt.Errorf("invalid vod paths: %w", err)
	}
	data, err := utils.ReadChatFile(v.ChatPath)
	if err != nil {
		return nil, fmt.Errorf("error getting vod chat emotes: %v", err)
	}

	var chatData *chat.ChatOnlyBadges
	var chatDataOld *chat.ChatOnlyBadgesOld
	err = json.Unmarshal(data, &chatData)
	if err != nil {
		// attempt to unmarshal old format
		err = json.Unmarshal(data, &chatDataOld)
		if err != nil {
			return nil, fmt.Errorf("error getting vod chat emotes: %v", err)
		}
	}

	// convert old format to new format
	if chatDataOld != nil {
		for _, badge := range chatDataOld.EmbeddedData.TwitchBadges {
			var tmpBadges = make(map[string]chat.ChatTwitchBadgeVersion)
			for v, imgData := range badge.Versions {
				chatTwitchBadgeVersion := chat.ChatTwitchBadgeVersion{
					Title:       badge.Name,
					Description: fmt.Sprintf("%s-%s", badge.Name, v),
					Bytes:       imgData,
				}
				tmpBadges[v] = chatTwitchBadgeVersion
			}
			chatData.EmbeddedData.TwitchBadges = append(chatData.EmbeddedData.TwitchBadges, chat.ChatTwitchBadge{
				Name:     badge.Name,
				Versions: tmpBadges,
			})
		}
	}

	badgeResp := platform.Badges{Badges: []platform.Badge{}}

	// If emebedded badges
	if len(chatData.EmbeddedData.TwitchBadges) != 0 {
		log.Debug().Str("vod_id", vodID.String()).Msg("Found embedded badges")
		// Emebedded badges have duplicate arrays for each of the below
		// So we need to check if we have already added the badge to the response
		// To ensure we use the channel's badge and not the global one
		subscriberBadgesSet := false
		bitsBadgesSet := false
		subGiftBadgesSet := false

		for _, badge := range chatData.EmbeddedData.TwitchBadges {

			if badge.Name == "subscriber" && !subscriberBadgesSet {
				empty := false
				for v, imgData := range badge.Versions {
					// check if empty
					if imgData.Title == "" {
						empty = true
					} else {
						var badgeTitle string
						if imgData.Description != "" {
							// Use the description instead of the title because the title
							// looks broken for the default "1-Year Subscriber" badge
							badgeTitle = imgData.Description
						} else {
							// Fallback on the title just in case
							badgeTitle = imgData.Title
						}

						badgeResp.Badges = append(badgeResp.Badges, platform.Badge{
							Name:       badge.Name,
							Version:    v,
							Title:      badgeTitle,
							ImageUrl1X: chat.ImageDataURL(imgData.Bytes),
						})
					}
				}
				if empty {
					continue
				} else {
					subscriberBadgesSet = true
					continue
				}
			}

			if badge.Name == "bits" && !bitsBadgesSet {
				empty := false
				for v, imgData := range badge.Versions {
					if imgData.Title == "" {
						empty = true
					} else {
						badgeResp.Badges = append(badgeResp.Badges, platform.Badge{
							Name:       badge.Name,
							Version:    v,
							Title:      imgData.Title,
							ImageUrl1X: chat.ImageDataURL(imgData.Bytes),
						})
					}
				}
				if empty {
					continue
				} else {
					bitsBadgesSet = true
					continue
				}
			}
			if badge.Name == "sub-gifter" && !subGiftBadgesSet {
				empty := false
				for v, imgData := range badge.Versions {
					if imgData.Title == "" {
						empty = true
					} else {
						badgeResp.Badges = append(badgeResp.Badges, platform.Badge{
							Name:       badge.Name,
							Version:    v,
							Title:      imgData.Title,
							ImageUrl1X: chat.ImageDataURL(imgData.Bytes),
						})
					}
				}
				if empty {
					continue
				} else {
					subGiftBadgesSet = true
					continue
				}
			}

			if badge.Name != "subscriber" && badge.Name != "bits" && badge.Name != "sub-gifter" {
				for v, imgData := range badge.Versions {
					if imgData.Title == "" {
					} else {
						badgeResp.Badges = append(badgeResp.Badges, platform.Badge{
							Name:       badge.Name,
							Version:    v,
							Title:      imgData.Title,
							ImageUrl1X: chat.ImageDataURL(imgData.Bytes),
						})
					}
					break
				}
			}

		}

	} else if v.Platform == utils.PlatformKick {
		badgeResp.Badges = append(badgeResp.Badges, kickFallback(ctx, s, v, func(k platform.Platform, slug string) ([]platform.Badge, error) {
			return k.GetChannelBadges(ctx, slug)
		})...)
	} else {
		log.Debug().Str("vod_id", vodID.String()).Msg("No embedded badges found; fetching from provider")
		// get streamer id from chat
		streamerId, err := getStreamerIdFromInterface(chatData.Streamer.ID)
		if err != nil {
			return nil, err
		}

		twitchBadges, err := s.Platform.GetGlobalBadges(ctx)
		if err != nil {
			return nil, fmt.Errorf("error getting twitch global badges: %v", err)
		}
		badgeResp.Badges = append(badgeResp.Badges, twitchBadges...)
		channelBadges, err := s.Platform.GetChannelBadges(ctx, streamerId)
		if err != nil {
			return nil, fmt.Errorf("error getting twitch channel badges: %v", err)
		}
		badgeResp.Badges = append(badgeResp.Badges, channelBadges...)
	}

	chatData = nil
	defer runtime.GC()

	return &badgeResp, nil
}

// LockVod locks or unlocks a VOD
func (s *Service) LockVod(c echo.Context, vID uuid.UUID, status bool) error {
	_, err := s.Store.Client.Vod.UpdateOneID(vID).SetLocked(status).Save(c.Request().Context())
	if err != nil {
		log.Debug().Err(err).Msg("error updating vod")

		// if vod not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return fmt.Errorf("vod not found")
		}
		return fmt.Errorf("error updating vod: %v", err)
	}

	return nil
}

// UpdateVodNotes updates the user notes for a VOD
func (s *Service) UpdateVodNotes(ctx context.Context, vID uuid.UUID, notes string) (*ent.Vod, error) {
	v, err := s.Store.Client.Vod.UpdateOneID(vID).SetNotes(notes).Save(ctx)
	if err != nil {
		log.Debug().Err(err).Msg("error updating vod notes")

		// if vod not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return nil, fmt.Errorf("vod not found")
		}
		return nil, fmt.Errorf("error updating vod notes: %v", err)
	}

	return v, nil
}

// getStreamerIdFromInterface returns the string representation of the streamer id
//
// Older chat files have the streamer ID stored as an int, need to convert to a string
func getStreamerIdFromInterface(id interface{}) (string, error) {
	var streamerId string
	switch i := id.(type) {
	case string:
		streamerId = i
	case int:
		streamerId = strconv.Itoa(i)
	case int64:
		streamerId = strconv.FormatInt(i, 10)
	case float64:
		streamerId = strconv.FormatFloat(i, 'f', -1, 64)
	default:
		return "", fmt.Errorf("unsupported streamer id type: %T", streamerId)
	}
	return streamerId, nil
}

// GetVodChatHistogram returns a histogram of chat messages for a VOD
func (s *Service) GetVodChatHistogram(ctx context.Context, videoId uuid.UUID, resolutionSeconds float64) (map[int]int, error) {
	if resolutionSeconds <= 0 {
		return nil, fmt.Errorf("resolutionSeconds must be greater than 0")
	}

	video, err := s.Store.Client.Vod.Query().Where(vod.ID(videoId)).Only(ctx)
	if err != nil {
		return nil, err
	}

	cacheData, exists := cache.Cache().Get(video.ID.String())
	if !exists {
		err = loadChatIntoCache(video)
		if err != nil {
			log.Debug().Err(err).Msg("error loading chat into cache")
			return nil, fmt.Errorf("error loading chat into cache: %v", err)
		}
		cacheData, _ = cache.Cache().Get(video.ID.String())
	}
	comments := cacheData.([]chat.Comment)

	histogram := make(map[int]int)

	// Populate histogram with bucket start times as keys
	for _, comment := range comments {
		if comment.ContentOffsetSeconds < 0 || comment.ContentOffsetSeconds > float64(video.Duration) {
			continue
		}

		// Calculate the bucket's start time as an integer
		bucketStart := int(math.Floor(comment.ContentOffsetSeconds/resolutionSeconds) * resolutionSeconds)
		histogram[bucketStart]++
	}

	// Convert the histogram to a sorted map
	sortedHistogram := make(map[int]int)
	keys := make([]int, 0, len(histogram))
	for k := range histogram {
		keys = append(keys, k)
	}
	sort.Ints(keys) // Sort the bucket start times

	for _, k := range keys {
		sortedHistogram[k] = histogram[k]
	}

	return sortedHistogram, nil
}

// applyVodSorting applies sorting to a VodQuery based on sortBy and sortOrder
func applyVodSorting(query *ent.VodQuery, sortBy utils.VideoSort, sortOrder utils.SortOrder) (*ent.VodQuery, error) {
	if sortOrder == "" {
		sortOrder = utils.SortOrderDesc
	}
	if sortBy != "" {
		switch sortBy {
		case utils.SortDate:
			if sortOrder == utils.SortOrderAsc {
				query = query.Order(ent.Asc(vod.FieldStreamedAt))
			} else {
				query = query.Order(ent.Desc(vod.FieldStreamedAt))
			}
		case utils.SortViews:
			if sortOrder == utils.SortOrderAsc {
				query = query.Order(ent.Asc(vod.FieldViews))
			} else {
				query = query.Order(ent.Desc(vod.FieldViews))
			}
		case utils.SortLocalViews:
			if sortOrder == utils.SortOrderAsc {
				query = query.Order(ent.Asc(vod.FieldLocalViews))
			} else {
				query = query.Order(ent.Desc(vod.FieldLocalViews))
			}
		case utils.SortCreated:
			if sortOrder == utils.SortOrderAsc {
				query = query.Order(ent.Asc(vod.FieldCreatedAt))
			} else {
				query = query.Order(ent.Desc(vod.FieldCreatedAt))
			}
		case utils.SortTitle:
			query = query.Order(vod.ByTitle(orderTerm(sortOrder)))
		case utils.SortType:
			query = query.Order(vod.ByType(orderTerm(sortOrder)))
		case utils.SortLocked:
			query = query.Order(vod.ByLocked(orderTerm(sortOrder)))
		case utils.SortStorageSize:
			query = query.Order(vod.ByStorageSizeBytes(orderTerm(sortOrder)))
		case utils.SortChannel:
			query = query.Order(vod.ByChannelField(channel.FieldDisplayName, orderTerm(sortOrder)))
		default:
			return query, fmt.Errorf("invalid sortBy option, must be one of: %v", utils.VideoSort("").Values())
		}
	} else {
		// Default sortBy by streamed at
		query = query.Order(ent.Desc(vod.FieldStreamedAt))
	}

	// A unique tie-breaker keeps LIMIT/OFFSET pagination deterministic when
	// primary sort values are equal.
	return query.Order(ent.Asc(vod.FieldID)), nil
}

func orderTerm(order utils.SortOrder) entsql.OrderTermOption {
	if order == utils.SortOrderAsc {
		return entsql.OrderAsc()
	}
	return entsql.OrderDesc()
}

func appendTextContainsFold(s *entsql.Selector, column, search string) {
	s.Where(entsql.P().Append(func(b *entsql.Builder) {
		b.WriteString("CAST(")
		b.WriteString(s.C(column))
		b.WriteString(" AS TEXT) ILIKE ")
		b.Arg("%" + escapeLikeSearch(search) + "%")
	}))
}

func escapeLikeSearch(search string) string {
	var b strings.Builder
	b.Grow(len(search))
	for _, r := range search {
		if r == '%' || r == '_' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func vodTextContainsFold(column, search string) predicate.Vod {
	return func(s *entsql.Selector) {
		appendTextContainsFold(s, column, search)
	}
}

func channelTextContainsFold(column, search string) predicate.Channel {
	return func(s *entsql.Selector) {
		appendTextContainsFold(s, column, search)
	}
}
