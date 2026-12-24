package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func validConfigForTest() *Config {
	cfg := &Config{}
	cfg.SetDefaults()
	return cfg
}

func TestValidateConfigRejectsDangerousYtDlpOptions(t *testing.T) {
	options := []string{
		"--exec=sh -c id",
		"--exec-before-download=sh -c id",
		"--config-location=/tmp/evil",
		"--load-info-json=/tmp/evil.json",
		"--batch-file=/tmp/urls.txt",
		"-a /tmp/urls.txt",
		"-o /tmp/out",
		"-P /tmp",
		"--paths /tmp",
		"--output=/tmp/out",
		"--cookies /tmp/cookies",
		"--plugin-dirs /tmp/plugins",
	}
	for _, option := range options {
		t.Run(option, func(t *testing.T) {
			cfg := validConfigForTest()
			cfg.Parameters.YtDlpVideo = option
			require.Error(t, ValidateConfig(cfg))
		})
	}
}

func TestValidateConfigAcceptsSafeSettings(t *testing.T) {
	cfg := validConfigForTest()
	cfg.Parameters.YtDlpVideo = "--no-part, --retries=3"
	require.NoError(t, ValidateConfig(cfg))
}

func TestValidateConfigRejectsInvalidProxySettings(t *testing.T) {
	t.Run("unsupported scheme", func(t *testing.T) {
		cfg := validConfigForTest()
		cfg.Livestream.Proxies = []ProxyListItem{{URL: "file:///etc/passwd", ProxyType: "http"}}
		require.Error(t, ValidateConfig(cfg))
	})
	t.Run("header newline", func(t *testing.T) {
		cfg := validConfigForTest()
		cfg.Livestream.Proxies = []ProxyListItem{{URL: "https://proxy.example", Header: "X-Test: ok\r\nInjected: 1", ProxyType: "http"}}
		require.Error(t, ValidateConfig(cfg))
	})
	t.Run("non-positive intervals", func(t *testing.T) {
		cfg := validConfigForTest()
		cfg.LiveCheckInterval = 0
		require.Error(t, ValidateConfig(cfg))
		cfg = validConfigForTest()
		cfg.VideoCheckInterval = -1
		require.Error(t, ValidateConfig(cfg))
	})
}

func TestSensitiveSettingsChanged(t *testing.T) {
	a := validConfigForTest()
	b := validConfigForTest()
	require.False(t, SensitiveSettingsChanged(a, b))

	b.Parameters.YtDlpVideo = "--no-part"
	require.True(t, SensitiveSettingsChanged(a, b))

	b = validConfigForTest()
	b.StorageTemplates.FolderTemplate = "{{id}}"
	require.True(t, SensitiveSettingsChanged(a, b))

	b = validConfigForTest()
	b.Livestream.Proxies = append([]ProxyListItem(nil), a.Livestream.Proxies...)
	b.Livestream.ProxyEnabled = true
	require.True(t, SensitiveSettingsChanged(a, b))

	b = validConfigForTest()
	b.RegistrationEnabled = !a.RegistrationEnabled
	require.True(t, SensitiveSettingsChanged(a, b))

	b = validConfigForTest()
	b.ApiKeysEnabled = !a.ApiKeysEnabled
	require.True(t, SensitiveSettingsChanged(a, b))

	b = validConfigForTest()
	b.LiveCheckInterval = a.LiveCheckInterval + 1
	require.False(t, SensitiveSettingsChanged(a, b))
}
