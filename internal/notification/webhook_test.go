package notification

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateWebhookURLRejectsInternalTargets(t *testing.T) {
	urls := []string{
		"",
		"not-a-url",
		"file:///etc/passwd",
		"ftp://example.com/hook",
		"http://localhost/hook",
		"http://foo.localhost/hook",
		"http://127.0.0.1/hook",
		"http://[::1]/hook",
		"http://10.0.0.5/hook",
		"http://172.16.0.1/hook",
		"http://192.168.1.1/hook",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.64.0.1/hook",
		"http://198.18.0.1/hook",
	}
	for _, raw := range urls {
		t.Run(raw, func(t *testing.T) {
			require.Error(t, ValidateWebhookURL(raw))
		})
	}
}

func TestValidateWebhookURLAcceptsPublicTargets(t *testing.T) {
	for _, raw := range []string{
		"https://discord.com/api/webhooks/123/abc",
		"http://example.com/hook",
		"https://8.8.8.8/hook",
	} {
		t.Run(raw, func(t *testing.T) {
			require.NoError(t, ValidateWebhookURL(raw))
		})
	}
}

func TestValidateWebhookURLPrivateOverride(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NOTIFICATION_URLS", "true")
	require.NoError(t, ValidateWebhookURL("http://127.0.0.1:8000/hook"))
	require.NoError(t, ValidateWebhookURL("http://localhost:8000/hook"))
}

func TestIsDisallowedNotificationIP(t *testing.T) {
	require.True(t, isDisallowedNotificationIP(nil))
	require.True(t, isDisallowedNotificationIP([]byte{127, 0, 0, 1}))
	require.False(t, isDisallowedNotificationIP([]byte{8, 8, 8, 8}))
}

func TestSanitizeNotificationErrorRemovesURLSecret(t *testing.T) {
	raw := errors.New("dial failed")
	err := sanitizeNotificationError(&url.Error{
		Op:  "Post",
		URL: "https://discord.com/api/webhooks/1/secret-token",
		Err: raw,
	})
	require.NotNil(t, err)
	require.False(t, strings.Contains(err.Error(), "secret-token"))
	require.False(t, strings.Contains(err.Error(), "discord.com"))
}
