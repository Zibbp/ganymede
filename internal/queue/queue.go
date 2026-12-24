package queue

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/ent/queue"
	entVod "github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/archivestatus"
	"github.com/zibbp/ganymede/internal/channel"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	tasks_client "github.com/zibbp/ganymede/internal/tasks/client"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/internal/vod"
)

type Service struct {
	Store          *database.Database
	VodService     *vod.Service
	ChannelService *channel.Service
	RiverClient    *tasks_client.RiverClient
}

func NewService(store *database.Database, vodService *vod.Service, channelService *channel.Service, riverClient *tasks_client.RiverClient) *Service {
	return &Service{Store: store, VodService: vodService, ChannelService: channelService, RiverClient: riverClient}
}

type Queue struct {
	ID                       uuid.UUID        `json:"id"`
	LiveArchive              bool             `json:"live_archive"`
	OnHold                   bool             `json:"on_hold"`
	TaskVodCreateFolder      utils.TaskStatus `json:"task_vod_create_folder"`
	TaskVodDownloadThumbnail utils.TaskStatus `json:"task_vod_download_thumbnail"`
	TaskVodSaveInfo          utils.TaskStatus `json:"task_vod_save_info"`
	TaskVideoDownload        utils.TaskStatus `json:"task_video_download"`
	TaskVideoConvert         utils.TaskStatus `json:"task_video_convert"`
	TaskVideoMove            utils.TaskStatus `json:"task_video_move"`
	TaskChatDownload         utils.TaskStatus `json:"task_chat_download"`
	TaskChatConvert          utils.TaskStatus `json:"task_chat_convert"`
	TaskChatRender           utils.TaskStatus `json:"task_chat_render"`
	TaskChatMove             utils.TaskStatus `json:"task_chat_move"`
	ArchiveChat              bool             `json:"archive_chat"`
	RenderChat               bool             `json:"render_chat"`
	UpdatedAt                time.Time        `json:"updated_at"`
	CreatedAt                time.Time        `json:"created_at"`
}

func (s *Service) CreateQueueItem(queueDto Queue, vID uuid.UUID) (*ent.Queue, error) {
	return s.CreateQueueItemWithClient(context.Background(), s.Store.Client, queueDto, vID)
}

func (s *Service) CreateQueueItemWithClient(ctx context.Context, client *ent.Client, queueDto Queue, vID uuid.UUID) (*ent.Queue, error) {
	if queueDto.LiveArchive {
		q, err := client.Queue.Create().SetVodID(vID).SetLiveArchive(true).SetArchiveChat(queueDto.ArchiveChat).SetRenderChat(queueDto.RenderChat).Save(ctx)
		if err != nil {
			if _, ok := err.(*ent.ConstraintError); ok {
				return nil, fmt.Errorf("queue item exists for vod or vod does not exist")
			}
			log.Debug().Err(err).Msg("error creating queue")
			return nil, fmt.Errorf("error creating queue: %v", err)
		}
		return q, nil
	} else {
		q, err := client.Queue.Create().SetVodID(vID).SetArchiveChat(queueDto.ArchiveChat).SetRenderChat(queueDto.RenderChat).Save(ctx)
		if err != nil {
			if _, ok := err.(*ent.ConstraintError); ok {
				return nil, fmt.Errorf("queue item exists for vod or vod does not exist")
			}
			log.Debug().Err(err).Msg("error creating queue")
			return nil, fmt.Errorf("error creating queue: %v", err)
		}
		return q, nil
	}

}

func (s *Service) UpdateQueueItem(ctx context.Context, queueDto Queue, qID uuid.UUID) (*ent.Queue, error) {
	var q *ent.Queue
	err := s.Store.WithTx(ctx, func(client *ent.Client, _ *sql.Tx) error {
		var err error
		q, err = client.Queue.UpdateOneID(qID).SetLiveArchive(queueDto.LiveArchive).SetOnHold(queueDto.OnHold).SetTaskVodCreateFolder(queueDto.TaskVodCreateFolder).SetTaskVodDownloadThumbnail(queueDto.TaskVodDownloadThumbnail).SetTaskVodSaveInfo(queueDto.TaskVodSaveInfo).SetTaskVideoDownload(queueDto.TaskVideoDownload).SetTaskVideoConvert(queueDto.TaskVideoConvert).SetTaskVideoMove(queueDto.TaskVideoMove).SetTaskChatDownload(queueDto.TaskChatDownload).SetTaskChatConvert(queueDto.TaskChatConvert).SetTaskChatRender(queueDto.TaskChatRender).SetTaskChatMove(queueDto.TaskChatMove).Save(ctx)
		if err != nil {
			return err
		}
		v, err := q.QueryVod().Only(ctx)
		if err != nil {
			return err
		}
		return client.Vod.UpdateOneID(v.ID).SetStatus(archivestatus.FromQueue(q)).Exec(ctx)
	})
	if err != nil {
		return nil, fmt.Errorf("error updating queue: %v", err)
	}
	return q, nil
}

