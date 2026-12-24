package tasks

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	entChannel "github.com/zibbp/ganymede/ent/channel"
	"github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/chapter"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/exec"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/storagetemplate"
	"github.com/zibbp/ganymede/internal/utils"
)

// ////////////////////
// Create Directory //
// ///////////////////
type CreateDirectoryArgs struct {
	Continue bool              `json:"continue"`
	Input    ArchiveVideoInput `json:"input"`
}

func (CreateDirectoryArgs) Kind() string { return string(utils.TaskCreateFolder) }

func (w CreateDirectoryArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 5,
		Queue:       "default",
		Tags:        []string{"archive"},
		UniqueOpts:  archiveUniqueOpts(),
	}
}

func (w *CreateDirectoryWorker) Timeout(job *river.Job[CreateDirectoryArgs]) time.Duration {
	return 1 * time.Minute
}

type CreateDirectoryWorker struct {
	river.WorkerDefaults[CreateDirectoryArgs]
}

func (w CreateDirectoryWorker) Work(ctx context.Context, job *river.Job[CreateDirectoryArgs]) error {
	// get store from context
	store, err := StoreFromContext(ctx)
	if err != nil {
		return err
	}

	// set queue status to running
	err = setQueueStatus(ctx, store.Client, QueueStatusInput{
		Status:  utils.Running,
		QueueId: job.Args.Input.QueueId,
		Task:    utils.TaskCreateFolder,
	})
	if err != nil {
		return err
	}

	dbItems, err := getDatabaseItems(ctx, store.Client, job.Args.Input.QueueId)
	if err != nil {
		return err
	}

	// create directory
	// uses the videos directory from the the environment config
	c := config.GetEnvConfig()
	channelFolderName, err := storagetemplate.GetChannelFolderName(storagetemplate.ChannelTemplateInput{
		ChannelName:        dbItems.Channel.Name,
		ChannelID:          dbItems.Channel.ExtID,
		ChannelDisplayName: dbItems.Channel.DisplayName,
	})
	if err != nil {
		log.Warn().Err(err).Msg("error resolving channel folder template, falling back to channel login name")
		channelFolderName = utils.SanitizeFileName(dbItems.Channel.Name)
	}
	path := fmt.Sprintf("%s/%s/%s", c.VideosDir, channelFolderName, dbItems.Video.FolderName)
	err = utils.CreateDirectory(path)
	if err != nil {
		return err
	}

	next := []transactionalJob{}
	if job.Args.Continue {
		next = append(next, transactionalJob{Args: &SaveVideoInfoArgs{Continue: true, Input: nextArchiveInput(job.Args.Input)}})
	}
	err = setQueueStatusAndEnqueue(ctx, store, QueueStatusInput{
		Status:  utils.Success,
		QueueId: job.Args.Input.QueueId,
		Task:    utils.TaskCreateFolder,
	}, next...)
	if err != nil {
		return err
	}

	// check if tasks are done
	if err := checkIfTasksAreDone(ctx, store.Client, job.Args.Input); err != nil {
		return err
	}

	return nil
}

// //////////////////
// Save Video Info //
// //////////////////
type SaveVideoInfoArgs struct {
	Continue bool              `json:"continue"`
	Input    ArchiveVideoInput `json:"input"`
}

func (SaveVideoInfoArgs) Kind() string { return string(utils.TaskSaveInfo) }

func (args SaveVideoInfoArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 5,
		Queue:       "default",
		Tags:        []string{"archive"},
		UniqueOpts:  archiveUniqueOpts(),
	}
}

func (w *SaveVideoInfoWorker) Timeout(job *river.Job[SaveVideoInfoArgs]) time.Duration {
	return 1 * time.Minute
}

type SaveVideoInfoWorker struct {
	river.WorkerDefaults[SaveVideoInfoArgs]
}

