package channel

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/ent/channel"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/storagetemplate"
	"github.com/zibbp/ganymede/internal/utils"
	"path/filepath"
)

type Service struct {
	Store          *database.Database
	PlatformTwitch platform.Platform
}

func NewService(store *database.Database, platformTwitch platform.Platform) *Service {
	return &Service{Store: store, PlatformTwitch: platformTwitch}
}

type Channel struct {
	ID            uuid.UUID `json:"id"`
	ExtID         string    `json:"ext_id"`
	Name          string    `json:"name"`
	DisplayName   string    `json:"display_name"`
	ImagePath     string    `json:"image_path"`
	Retention     bool      `json:"retention"`
	RetentionDays int64     `json:"retention_days"`
	UpdatedAt     time.Time `json:"updated_at"`
	CreatedAt     time.Time `json:"created_at"`
}

// ErrInvalidRetentionDays indicates an invalid channel retention setting.
var ErrInvalidRetentionDays = errors.New("invalid retention_days")

// MaxRetentionDays bounds retention periods so the day-to-duration
// multiplication used during pruning cannot overflow.
const MaxRetentionDays int64 = 36500

// ValidateRetention rejects negative retention periods, requires at least
// one day when retention is enabled, and rejects absurdly large periods.
func ValidateRetention(retention bool, days int64) error {
	if days < 0 {
		return fmt.Errorf("%w: must not be negative", ErrInvalidRetentionDays)
	}
	if days > MaxRetentionDays {
		return fmt.Errorf("%w: must not exceed %d", ErrInvalidRetentionDays, MaxRetentionDays)
	}
	if retention && days < 1 {
		return fmt.Errorf("%w: must be at least 1 when retention is enabled", ErrInvalidRetentionDays)
	}
	return nil
}

func (s *Service) CreateChannel(channelDto Channel) (*ent.Channel, error) {
	if err := ValidateRetention(channelDto.Retention, channelDto.RetentionDays); err != nil {
		return nil, err
	}

	cha, err := s.Store.Client.Channel.Create().SetExtID(channelDto.ExtID).SetName(channelDto.Name).SetDisplayName(channelDto.DisplayName).SetImagePath(channelDto.ImagePath).SetRetention(channelDto.Retention).SetRetentionDays(channelDto.RetentionDays).Save(context.Background())
	if err != nil {
		if _, ok := err.(*ent.ConstraintError); ok {
			return nil, fmt.Errorf("channel already exists: %v", err)
		}
		log.Debug().Err(err).Msg("error creating channel")
		return nil, fmt.Errorf("error creating channel: %v", err)
	}

	return cha, nil
}

func (s *Service) GetChannels() ([]*ent.Channel, error) {
	channels, err := s.Store.Client.Channel.Query().Order(ent.Desc(channel.FieldCreatedAt)).All(context.Background())
	if err != nil {
		log.Debug().Err(err).Msg("error getting channels")
		return nil, fmt.Errorf("error getting channels: %v", err)
	}

	return channels, nil
}

func (s *Service) GetChannel(channelID uuid.UUID) (*ent.Channel, error) {
	cha, err := s.Store.Client.Channel.Query().Where(channel.ID(channelID)).WithVods().Only(context.Background())
	if err != nil {
		// if channel not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return nil, fmt.Errorf("channel not found")
		}
		log.Debug().Err(err).Msg("error getting channel")
		return nil, fmt.Errorf("error getting channel: %v", err)
	}

	return cha, nil
}

func (s *Service) GetChannelByName(cName string) (*ent.Channel, error) {
	cha, err := s.Store.Client.Channel.Query().Where(channel.Name(cName)).Only(context.Background())
	if err != nil {
		// if channel not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return nil, fmt.Errorf("channel not found")
		}
		log.Debug().Err(err).Msg("error getting channel")
		return nil, fmt.Errorf("error getting channel: %v", err)
	}

	return cha, nil
}

// GetChannelByExtId returns the channel by it's external (platform) ID.
func (s *Service) GetChannelByExtId(id string) (*ent.Channel, error) {
	cha, err := s.Store.Client.Channel.Query().Where(channel.ExtID(id)).Only(context.Background())
	if err != nil {
		// if channel not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return nil, fmt.Errorf("channel not found")
		}
		log.Debug().Err(err).Msg("error getting channel")
		return nil, fmt.Errorf("error getting channel: %v", err)
	}

	return cha, nil
}

func (s *Service) DeleteChannel(channelID uuid.UUID) error {
	err := s.Store.Client.Channel.DeleteOneID(channelID).Exec(context.Background())
	if err != nil {
		// if channel not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return fmt.Errorf("channel not found")
		}
		log.Debug().Err(err).Msg("error deleting channel")
		return fmt.Errorf("error deleting channel: %v", err)
	}

	return nil
}

