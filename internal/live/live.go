package live

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/ent/channel"
	"github.com/zibbp/ganymede/ent/live"
	"github.com/zibbp/ganymede/ent/livecategory"
	"github.com/zibbp/ganymede/ent/livetitleregex"
	entVod "github.com/zibbp/ganymede/ent/vod"
	"github.com/zibbp/ganymede/internal/archive"
	"github.com/zibbp/ganymede/internal/chapter"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/notification"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/queue"
	"github.com/zibbp/ganymede/internal/utils"
)

type Service struct {
	Store               *database.Database
	ArchiveService      *archive.Service
	PlatformTwitch      platform.Platform
	Platforms           platform.Registry
	ChapterService      *chapter.Service
	QueueService        *queue.Service
	NotificationService *notification.Service
}

type Live struct {
	ID                     uuid.UUID            `json:"id"`
	WatchLive              bool                 `json:"watch_live"`
	WatchVod               bool                 `json:"watch_vod"`
	DownloadArchives       bool                 `json:"download_archives"`
	DownloadHighlights     bool                 `json:"download_highlights"`
	DownloadUploads        bool                 `json:"download_uploads"`
	IsLive                 bool                 `json:"is_live"`
	ArchiveChat            bool                 `json:"archive_chat"`
	Resolution             string               `json:"resolution"`
	VodResolution          string               `json:"vod_resolution"`
	ClipResolution         string               `json:"clip_resolution"`
	LastLive               time.Time            `json:"last_live"`
	RenderChat             bool                 `json:"render_chat"`
	DownloadSubOnly        bool                 `json:"download_sub_only"`
	Categories             []string             `json:"categories"`               // List of category names
	ApplyCategoriesToLive  bool                 `json:"apply_categories_to_live"` // Apply category restrictions to live streams
	StrictCategoriesLive   bool                 `json:"strict_categories_live"`   // Strictly enforce category restrictions for live streams. Stop archiving if category changes to one that is not selected.
	BlacklistCategories    bool                 `json:"blacklist_categories"`     // Blacklist selected categories for live streams and videos.
	VideoAge               int64                `json:"video_age"`                // Restrict fetching videos to a certain age.
	TitleRegex             []ent.LiveTitleRegex `json:"title_regex"`
	WatchClips             bool                 `json:"watch_clips"`
	ClipsLimit             int                  `json:"clips_limit"`
	ClipsIntervalDays      int                  `json:"clips_interval_days"`
	ClipsIgnoreLastChecked bool                 `json:"clips_ignore_last_checked"`
	UpdateMetadataMinutes  int                  `json:"update_metadata_minutes"` // Queue metadata update X minutes after the stream is live. Set to 0 to disable.
}

type ConvertChat struct {
	FileName      string `json:"file_name"`
	ChannelName   string `json:"channel_name"`
	VodID         string `json:"vod_id"`
	ChannelID     int    `json:"channel_id"`
	VodExternalID string `json:"vod_external_id"`
	ChatStart     string `json:"chat_start"`
}

type ArchiveLive struct {
	ChannelID   uuid.UUID `json:"channel_id"`
	Resolution  string    `json:"resolution"`
	ArchiveChat bool      `json:"archive_chat"`
	RenderChat  bool      `json:"render_chat"`
}

func NewService(store *database.Database, archiveService *archive.Service, platformTwitch platform.Platform, chapterService *chapter.Service, queueService *queue.Service, notificationService *notification.Service) *Service {
	return &Service{Store: store, ArchiveService: archiveService, PlatformTwitch: platformTwitch, ChapterService: chapterService, QueueService: queueService, NotificationService: notificationService}
}

// ResolveClipResolution returns the effective clip archive quality following
// clip_resolution -> vod_resolution -> resolution. It keeps older rows and
// API clients that omit clip_resolution working.
func ResolveClipResolution(clipResolution, vodResolution, resolution string) string {
	if clipResolution != "" {
		return clipResolution
	}
	if vodResolution != "" {
		return vodResolution
	}
	return resolution
}

// ResolveClipResolutionForLive resolves the effective clip quality for a
// persisted watched channel entity.
func ResolveClipResolutionForLive(l *ent.Live) string {
	if l == nil {
		return ""
	}
	return ResolveClipResolution(l.ClipResolution, l.VodResolution, l.Resolution)
}