func (w SaveVideoInfoWorker) Work(ctx context.Context, job *river.Job[SaveVideoInfoArgs]) error {
	// get store from context
	store, err := StoreFromContext(ctx)
	if err != nil {
		return err
	}

	// set queue status to running
	err = setQueueStatus(ctx, store.Client, QueueStatusInput{
		Status:  utils.Running,
		QueueId: job.Args.Input.QueueId,
		Task:    utils.TaskSaveInfo,
	})
	if err != nil {
		return err
	}

	dbItems, err := getDatabaseItems(ctx, store.Client, job.Args.Input.QueueId)
	if err != nil {
		return err
	}

	platformService, err := PlatformForChannel(ctx, &dbItems.Channel)
	if err != nil {
		return err
	}

	var info interface{}

	if dbItems.Queue.LiveArchive {
		info, err = platformService.GetLiveStream(ctx, channelLogin(&dbItems.Channel))
		if err != nil {
			return err
		}
	} else if dbItems.Video.Type == utils.Clip {
		info, err = platformService.GetClip(ctx, dbItems.Video.ExtID)
		if err != nil {
			return err
		}
	} else {
		videoInfo, err := platformService.GetVideo(ctx, dbItems.Video.ExtID, true, true)
		if err != nil {
			return err
		}

		// add chapters to database
		chapterService := chapter.NewService(store)
		for _, chapter := range videoInfo.Chapters {
			_, err = chapterService.CreateChapter(chapter, dbItems.Video.ID)
			if err != nil {
				return err
			}
		}

		// add muted segments to database
		for _, segment := range videoInfo.MutedSegments {
			// parse twitch duration
			segmentEnd := segment.Offset + segment.Duration
			if segmentEnd > int(videoInfo.Duration.Seconds()) {
				segmentEnd = int(videoInfo.Duration.Seconds())
			}
			// insert into database
			_, err := store.Client.MutedSegment.Create().SetStart(segment.Offset).SetEnd(segmentEnd).SetVod(&dbItems.Video).Save(ctx)
			if err != nil {
				return err
			}
		}

		info = videoInfo
	}

	// write info to file
	infoChannelFolderName, err := storagetemplate.GetChannelFolderName(storagetemplate.ChannelTemplateInput{
		ChannelName:        dbItems.Channel.Name,
		ChannelID:          dbItems.Channel.ExtID,
		ChannelDisplayName: dbItems.Channel.DisplayName,
	})
	if err != nil {
		log.Warn().Err(err).Msg("error resolving channel folder template for info file, falling back to channel login name")
		infoChannelFolderName = utils.SanitizeFileName(dbItems.Channel.Name)
	}
	err = utils.WriteJsonFile(info, fmt.Sprintf("%s/%s/%s/%s-info.json", config.GetEnvConfig().VideosDir, infoChannelFolderName, dbItems.Video.FolderName, dbItems.Video.FileName))
	if err != nil {
		return err
	}

	next := []transactionalJob{}
	if job.Args.Continue {
		next = append(next, transactionalJob{Args: &DownloadThumbnailArgs{Continue: true, Input: nextArchiveInput(job.Args.Input)}})
	}
	err = setQueueStatusAndEnqueue(ctx, store, QueueStatusInput{
		Status:  utils.Success,
		QueueId: job.Args.Input.QueueId,
		Task:    utils.TaskSaveInfo,
	}, next...)
	if err != nil {
		return err
	}

	// check if tasks are done
	if err := checkIfTasksAreDone(ctx, store.Client, job.Args.Input); err != nil {
		return err
	}

	return nil
}

// //////////////////////
// Download Thumbnails //
// //////////////////////
type DownloadThumbnailArgs struct {
	Continue bool              `json:"continue"`
	Input    ArchiveVideoInput `json:"input"`
}

func (DownloadThumbnailArgs) Kind() string { return string(utils.TaskDownloadThumbnail) }

func (args DownloadThumbnailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 5,
		Queue:       "default",
		Tags:        []string{"archive"},
		UniqueOpts:  archiveUniqueOpts(),
	}
}

func (w *DownloadTumbnailsWorker) Timeout(job *river.Job[DownloadThumbnailArgs]) time.Duration {
	return 1 * time.Minute
}

// kickThumbnailTimeout bounds each optional Kick thumbnail download within the
// one-minute job timeout.
const kickThumbnailTimeout = 15 * time.Second

