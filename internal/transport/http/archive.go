package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/archive"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
)

type ArchiveService interface {
	ArchiveChannel(ctx context.Context, channelName string) (*ent.Channel, error)
	ArchiveKickChannel(ctx context.Context, slug string) (*ent.Channel, error)
	ArchiveVideo(ctx context.Context, input archive.ArchiveVideoInput) (*archive.ArchiveResponse, error)
	ArchiveLivestream(ctx context.Context, input archive.ArchiveVideoInput) (*archive.ArchiveResponse, error)
	ArchiveClip(ctx context.Context, input archive.ArchiveClipInput) (*archive.ArchiveResponse, error)
}

type ArchiveChannelRequest struct {
	ChannelName string `json:"channel_name" validate:"required"`
	// Platform is "twitch" (default) or "kick".
	Platform string `json:"platform" validate:"omitempty,oneof=twitch kick"`
}
type ArchiveVideoRequest struct {
	VideoId     string           `json:"video_id"`
	ChannelId   string           `json:"channel_id"`
	Quality     utils.VodQuality `json:"quality" validate:"required,oneof=best 1440p 1080p 720p 480p 360p 160p audio"`
	ArchiveChat bool             `json:"archive_chat"`
	RenderChat  bool             `json:"render_chat"`
}

type ConvertTwitchChatRequest struct {
	LiveChatPath      string `json:"live_chat_path"`
	ChannelName       string `json:"channel_name"`
	VideoID           string `json:"video_id"`
	VideoExternalID   string `json:"video_external_id"`
	ChannelID         int    `json:"channel_id"`
	PreviousVideoID   string `json:"previous_video_id"`
	FirstMessageEpoch string `json:"first_message_epoch"`
}

// CheckIDType checks if the provided ID is a video id (numeric) or clip (alphanumeric)
func CheckIDType(id string) string {
	// Try to parse as a number
	if _, err := strconv.ParseUint(id, 10, 64); err == nil {
		return "numeric"
	}

	// Check for alphanumeric pattern
	alphanumericRegex := regexp.MustCompile(`^[a-zA-Z0-9\-_]+$`)
	if alphanumericRegex.MatchString(id) {
		return "alphanumeric"
	}

	return "unknown"
}

// ArchiveChannel godoc
//
//	@Summary		Archive a channel
//	@Description	Archive a Twitch or Kick channel (creates channel in database and download profile image)
//	@Tags			archive
//	@Accept			json
//	@Produce		json
//	@Param			channel	body		ArchiveChannelRequest	true	"Channel"
//	@Success		200		{object}	ent.Channel
//	@Failure		400		{object}	utils.ErrorResponse
//	@Failure		500		{object}	utils.ErrorResponse
//	@Router			/archive/channel [post]
//	@Security		ApiKeyAuth
func (h *Handler) ArchiveChannel(c echo.Context) error {
	body := new(ArchiveChannelRequest)
	if err := c.Bind(body); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(body); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}
	if body.Platform == string(utils.PlatformKick) {
		channel, err := h.Service.ArchiveService.ArchiveKickChannel(c.Request().Context(), body.ChannelName)
		if err != nil {
			return ErrorResponse(c, http.StatusInternalServerError, err.Error())
		}
		return SuccessResponse(c, channel, "kick channel created")
	}
	channel, err := h.Service.ArchiveService.ArchiveChannel(c.Request().Context(), body.ChannelName)
	if err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, err.Error())
	}
	return SuccessResponse(c, channel, "twitch channel created")
}

