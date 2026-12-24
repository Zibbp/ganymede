// Package config provides application configuration loading, caching, and explicit updates.
package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/internal/utils"
)

// SecretMask replaces secrets in API responses. Update handlers restore the
// stored value when a client submits this mask unchanged.
const SecretMask = "********"

// Config is the main application configuration saved to disk and used in memory.
type Config struct {
	LiveCheckInterval   int  `json:"live_check_interval_seconds"`  // How often in seconds watched channels are checked for live streams.
	VideoCheckInterval  int  `json:"video_check_interval_minutes"` // How often in minutes watched channels are checked for new videos.
	RegistrationEnabled bool `json:"registration_enabled"`         // Enable registration.
	Parameters          struct {
		TwitchToken  string `json:"twitch_token"`  // Twitch token for ad-free live streams or subscriber-only videos.
		VideoConvert string `json:"video_convert"` // FFmpeg arguments for video conversion.
		ChatRender   string `json:"chat_render"`   // TwitchDownloaderCLI arguments for chat rendering.
		YtDlpVideo   string `json:"yt_dlp_video"`  // yt-dlp arguments for video downloads.
	} `json:"parameters"`
	Archive struct {
		SaveAsHls                  bool `json:"save_as_hls"`                                     // Save as HLS rather than MP4.
		GenerateSpriteThumbnails   bool `json:"generate_sprite_thumbnails"`                      // Generate sprite thumbnails for scrubbing.
		GenerateNFOFiles           bool `json:"generate_nfo_files"`                              // Generate Kodi-compatible NFO sidecars for archived videos.
		StorageCheckEnabled        bool `json:"storage_check_enabled"`                           // Pause new archives when the temp directory is low on space.
		TempDirWarningThresholdGB  int  `json:"temp_dir_warning_threshold_gb" validate:"gte=0"`  // Pause new archives at or below this much free space (GB).
		TempDirCriticalThresholdGB int  `json:"temp_dir_critical_threshold_gb" validate:"gte=0"` // Stop live captures at or below this much free space (GB).
	} `json:"archive"`
	StorageTemplates StorageTemplate `json:"storage_templates"` // Storage folder/file templates.
	Livestream       struct {
		Proxies         []ProxyListItem `json:"proxies" validate:"dive"` // List of proxies for live stream download.
		ProxyEnabled    bool            `json:"proxy_enabled"`           // Enable proxy usage.
		ProxyParameters string          `json:"proxy_parameters"`        // Query parameters for proxy URL.
		ProxyWhitelist  []string        `json:"proxy_whitelist"`         // Channels exempt from proxy.
	} `json:"livestream"`
	Experimental struct {
		BetterLiveStreamDetectionAndCleanup bool `json:"better_live_stream_detection_and_cleanup"` // [EXPERIMENTAL] Enable enhanced detection and cleanup.
	} `json:"experimental"`
	LogRetentionDays int  `json:"log_retention_days"` // Number of days to retain log files.
	ApiKeysEnabled   bool `json:"api_keys_enabled"`   // Allow API key authentication via Authorization: Bearer header.
	Tasks            struct {
		PeriodicUpdateChannels bool `json:"periodic_update_channels"` // Enable periodic channel updates - can cause disks to spin up as it checks profile images.
	} `json:"tasks"`
	// Notifications preserves legacy config.json notifications during migration.
	// Deprecated: notifications are now stored in the database.
	Notifications *LegacyNotification `json:"notifications,omitempty"`
}

// LegacyNotification is the old config.json notification format used before
// the database-backed notification system. It is only used for migration.
type LegacyNotification struct {
	VideoSuccessWebhookUrl string `json:"video_success_webhook_url"`
	VideoSuccessTemplate   string `json:"video_success_template"`
	VideoSuccessEnabled    bool   `json:"video_success_enabled"`
	LiveSuccessWebhookUrl  string `json:"live_success_webhook_url"`
	LiveSuccessTemplate    string `json:"live_success_template"`
	LiveSuccessEnabled     bool   `json:"live_success_enabled"`
	ErrorWebhookUrl        string `json:"error_webhook_url"`
	ErrorTemplate          string `json:"error_template"`
	ErrorEnabled           bool   `json:"error_enabled"`
	IsLiveWebhookUrl       string `json:"is_live_webhook_url"`
	IsLiveTemplate         string `json:"is_live_template"`
	IsLiveEnabled          bool   `json:"is_live_enabled"`
}