func liveThumbnailURL(ctx context.Context, provider platform.Platform, ch *ent.Channel) (string, error) {
	if ch.Platform == utils.PlatformKick {
		lookupCtx, cancel := context.WithTimeout(ctx, kickThumbnailTimeout)
		defer cancel()
		info, err := provider.GetLiveStream(lookupCtx, channelLogin(ch))
		if err != nil {
			log.Warn().Err(err).Str("channel", ch.Name).Msg("skipping optional Kick thumbnail")
			return "", ctx.Err()
		}
		return info.ThumbnailURL, nil
	}
	info, err := provider.GetLiveStream(ctx, channelLogin(ch))
	if err != nil {
		return "", err
	}
	return info.ThumbnailURL, nil
}

type DownloadTumbnailsWorker struct {
	river.WorkerDefaults[DownloadThumbnailArgs]
}

func (w DownloadTumbnailsWorker) Work(ctx context.Context, job *river.Job[DownloadThumbnailArgs]) error {
	// get store from context
	store, err := StoreFromContext(ctx)
	if err != nil {
		return err
	}

	// set queue status to running
	err = setQueueStatus(ctx, store.Client, QueueStatusInput{
		Status:  utils.Running,
		QueueId: job.Args.Input.QueueId,
		Task:    utils.TaskDownloadThumbnail,
	})
	if err != nil {
		return err
	}

	dbItems, err := getDatabaseItems(ctx, store.Client, job.Args.Input.QueueId)
	if err != nil {
		return err
	}

	platformService, err := PlatformForChannel(ctx, &dbItems.Channel)
	if err != nil {
		return err
	}

	var thumbnailUrl string
	var fullResThumbnailUrl string
	var webResThumbnailUrl string

	// create the correct URL for each thumbnail type
	if dbItems.Queue.LiveArchive {
		thumbnailUrl, err = liveThumbnailURL(ctx, platformService, &dbItems.Channel)
		if err != nil {
			return err
		}
		fullResThumbnailUrl = replaceThumbnailPlaceholders(thumbnailUrl, "1920", "1080", dbItems.Queue.LiveArchive)
		webResThumbnailUrl = replaceThumbnailPlaceholders(thumbnailUrl, "640", "360", dbItems.Queue.LiveArchive)

	} else if dbItems.Video.Type == utils.Clip {
		info, err := platformService.GetClip(ctx, dbItems.Video.ExtID)
		if err != nil {
			return err
		}
		thumbnailUrl = info.ThumbnailURL
		fullResThumbnailUrl = thumbnailUrl
		webResThumbnailUrl = thumbnailUrl
	} else {
		info, err := platformService.GetVideo(ctx, dbItems.Video.ExtID, false, false)
		if err != nil {
			return err
		}
		thumbnailUrl = info.ThumbnailURL
		fullResThumbnailUrl = replaceThumbnailPlaceholders(thumbnailUrl, "1920", "1080", dbItems.Queue.LiveArchive)
		webResThumbnailUrl = replaceThumbnailPlaceholders(thumbnailUrl, "640", "360", dbItems.Queue.LiveArchive)
	}

	if dbItems.Channel.Platform == utils.PlatformKick {
		// Kick thumbnails come from an unofficial CDN; never let them block
		// the capture that follows in the chain.
		for _, t := range []struct{ url, path string }{
			{fullResThumbnailUrl, dbItems.Video.ThumbnailPath},
			{webResThumbnailUrl, dbItems.Video.WebThumbnailPath},
		} {
			if t.url == "" {
				log.Warn().Str("queue_id", job.Args.Input.QueueId.String()).Msg("kick stream has no thumbnail; skipping")
				continue
			}
			// A short child deadline leaves the job time to enqueue the capture.
			thumbCtx, cancel := context.WithTimeout(ctx, kickThumbnailTimeout)
			if err := utils.DownloadAndSaveFile(thumbCtx, t.url, t.path); err != nil {
				log.Warn().Err(err).Str("queue_id", job.Args.Input.QueueId.String()).Msg("failed to download kick thumbnail; continuing")
			} else if err := exec.EnsureImageMatchesExtension(thumbCtx, t.path); err != nil {
				log.Warn().Err(err).Str("queue_id", job.Args.Input.QueueId.String()).Msg("failed to convert kick thumbnail")
			}
			cancel()
		}
	} else {
		err = utils.DownloadAndSaveFile(ctx, fullResThumbnailUrl, dbItems.Video.ThumbnailPath)
		if err != nil {
			return err
		}
		err = utils.DownloadAndSaveFile(ctx, webResThumbnailUrl, dbItems.Video.WebThumbnailPath)
		if err != nil {
			return err
		}
	}

	next := []transactionalJob{}
	if job.Args.Continue {
		if dbItems.Queue.LiveArchive {
			next = append(next, transactionalJob{Args: &DownloadLiveVideoArgs{Continue: true, Input: nextArchiveInput(job.Args.Input)}})

			// Check if channel has a live edge
			// If so queue a job to update the live stream metadata if enabled
			hasLive, err := store.Client.Channel.Query().Where(entChannel.ID(dbItems.Channel.ID)).QueryLive().Exist(ctx)
			if err != nil {
				return err
			}

			if hasLive {
				// Queue live stream metadata update job for in the future if the channel has it enabled
				watchedChannel, err := dbItems.Channel.QueryLive().First(ctx)
				if err != nil {
					return err
				}
				if watchedChannel.UpdateMetadataMinutes > 0 {
					next = append(next, transactionalJob{
						Args: &UpdateLiveStreamMetadataArgs{Continue: false, Input: nextArchiveInput(job.Args.Input)},
						Opts: &river.InsertOpts{ScheduledAt: time.Now().Add(time.Duration(watchedChannel.UpdateMetadataMinutes) * time.Minute)},
					})
				}
			}

		} else {
			next = append(next, transactionalJob{Args: &DownloadVideoArgs{Continue: true, Input: nextArchiveInput(job.Args.Input)}})

			// download chat if needed
			if dbItems.Queue.ArchiveChat {
				next = append(next, transactionalJob{Args: &DownloadChatArgs{Continue: true, Input: nextArchiveInput(job.Args.Input)}})
			}
		}
	}
	err = setQueueStatusAndEnqueue(ctx, store, QueueStatusInput{
		Status:  utils.Success,
		QueueId: job.Args.Input.QueueId,
		Task:    utils.TaskDownloadThumbnail,
	}, next...)
	if err != nil {
		return err
	}

	// check if tasks are done
	if err := checkIfTasksAreDone(ctx, store.Client, job.Args.Input); err != nil {
		return err
	}

	return nil
}