// ValidateClipResolution rejects audio-only clip quality. Twitch does not
// publish audio-only clip renditions, so such jobs would always fail.
func ValidateClipResolution(resolution string) error {
	if utils.VodQuality(resolution) == utils.Audio {
		return fmt.Errorf("clip_resolution must not be audio: Twitch clips have no audio-only renditions")
	}
	return nil
}

// ResetLiveStatus sets is_live=false for all watched channels.
// This is intended to run on application startup so live detection starts from a clean state.
func (s *Service) ResetLiveStatus(ctx context.Context) error {
	updated, err := s.Store.Client.Live.Update().SetIsLive(false).Save(ctx)
	if err != nil {
		return fmt.Errorf("error resetting watched channels live status: %v", err)
	}

	log.Info().Int("channels", updated).Msg("reset watched channel live status")
	return nil
}

func (s *Service) GetLiveWatchedChannels(c echo.Context) ([]*ent.Live, error) {
	watchedChannels, err := s.Store.Client.Live.Query().WithChannel().WithCategories().WithTitleRegex().All(c.Request().Context())
	if err != nil {
		return nil, fmt.Errorf("error getting watched channels: %v", err)
	}
	return watchedChannels, nil
}

func (l *Live) applyPlatform(provider utils.VideoPlatform) {
	if provider == utils.PlatformKick {
		l.WatchVod, l.WatchClips, l.RenderChat = false, false, false
	}
}

func (s *Service) AddLiveWatchedChannel(ctx context.Context, liveDto Live) (*ent.Live, error) {
	// Check if channel is already in database
	liveWatchedChannel, err := s.Store.Client.Live.Query().WithChannel().Where(live.HasChannelWith(channel.ID(liveDto.ID))).All(context.Background())
	if err != nil {
		log.Error().Err(err).Msg("error getting live watched channel")
	}
	if len(liveWatchedChannel) > 0 {
		return nil, fmt.Errorf("channel already watched")
	}

	ch, err := s.Store.Client.Channel.Query().Where(channel.ID(liveDto.ID)).Only(ctx)
	if err != nil {
		return nil, fmt.Errorf("get watched channel: %w", err)
	}
	liveDto.applyPlatform(ch.Platform)

	// Validate conflicting options
	if liveDto.StrictCategoriesLive && liveDto.BlacklistCategories {
		return nil, fmt.Errorf("conflicting category options: strict_categories_live and blacklist_categories cannot both be enabled")
	}
	if liveDto.VodResolution == "" {
		liveDto.VodResolution = liveDto.Resolution
	}
	liveDto.ClipResolution = ResolveClipResolution(liveDto.ClipResolution, liveDto.VodResolution, liveDto.Resolution)
	// Audio-only archiving is legitimate for live/VODs, so the clip audio ban
	// only applies when clips are actually watched.
	if liveDto.WatchClips {
		if err := ValidateClipResolution(liveDto.ClipResolution); err != nil {
			return nil, err
		}
	}

	l, err := s.Store.Client.Live.Create().
		SetChannelID(liveDto.ID).
		SetWatchLive(liveDto.WatchLive).
		SetWatchVod(liveDto.WatchVod).
		SetDownloadArchives(liveDto.DownloadArchives).
		SetDownloadHighlights(liveDto.DownloadHighlights).
		SetDownloadUploads(liveDto.DownloadUploads).
		SetResolution(liveDto.Resolution).
		SetVodResolution(liveDto.VodResolution).
		SetClipResolution(liveDto.ClipResolution).
		SetArchiveChat(liveDto.ArchiveChat).
		SetRenderChat(liveDto.RenderChat).
		SetDownloadSubOnly(liveDto.DownloadSubOnly).
		SetVideoAge(liveDto.VideoAge).
		SetApplyCategoriesToLive(liveDto.ApplyCategoriesToLive).
		SetStrictCategoriesLive(liveDto.StrictCategoriesLive).
		SetBlacklistCategories(liveDto.BlacklistCategories).
		SetWatchClips(liveDto.WatchClips).
		SetClipsLimit(liveDto.ClipsLimit).
		SetClipsIntervalDays(liveDto.ClipsIntervalDays).
		SetClipsIgnoreLastChecked(liveDto.ClipsIgnoreLastChecked).
		SetUpdateMetadataMinutes(liveDto.UpdateMetadataMinutes).
		Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("error adding watched channel: %v", err)
	}
	// If category is set, add to database
	if len(liveDto.Categories) > 0 {
		for _, category := range liveDto.Categories {
			_, err := s.Store.Client.LiveCategory.Create().SetName(category).SetLive(l).Save(ctx)
			if err != nil {
				return nil, fmt.Errorf("error adding category: %v", err)
			}
		}
	}
	// add title regexes
	if len(liveDto.TitleRegex) > 0 {
		for _, regex := range liveDto.TitleRegex {
			_, err := s.Store.Client.LiveTitleRegex.Create().SetNegative(regex.Negative).SetApplyToVideos(regex.ApplyToVideos).SetRegex(regex.Regex).SetLive(l).Save(ctx)
			if err != nil {
				return nil, fmt.Errorf("error adding title regex: %v", err)
			}
		}
	}
	return l, nil
}

