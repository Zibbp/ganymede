package channel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/ent/channel"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/exec"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/storagetemplate"
	"github.com/zibbp/ganymede/internal/utils"
)

type Service struct {
	Store          *database.Database
	PlatformTwitch platform.Platform
	Platforms      platform.Registry
}

func NewService(store *database.Database, platformTwitch platform.Platform) *Service {
	return &Service{Store: store, PlatformTwitch: platformTwitch}
}

func (s *Service) platformFor(channelPlatform utils.VideoPlatform) (platform.Platform, error) {
	if channelPlatform == "" {
		channelPlatform = utils.PlatformTwitch
	}
	provider, err := s.Platforms.Get(channelPlatform)
	if err == nil {
		return provider, nil
	}
	if channelPlatform == utils.PlatformTwitch && s.PlatformTwitch != nil {
		return s.PlatformTwitch, nil
	}
	return nil, err
}

// ProfileImageBasePath resolves the profile image base path (without
// extension) from stored channel fields so collision-disambiguated channels
// keep their own folder.
func ProfileImageBasePath(channelName, channelExtID, channelDisplayName string) string {
	channelFolderName, err := storagetemplate.GetChannelFolderName(storagetemplate.ChannelTemplateInput{
		ChannelName:        channelName,
		ChannelID:          channelExtID,
		ChannelDisplayName: channelDisplayName,
	})
	if err != nil {
		log.Warn().Err(err).Str("channel", channelName).Msg("error resolving channel folder template, falling back to channel name")
		channelFolderName = utils.SanitizeFileName(channelName)
	}
	return filepath.Join(config.GetEnvConfig().VideosDir, channelFolderName, "profile")
}

// DownloadProfileImage downloads the platform profile image and keeps WebP
// assets as .webp while writing other images (including PNG) as .png.
func DownloadProfileImage(ctx context.Context, imageURL, basePath string, checkIfExists bool) (string, bool, error) {
	tmpPath := basePath + ".download"
	_ = os.Remove(tmpPath)
	if err := utils.DownloadFile(ctx, imageURL, tmpPath); err != nil {
		return "", false, fmt.Errorf("error downloading channel profile image: %v", err)
	}
	defer os.Remove(tmpPath) //nolint:errcheck

	webp, err := exec.IsWebPFile(tmpPath)
	if err != nil {
		return "", false, fmt.Errorf("error inspecting channel profile image: %v", err)
	}
	finalPath := basePath + ".png"
	if webp {
		finalPath = basePath + ".webp"
	}

	changed := true
	if checkIfExists {
		same, compareErr := sameFileContents(tmpPath, finalPath)
		if compareErr == nil && same {
			changed = false
		}
	}
	if changed {
		if err := os.Rename(tmpPath, finalPath); err != nil {
			return "", false, fmt.Errorf("error saving channel profile image: %v", err)
		}
	}

	// Remove the stale sibling so switching between PNG and WebP does not
	// leave two profile images behind.
	stalePath := basePath + ".webp"
	if webp {
		stalePath = basePath + ".png"
	}
	if err := os.Remove(stalePath); err != nil && !os.IsNotExist(err) {
		log.Debug().Err(err).Str("path", stalePath).Msg("error removing stale channel profile image")
	}
	return finalPath, changed, nil
}

func sameFileContents(a, b string) (bool, error) {
	aData, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	bData, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(aData, bData), nil
}

type Channel struct {
	ID            uuid.UUID           `json:"id"`
	ExtID         string              `json:"ext_id"`
	Name          string              `json:"name"`
	DisplayName   string              `json:"display_name"`
	ImagePath     string              `json:"image_path"`
	Platform      utils.VideoPlatform `json:"platform"`
	ExtLogin      string              `json:"ext_login"`
	Retention     bool                `json:"retention"`
	RetentionDays int64               `json:"retention_days"`
	UpdatedAt     time.Time           `json:"updated_at"`
	CreatedAt     time.Time           `json:"created_at"`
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

	create := s.Store.Client.Channel.Create().SetExtID(channelDto.ExtID).SetName(channelDto.Name).SetDisplayName(channelDto.DisplayName).SetImagePath(channelDto.ImagePath).SetRetention(channelDto.Retention).SetRetentionDays(channelDto.RetentionDays)
	if channelDto.Platform != "" {
		create.SetPlatform(channelDto.Platform)
	}
	if channelDto.ExtLogin != "" {
		create.SetExtLogin(channelDto.ExtLogin)
	}
	cha, err := create.Save(context.Background())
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

// CheckChannelDisplayNameExists returns whether a channel uses displayName.
func (s *Service) CheckChannelDisplayNameExists(ctx context.Context, displayName string) bool {
	exists, err := s.Store.Client.Channel.Query().Where(channel.DisplayName(displayName)).Exist(ctx)
	if err != nil {
		log.Error().Err(err).Msg("error checking channel display name exists")
		return false
	}
	return exists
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
	channels, err := s.Store.Client.Channel.Query().All(ctx)
	if err != nil {
		log.Debug().Err(err).Msg("error getting channels")
		return
	}

	for _, c := range channels {
		if c.ExtID != "" {
			continue
		}
		provider, err := s.platformFor(c.Platform)
		if err != nil {
			log.Error().Err(err).Str("channel", c.Name).Msg("error selecting platform for channel")
			continue
		}
		login := platform.ChannelLogin(c.Name, c.ExtLogin)
		platformChannel, err := provider.GetChannel(ctx, &login, nil)
		if err != nil {
			log.Error().Err(err).Str("channel", c.Name).Msg("error getting channel")
			continue
		}
		_, err = s.Store.Client.Channel.UpdateOneID(c.ID).SetExtID(platformChannel.ID).Save(ctx)
		if err != nil {
			log.Error().Err(err).Str("channel", c.Name).Msg("error updating channel")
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

	provider, err := s.platformFor(channel.Platform)
	if err != nil {
		return fmt.Errorf("error selecting platform for channel: %v", err)
	}

	login := platform.ChannelLogin(channel.Name, channel.ExtLogin)
	platformChannel, err := provider.GetChannel(ctx, &login, nil)
	if err != nil {
		return fmt.Errorf("error fetching channel: %v", err)
	}

	basePath := ProfileImageBasePath(channel.Name, channel.ExtID, channel.DisplayName)
	imagePath, changed, err := DownloadProfileImage(ctx, platformChannel.ProfileImageURL, basePath, checkIfExists)
	if err != nil {
		return err
	}
	if channel.ImagePath != imagePath {
		if oldDir, newDir := filepath.Dir(channel.ImagePath), filepath.Dir(imagePath); channel.ImagePath != "" && oldDir == newDir {
			if removeErr := os.Remove(channel.ImagePath); removeErr != nil && !os.IsNotExist(removeErr) {
				log.Debug().Err(removeErr).Str("path", channel.ImagePath).Msg("error removing old channel profile image")
			}
		}
		if _, err := s.Store.Client.Channel.UpdateOneID(channel.ID).SetImagePath(imagePath).Save(ctx); err != nil {
			return fmt.Errorf("error updating channel image path: %v", err)
		}
	}
	if checkIfExists {
		if !changed {
			log.Debug().Msgf("channel profile image unchanged for channel: %s", channel.Name)
		} else {
			log.Debug().Msgf("channel profile image updated for channel: %s", channel.Name)
		}
	}

	return nil
}