// //////////////////////////////
// Update Live Stream Metadata //
// //////////////////////////////
//
// Update live stream metadata task that is run X minutes after a live stream archive is started.
//
// This is used to update the video metadata with the correct title and non-blank thumbnail.
type UpdateLiveStreamMetadataArgs struct {
	Continue bool              `json:"continue"`
	Input    ArchiveVideoInput `json:"input"`
}

func (UpdateLiveStreamMetadataArgs) Kind() string { return string(utils.TaskUpdateLiveStreamMetadata) }

func (args UpdateLiveStreamMetadataArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 5,
		Tags:        []string{archive_tag, allow_fail_tag},
		UniqueOpts:  archiveUniqueOpts(),
	}
}

func (w *UpdateLiveStreamMetadataWorker) Timeout(job *river.Job[UpdateLiveStreamMetadataArgs]) time.Duration {
	return 1 * time.Minute
}

type UpdateLiveStreamMetadataWorker struct {
	river.WorkerDefaults[UpdateLiveStreamMetadataArgs]
}

func (w UpdateLiveStreamMetadataWorker) Work(ctx context.Context, job *river.Job[UpdateLiveStreamMetadataArgs]) error {
	// get store from context
	store, err := StoreFromContext(ctx)
	if err != nil {
		return err
	}

	dbItems, err := getDatabaseItems(ctx, store.Client, job.Args.Input.QueueId)
	if err != nil {
		return err
	}

	platformService, err := PlatformForChannel(ctx, &dbItems.Channel)
	if err != nil {
		return err
	}

	// Manually update the live stream metadata
	info, err := platformService.GetLiveStream(ctx, channelLogin(&dbItems.Channel))
	if err != nil {
		return err
	}

	enqueuer, err := EnqueuerFromContext(ctx)
	if err != nil {
		return err
	}
	return store.WithTx(ctx, func(txClient *ent.Client, tx *sql.Tx) error {
		if _, err := txClient.Vod.UpdateOneID(dbItems.Video.ID).SetTitle(info.Title).Save(ctx); err != nil {
			return err
		}
		if _, err := enqueuer.InsertTx(ctx, tx, &DownloadThumbnailArgs{Continue: false, Input: nextArchiveInput(job.Args.Input)}, nil); err != nil {
			return err
		}
		_, err := enqueuer.InsertTx(ctx, tx, &SaveVideoInfoArgs{Continue: false, Input: nextArchiveInput(job.Args.Input)}, nil)
		return err
	})
}