func (s *Service) UpdateChannel(cId uuid.UUID, channelDto Channel) (*ent.Channel, error) {
	existing, err := s.Store.Client.Channel.Get(context.Background(), cId)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("channel not found")
		}
		return nil, fmt.Errorf("error getting channel: %v", err)
	}
	if existing.Retention != channelDto.Retention || existing.RetentionDays != channelDto.RetentionDays {
		if err := ValidateRetention(channelDto.Retention, channelDto.RetentionDays); err != nil {
			return nil, err
		}
	}
	cha, err := s.Store.Client.Channel.UpdateOneID(cId).SetName(channelDto.Name).SetDisplayName(channelDto.DisplayName).SetImagePath(channelDto.ImagePath).SetRetention(channelDto.Retention).SetRetentionDays(channelDto.RetentionDays).Save(context.Background())
	if err != nil {
		// if channel not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return nil, fmt.Errorf("channel not found")
		}
		log.Debug().Err(err).Msg("error updating channel")
		return nil, fmt.Errorf("error updating channel: %v", err)
	}

	return cha, nil
}

func (s *Service) CheckChannelExists(cName string) bool {
	_, err := s.Store.Client.Channel.Query().Where(channel.Name(cName)).Only(context.Background())
	if err != nil {
		// if channel not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return false
		}
		log.Error().Err(err).Msg("error checking channel exists")
		return false
	}

	return true
}

// CheckChannelExistsByExtId returns a bool whether a channel exists using the external (platform) ID
func (s *Service) CheckChannelExistsByExtId(id string) bool {
	_, err := s.Store.Client.Channel.Query().Where(channel.ExtID(id)).Only(context.Background())
	if err != nil {
		// if channel not found
		if _, ok := err.(*ent.NotFoundError); ok {
			return false
		}
		log.Error().Err(err).Msg("error checking channel exists")
		return false
	}

	return true
}

func (s *Service) PopulateExternalChannelID(ctx context.Context) {
	channels, err := database.DB().Client.Channel.Query().All(context.Background())
	if err != nil {
		log.Debug().Err(err).Msg("error getting channels")
	}

	for _, c := range channels {
		if c.ExtID != "" {
			continue
		}
		twitcChannel, err := s.PlatformTwitch.GetChannel(ctx, &c.Name, nil)
		if err != nil {
			log.Error().Msg("error getting twitch channel")
			continue
		}
		_, err = database.DB().Client.Channel.UpdateOneID(c.ID).SetExtID(twitcChannel.ID).Save(context.Background())
		if err != nil {
			log.Error().Err(err).Msg("error updating channel")
			continue
		}
		log.Debug().Msgf("updated channel %s", c.Name)
	}
}

func (s *Service) UpdateChannelImage(ctx context.Context, channelID uuid.UUID, checkIfExists bool) error {
	channel, err := s.GetChannel(channelID)
	if err != nil {
		return fmt.Errorf("error getting channel: %v", err)
	}

	// Fetch channel from Twitch API
	twitchChannel, err := s.PlatformTwitch.GetChannel(ctx, &channel.Name, nil)
	if err != nil {
		return fmt.Errorf("error fetching twitch channel: %v", err)
	}

	env := config.GetEnvConfig()

	// Resolve channel folder name from template
	channelFolderName, chErr := storagetemplate.GetChannelFolderName(storagetemplate.ChannelTemplateInput{
		ChannelName:        twitchChannel.Login,
		ChannelID:          twitchChannel.ID,
		ChannelDisplayName: twitchChannel.DisplayName,
	})
	if chErr != nil {
		log.Warn().Err(chErr).Msg("error resolving channel folder template, falling back to channel login name")
		channelFolderName = utils.SanitizeFileName(twitchChannel.Login)
	}

	// Download channel profile image
	imagePath := filepath.Join(env.VideosDir, channelFolderName, "profile.png")
	if checkIfExists {
		changed, err := utils.DownloadFileIfChanged(ctx, twitchChannel.ProfileImageURL, imagePath)
		if err != nil {
			return fmt.Errorf("error downloading channel profile image: %v", err)
		}
		if !changed {
			log.Debug().Msgf("channel profile image unchanged for channel: %s", twitchChannel.Login)
		} else {
			log.Debug().Msgf("channel profile image updated for channel: %s", twitchChannel.Login)
		}
		return nil
	}

	err = utils.DownloadFile(ctx, twitchChannel.ProfileImageURL, imagePath)
	if err != nil {
		return fmt.Errorf("error downloading channel profile image: %v", err)
	}

	return nil
}
