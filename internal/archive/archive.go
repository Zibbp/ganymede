package archive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	entChannel "github.com/zibbp/ganymede/ent/channel"
	entQueue "github.com/zibbp/ganymede/ent/queue"
	entVod "github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/blocked"
	"github.com/zibbp/ganymede/internal/channel"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/queue"
	"github.com/zibbp/ganymede/internal/storage"
	"github.com/zibbp/ganymede/internal/tasks"
	tasks_client "github.com/zibbp/ganymede/internal/tasks/client"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/internal/vod"
)

// ErrActiveLiveArchive indicates that this stream already has an active archive.
var ErrActiveLiveArchive = errors.New("stream already has an active archive")

// ErrTempDirLowSpace indicates new archives are paused because the temp
// directory is below its configured free-space threshold.
var ErrTempDirLowSpace = storage.ErrLowSpace

type Service struct {
	Store              *database.Database
	ChannelService     *channel.Service
	VodService         *vod.Service
	QueueService       *queue.Service
	BlockedVodsService *blocked.Service
	RiverClient        *tasks_client.RiverClient
	PlatformTwitch     platform.Platform
	Platforms          platform.Registry
	StorageChecker     storage.Checker
}

type TwitchVodResponse struct {
	VOD   *ent.Vod   `json:"vod"`
	Queue *ent.Queue `json:"queue"`
}

type ArchiveResponse struct {
	Queue *ent.Queue `json:"queue"`
	Video *ent.Vod   `json:"video"`
}

func NewService(store *database.Database, channelService *channel.Service, vodService *vod.Service, queueService *queue.Service, blockedVodService *blocked.Service, riverClient *tasks_client.RiverClient, platformTwitch platform.Platform, storageChecker storage.Checker) *Service {
	return &Service{Store: store, ChannelService: channelService, VodService: vodService, QueueService: queueService, BlockedVodsService: blockedVodService, RiverClient: riverClient, PlatformTwitch: platformTwitch, StorageChecker: storageChecker}
}

