package http

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	e.GET("/media/*", h.staticFileHandler(root, "/media", false))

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

func TestStaticFileHandlerAllowsArchiveDotfiles(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "channel", ".NET_tutorial"), 0o755))
	videoPath := filepath.Join(root, "channel", ".NET_tutorial", ".NET_tutorial-video.mp4")
	require.NoError(t, os.WriteFile(videoPath, []byte("media"), 0o644))

	e := echo.New()
	h := &Handler{}
	e.GET("/media/*", h.staticFileHandler(root, "/media", true))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/media/channel/.NET_tutorial/.NET_tutorial-video.mp4", nil)
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "media", rec.Body.String())
	require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
}

func TestSecurityHeadersAllowGoogleCast(t *testing.T) {
	e := echo.New()
	e.Use(securityHeadersMiddleware)
	e.GET("/", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	sources := map[string]bool{}
	for _, directive := range strings.Split(rec.Header().Get("Content-Security-Policy"), ";") {
		fields := strings.Fields(strings.TrimSpace(directive))
		if len(fields) == 0 || fields[0] != "script-src" {
			continue
		}
		for _, source := range fields[1:] {
			sources[source] = true
		}
	}
	require.True(t, sources["'self'"])
	require.True(t, sources["https://www.gstatic.com"])
	require.True(t, sources["http://www.gstatic.com"])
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

func TestConfigureTrustedProxies(t *testing.T) {
	t.Run("direct peer by default ignores forwarding headers", func(t *testing.T) {
		e := echo.New()
		configureTrustedProxies(e, "")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "203.0.113.10:12345"
		req.Header.Set("X-Forwarded-For", "198.51.100.7")
		require.Equal(t, "203.0.113.10", e.IPExtractor(req))
	})

	t.Run("trusted proxy supplies client address", func(t *testing.T) {
		e := echo.New()
		configureTrustedProxies(e, "203.0.113.0/24")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "203.0.113.10:12345"
		req.Header.Set("X-Forwarded-For", "198.51.100.7, 203.0.113.10")
		require.Equal(t, "198.51.100.7", e.IPExtractor(req))
	})

	t.Run("untrusted peer cannot spoof forwarding header", func(t *testing.T) {
		e := echo.New()
		configureTrustedProxies(e, "203.0.113.0/24")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "192.0.2.20:12345"
		req.Header.Set("X-Forwarded-For", "198.51.100.7")
		require.Equal(t, "192.0.2.20", e.IPExtractor(req))
	})
}

func TestParseTrustedProxyRanges(t *testing.T) {
	ranges := parseTrustedProxyRanges("127.0.0.1, 10.0.0.0/8, not-an-ip, 2001:db8::/32")
	require.Len(t, ranges, 3)
	require.True(t, ranges[0].Contains(net.ParseIP("127.0.0.1")))
	require.True(t, ranges[1].Contains(net.ParseIP("10.2.3.4")))
	require.True(t, ranges[2].Contains(net.ParseIP("2001:db8::1")))
}

func TestBoundedTrackingMaps(t *testing.T) {
	limiter := newRateLimiter(100, time.Minute)
	limiter.maxEntries = 2
	for _, key := range []string{"a", "b", "c"} {
		require.True(t, limiter.allow(key))
	}
	require.LessOrEqual(t, len(limiter.entries), 2)

	tracker := newViewTracker(time.Minute)
	tracker.maxEntries = 2
	require.True(t, tracker.allow("a"))
	require.True(t, tracker.allow("b"))
	require.True(t, tracker.allow("c"))
	require.LessOrEqual(t, len(tracker.seen), 2)

	tracker.release("c")
	require.NotContains(t, tracker.seen, "c")
}
