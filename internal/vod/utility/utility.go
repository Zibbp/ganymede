package vods_utility

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	entChapter "github.com/zibbp/ganymede/ent/chapter"
	entMutedSegment "github.com/zibbp/ganymede/ent/mutedsegment"
	"github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/utils"
)

// ErrVodLocked is returned when a locked VOD is deleted through the API.
var ErrVodLocked = errors.New("vod is locked")

// DeleteVod deletes a VOD and its associated files from the database and filesystem.
// This is in a separate package to avoid circular dependencies with the vod service.
func DeleteVod(ctx context.Context, store *database.Database, vodID uuid.UUID, deleteFiles bool) error {

	log.Debug().Msgf("deleting vod %s", vodID)
	// delete vod and queue item
	v, err := store.Client.Vod.Query().Where(vod.ID(vodID)).WithQueue().WithChannel().WithChapters().WithMutedSegments().Only(ctx)
	if err != nil {
		if _, ok := err.(*ent.NotFoundError); ok {
			return fmt.Errorf("vod not found")
		}
		return fmt.Errorf("error deleting vod: %v", err)
	}
	if v.Locked {
		return ErrVodLocked
	}

	// Validate every filesystem target before mutating database state.
	var targets deleteTargets
	var deleteEnv config.EnvConfig
	if deleteFiles {
		deleteEnv = config.GetEnvConfig()
		targets, err = resolveDeleteTargets(v, deleteEnv)
		if err != nil {
			log.Warn().Err(err).Str("video_id", v.ID.String()).Msg("refusing to delete video files")
			return err
		}
	}

	if v.Edges.Queue != nil {
		err = store.Client.Queue.DeleteOneID(v.Edges.Queue.ID).Exec(ctx)
		if err != nil {
			return fmt.Errorf("error deleting queue item: %v", err)
		}
	}
	if v.Edges.Chapters != nil {
		_, err = store.Client.Chapter.Delete().Where(entChapter.HasVodWith(vod.ID(vodID))).Exec(ctx)
		if err != nil {
			return fmt.Errorf("error deleting chapters: %v", err)
		}
	}
	if v.Edges.MutedSegments != nil {
		_, err = store.Client.MutedSegment.Delete().Where(entMutedSegment.HasVodWith(vod.ID(vodID))).Exec(ctx)
		if err != nil {
			return fmt.Errorf("error deleting muted segments: %v", err)
		}
	}

	// delete files
	if deleteFiles {
		log.Info().Msgf("deleting files for vod %s", v.ID)
		log.Info().Msgf("deleting directory %s", targets.videoDirectory)

		if err := utils.DeleteDirectory(targets.videoDirectory); err != nil {
			log.Error().Err(err).Msg("error deleting directory")
			return fmt.Errorf("error deleting directory: %v", err)
		}

		// attempt to delete temp files
		for _, path := range targets.tempFiles {
			err := utils.DeleteFile(path)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					log.Debug().Msgf("temp file %s does not exist", path)
				} else {
					return err
				}
			}
		}
		if targets.tempHLSDirectory != "" {
			err := utils.DeleteDirectory(targets.tempHLSDirectory)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					log.Debug().Msgf("temp directory %s does not exist", targets.tempHLSDirectory)
				} else {
					return err
				}
			}
		}

	}

	err = store.Client.Vod.DeleteOneID(vodID).Exec(ctx)
	if err != nil {
		log.Debug().Err(err).Msg("error deleting vod")
		return fmt.Errorf("error deleting vod: %v", err)
	}
	return nil
}