// ValidateConfig checks configuration values that are used to build external
// tool arguments or URLs. It is called for API updates and should keep
// legitimate customization working while rejecting command-execution options.
func ValidateConfig(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}
	if cfg.LiveCheckInterval <= 0 {
		return fmt.Errorf("live_check_interval_seconds must be greater than 0")
	}
	if cfg.VideoCheckInterval <= 0 {
		return fmt.Errorf("video_check_interval_minutes must be greater than 0")
	}
	if cfg.LogRetentionDays < 0 {
		return fmt.Errorf("log_retention_days must not be negative")
	}
	if err := validateYtDlpArgs(cfg.Parameters.YtDlpVideo); err != nil {
		return err
	}
	for i, proxy := range cfg.Livestream.Proxies {
		u, err := url.Parse(strings.TrimSpace(proxy.URL))
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("livestream proxies[%d].url is invalid", i)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" && scheme != "socks5" && scheme != "socks5h" {
			return fmt.Errorf("livestream proxies[%d].url has unsupported scheme %q", i, u.Scheme)
		}
		if strings.ContainsAny(proxy.Header, "\r\n") {
			return fmt.Errorf("livestream proxies[%d].header contains invalid characters", i)
		}
	}
	return nil
}

// SensitiveSettingsChanged reports whether an update touches fields that can
// alter command execution paths, storage layout, network behavior, or secrets.
// API keys need config:admin (not just config:write) to change these.
func SensitiveSettingsChanged(oldCfg, newCfg *Config) bool {
	if oldCfg == nil || newCfg == nil {
		return true
	}
	if oldCfg.Parameters != newCfg.Parameters || oldCfg.StorageTemplates != newCfg.StorageTemplates {
		return true
	}
	if oldCfg.RegistrationEnabled != newCfg.RegistrationEnabled || oldCfg.ApiKeysEnabled != newCfg.ApiKeysEnabled {
		return true
	}
	if oldCfg.Livestream.ProxyEnabled != newCfg.Livestream.ProxyEnabled ||
		oldCfg.Livestream.ProxyParameters != newCfg.Livestream.ProxyParameters ||
		!stringSlicesEqual(oldCfg.Livestream.ProxyWhitelist, newCfg.Livestream.ProxyWhitelist) ||
		!proxySlicesEqual(oldCfg.Livestream.Proxies, newCfg.Livestream.Proxies) {
		return true
	}
	if (oldCfg.Notifications == nil) != (newCfg.Notifications == nil) {
		return true
	}
	if oldCfg.Notifications != nil && *oldCfg.Notifications != *newCfg.Notifications {
		return true
	}
	return false
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func proxySlicesEqual(a, b []ProxyListItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func validateYtDlpArgs(args string) error {
	dangerousPrefixes := []string{
		"--exec", "--config-location", "--config-locations", "--load-info-json",
		"--batch-file", "--cookies", "--cookies-from-browser", "--plugin-dirs",
		"--ffmpeg-location", "--download-archive", "--alias", "--update",
		"--output", "--paths", "--print-to-file", "--write-info-json",
	}
	optionMatches := func(arg, prefix string) bool {
		return arg == prefix || strings.HasPrefix(arg, prefix+"=") ||
			strings.HasPrefix(arg, prefix+" ") || strings.HasPrefix(arg, prefix+"\t")
	}
	for _, raw := range strings.Split(args, ",") {
		arg := strings.TrimSpace(raw)
		if arg == "" {
			continue
		}
		switch {
		case optionMatches(arg, "-o") || strings.HasPrefix(arg, "-o") || strings.HasPrefix(arg, "-P"):
			return fmt.Errorf("yt_dlp_video contains unsupported output/path option %q", arg)
		case optionMatches(arg, "-a") || strings.HasPrefix(arg, "-a"):
			return fmt.Errorf("yt_dlp_video contains unsupported batch option %q", arg)
		case strings.HasPrefix(arg, "--exec"):
			return fmt.Errorf("yt_dlp_video contains unsupported execution option %q", arg)
		}
		for _, prefix := range dangerousPrefixes {
			if optionMatches(arg, prefix) {
				return fmt.Errorf("yt_dlp_video contains unsupported option %q", arg)
			}
		}
	}
	return nil
}

// ReadLegacyNotifications reads the old config.json and returns any legacy notification settings.
// Returns nil if the config file doesn't exist or has no configured webhook URLs.
func ReadLegacyNotifications() *LegacyNotification {
	env := GetEnvConfig()
	path := env.ConfigDir + "/config.json"

	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	var cfg Config
	cfg.SetDefaults()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil
	}

	if cfg.Notifications == nil {
		return nil
	}

	n := cfg.Notifications
	// Only return if at least one webhook URL was configured
	if n.VideoSuccessWebhookUrl == "" && n.LiveSuccessWebhookUrl == "" && n.ErrorWebhookUrl == "" && n.IsLiveWebhookUrl == "" {
		return nil
	}

	return n
}

// StorageTemplate defines folder and file naming patterns.
type StorageTemplate struct {
	FolderTemplate        string `json:"folder_template"`
	FileTemplate          string `json:"file_template"`
	ChannelFolderTemplate string `json:"channel_folder_template"` // Template for channel-level directory naming. Available variables: {{channel}}, {{channel_id}}, {{channel_display_name}}.
}

// ProxyListItem defines a single proxy and optional header.
type ProxyListItem struct {
	URL       string          `json:"url" validate:"required,min=1"`        // URL of the proxy server.
	Header    string          `json:"header"`                               // Optional header to send with the proxy request.
	ProxyType utils.ProxyType `json:"proxy_type" validate:"required,min=1"` // Type of proxy to use.
}

var (
	instance     *Config      // in-memory singleton
	configFile   string       // path to JSON file
	onceInit     sync.Once    // ensures Init runs only once
	configMutex  sync.RWMutex // guards instance
	initialError error        // error encountered during Init
)

// Init loads the configuration from the given file path exactly once.
// If the file does not exist, it will be created with default values.
// If new fields are added, the file will be rewritten to include them.
func Init() (*Config, error) {
	env := GetEnvConfig()
	configFile = env.ConfigDir + "/config.json"
	onceInit.Do(func() {
		cfg := &Config{}
		cfg.SetDefaults()

		// Attempt to read existing file
		data, err := os.ReadFile(configFile)
		if err == nil {
			// Unmarshal existing values over defaults
			if err = json.Unmarshal(data, cfg); err != nil {
				initialError = err
				return
			}
			// Rewrite to include any new defaults
			if err = saveConfigUnsafe(cfg); err != nil {
				initialError = err
				return
			}
		} else if os.IsNotExist(err) {
			// Create new file with defaults
			if err = saveConfigUnsafe(cfg); err != nil {
				initialError = err
				return
			}
		} else {
			initialError = err
			return
		}

		instance = cfg
	})
	return instance, initialError
}

// Get reads the latest configuration from disk each time it is called.
// Init must be called beforehand to ensure the config file path is set.
func Get() *Config {
	configMutex.RLock()
	defer configMutex.RUnlock()

	data, err := os.ReadFile(configFile)
	if err != nil {
		return instance
	}

	cfg := &Config{}
	cfg.SetDefaults()
	if err := json.Unmarshal(data, cfg); err != nil {
		return instance
	}

	return cfg
}

// UpdateConfig replaces the in-memory config and persists it to disk.
func UpdateConfig(newCfg *Config) error {
	configMutex.Lock()
	defer configMutex.Unlock()
	if err := saveConfigUnsafe(newCfg); err != nil {
		return err
	}
	instance = newCfg
	return nil
}

// saveConfigUnsafe writes the given config struct to disk in JSON format.
func saveConfigUnsafe(cfg *Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(configFile, data, 0600); err != nil {
		return err
	}
	if err := os.Chmod(configFile, 0600); err != nil {
		log.Warn().Err(err).Str("path", configFile).Msg("failed to enforce config file permissions")
	}
	return nil
}

// SetDefaults initializes all fields of Config to their default values.
func (c *Config) SetDefaults() {
	c.LiveCheckInterval = 300
	c.VideoCheckInterval = 180
	c.RegistrationEnabled = false
	c.Parameters.TwitchToken = ""
	c.Parameters.VideoConvert = "-c:v copy -c:a copy"
	c.Parameters.ChatRender = "-h 1440 -w 340 --framerate 30 --font Inter --font-size 13"
	c.Parameters.YtDlpVideo = ""

	c.Archive.SaveAsHls = false
	c.Archive.GenerateSpriteThumbnails = true
	c.Archive.GenerateNFOFiles = true
	c.Archive.StorageCheckEnabled = true
	c.Archive.TempDirWarningThresholdGB = 50
	c.Archive.TempDirCriticalThresholdGB = 5

	// storage templates
	c.StorageTemplates.FolderTemplate = "{{date}}-{{id}}-{{type}}-{{uuid}}"
	c.StorageTemplates.FileTemplate = "{{id}}"
	c.StorageTemplates.ChannelFolderTemplate = "{{channel}}"

	// livestream proxies
	c.Livestream.Proxies = []ProxyListItem{
		{URL: "https://eu.luminous.dev", Header: "", ProxyType: utils.ProxyTypeTwitchHLS},
	}
	c.Livestream.ProxyEnabled = false
	c.Livestream.ProxyParameters = "%3Fplayer%3Dtwitchweb%26type%3Dany%26allow_source%3Dtrue%26allow_audio_only%3Dtrue%26allow_spectre%3Dfalse%26fast_bread%3Dtrue"
	c.Livestream.ProxyWhitelist = []string{}

	c.LogRetentionDays = 30

	// API keys are enabled by default; admins still need to mint a key
	// before any external client can authenticate.
	c.ApiKeysEnabled = true

	c.Tasks.PeriodicUpdateChannels = true

	// experimental features
	c.Experimental.BetterLiveStreamDetectionAndCleanup = false
}