// UpdateStreamVideoId is scheduled to run after a livestream archive finishes. It will attempt to update the external ID of the stream video (vod).
//
// Has two use modes:
// - Supply a Queue ID to update the video ID of the video related to the queue
// - Do not supply a Queue ID (set to uuid.Nil) to update the video IDs of all videos
type UpdateStreamVideoIdArgs struct {
	Input ArchiveVideoInput `json:"input"`
}

func (UpdateStreamVideoIdArgs) Kind() string { return TaskUpdateStreamVideoId }

func (args UpdateStreamVideoIdArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 2,
		Queue:       "default",
		Tags:        []string{"archive"},
		UniqueOpts:  archiveUniqueOpts(),
	}
}

func (w *UpdateStreamVideoIdWorker) Timeout(job *river.Job[UpdateStreamVideoIdArgs]) time.Duration {
	return 10 * time.Minute
}

type UpdateStreamVideoIdWorker struct {
	river.WorkerDefaults[UpdateStreamVideoIdArgs]
}

func (w UpdateStreamVideoIdWorker) Work(ctx context.Context, job *river.Job[UpdateStreamVideoIdArgs]) error {
	logger := log.With().Str("task", job.Kind).Str("job_id", fmt.Sprintf("%d", job.ID)).Logger()
	logger.Info().Msg("starting task")

	// get store from context
	store, err := StoreFromContext(ctx)
	if err != nil {
		return err
	}

	var channels []*ent.Channel
	var videos []*ent.Vod

	// check if queue id is set and only one video needs to be updated
	if job.Args.Input.QueueId != uuid.Nil {
		dbItems, err := getDatabaseItems(ctx, store.Client, job.Args.Input.QueueId)
		if err != nil {
			// The archive (and its queue row) may have been deleted while
			// this delayed job was scheduled. There is nothing to update,
			// so succeed instead of retrying and erroring.
			if ent.IsNotFound(err) {
				logger.Info().Str("queue_id", job.Args.Input.QueueId.String()).Msg("queue not found for stream video ID update; skipping")
				return nil
			}
			return err
		}
		channels = []*ent.Channel{&dbItems.Channel}
		videos = []*ent.Vod{&dbItems.Video}
	}

	if len(channels) == 0 {
		channels, err = store.Client.Channel.Query().All(ctx)
		if err != nil {
			return err
		}
	}

	// loop over each channel and get all channel videos
	// this is necessary because the 'streamid' is not an id we can query from APIs
	for _, channel := range channels {
		logger.Info().Str("channel", channel.Name).Msg("fetching channel videos")

		// only get videos if no queue id is set
		if job.Args.Input.QueueId == uuid.Nil {
			videos, err = store.Client.Vod.Query().Where(vod.HasChannelWith(entChannel.ID(channel.ID))).All(ctx)
			if err != nil {
				return err
			}
		}

		platformService, err := PlatformForChannel(ctx, channel)
		if err != nil {
			return err
		}

		// get all channel videos from platform
		platformVideos, err := platformService.GetVideos(ctx, channel.ExtID, platform.VideoTypeArchive, false, false)
		if err != nil {
			return err
		}

		logger.Info().Str("channel", channel.Name).Msgf("found %d videos in platform", len(platformVideos))

		for _, video := range videos {
			if video.Type != utils.Live {
				continue
			}
			if video.ExtID == "" {
				continue
			}

			// attempt to find video in list of platform videos
			for _, platformVideo := range platformVideos {
				if platformVideo.StreamID == video.ExtStreamID {
					logger.Info().Str("channel", channel.Name).Str("video_id", video.ID.String()).Msg("found video in platform")
					_, err := store.Client.Vod.UpdateOneID(video.ID).SetExtID(platformVideo.ID).Save(ctx)
					if err != nil {
						return err
					}
					// TODO: kick off job to save chapters and muted segments?
					break
				}
			}

		}

	}

	logger.Info().Msg("task completed")

	return nil
}