func (s *Service) UpdateLiveWatchedChannel(ctx context.Context, liveDto Live) (*ent.Live, error) {
	ch, err := s.Store.Client.Live.Query().Where(live.ID(liveDto.ID)).QueryChannel().Only(ctx)
	if err != nil {
		return nil, fmt.Errorf("get watched channel: %w", err)
	}
	liveDto.applyPlatform(ch.Platform)

	// Validate conflicting options
	if liveDto.StrictCategoriesLive && liveDto.BlacklistCategories {
		return nil, fmt.Errorf("conflicting category options: strict_categories_live and blacklist_categories cannot both be enabled")
	}
	if liveDto.VodResolution == "" {
		liveDto.VodResolution = liveDto.Resolution
	}
	liveDto.ClipResolution = ResolveClipResolution(liveDto.ClipResolution, liveDto.VodResolution, liveDto.Resolution)
	// Audio-only archiving is legitimate for live/VODs, so the clip audio ban
	// only applies when clips are actually watched.
	if liveDto.WatchClips {
		if err := ValidateClipResolution(liveDto.ClipResolution); err != nil {
			return nil, err
		}
	}

	l, err := s.Store.Client.Live.UpdateOneID(liveDto.ID).
		SetWatchLive(liveDto.WatchLive).
		SetWatchVod(liveDto.WatchVod).
		SetDownloadArchives(liveDto.DownloadArchives).
		SetDownloadHighlights(liveDto.DownloadHighlights).
		SetDownloadUploads(liveDto.DownloadUploads).
		SetResolution(liveDto.Resolution).
		SetVodResolution(liveDto.VodResolution).
		SetClipResolution(liveDto.ClipResolution).
		SetArchiveChat(liveDto.ArchiveChat).
		SetRenderChat(liveDto.RenderChat).
		SetDownloadSubOnly(liveDto.DownloadSubOnly).
		SetVideoAge(liveDto.VideoAge).
		SetApplyCategoriesToLive(liveDto.ApplyCategoriesToLive).
		SetStrictCategoriesLive(liveDto.StrictCategoriesLive).
		SetBlacklistCategories(liveDto.BlacklistCategories).
		SetClipsLimit(liveDto.ClipsLimit).
		SetClipsIntervalDays(liveDto.ClipsIntervalDays).
		SetClipsIgnoreLastChecked(liveDto.ClipsIgnoreLastChecked).
		SetWatchClips(liveDto.WatchClips).
		SetUpdateMetadataMinutes(liveDto.UpdateMetadataMinutes).
		Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("error updating watched channel: %v", err)
	}

	// Delete all categories
	_, err = s.Store.Client.LiveCategory.Delete().Where(livecategory.HasLiveWith(live.ID(liveDto.ID))).Exec(ctx)
	if err != nil {
		return nil, fmt.Errorf("error deleting categories: %v", err)
	}

	// Update categories
	if len(liveDto.Categories) > 0 {
		// Add new categories
		for _, category := range liveDto.Categories {
			_, err := s.Store.Client.LiveCategory.Create().SetName(category).SetLive(l).Save(ctx)
			if err != nil {
				return nil, fmt.Errorf("error adding category: %v", err)
			}
		}
	}

	// delete all title regexes
	_, err = s.Store.Client.LiveTitleRegex.Delete().Where(livetitleregex.HasLiveWith(live.ID(liveDto.ID))).Exec(ctx)
	if err != nil {
		return nil, fmt.Errorf("error deleting title regexes: %v", err)
	}

	// update title regexes
	if len(liveDto.TitleRegex) > 0 {
		for _, regex := range liveDto.TitleRegex {
			_, err := s.Store.Client.LiveTitleRegex.Create().SetNegative(regex.Negative).SetApplyToVideos(regex.ApplyToVideos).SetRegex(regex.Regex).SetLive(l).Save(ctx)
			if err != nil {
				return nil, fmt.Errorf("error adding title regex: %v", err)
			}
		}
	}

	return l, nil
}

