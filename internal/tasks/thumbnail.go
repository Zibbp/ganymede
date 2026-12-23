package tasks

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/exec"
	"github.com/zibbp/ganymede/internal/storagetemplate"
	"github.com/zibbp/ganymede/internal/utils"
)

type GenerateStaticThumbnailArgs struct {
	VideoId string `json:"video_id"`
}

func (GenerateStaticThumbnailArgs) Kind() string { return TaskGenerateStaticThumbnails }

func (args GenerateStaticThumbnailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 1,
	}
}

func (w *GenerateStaticThubmnailWorker) Timeout(job *river.Job[GenerateStaticThumbnailArgs]) time.Duration {
	return 1 * time.Minute
}

type GenerateStaticThubmnailWorker struct {
	river.WorkerDefaults[GenerateStaticThumbnailArgs]
}

func (w GenerateStaticThubmnailWorker) Work(ctx context.Context, job *river.Job[GenerateStaticThumbnailArgs]) error {
	// get store from context
	store, err := StoreFromContext(ctx)
	if err != nil {
		return err
	}

	videoUUID, err := uuid.Parse(job.Args.VideoId)
	if err != nil {
		return err
	}

	video, err := store.Client.Vod.Get(ctx, videoUUID)
	if err != nil {
		return err
	}

	env := config.GetEnvConfig()
	if err := utils.ValidatePathWithinRoots(video.VideoPath, env.VideosDir); err != nil {
		return fmt.Errorf("invalid video path: %w", err)
	}
	if err := utils.ValidatePathWithinRoots(video.ThumbnailPath, env.VideosDir); err != nil {
		return fmt.Errorf("invalid thumbnail path: %w", err)
	}
	if err := utils.ValidatePathWithinRoots(video.WebThumbnailPath, env.VideosDir); err != nil {
		return fmt.Errorf("invalid web thumbnail path: %w", err)
	}

	// get random time
	time := rand.Intn(video.Duration)

	// generate full-res thumbnail
	err = exec.GenerateStaticThumbnail(ctx, video.VideoPath, time, video.ThumbnailPath, "")
	if err != nil {
		return err
	}

	// generate webp thumbnail
	err = exec.GenerateStaticThumbnail(ctx, video.VideoPath, time, video.WebThumbnailPath, "640x360")
	if err != nil {
		return err
	}

	return nil
}

type GenerateSpriteThumbnailArgs struct {
	VideoId string `json:"video_id"`
}

func (GenerateSpriteThumbnailArgs) Kind() string { return TaskGenerateSpriteThumbnails }

func (args GenerateSpriteThumbnailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 1,
		Queue:       QueueGenerateThumbnailSprites,
	}
}

func (w *GenerateSpriteThumbnailWorker) Timeout(job *river.Job[GenerateSpriteThumbnailArgs]) time.Duration {
	return 1 * time.Hour
}

type GenerateSpriteThumbnailWorker struct {
	river.WorkerDefaults[GenerateSpriteThumbnailArgs]
}