// ArchiveVideo godoc
//
//	@Summary		Archive a twitch vod
//	@Description	Archive a twitch vod
//	@Tags			archive
//	@Accept			json
//	@Produce		json
//	@Param			vod	body		ArchiveVideoRequest	true	"Vod"
//	@Success		200	{object}	archive.TwitchVodResponse
//	@Failure		400	{object}	utils.ErrorResponse
//	@Failure		409	{object}	utils.ErrorResponse
//	@Failure		500	{object}	utils.ErrorResponse
//	@Failure		507	{object}	utils.ErrorResponse
//	@Router			/archive/video [post]
//	@Security		ApiKeyAuth
func (h *Handler) ArchiveVideo(c echo.Context) error {
	body := new(ArchiveVideoRequest)
	if err := c.Bind(body); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(body); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}

	if body.VideoId == "" && body.ChannelId == "" {
		return ErrorResponse(c, http.StatusBadRequest, "either channel_id or video_id must be set")
	}

	if body.VideoId != "" && body.ChannelId != "" {
		return ErrorResponse(c, http.StatusBadRequest, "either channel_id or video_id must be set")
	}

	var archiveResponse *archive.ArchiveResponse
	var err error

	if body.ChannelId != "" {
		// validate channel id
		parsedChannelId, err := uuid.Parse(body.ChannelId)
		if err != nil {
			return ErrorResponse(c, http.StatusBadRequest, err.Error())
		}

		archiveResponse, err = h.Service.ArchiveService.ArchiveLivestream(c.Request().Context(), archive.ArchiveVideoInput{
			ChannelId:   parsedChannelId,
			Quality:     body.Quality,
			ArchiveChat: body.ArchiveChat,
			RenderChat:  body.RenderChat,
		})
		if errors.Is(err, archive.ErrActiveLiveArchive) {
			return ErrorResponse(c, http.StatusConflict, archive.ErrActiveLiveArchive.Error())
		}
		if errors.Is(err, archive.ErrTempDirLowSpace) {
			return ErrorResponse(c, http.StatusInsufficientStorage, err.Error())
		}
		if err != nil {
			return ErrorResponse(c, http.StatusInternalServerError, err.Error())
		}
	} else if body.VideoId != "" {
		idType := CheckIDType(body.VideoId)

		switch idType {
		case "numeric":
			archiveResponse, err = h.Service.ArchiveService.ArchiveVideo(c.Request().Context(), archive.ArchiveVideoInput{
				VideoId:     body.VideoId,
				Quality:     body.Quality,
				ArchiveChat: body.ArchiveChat,
				RenderChat:  body.RenderChat,
			})
			if errors.Is(err, archive.ErrTempDirLowSpace) {
				return ErrorResponse(c, http.StatusInsufficientStorage, err.Error())
			}
			if err != nil {
				return ErrorResponse(c, http.StatusInternalServerError, err.Error())
			}

		case "alphanumeric":
			archiveResponse, err = h.Service.ArchiveService.ArchiveClip(c.Request().Context(), archive.ArchiveClipInput{
				ID:          body.VideoId,
				Quality:     body.Quality,
				ArchiveChat: body.ArchiveChat,
				RenderChat:  body.RenderChat,
			})
			if errors.Is(err, archive.ErrTempDirLowSpace) {
				return ErrorResponse(c, http.StatusInsufficientStorage, err.Error())
			}
			if err != nil {
				return ErrorResponse(c, http.StatusInternalServerError, err.Error())
			}

		default:
			return ErrorResponse(c, http.StatusBadRequest, "Unknown Video ID")
		}

	}

	return SuccessResponse(c, archiveResponse, "archive started")
}

// ConvertTwitchChat godoc
//
//	@Summary		Convert twitch live chat file
//	@Description	Convert a twitch live chat file to TDL chat format (debug route)
//	@Tags			archive
//	@Accept			json
//	@Produce		json
//	@Param			body	body		ConvertTwitchChatRequest	true	"Convert chat"
//	@Success		200		{object}	string
//	@Failure		400		{object}	utils.ErrorResponse
//	@Failure		500		{object}	utils.ErrorResponse
//	@Router			/archive/convert-twitch-live-chat [post]
//	@Security		ApiKeyAuth
func (h *Handler) ConvertTwitchChat(c echo.Context) error {
	body := new(ConvertTwitchChatRequest)
	if err := c.Bind(body); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	if body.LiveChatPath == "" || body.VideoID == "" || body.ChannelName == "" ||
		body.VideoExternalID == "" || body.FirstMessageEpoch == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "live_chat_path, video_id, channel_name, video_external_id, and first_message_epoch are required")
	}
	videoID, err := uuid.Parse(body.VideoID)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid video_id")
	}

	epoch, err := strconv.Atoi(body.FirstMessageEpoch)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	epochMicroseconds := int64(epoch)
	seconds := epochMicroseconds / 1_000_000
	nanoseconds := (epochMicroseconds % 1_000_000) * 1_000

	t := time.Unix(seconds, nanoseconds)

	envConfig := config.GetEnvConfig()
	if err := utils.ValidatePathWithinRoots(body.LiveChatPath, envConfig.VideosDir, envConfig.TempDir); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, fmt.Sprintf("invalid live_chat_path: %v", err))
	}
	outPath := filepath.Join(envConfig.TempDir, videoID.String()+"-chat-convert.json")

	err = utils.ConvertTwitchLiveChatToTDLChat(body.LiveChatPath, outPath, body.ChannelName, body.VideoID, body.VideoExternalID, body.ChannelID, t, body.PreviousVideoID, 0)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}

	return c.NoContent(http.StatusOK)
}