func (s *Service) DeleteLiveWatchedChannel(c echo.Context, lID uuid.UUID) error {
	// delete watched channel and categories
	v, err := s.Store.Client.Live.Query().Where(live.ID(lID)).WithCategories().Only(c.Request().Context())
	if err != nil {
		if _, ok := err.(*ent.NotFoundError); ok {
			return fmt.Errorf("watched channel not found")
		}
		return fmt.Errorf("error deleting watched channel: %v", err)
	}
	if v.Edges.Categories != nil {
		for _, category := range v.Edges.Categories {
			err := s.Store.Client.LiveCategory.DeleteOneID(category.ID).Exec(c.Request().Context())
			if err != nil {
				return fmt.Errorf("error deleting watched channel: %v", err)
			}
		}
	}

	err = s.Store.Client.Live.DeleteOneID(lID).Exec(c.Request().Context())
	if err != nil {
		return fmt.Errorf("error deleting watched channel: %v", err)
	}
	return nil
}

func (s *Service) Check(ctx context.Context) error {
	log.Debug().Msg("checking live channels")
	// get live watched channels from database
	liveWatchedChannels, err := s.Store.Client.Live.Query().Where(live.WatchLive(true)).WithChannel().WithCategories().WithTitleRegex(func(ltrq *ent.LiveTitleRegexQuery) {
		ltrq.Where(livetitleregex.ApplyToVideosEQ(false))
	}).All(ctx)
	if err != nil {
		return fmt.Errorf("query live watches: %w", err)
	}
	var twitch, kick []*ent.Live
	for _, watch := range liveWatchedChannels {
		if watch.Edges.Channel.Platform == utils.PlatformKick {
			kick = append(kick, watch)
		} else {
			twitch = append(twitch, watch)
		}
	}
	// Each provider can start captures while the other is still polling.
	var wg sync.WaitGroup
	if len(kick) > 0 {
		wg.Go(func() {
			streams, failed := s.checkKickLiveStreams(ctx, kick)
			s.processLiveStreams(ctx, kick, streams, failed)
		})
	}
	defer wg.Wait()
	if len(twitch) == 0 {
		return nil
	}
	if s.PlatformTwitch == nil {
		return errors.New("twitch platform is not configured")
	}
	return s.checkTwitchLiveStreams(ctx, twitch)
}

func (s *Service) checkTwitchLiveStreams(ctx context.Context, liveWatchedChannels []*ent.Live) error {
	// split into 99 channels per requests to avoid 100 channel limit
	var liveWatchedChannelsSplit [][]*ent.Live
	for i := 0; i < len(liveWatchedChannels); i += 99 {
		end := i + 99
		if end > len(liveWatchedChannels) {
			end = len(liveWatchedChannels)
		}
		liveWatchedChannelsSplit = append(liveWatchedChannelsSplit, liveWatchedChannels[i:end])
	}

	var streams []platform.LiveStreamInfo
	// generate query string for twitch api
	for _, lwc := range liveWatchedChannelsSplit {
		channelIDs := make([]string, 0, len(lwc))
		for _, lwc := range lwc {
			if lwc.Edges.Channel.ExtID == "" {
				log.Warn().
					Str("channel_id", lwc.Edges.Channel.ID.String()).
					Msg("missing twitch external ID; skipping live check for this channel")
				continue
			}
			channelIDs = append(channelIDs, lwc.Edges.Channel.ExtID)
		}
		if len(channelIDs) == 0 {
			continue
		}
		log.Debug().Str("channels", strings.Join(channelIDs, ", ")).Msg("checking live streams")
		twitchStreams, err := s.PlatformTwitch.GetLiveStreams(ctx, channelIDs)
		if err != nil {
			var e platform.ErrorNoStreamsFound
			if errors.As(err, &e) {
				log.Debug().Msgf("live stream not found for channels: %s, skipping", strings.Join(channelIDs, ", "))
				continue
			} else {
				return fmt.Errorf("error getting live streams: %v", err)
			}
		}

		streams = append(streams, twitchStreams...)
	}

	s.processLiveStreams(ctx, liveWatchedChannels, streams, nil)
	return nil
}