// createArchiveRecordsAndEnqueue atomically creates the VOD and queue state,
// applies disabled-chat options, and inserts the first River job.
func (s *Service) createArchiveRecordsAndEnqueue(ctx context.Context, vodDTO vod.Vod, channelID uuid.UUID, queueDTO queue.Queue) (*ArchiveResponse, error) {
	// Only new archives are blocked here; running archives keep processing.
	if err := storage.Gate(ctx, s.StorageChecker); err != nil {
		return nil, err
	}
	var queueID uuid.UUID
	err := s.Store.WithTx(ctx, func(txClient *ent.Client, tx *sql.Tx) error {
		// Serialize archive creation for this channel across API and worker
		// processes, then perform duplicate checks inside the transaction.
		var lockedChannelID uuid.UUID
		if err := tx.QueryRowContext(ctx, "SELECT id FROM channels WHERE id = $1 FOR UPDATE", channelID).Scan(&lockedChannelID); err != nil {
			return fmt.Errorf("lock archive channel: %w", err)
		}
		if queueDTO.LiveArchive {
			exists, err := txClient.Vod.Query().Where(
				entVod.HasChannelWith(entChannel.ID(channelID)),
				entVod.PlatformEQ(vodDTO.Platform),
				entVod.ExtStreamID(vodDTO.ExtStreamID),
				// Finalization can continue alongside a new capture of the same stream.
				entVod.StatusIn(utils.ArchiveQueued, utils.ArchiveRunning),
			).Exist(ctx)
			if err != nil {
				return err
			}
			if exists {
				return ErrActiveLiveArchive
			}
		} else if vodDTO.ExtID != "" {
			exists, err := txClient.Vod.Query().Where(
				entVod.PlatformEQ(vodDTO.Platform),
				entVod.ExtID(vodDTO.ExtID),
			).Exist(ctx)
			if err != nil {
				return err
			}
			if exists {
				return fmt.Errorf("vod already exists")
			}
		}
		v, err := s.VodService.CreateVodWithClient(ctx, txClient, tx, vodDTO, channelID)
		if err != nil {
			return err
		}
		q, err := s.QueueService.CreateQueueItemWithClient(ctx, txClient, queueDTO, v.ID)
		if err != nil {
			return err
		}
		queueID = q.ID

		if !queueDTO.ArchiveChat {
			update := txClient.Queue.UpdateOneID(q.ID).
				SetTaskChatDownload(utils.Success).
				SetTaskChatRender(utils.Success).
				SetTaskChatMove(utils.Success)
			if queueDTO.LiveArchive {
				update.SetTaskChatConvert(utils.Success)
			}
			if _, err := update.Save(ctx); err != nil {
				return err
			}
			if _, err := txClient.Vod.UpdateOneID(v.ID).SetChatPath("").SetChatVideoPath("").Save(ctx); err != nil {
				return err
			}
		}

		if !queueDTO.RenderChat {
			if _, err := txClient.Queue.UpdateOneID(q.ID).SetTaskChatRender(utils.Success).SetRenderChat(false).Save(ctx); err != nil {
				return err
			}
			if _, err := txClient.Vod.UpdateOneID(v.ID).SetChatVideoPath("").Save(ctx); err != nil {
				return err
			}
		}

		_, err = s.RiverClient.InsertTx(ctx, tx, tasks.CreateDirectoryArgs{
			Continue: true,
			Input:    tasks.ArchiveVideoInput{QueueId: q.ID},
		}, nil)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("create archive and enqueue first task: %w", err)
	}

	q, err := s.Store.Client.Queue.Query().Where(entQueue.ID(queueID)).WithVod().Only(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.Store.Client.Vod.Get(ctx, vodDTO.ID)
	if err != nil {
		return nil, err
	}
	return &ArchiveResponse{Queue: q, Video: v}, nil
}

func channelPlatformDisplayName(p utils.VideoPlatform) string {
	switch p {
	case utils.PlatformTwitch:
		return "Twitch"
	case utils.PlatformKick:
		return "Kick"
	case utils.PlatformYoutube:
		return "YouTube"
	default:
		return string(p)
	}
}

func channelPlatformCollisionError(channelName string, existing, requested utils.VideoPlatform) error {
	return fmt.Errorf(
		"channel name %q is used by a %s channel; add the %s channel before the %s channel with the same name",
		channelName,
		channelPlatformDisplayName(existing),
		channelPlatformDisplayName(requested),
		channelPlatformDisplayName(existing),
	)
}

func (s *Service) ensureChannelPlatform(channel *ent.Channel, requested utils.VideoPlatform) error {
	if channel.Platform == "" || channel.Platform == requested {
		return nil
	}
	return channelPlatformCollisionError(channel.Name, channel.Platform, requested)
}

// ArchiveChannel - Create channel entry in database along with folder, profile image, etc.
func (s *Service) ArchiveChannel(ctx context.Context, channelName string) (*ent.Channel, error) {
	if s.PlatformTwitch == nil {
		return nil, fmt.Errorf("twitch platform is not configured; set TWITCH_CLIENT_ID/SECRET")
	}

	env := config.GetEnvConfig()
	// get channel from platform
	platformChannel, err := s.PlatformTwitch.GetChannel(ctx, &channelName, nil)
	if err != nil {
		return nil, fmt.Errorf("error fetching twitch channel: %v", err)
	}

	// Check if channel exists in DB
	cCheck := s.ChannelService.CheckChannelExists(platformChannel.Login)
	if cCheck {
		// Kick channels only avoid name collisions when added after the
		// Twitch channel, so explain the order instead of a generic error.
		if existing, err := s.ChannelService.GetChannelByName(platformChannel.Login); err == nil && existing.Platform != "" && existing.Platform != utils.PlatformTwitch {
			return nil, channelPlatformCollisionError(platformChannel.Login, existing.Platform, utils.PlatformTwitch)
		}
		return nil, fmt.Errorf("channel already exists")
	}

	// Resolve channel folder name from template
	channelFolderName, err := GetChannelFolderName(ChannelTemplateInput{
		ChannelName:        platformChannel.Login,
		ChannelID:          platformChannel.ID,
		ChannelDisplayName: platformChannel.DisplayName,
	})
	if err != nil {
		log.Warn().Err(err).Msg("error resolving channel folder template, falling back to channel login name")
		channelFolderName = utils.SanitizeFileName(platformChannel.Login)
	}

	// Create channel folder
	err = utils.CreateDirectory(fmt.Sprintf("%s/%s", env.VideosDir, channelFolderName))
	if err != nil {
		return nil, fmt.Errorf("error creating channel folder: %v", err)
	}

	// Download channel profile image
	err = utils.DownloadFile(ctx, platformChannel.ProfileImageURL, filepath.Join(env.VideosDir, channelFolderName, "profile.png"))
	if err != nil {
		log.Error().Err(err).Msg("error downloading channel profile image")
	}

	// Create channel in DB
	channelDTO := channel.Channel{
		ExtID:       platformChannel.ID,
		Name:        platformChannel.Login,
		DisplayName: platformChannel.DisplayName,
		ImagePath:   filepath.Join(env.VideosDir, channelFolderName, "profile.png"),
	}

	dbC, err := s.ChannelService.CreateChannel(channelDTO)
	if err != nil {
		return nil, fmt.Errorf("error creating channel: %v", err)
	}

	return dbC, nil

}

// ArchiveKickChannel creates a Kick channel entry along with its folder and
// profile image. Names that collide with an existing (Twitch) channel get a
// "_kick" suffix; the real slug is kept in ext_login for API calls.
func (s *Service) ArchiveKickChannel(ctx context.Context, slug string) (*ent.Channel, error) {
	kick, err := s.Platforms.Get(utils.PlatformKick)
	if err != nil {
		return nil, err
	}
	slug = strings.ToLower(strings.TrimSpace(slug))
	platformChannel, err := kick.GetChannel(ctx, &slug, nil)
	if err != nil {
		return nil, fmt.Errorf("error fetching kick channel: %v", err)
	}
	if s.ChannelService.CheckChannelExistsByExtId(platformChannel.ID) {
		return nil, fmt.Errorf("channel already exists")
	}

	name := platformChannel.Login
	displayName := platformChannel.DisplayName
	if s.ChannelService.CheckChannelExists(name) {
		name = platformChannel.Login + "_kick"
		if s.ChannelService.CheckChannelExists(name) {
			return nil, fmt.Errorf("channel already exists")
		}
	}
	if s.ChannelService.CheckChannelDisplayNameExists(ctx, displayName) {
		displayName = platformChannel.DisplayName + " (Kick)"
	}
	extLogin := ""
	if name != platformChannel.Login {
		extLogin = platformChannel.Login
	}

	basePath := channel.ProfileImageBasePath(name, platformChannel.ID, displayName)
	if err := utils.CreateDirectory(filepath.Dir(basePath)); err != nil {
		return nil, fmt.Errorf("error creating channel folder: %v", err)
	}
	imagePath := basePath + ".png"
	if platformChannel.ProfileImageURL != "" {
		if path, _, err := channel.DownloadProfileImage(ctx, platformChannel.ProfileImageURL, basePath, false); err != nil {
			log.Error().Err(err).Msg("error updating kick channel profile image")
		} else {
			imagePath = path
		}
	}

	return s.ChannelService.CreateChannel(channel.Channel{
		ExtID:       platformChannel.ID,
		Name:        name,
		DisplayName: displayName,
		ImagePath:   imagePath,
		Platform:    utils.PlatformKick,
		ExtLogin:    extLogin,
	})
}

type ArchiveVideoInput struct {
	// The watcher already checked the playlist for this specific broadcast.
	VerifiedLiveStreamID string `json:"-"`
	VideoId              string
	ChannelId            uuid.UUID
	Quality              utils.VodQuality
	ArchiveChat          bool
	RenderChat           bool
}

func (s *Service) ArchiveVideo(ctx context.Context, input ArchiveVideoInput) (*ArchiveResponse, error) {
	// log.Debug().Msgf("Archiving video %s quality: %s chat: %t render chat: %t", videoId, quality, chat, renderChat)

	if err := storage.Gate(ctx, s.StorageChecker); err != nil {
		return nil, err
	}

	envConfig := config.GetEnvConfig()

	// check if video is blocked
	blocked, err := s.BlockedVodsService.IsVideoBlocked(ctx, input.VideoId)
	if err != nil {
		return nil, fmt.Errorf("error checking if vod is blocked: %v", err)
	}
	if blocked {
		return nil, fmt.Errorf("video id is blocked")
	}

	// get video
	video, err := s.PlatformTwitch.GetVideo(ctx, input.VideoId, false, false)
	if err != nil {
		return nil, err
	}

	// check if video is processing
	if strings.Contains(video.ThumbnailURL, "processing") {
		return nil, fmt.Errorf("vod is still processing")
	}

	// Check if video is already archived
	vCheck, err := s.VodService.CheckVodExists(video.ID)
	if err != nil {
		return nil, fmt.Errorf("error checking if vod exists: %v", err)
	}
	if vCheck {
		return nil, fmt.Errorf("vod already exists")
	}

	// Check if channel exists
	cCheck := s.ChannelService.CheckChannelExists(video.UserLogin)
	if !cCheck {
		log.Debug().Msgf("channel does not exist: %s while archiving vod. creating now.", video.UserLogin)
		_, err := s.ArchiveChannel(ctx, video.UserLogin)
		if err != nil {
			return nil, fmt.Errorf("error creating channel: %v", err)
		}
	}

	// Fetch channel
	channel, err := s.ChannelService.GetChannelByName(video.UserLogin)
	if err != nil {
		return nil, fmt.Errorf("error fetching channel: %v", err)
	}
	if err := s.ensureChannelPlatform(channel, utils.PlatformTwitch); err != nil {
		return nil, err
	}

	// Generate Ganymede video ID for directory and file naming
	vUUID, err := uuid.NewUUID()
	if err != nil {
		return nil, fmt.Errorf("error creating vod uuid: %v", err)
	}

	// Resolve channel folder name from template
	channelFolderName, err := GetChannelFolderName(ChannelTemplateInput{
		ChannelName:        channel.Name,
		ChannelID:          channel.ExtID,
		ChannelDisplayName: channel.DisplayName,
	})
	if err != nil {
		log.Warn().Err(err).Msg("error resolving channel folder template, falling back to channel login name")
		channelFolderName = utils.SanitizeFileName(channel.Name)
	}

	storageTemplateInput := StorageTemplateInput{
		UUID:               vUUID,
		ID:                 input.VideoId,
		Channel:            channel.Name,
		ChannelID:          channel.ExtID,
		ChannelDisplayName: channel.DisplayName,
		Title:              video.Title,
		Type:               video.Type,
		Date:               video.CreatedAt.Format("2006-01-02"),
		YYYY:               video.CreatedAt.Format("2006"),
		MM:                 video.CreatedAt.Format("01"),
		DD:                 video.CreatedAt.Format("02"),
		HH:                 video.CreatedAt.Format("15"),
	}
	// Create directory paths
	folderName, err := GetFolderName(vUUID, storageTemplateInput)
	if err != nil {
		log.Error().Err(err).Msg("error using template to create folder name, falling back to default")
		folderName = fmt.Sprintf("%s-%s", video.ID, vUUID.String())
	}
	fileName, err := GetFileName(vUUID, storageTemplateInput)
	if err != nil {
		log.Error().Err(err).Msg("error using template to create file name, falling back to default")
		fileName = video.ID
	}

	// set facts
	rootVideoPath := fmt.Sprintf("%s/%s/%s", envConfig.VideosDir, channelFolderName, folderName)
	chatPath := ""
	chatVideoPath := ""
	liveChatPath := ""
	liveChatConvertPath := ""

	if input.ArchiveChat {
		chatPath = fmt.Sprintf("%s/%s-chat.json", rootVideoPath, fileName)
		chatVideoPath = fmt.Sprintf("%s/%s-chat.mp4", rootVideoPath, fileName)
		if utils.VodType(video.Type) == utils.Live {
			liveChatPath = fmt.Sprintf("%s/%s-live-chat.json", rootVideoPath, fileName)
			liveChatConvertPath = fmt.Sprintf("%s/%s-chat-convert.json", rootVideoPath, fileName)
		}
	}

	videoExtension := "mp4"

	// Create VOD in DB
	vodDTO := vod.Vod{
		ID:                  vUUID,
		ExtID:               video.ID,
		Platform:            "twitch",
		Type:                utils.VodType(video.Type),
		Title:               video.Title,
		Duration:            int(video.Duration.Seconds()),
		Views:               int(video.ViewCount),
		Resolution:          input.Quality.String(),
		Status:              utils.ArchiveQueued,
		ThumbnailPath:       fmt.Sprintf("%s/%s-thumbnail.jpg", rootVideoPath, fileName),
		WebThumbnailPath:    fmt.Sprintf("%s/%s-web_thumbnail.jpg", rootVideoPath, fileName),
		VideoPath:           fmt.Sprintf("%s/%s-video.%s", rootVideoPath, fileName, videoExtension),
		ChatPath:            chatPath,
		LiveChatPath:        liveChatPath,
		ChatVideoPath:       chatVideoPath,
		LiveChatConvertPath: liveChatConvertPath,
		InfoPath:            fmt.Sprintf("%s/%s-info.json", rootVideoPath, fileName),
		StreamedAt:          video.CreatedAt,
		FolderName:          folderName,
		FileName:            fileName,
		// create temporary paths
		TmpVideoDownloadPath:    fmt.Sprintf("%s/%s_%s-video.%s", envConfig.TempDir, video.ID, vUUID, videoExtension),
		TmpVideoConvertPath:     fmt.Sprintf("%s/%s_%s-video-convert.%s", envConfig.TempDir, video.ID, vUUID, videoExtension),
		TmpChatDownloadPath:     fmt.Sprintf("%s/%s_%s-chat.json", envConfig.TempDir, video.ID, vUUID),
		TmpLiveChatDownloadPath: fmt.Sprintf("%s/%s_%s-live-chat.json", envConfig.TempDir, video.ID, vUUID),
		TmpLiveChatConvertPath:  fmt.Sprintf("%s/%s_%s-chat-convert.json", envConfig.TempDir, video.ID, vUUID),
		TmpChatRenderPath:       fmt.Sprintf("%s/%s_%s-chat.mp4", envConfig.TempDir, video.ID, vUUID),
	}

	if config.Get().Archive.SaveAsHls {
		vodDTO.TmpVideoHLSPath = fmt.Sprintf("%s/%s_%s-video_hls0", envConfig.TempDir, video.ID, vUUID)
		vodDTO.VideoHLSPath = fmt.Sprintf("%s/%s-video_hls", rootVideoPath, fileName)
		vodDTO.VideoPath = fmt.Sprintf("%s/%s-video_hls/%s-video.m3u8", rootVideoPath, fileName, video.ID)
	}

	return s.createArchiveRecordsAndEnqueue(ctx, vodDTO, channel.ID, queue.Queue{
		LiveArchive: false,
		ArchiveChat: input.ArchiveChat,
		RenderChat:  input.RenderChat,
	})
}

type ArchiveClipInput struct {
	ID          string
	ChannelId   uuid.UUID
	Quality     utils.VodQuality
	ArchiveChat bool
	RenderChat  bool
}

// ArchiveClip archives a clip from a platform
func (s *Service) ArchiveClip(ctx context.Context, input ArchiveClipInput) (*ArchiveResponse, error) {

	if err := storage.Gate(ctx, s.StorageChecker); err != nil {
		return nil, err
	}

	envConfig := config.GetEnvConfig()

	// check if video is blocked
	blocked, err := s.BlockedVodsService.IsVideoBlocked(ctx, input.ID)
	if err != nil {
		return nil, fmt.Errorf("error checking if clip is blocked: %v", err)
	}
	if blocked {
		return nil, fmt.Errorf("clip id is blocked")
	}

	// get clip
	clip, err := s.PlatformTwitch.GetClip(ctx, input.ID)
	if err != nil {
		return nil, err
	}

	// Check if video is already archived
	vCheck, err := s.VodService.CheckVodExists(clip.ID)
	if err != nil {
		return nil, fmt.Errorf("error checking if clip exists: %v", err)
	}
	if vCheck {
		return nil, fmt.Errorf("clip already exists")
	}

	// Check if channel exists
	cCheck := s.ChannelService.CheckChannelExistsByExtId(clip.ChannelID)
	if !cCheck {
		log.Debug().Msg("channel does not exist: %s while archiving clip. creating now")
		_, err := s.ArchiveChannel(ctx, *clip.ChannelName)
		if err != nil {
			return nil, fmt.Errorf("error creating channel: %v", err)
		}
	}

	// Fetch channel
	channel, err := s.ChannelService.GetChannelByExtId(clip.ChannelID)
	if err != nil {
		return nil, fmt.Errorf("error fetching channel: %v", err)
	}
	if err := s.ensureChannelPlatform(channel, utils.PlatformTwitch); err != nil {
		return nil, err
	}

	// Generate Ganymede video ID for directory and file naming
	vUUID, err := uuid.NewUUID()
	if err != nil {
		return nil, fmt.Errorf("error creating vod uuid: %v", err)
	}

	// Resolve channel folder name from template
	channelFolderName, err := GetChannelFolderName(ChannelTemplateInput{
		ChannelName:        channel.Name,
		ChannelID:          channel.ExtID,
		ChannelDisplayName: channel.DisplayName,
	})
	if err != nil {
		log.Warn().Err(err).Msg("error resolving channel folder template, falling back to channel login name")
		channelFolderName = utils.SanitizeFileName(channel.Name)
	}

	storageTemplateInput := StorageTemplateInput{
		UUID:               vUUID,
		ID:                 clip.ID,
		Channel:            channel.Name,
		ChannelID:          channel.ExtID,
		ChannelDisplayName: channel.DisplayName,
		Title:              clip.Title,
		Type:               string(utils.Clip),
		Date:               clip.CreatedAt.Format("2006-01-02"),
		YYYY:               clip.CreatedAt.Format("2006"),
		MM:                 clip.CreatedAt.Format("01"),
		DD:                 clip.CreatedAt.Format("02"),
		HH:                 clip.CreatedAt.Format("15"),
	}
	// Create directory paths
	folderName, err := GetFolderName(vUUID, storageTemplateInput)
	if err != nil {
		log.Error().Err(err).Msg("error using template to create folder name, falling back to default")
		folderName = fmt.Sprintf("%s-%s", clip.ID, vUUID.String())
	}
	fileName, err := GetFileName(vUUID, storageTemplateInput)
	if err != nil {
		log.Error().Err(err).Msg("error using template to create file name, falling back to default")
		fileName = clip.ID
	}

	// set facts
	rootVideoPath := fmt.Sprintf("%s/%s/%s", envConfig.VideosDir, channelFolderName, folderName)
	chatPath := ""
	chatVideoPath := ""
	liveChatPath := ""
	liveChatConvertPath := ""

	// Disable chat archive if the clip doesn't have a VOD to fetch the chat from
	if clip.VideoID == "" {
		input.ArchiveChat = false
	}

	if input.ArchiveChat {
		chatPath = fmt.Sprintf("%s/%s-chat.json", rootVideoPath, fileName)
		chatVideoPath = fmt.Sprintf("%s/%s-chat.mp4", rootVideoPath, fileName)
	}

	videoExtension := "mp4"

	// Create VOD in DB
	vodDTO := vod.Vod{
		ID:                  vUUID,
		ExtID:               clip.ID,
		ClipExtVodID:        clip.VideoID,
		Platform:            "twitch",
		Type:                utils.Clip,
		Title:               clip.Title,
		Duration:            clip.Duration,
		ClipVodOffset:       *clip.VodOffset,
		Views:               int(clip.ViewCount),
		Resolution:          input.Quality.String(),
		Status:              utils.ArchiveQueued,
		ThumbnailPath:       fmt.Sprintf("%s/%s-thumbnail.jpg", rootVideoPath, fileName),
		WebThumbnailPath:    fmt.Sprintf("%s/%s-web_thumbnail.jpg", rootVideoPath, fileName),
		VideoPath:           fmt.Sprintf("%s/%s-video.%s", rootVideoPath, fileName, videoExtension),
		ChatPath:            chatPath,
		LiveChatPath:        liveChatPath,
		ChatVideoPath:       chatVideoPath,
		LiveChatConvertPath: liveChatConvertPath,
		InfoPath:            fmt.Sprintf("%s/%s-info.json", rootVideoPath, fileName),
		StreamedAt:          clip.CreatedAt,
		FolderName:          folderName,
		FileName:            fileName,
		// create temporary paths
		TmpVideoDownloadPath:    fmt.Sprintf("%s/%s_%s-video.%s", envConfig.TempDir, clip.ID, vUUID, videoExtension),
		TmpVideoConvertPath:     fmt.Sprintf("%s/%s_%s-video-convert.%s", envConfig.TempDir, clip.ID, vUUID, videoExtension),
		TmpChatDownloadPath:     fmt.Sprintf("%s/%s_%s-chat.json", envConfig.TempDir, clip.ID, vUUID),
		TmpLiveChatDownloadPath: fmt.Sprintf("%s/%s_%s-live-chat.json", envConfig.TempDir, clip.ID, vUUID),
		TmpLiveChatConvertPath:  fmt.Sprintf("%s/%s_%s-chat-convert.json", envConfig.TempDir, clip.ID, vUUID),
		TmpChatRenderPath:       fmt.Sprintf("%s/%s_%s-chat.mp4", envConfig.TempDir, clip.ID, vUUID),
	}

	if config.Get().Archive.SaveAsHls {
		vodDTO.TmpVideoHLSPath = fmt.Sprintf("%s/%s_%s-video_hls0", envConfig.TempDir, clip.ID, vUUID)
		vodDTO.VideoHLSPath = fmt.Sprintf("%s/%s-video_hls", rootVideoPath, fileName)
		vodDTO.VideoPath = fmt.Sprintf("%s/%s-video_hls/%s-video.m3u8", rootVideoPath, fileName, clip.ID)
	}

	return s.createArchiveRecordsAndEnqueue(ctx, vodDTO, channel.ID, queue.Queue{
		LiveArchive: false,
		ArchiveChat: input.ArchiveChat,
		RenderChat:  input.RenderChat,
	})
}

func (s *Service) ArchiveLivestream(ctx context.Context, input ArchiveVideoInput) (*ArchiveResponse, error) {
	if err := storage.Gate(ctx, s.StorageChecker); err != nil {
		return nil, err
	}

	channel, err := s.ChannelService.GetChannel(input.ChannelId)
	if err != nil {
		return nil, fmt.Errorf("error fetching channel: %v", err)
	}

	livePlatform, err := s.Platforms.Get(channel.Platform)
	if err != nil {
		return nil, err
	}
	videoPlatform := utils.PlatformTwitch
	if channel.Platform == utils.PlatformKick {
		videoPlatform = utils.PlatformKick
		// Chat rendering uses TwitchDownloader, which cannot render Kick chat.
		input.RenderChat = false
	}

	// get video
	video, err := livePlatform.GetLiveStream(ctx, platform.ChannelLogin(channel.Name, channel.ExtLogin))
	if err != nil {
		return nil, err
	}

	if videoPlatform == utils.PlatformKick && (input.VerifiedLiveStreamID == "" || video.ID != input.VerifiedLiveStreamID) {
		live, err := livePlatform.CheckIfStreamIsLive(ctx, platform.ChannelLogin(channel.Name, channel.ExtLogin))
		if err != nil {
			return nil, fmt.Errorf("verify live playlist: %w", err)
		}
		if !live {
			return nil, platform.ErrorNoStreamsFound{}
		}
	}

	envConfig := config.GetEnvConfig()

	// Generate Ganymede video ID for directory and file naming
	vUUID, err := uuid.NewUUID()
	if err != nil {
		return nil, fmt.Errorf("error creating vod uuid: %v", err)
	}

	// Resolve channel folder name from template
	channelFolderName, err := GetChannelFolderName(ChannelTemplateInput{
		ChannelName:        channel.Name,
		ChannelID:          channel.ExtID,
		ChannelDisplayName: channel.DisplayName,
	})
	if err != nil {
		log.Warn().Err(err).Msg("error resolving channel folder template, falling back to channel login name")
		channelFolderName = utils.SanitizeFileName(channel.Name)
	}

	storageTemplateInput := StorageTemplateInput{
		UUID:               vUUID,
		ID:                 video.ID,
		Channel:            channel.Name,
		ChannelID:          channel.ExtID,
		ChannelDisplayName: channel.DisplayName,
		Title:              video.Title,
		Type:               video.Type,
		Date:               video.StartedAt.Format("2006-01-02"),
		YYYY:               video.StartedAt.Format("2006"),
		MM:                 video.StartedAt.Format("01"),
		DD:                 video.StartedAt.Format("02"),
		HH:                 video.StartedAt.Format("15"),
	}
	// Create directory paths
	folderName, err := GetFolderName(vUUID, storageTemplateInput)
	if err != nil {
		log.Error().Err(err).Msg("error using template to create folder name, falling back to default")
		folderName = fmt.Sprintf("%s-%s", video.ID, vUUID.String())
	}
	fileName, err := GetFileName(vUUID, storageTemplateInput)
	if err != nil {
		log.Error().Err(err).Msg("error using template to create file name, falling back to default")
		fileName = video.ID
	}

	// set facts
	rootVideoPath := fmt.Sprintf("%s/%s/%s", envConfig.VideosDir, channelFolderName, folderName)
	chatPath := ""
	chatVideoPath := ""
	liveChatPath := ""
	liveChatConvertPath := ""

	if input.ArchiveChat {
		chatPath = fmt.Sprintf("%s/%s-chat.json", rootVideoPath, fileName)
		chatVideoPath = fmt.Sprintf("%s/%s-chat.mp4", rootVideoPath, fileName)
		liveChatPath = fmt.Sprintf("%s/%s-live-chat.json", rootVideoPath, fileName)
		liveChatConvertPath = fmt.Sprintf("%s/%s-chat-convert.json", rootVideoPath, fileName)
	}

	videoExtension := "mp4"

	// Live temp capture is HLS (fmp4); final is HLS or MP4 via save_as_hls.
	// Create VOD in DB
	vodDTO := vod.Vod{
		ID:                  vUUID,
		ExtID:               video.ID,
		ExtStreamID:         video.ID,
		Platform:            videoPlatform,
		Type:                utils.VodType(video.Type),
		Title:               video.Title,
		Duration:            1,
		Views:               1,
		Resolution:          input.Quality.String(),
		Status:              utils.ArchiveQueued,
		ThumbnailPath:       fmt.Sprintf("%s/%s-thumbnail.jpg", rootVideoPath, fileName),
		WebThumbnailPath:    fmt.Sprintf("%s/%s-web_thumbnail.jpg", rootVideoPath, fileName),
		VideoPath:           fmt.Sprintf("%s/%s-video.%s", rootVideoPath, fileName, videoExtension),
		ChatPath:            chatPath,
		LiveChatPath:        liveChatPath,
		ChatVideoPath:       chatVideoPath,
		LiveChatConvertPath: liveChatConvertPath,
		InfoPath:            fmt.Sprintf("%s/%s-info.json", rootVideoPath, fileName),
		StreamedAt:          video.StartedAt,
		FolderName:          folderName,
		FileName:            fileName,
		// create temporary paths
		TmpVideoDownloadPath:    filepath.Join(envConfig.TempDir, fmt.Sprintf("%s_%s-video_hls0", video.ID, vUUID), video.ID+"-video.m3u8"),
		TmpVideoConvertPath:     fmt.Sprintf("%s/%s_%s-video-convert.%s", envConfig.TempDir, video.ID, vUUID, videoExtension),
		TmpChatDownloadPath:     fmt.Sprintf("%s/%s_%s-chat.json", envConfig.TempDir, video.ID, vUUID),
		TmpLiveChatDownloadPath: fmt.Sprintf("%s/%s_%s-live-chat.json", envConfig.TempDir, video.ID, vUUID),
		TmpLiveChatConvertPath:  fmt.Sprintf("%s/%s_%s-chat-convert.json", envConfig.TempDir, video.ID, vUUID),
		TmpChatRenderPath:       fmt.Sprintf("%s/%s_%s-chat.mp4", envConfig.TempDir, video.ID, vUUID),
		TmpVideoHLSPath:         filepath.Join(envConfig.TempDir, fmt.Sprintf("%s_%s-video_hls0", video.ID, vUUID)),
	}

	if config.Get().Archive.SaveAsHls {
		vodDTO.VideoHLSPath = fmt.Sprintf("%s/%s-video_hls", rootVideoPath, fileName)
		vodDTO.VideoPath = fmt.Sprintf("%s/%s-video_hls/%s-video.m3u8", rootVideoPath, fileName, video.ID)
	}

	return s.createArchiveRecordsAndEnqueue(ctx, vodDTO, channel.ID, queue.Queue{
		LiveArchive: true,
		ArchiveChat: input.ArchiveChat,
		RenderChat:  input.RenderChat,
	})
}