func (w GenerateSpriteThumbnailWorker) Work(ctx context.Context, job *river.Job[GenerateSpriteThumbnailArgs]) error {
	logger := log.With().Str("task", job.Kind).Str("job_id", fmt.Sprintf("%d", job.ID)).Logger()
	// Get store from context
	store, err := StoreFromContext(ctx)
	if err != nil {
		return err
	}

	videoUUID, err := uuid.Parse(job.Args.VideoId)
	if err != nil {
		return err
	}

	video, err := store.Client.Vod.Get(ctx, videoUUID)
	if err != nil {
		return err
	}
	videoChannel := video.QueryChannel()
	channel, err := videoChannel.Only(ctx)
	if err != nil {
		return err
	}

	logger.Info().Str("video_id", video.ID.String()).Msg("generating sprite thumbnails for video")

	env := config.GetEnvConfig()

	if err := utils.ValidatePathWithinRoots(video.VideoPath, env.VideosDir); err != nil {
		return fmt.Errorf("invalid video path: %w", err)
	}
	if video.ThumbnailPath != "" {
		if err := utils.ValidatePathWithinRoots(video.ThumbnailPath, env.VideosDir); err != nil {
			return fmt.Errorf("invalid thumbnail path: %w", err)
		}
	}

	// Create temp directory
	tmpThumbnailsDirectory, err := os.MkdirTemp(env.TempDir, video.ID.String())
	if err != nil {
		return err
	}

	// Derive rootVideoPath from the stored ThumbnailPath (which is always at
	// {rootVideoPath}/{fileName}-thumbnail.jpg) rather than re-resolving the
	// channel folder template. This avoids writing sprites to the wrong location
	// if channel_folder_template changed after the video was originally archived.
	var rootVideoPath string
	if video.ThumbnailPath != "" {
		rootVideoPath = filepath.Dir(video.ThumbnailPath)
	} else {
		// Fallback: resolve from current template (only for videos with no thumbnail path)
		channelFolderName, chErr := storagetemplate.GetChannelFolderName(storagetemplate.ChannelTemplateInput{
			ChannelName:        channel.Name,
			ChannelID:          channel.ExtID,
			ChannelDisplayName: channel.DisplayName,
		})
		if chErr != nil {
			log.Warn().Err(chErr).Msg("error resolving channel folder template, falling back to channel login name")
			channelFolderName = channel.Name
		}
		rootVideoPath = fmt.Sprintf("%s/%s/%s", env.VideosDir, channelFolderName, video.FolderName)
	}
	if err := utils.ValidatePathWithinRoots(rootVideoPath, env.VideosDir); err != nil {
		return fmt.Errorf("invalid video directory: %w", err)
	}
	spritesDirectory := fmt.Sprintf("%s/sprites", rootVideoPath)

	err = os.MkdirAll(spritesDirectory, os.ModePerm)
	if err != nil {
		return err
	}

	thumbnailWidth := 220
	thumbnailHeight := 124
	spriteTilesX := 5
	spriteTilesY := 10
	thumbnailInterval := 60 // default to thumbnails every 60 seconds

	switch {
	case video.Duration < 60:
		thumbnailInterval = 1 // thumbnails every 1 second for <60 seconds
	case video.Duration < 300:
		thumbnailInterval = 2 // thumbnails every 2 seconds for <5 minutes
	case video.Duration < 900:
		thumbnailInterval = 10 // thumbnails every 10 seconds for <15 minutes
	case video.Duration < 1800:
		thumbnailInterval = 30 // thumbnails every 30 seconds for <30 minutes
	}

	logger.Debug().Str("video_id", video.ID.String()).Str("thumbnails", tmpThumbnailsDirectory).Str("sprites", spritesDirectory).Msg("sprite thumbnail paths")

	// Create thumbnails
	generateThumbnailsConfig := exec.GenerateThumbnailsInput{
		Video:        video.VideoPath,
		Duration:     video.Duration,
		ThumbnailDir: tmpThumbnailsDirectory,
		Interval:     thumbnailInterval,
		Width:        thumbnailWidth,
		Height:       thumbnailHeight,
	}
	err = exec.GenerateThumbnails(ctx, generateThumbnailsConfig)
	if err != nil {
		return fmt.Errorf("error generating thumbnails: %v", err)
	}

	// Create sprites with thumbnails
	createSpritesConfig := exec.CreateSpritesInput{
		SpriteDir:    spritesDirectory,
		ThumbnailDir: tmpThumbnailsDirectory,
		Width:        thumbnailWidth,
		Height:       thumbnailHeight,
		TilesX:       spriteTilesX,
		TilesY:       spriteTilesY,
	}
	spritePaths, err := exec.CreateSprites(createSpritesConfig)
	if err != nil {
		return fmt.Errorf("error generating sprites: %v", err)
	}

	// Enable sprite thumbnails for video
	_, err = video.Update().SetSpriteThumbnailsEnabled(true).SetSpriteThumbnailsImages(spritePaths).SetSpriteThumbnailsInterval(thumbnailInterval).SetSpriteThumbnailsRows(spriteTilesY).SetSpriteThumbnailsColumns(spriteTilesX).SetSpriteThumbnailsWidth(thumbnailWidth).SetSpriteThumbnailsHeight(thumbnailHeight).Save(ctx)
	if err != nil {
		return fmt.Errorf("error updating video: %v", err)
	}

	// Delete temporary thumbnail directory
	err = os.RemoveAll(tmpThumbnailsDirectory)
	if err != nil {
		return err
	}

	logger.Info().Str("video_id", video.ID.String()).Msg("generated video thumbnail sprites")

	return nil
}