func (s *Service) processLiveStreams(ctx context.Context, liveWatchedChannels []*ent.Live, streams []platform.LiveStreamInfo, failed map[uuid.UUID]bool) {
OUTER:
	for _, lwc := range liveWatchedChannels {
		// A failed Kick lookup is not evidence the channel went offline.
		if failed[lwc.ID] {
			continue
		}
		channelPlatform := lwc.Edges.Channel.Platform
		if channelPlatform == "" {
			channelPlatform = utils.PlatformTwitch
		}
		stream := channelInLiveStreamInfo(lwc.Edges.Channel.ExtID, streams)
		if len(stream.ID) > 0 {
			// Build map of channel watched categories
			watchedChannelCategories := make(map[string]struct{}, len(lwc.Edges.Categories))
			categoryNamesForLog := make([]string, 0, len(lwc.Edges.Categories))
			for _, category := range lwc.Edges.Categories {
				watchedChannelCategories[strings.ToLower(*category.Name)] = struct{}{}
				categoryNamesForLog = append(categoryNamesForLog, *category.Name)
			}

			// Check if watched channel has strict category mode on
			// Stop live stream archive if category is not in select list
			// GH: 852
			if lwc.IsLive && lwc.ApplyCategoriesToLive && lwc.StrictCategoriesLive && len(lwc.Edges.Categories) > 0 {
				if _, found := watchedChannelCategories[strings.ToLower(stream.GameName)]; !found {
					log.Info().Str("channel", lwc.Edges.Channel.Name).Str("category", stream.GameName).Str("category_restrictions", strings.Join(categoryNamesForLog, ", ")).Msg("stream does not match selected categories, stopping archive")
					// Stop archive
					video, err := s.Store.Client.Vod.Query().Where(entVod.ExtStreamID(stream.ID), entVod.PlatformEQ(channelPlatform)).WithChannel().WithQueue().Order(ent.Desc(entVod.FieldCreatedAt)).First(ctx)
					if err != nil {
						log.Error().Err(err).Msg("error getting video")
						continue OUTER
					}
					err = s.QueueService.StopQueueItem(ctx, video.Edges.Queue.ID)
					if err != nil {
						log.Error().Err(err).Msg("error stopping live stream archive")
						continue OUTER
					}
					// Continue to next liveWatchedChannel
					continue OUTER
				} else {
					log.Debug().Str("category", stream.GameName).Str("category_restrictions", strings.Join(categoryNamesForLog, ", ")).Msgf("%s matches category restrictions", lwc.Edges.Channel.Name)
				}
			}

			// Run chapter update, this needs to be done before additional checks to cover the case where a stream is being archived but fails restriction checks
			err := s.updateLiveStreamArchiveChapter(stream, channelPlatform)
			if err != nil {
				log.Error().Err(err).Msg("error updating live stream archive chapter")
			}

			if !lwc.IsLive {
				// stream is live
				log.Debug().Str("channel", lwc.Edges.Channel.Name).Msg("stream is live; checking for restrictions before archiving")

				// check for any user-constraints before archiving
				if len(lwc.Edges.TitleRegex) > 0 {
					// run regexes against title
					for _, titleRegex := range lwc.Edges.TitleRegex {
						regex, err := regexp.Compile(titleRegex.Regex)
						if err != nil {
							log.Error().Err(err).Msg("error compiling regex for watched channel check, skipping this regex")
							continue
						}
						matches := regex.FindAllString(stream.Title, -1)

						if titleRegex.Negative && len(matches) == 0 {
							continue
						}

						if !titleRegex.Negative && len(matches) > 0 {
							continue
						}

						log.Debug().Str("regex", titleRegex.Regex).Str("title", stream.Title).Msgf("no regex matches for stream")
						continue OUTER
					}
				}

				// check for category restrictions
				if lwc.ApplyCategoriesToLive && len(lwc.Edges.Categories) > 0 {
					_, found := watchedChannelCategories[strings.ToLower(stream.GameName)]

					if lwc.BlacklistCategories {
						if found {
							log.Debug().Str("category", stream.GameName).Str("blacklist_categories", strings.Join(categoryNamesForLog, ", ")).Msgf("%s is in blacklist categories, skipping", lwc.Edges.Channel.Name)
							continue OUTER
						}
						log.Debug().Str("category", stream.GameName).Str("blacklist_categories", strings.Join(categoryNamesForLog, ", ")).Msgf("%s is not in blacklist categories", lwc.Edges.Channel.Name)
					} else { // Whitelist mode
						if !found {
							log.Debug().Str("category", stream.GameName).Str("category_restrictions", strings.Join(categoryNamesForLog, ", ")).Msgf("%s does not match category restrictions", lwc.Edges.Channel.Name)
							continue OUTER
						}
						log.Debug().Str("category", stream.GameName).Str("category_restrictions", strings.Join(categoryNamesForLog, ", ")).Msgf("%s matches category restrictions", lwc.Edges.Channel.Name)
					}
				}

				startArchive, err := s.shouldStartLiveArchive(ctx, lwc, stream)
				if err != nil {
					log.Error().Err(err).Msg("error checking if stream should be archived")
					continue OUTER
				}
				if !startArchive {
					continue OUTER
				}

				// Archive stream
				_, err = s.ArchiveService.ArchiveLivestream(ctx, archive.ArchiveVideoInput{
					VerifiedLiveStreamID: stream.ID,
					ChannelId:            lwc.Edges.Channel.ID,
					Quality:              utils.VodQuality(lwc.Resolution),
					ArchiveChat:          lwc.ArchiveChat,
					RenderChat:           lwc.RenderChat,
				})
				if errors.Is(err, archive.ErrActiveLiveArchive) {
					log.Debug().Str("stream_id", stream.ID).Msg("stream already has an active archive")
					continue OUTER
				}
				if errors.Is(err, archive.ErrTempDirLowSpace) {
					log.Warn().Err(err).Str("channel", lwc.Edges.Channel.Name).Msg("temp directory low on space; skipping new live archive")
					continue OUTER
				}
				if err != nil {
					log.Error().Err(err).Msg("error archiving livestream")
					continue
				}

				// Stream is online and archive started, update database
				_, err = s.Store.Client.Live.UpdateOneID(lwc.ID).SetIsLive(true).Save(ctx)
				if err != nil {
					log.Error().Err(err).Msg("error updating live watched channel")
				}

				log.Info().Msgf("started live archive of %s", lwc.Edges.Channel.Name)

				// Notification
				// Fetch vod for notification and chapter creation
				vod, err := s.Store.Client.Vod.Query().Where(entVod.ExtStreamID(stream.ID), entVod.PlatformEQ(channelPlatform)).WithChannel().WithQueue().Order(ent.Desc(entVod.FieldCreatedAt)).First(ctx)
				if err != nil {
					log.Error().Err(err).Msg("error getting vod")
					continue
				}
				if s.NotificationService != nil {
					// Use a detached context so the notification is not cancelled when the parent context ends
					notifCtx := context.WithoutCancel(ctx)
					go func() {
						defer func() {
							if r := recover(); r != nil {
								log.Error().Interface("panic", r).Msg("panic in SendLive notification")
							}
						}()
						s.NotificationService.SendLive(notifCtx, lwc.Edges.Channel, vod, vod.Edges.Queue, stream.GameName)
					}()
				}

				// Create initial chapter
				_, err = s.ChapterService.CreateChapter(chapter.Chapter{
					Type:  string(utils.ChapterTypeGameChange),
					Start: 0,
					End:   0,
					Title: stream.GameName,
				}, vod.ID)
				if err != nil {
					log.Error().Err(err).Msg("error creating initial chapter")
				}

			}
		} else {
			if lwc.IsLive {
				log.Debug().Msgf("%s is now offline", lwc.Edges.Channel.Name)
				// Stream is offline, update database
				_, err := s.Store.Client.Live.UpdateOneID(lwc.ID).SetIsLive(false).SetLastLive(time.Now()).Save(ctx)
				if err != nil {
					log.Error().Err(err).Msg("error updating live watched channel")
				}
			}
		}
	}
}

