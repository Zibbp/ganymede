package worker

import (
	"context"
	"fmt"
	"os"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/rs/zerolog/pkgerrors"
	"github.com/zibbp/ganymede/internal/archive"
	"github.com/zibbp/ganymede/internal/blocked"
	"github.com/zibbp/ganymede/internal/channel"
	"github.com/zibbp/ganymede/internal/chapter"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/live"
	"github.com/zibbp/ganymede/internal/notification"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/queue"
	"github.com/zibbp/ganymede/internal/storage"
	tasks_client "github.com/zibbp/ganymede/internal/tasks/client"
	tasks_worker "github.com/zibbp/ganymede/internal/tasks/worker"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/internal/vod"
)

// SetupWorker sets up the worker
func SetupWorker(ctx context.Context) (*tasks_worker.RiverWorkerClient, error) {
	envConfig := config.GetEnvConfig()
	envAppConfig := config.GetEnvApplicationConfig()
	_, err := config.Init()
	if err != nil {
		return nil, err
	}

	zerolog.ErrorStackMarshaler = pkgerrors.MarshalStack
	if envConfig.DEBUG {
		log.Info().Msg("debug mode enabled")
		zerolog.SetGlobalLevel(zerolog.DebugLevel)
	} else {
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
	}

	// Disable logging for tests
	if os.Getenv("TESTS_LOGGING") == "false" {
		zerolog.SetGlobalLevel(zerolog.Disabled)
	}

	dbString := fmt.Sprintf("user=%s password=%s host=%s port=%s dbname=%s sslmode=%s sslrootcert=%s", envAppConfig.DB_USER, envAppConfig.DB_PASS, envAppConfig.DB_HOST, envAppConfig.DB_PORT, envAppConfig.DB_NAME, envAppConfig.DB_SSL, envAppConfig.DB_SSL_ROOT_CERT)

	db := database.NewDatabase(ctx, database.DatabaseConnectionInput{
		DBString: dbString,
		IsWorker: true,
		MaxConns: envAppConfig.DB_MAX_CONNS,
	})

	riverClient, err := tasks_client.NewRiverClient(tasks_client.RiverClientInput{
		Database: db,
	})
	if err != nil {
		return nil, err
	}

	var platformTwitch platform.Platform
	// setup twitch platform
	if envConfig.TwitchClientId != "" && envConfig.TwitchClientSecret != "" {
		platformTwitch = &platform.TwitchConnection{
			ClientId:     envConfig.TwitchClientId,
			ClientSecret: envConfig.TwitchClientSecret,
		}
		if _, err := platformTwitch.Authenticate(ctx); err != nil {
			log.Warn().Err(err).Msg("failed to authenticate with Twitch; continuing startup without Twitch connectivity")
		}
	}

	// Kick needs no credentials; it uses the public web API.
	platforms := platform.NewRegistry(map[utils.VideoPlatform]platform.Platform{
		utils.PlatformTwitch: platformTwitch,
		utils.PlatformKick:   platform.NewKickConnection(),
	})

	chapterService := chapter.NewService(db)
	channelService := channel.NewService(db, platformTwitch)
	channelService.Platforms = platforms
	vodService := vod.NewService(db, riverClient, platformTwitch)
	vodService.Platforms = platforms
	queueService := queue.NewService(db, vodService, channelService, riverClient)
	blockedVodsService := blocked.NewService(db)
	notificationService := notification.NewService(db)
	storageChecker := storage.NewService()
	archiveService := archive.NewService(db, channelService, vodService, queueService, blockedVodsService, riverClient, platformTwitch, storageChecker)
	archiveService.Platforms = platforms
	liveService := live.NewService(db, archiveService, platformTwitch, chapterService, queueService, notificationService)
	liveService.Platforms = platforms

	// initialize river
	riverWorkerClient, err := tasks_worker.NewRiverWorker(tasks_worker.RiverWorkerInput{
		Context:                 ctx,
		DB_URL:                  dbString,
		DBMaxConns:              envAppConfig.DB_MAX_CONNS,
		DB:                      db,
		LiveService:             liveService,
		PlatformTwitch:          platformTwitch,
		Platforms:               platforms,
		NotificationService:     notificationService,
		Enqueuer:                riverClient,
		StorageChecker:          storageChecker,
		VideoDownloadWorkers:    envConfig.MaxVideoDownloadExecutions,
		VideoPostProcessWorkers: envConfig.MaxVideoConvertExecutions,
		ChatDownloadWorkers:     envConfig.MaxChatDownloadExecutions,
		ChatRenderWorkers:       envConfig.MaxChatRenderExecutions,
		SpriteThumbnailWorkers:  envConfig.MaxVideoSpriteThumbnailExecutions,
	})
	if err != nil {
		return nil, err
	}

	if err := liveService.ResetLiveStatus(ctx); err != nil {
		return nil, err
	}

	return riverWorkerClient, nil
}
