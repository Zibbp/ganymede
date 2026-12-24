package http

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/config"
)

func TestStaticFileHandlerSafety(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "video.mp4"), []byte("media"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".hidden"), []byte("secret"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "link.txt")))
	require.NoError(t, os.Mkdir(filepath.Join(root, "sub"), 0o755))

	e := echo.New()
	h := &Handler{}
	e.GET("/media/*", h.staticFileHandler(root, "/media"))

	t.Run("serves regular file", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/media/video.mp4", nil)
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "media", rec.Body.String())
		require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	})

	for _, path := range []string{
		"/media/",
		"/media/sub/",
		"/media/.hidden",
		"/media/link.txt",
		"/media/../secret.txt",
	} {
		t.Run("rejects "+path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, path, nil)
			if path == "/media/../secret.txt" {
				// Use a raw path that httptest's URL cleaner will not collapse.
				req.URL.Path = path
			}
			e.ServeHTTP(rec, req)
			require.NotEqual(t, http.StatusOK, rec.Code)
		})
	}
}

func TestParseCORSOrigins(t *testing.T) {
	origins := parseCORSOrigins("http://localhost:3000, https://Example.com/ , invalid, ftp://nope")
	_, ok := origins["http://localhost:3000"]
	require.True(t, ok)
	_, ok = origins["https://example.com"]
	require.True(t, ok)
	require.Len(t, origins, 2)
}

func TestViewTrackerDebounces(t *testing.T) {
	tracker := newViewTracker(time.Minute)
	require.True(t, tracker.allow("client:video"))
	require.False(t, tracker.allow("client:video"))
	require.True(t, tracker.allow("other:video"))
}

func TestCookieSecurityMiddlewareRewritesHTTPSRequest(t *testing.T) {
	e := echo.New()
	e.Use(cookieSecurityRequestMiddleware)
	e.Use(cookieSecurityResponseMiddleware)
	e.GET("/", func(c echo.Context) error {
		require.Equal(t, "session=from-host-cookie", c.Request().Header.Get("Cookie"))
		c.Response().Header().Set("Set-Cookie", "session=abc; Path=/; HttpOnly; SameSite=Lax")
		return c.NoContent(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Cookie", "session=attacker; __Host-session=from-host-cookie")
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Header().Get("Set-Cookie"), "__Host-session=abc;")
	require.Contains(t, rec.Header().Get("Set-Cookie"), "Secure")
}

func TestRedactConfigMasksSecrets(t *testing.T) {
	cfg := &config.Config{}
	cfg.SetDefaults()
	cfg.Parameters.TwitchToken = "token"
	cfg.Livestream.Proxies = []config.ProxyListItem{{URL: "https://proxy.example", Header: "X-Secret: abc"}}
	cfg.Notifications = &config.LegacyNotification{VideoSuccessWebhookUrl: "https://discord.com/api/webhooks/1/secret"}
	redacted := redactConfig(cfg)
	require.Equal(t, config.SecretMask, redacted.Parameters.TwitchToken)
	require.Equal(t, config.SecretMask, redacted.Livestream.Proxies[0].Header)
	require.Nil(t, redacted.Notifications)
	require.Equal(t, "token", cfg.Parameters.TwitchToken)
	require.Equal(t, "X-Secret: abc", cfg.Livestream.Proxies[0].Header)
}