// channelInLiveStreamInfo searches for a string in a slice of LiveStreamInfo and returns the first match.
func channelInLiveStreamInfo(a string, list []platform.LiveStreamInfo) platform.LiveStreamInfo {
	for _, b := range list {
		if b.UserLogin == a || b.UserID == a {
			return b
		}
	}
	return platform.LiveStreamInfo{}
}

// shouldStartLiveArchive reports whether the automatic check should start a capture.
func (s *Service) shouldStartLiveArchive(ctx context.Context, lwc *ent.Live, stream platform.LiveStreamInfo) (bool, error) {
	channelPlatform := lwc.Edges.Channel.Platform
	if channelPlatform == "" {
		channelPlatform = utils.PlatformTwitch
	}
	archives, err := s.streamArchives(ctx, lwc.Edges.Channel.ID, channelPlatform, stream.ID)
	if err != nil {
		return false, fmt.Errorf("check existing stream archives: %w", err)
	}
	if len(archives) > 0 {
		if hasActiveCapture(archives) {
			log.Debug().Msgf("%s is already being archived", lwc.Edges.Channel.Name)
			return false, nil
		}
		streamIsLive, err := s.checkChannelIsLive(ctx, lwc.Edges.Channel)
		if err != nil {
			return false, fmt.Errorf("check if stream is live: %w", err)
		}
		if !shouldResumeArchive(archives, streamIsLive) {
			log.Info().Msgf("%s is not live, skipping archiving", lwc.Edges.Channel.Name)
			return false, nil
		}
		return true, nil
	}

	// Check if the stream is really live or if the API is just slow to update (GH#760).
	// Experimental for Twitch; always on for Kick, whose channel API keeps
	// reporting a stream as live for a while after it ends.
	if channelPlatform == utils.PlatformKick || config.Get().Experimental.BetterLiveStreamDetectionAndCleanup {
		log.Debug().Msgf("checking if %s is really live", lwc.Edges.Channel.Name)
		isLive, err := s.checkChannelIsLive(ctx, lwc.Edges.Channel)
		if err != nil {
			return false, fmt.Errorf("check if stream is live: %w", err)
		}
		if !isLive {
			log.Info().Msgf("%s is not live, skipping archiving", lwc.Edges.Channel.Name)
			return false, nil
		}
	}

	return true, nil
}