func (s *Service) GetQueueItems(c echo.Context) ([]*ent.Queue, error) {
	q, err := s.Store.Client.Queue.Query().WithVod(func(q *ent.VodQuery) {
		q.WithChannel()
	}).Order(ent.Desc(queue.FieldCreatedAt)).All(c.Request().Context())
	if err != nil {
		return nil, fmt.Errorf("error getting queue task: %v", err)
	}
	return q, nil
}
func (s *Service) GetQueueItemsFilter(c echo.Context, statuses []utils.ArchiveStatus) ([]*ent.Queue, error) {
	q, err := s.Store.Client.Queue.Query().Where(queue.HasVodWith(entVod.StatusIn(statuses...))).WithVod(func(q *ent.VodQuery) {
		q.WithChannel()
	}).Order(ent.Asc(queue.FieldCreatedAt)).All(c.Request().Context())
	if err != nil {
		return nil, fmt.Errorf("error getting queue task: %v", err)
	}
	return q, nil
}

func (s *Service) DeleteQueueItem(c echo.Context, qID uuid.UUID) error {
	err := s.Store.Client.Queue.DeleteOneID(qID).Exec(c.Request().Context())
	if err != nil {
		return fmt.Errorf("error deleting queue: %v", err)
	}
	return nil
}

func (s *Service) GetQueueItem(qID uuid.UUID) (*ent.Queue, error) {
	q, err := s.Store.Client.Queue.Query().Where(queue.ID(qID)).WithVod().Only(context.Background())
	if err != nil {
		return nil, fmt.Errorf("error getting queue task: %v", err)
	}
	return q, nil
}

func (s *Service) ReadLogFile(c echo.Context, qID uuid.UUID, logType string) ([]byte, error) {
	env := config.GetEnvConfig()
	q, err := s.GetQueueItem(qID)
	if err != nil {
		return nil, err
	}
	if q.Edges.Vod == nil {
		return nil, fmt.Errorf("queue %s has no associated vod", qID)
	}
	// Map the validated type to a fixed file suffix so no request string is
	// ever incorporated into a filesystem path.
	var suffix string
	switch logType {
	case "video":
		suffix = "video"
	case "video-convert":
		suffix = "video-convert"
	case "chat":
		suffix = "chat"
	case "chat-render":
		suffix = "chat-render"
	case "chat-convert":
		suffix = "chat-convert"
	default:
		return nil, fmt.Errorf("invalid log type: %s", logType)
	}
	path := filepath.Join(env.LogsDir, fmt.Sprintf("%s-%s.log", q.Edges.Vod.ID, suffix))
	if err := utils.ValidatePathWithinRoots(path, env.LogsDir); err != nil {
		return nil, fmt.Errorf("invalid log path: %w", err)
	}
	return readLogTail(path)
}

func readLogTail(path string) ([]byte, error) {
	if !utils.FileExists(path) {
		return []byte("No log output yet."), nil
	}
	logLines, err := utils.ReadLastLines(path, 30)
	if err != nil {
		return nil, err
	}
	return []byte(logLines), nil
}

func (s *Service) ArchiveGetQueueItem(qID uuid.UUID) (*ent.Queue, error) {
	q, err := s.Store.Client.Queue.Query().Where(queue.ID(qID)).WithVod().Only(context.Background())
	if err != nil {
		return nil, fmt.Errorf("error archiving queue: %v", err)
	}
	return q, nil
}

// StopQueueItem stops a queue item's tasks by canceling each job's context
func (s *Service) StopQueueItem(ctx context.Context, id uuid.UUID) error {
	q, err := s.Store.Client.Queue.Get(ctx, id)
	if err != nil {
		return fmt.Errorf("get queue item to stop: %w", err)
	}
	// A delayed or repeated stop must not cancel newly enqueued finalization jobs.
	if q.LiveArchive && (q.TaskVideoDownload == utils.Running || q.TaskVideoDownload == utils.Success) {
		return s.RiverClient.StopLiveRecording(ctx, id)
	}

	err = s.RiverClient.CancelJobsForQueueId(ctx, id)
	if err != nil {
		return err
	}

	return nil
}