// checkChannelIsLive asks the channel's own platform whether it is live.
func (s *Service) checkChannelIsLive(ctx context.Context, ch *ent.Channel) (bool, error) {
	if ch.Platform != utils.PlatformKick {
		return s.PlatformTwitch.CheckIfStreamIsLive(ctx, ch.Name)
	}
	kick, err := s.Platforms.Get(utils.PlatformKick)
	if err != nil {
		return false, err
	}
	return kick.CheckIfStreamIsLive(ctx, platform.ChannelLogin(ch.Name, ch.ExtLogin))
}

// streamArchives returns every archive for the stream, in any state.
func (s *Service) streamArchives(ctx context.Context, channelID uuid.UUID, videoPlatform utils.VideoPlatform, streamID string) ([]*ent.Vod, error) {
	if streamID == "" {
		return nil, nil
	}
	return s.Store.Client.Vod.Query().Where(
		entVod.HasChannelWith(channel.ID(channelID)),
		entVod.PlatformEQ(videoPlatform),
		entVod.ExtStreamID(streamID),
	).All(ctx)
}

// hasActiveCapture reports whether a capture is queued or running.
func hasActiveCapture(archives []*ent.Vod) bool {
	for _, archive := range archives {
		if archive.Status == utils.ArchiveQueued || archive.Status == utils.ArchiveRunning {
			return true
		}
	}
	return false
}

// shouldResumeArchive reports whether a stopped archive should be followed by
// another capture. The stream is checked separately so an outage can resume
// while a stale live status after the stream ended does not.
func shouldResumeArchive(archives []*ent.Vod, streamLive bool) bool {
	return len(archives) > 0 && !hasActiveCapture(archives) && streamLive
}

// updateLiveStreamArchiveChapter updates the last chapter of a live stream archive if the category has changed.
func (s *Service) updateLiveStreamArchiveChapter(stream platform.LiveStreamInfo, videoPlatform utils.VideoPlatform) error {
	// Get video
	video, err := s.Store.Client.Vod.Query().Where(entVod.ExtStreamID(stream.ID), entVod.PlatformEQ(videoPlatform)).Order(ent.Desc(entVod.FieldCreatedAt)).First(context.Background())
	if err != nil {
		if _, ok := err.(*ent.NotFoundError); ok {
			// Video not found, likely not archived yet because of restrictions
			return nil
		}
		log.Error().Err(err).Msg("error getting video")
		return err
	}

	// Get vod chapters
	chapters, err := s.ChapterService.GetVideoChapters(video.ID)
	if err != nil {
		return err
	}

	// Get the last chapter by start time
	var lastChapter *ent.Chapter
	if len(chapters) == 1 {
		lastChapter = chapters[0]
	} else {
		for _, chapter := range chapters {
			if lastChapter == nil || chapter.Start > lastChapter.Start {
				lastChapter = chapter
			}
		}
	}

	if lastChapter == nil {
		log.Debug().Msgf("no chapters found for video %s", video.ID)
		return nil
	}

	// Check if new chapter is needed
	if lastChapter.Title == stream.GameName {
		log.Debug().Msgf("no new chapter needed for video %s", video.ID)
		return nil
	}

	// New chapter needed, update last chapter end time to current time
	duration := time.Since(video.CreatedAt).Seconds()
	seconds := int(duration)
	lastChapter, err = s.ChapterService.UpdateChapter(chapter.Chapter{
		Type:  lastChapter.Type,
		Start: lastChapter.Start,
		End:   seconds,
		Title: lastChapter.Title,
	}, lastChapter.ID)
	if err != nil {
		return err
	}

	// Create new chapter
	_, err = s.ChapterService.CreateChapter(chapter.Chapter{
		Type:  string(utils.ChapterTypeGameChange),
		Start: lastChapter.End,
		End:   0,
		Title: stream.GameName,
	}, video.ID)
	if err != nil {
		return err
	}

	log.Info().Msgf("updated chapter %s -> %s for live stream %s", lastChapter.Title, stream.GameName, video.ID)
	return nil
}

const (
	// kickLiveCheckDelay spaces per-channel Kick lookups to stay under Kick's
	// (unofficial API) rate limits.
	kickLiveCheckDelay = 500 * time.Millisecond
	// kickLiveCheckBudget caps the whole Kick pass; channels not checked in
	// time keep their current live state until the next run.
	kickLiveCheckBudget   = 3 * time.Minute
	kickLiveLookupTimeout = 45 * time.Second
)

// checkKickLiveStreams looks up each watched Kick channel individually; Kick
// has no bulk endpoint. Channels whose lookup failed are returned separately so
// the caller neither archives nor marks them offline on a transient error.
func (s *Service) checkKickLiveStreams(ctx context.Context, watched []*ent.Live) ([]platform.LiveStreamInfo, map[uuid.UUID]bool) {
	// Bound the Kick pass so slow Kick lookups leave the periodic job enough
	// time to archive the live streams it already found.
	ctx, cancel := context.WithTimeout(ctx, kickLiveCheckBudget)
	defer cancel()
	failed := map[uuid.UUID]bool{}
	var streams []platform.LiveStreamInfo
	kick, kickErr := s.Platforms.Get(utils.PlatformKick)
	var kickWatched []*ent.Live
	for _, lwc := range watched {
		if ch := lwc.Edges.Channel; ch != nil && ch.Platform == utils.PlatformKick {
			kickWatched = append(kickWatched, lwc)
		}
	}
	// Vary the order between passes so channels behind persistently slow ones
	// still get checked before the budget runs out.
	rand.Shuffle(len(kickWatched), func(i, j int) { kickWatched[i], kickWatched[j] = kickWatched[j], kickWatched[i] })
	first := true
	for _, lwc := range kickWatched {
		ch := lwc.Edges.Channel
		if kickErr != nil {
			failed[lwc.ID] = true
			continue
		}
		if !first {
			select {
			case <-ctx.Done():
				failed[lwc.ID] = true
				continue
			case <-time.After(kickLiveCheckDelay):
			}
		}
		first = false
		lookupCtx, lookupCancel := context.WithTimeout(ctx, kickLiveLookupTimeout)
		stream, err := kick.GetLiveStream(lookupCtx, platform.ChannelLogin(ch.Name, ch.ExtLogin))
		lookupCancel()
		if err != nil {
			var noStreams platform.ErrorNoStreamsFound
			if errors.As(err, &noStreams) {
				continue
			}
			log.Warn().Err(err).Str("channel", ch.Name).Str("platform", "kick").Msg("kick live check failed; keeping current live state")
			failed[lwc.ID] = true
			continue
		}
		// Match the stream to the channel by ext_id like Twitch streams.
		stream.UserID = ch.ExtID
		streams = append(streams, *stream)
	}
	return streams, failed
}
