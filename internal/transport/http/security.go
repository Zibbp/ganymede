package http

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
)

func isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// securityHeadersMiddleware adds baseline browser hardening headers to every
// API/media/frontend response handled by Echo.
func securityHeadersMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		h := c.Response().Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob: http: https:; media-src 'self' blob: http: https:; connect-src 'self' http: https: ws: wss:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline' 'unsafe-eval'; font-src 'self' data:; frame-ancestors 'none'; object-src 'none'; base-uri 'self'")
		if isSecureRequest(c.Request()) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		return next(c)
	}
}

// cookieSecurityWriter rewrites the scs session cookie on HTTPS requests to a
// host-only, Secure __Host- prefixed cookie so a sibling subdomain cannot
// overwrite it via cookie tossing.
type cookieSecurityWriter struct {
	http.ResponseWriter
	secure      bool
	wroteHeader bool
}

func (w *cookieSecurityWriter) rewriteCookies() {
	if !w.secure {
		return
	}
	headers := w.Header().Values("Set-Cookie")
	if len(headers) == 0 {
		return
	}
	w.Header().Del("Set-Cookie")
	for _, raw := range headers {
		if strings.HasPrefix(raw, "session=") {
			raw = "__Host-session=" + strings.TrimPrefix(raw, "session=")
			lower := strings.ToLower(raw)
			if !strings.Contains(lower, "; secure") {
				raw += "; Secure"
			}
		}
		w.Header().Add("Set-Cookie", raw)
	}
}

func (w *cookieSecurityWriter) WriteHeader(statusCode int) {
	if !w.wroteHeader {
		w.rewriteCookies()
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *cookieSecurityWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.rewriteCookies()
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *cookieSecurityWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *cookieSecurityWriter) Flush() {
	if !w.wroteHeader {
		w.rewriteCookies()
		w.wroteHeader = true
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *cookieSecurityWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

func (w *cookieSecurityWriter) Push(target string, opts *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, opts)
	}
	return http.ErrNotSupported
}

// cookieSecurityMiddleware maps __Host-session cookies to scs's configured
// session cookie name on secure requests and marks the Set-Cookie header
// Secure. Plain HTTP development/local deployments continue using the
// unprefixed cookie so behavior is unchanged there.
func cookieSecurityMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		req := c.Request()
		if !isSecureRequest(req) {
			return next(c)
		}
		if rawCookie := req.Header.Get("Cookie"); rawCookie != "" {
			parts := strings.Split(rawCookie, ";")
			rewritten := make([]string, 0, len(parts))
			var hostSession, legacySession string
			var hasHostSession, hasLegacySession bool
			for _, part := range parts {
				trimmed := strings.TrimSpace(part)
				if trimmed == "" {
					continue
				}
				name, value, found := strings.Cut(trimmed, "=")
				if !found {
					rewritten = append(rewritten, trimmed)
					continue
				}
				switch name {
				case "__Host-session":
					if !hasHostSession {
						hostSession = value
						hasHostSession = true
					}
				case "session":
					if !hasLegacySession {
						legacySession = value
						hasLegacySession = true
					}
				default:
					rewritten = append(rewritten, trimmed)
				}
			}
			// Prefer the host-only __Host-session cookie over a possibly
			// subdomain-tossed legacy "session" cookie.
			if hasHostSession {
				rewritten = append(rewritten, "session="+hostSession)
			} else if hasLegacySession {
				rewritten = append(rewritten, "session="+legacySession)
			}
			req.Header.Set("Cookie", strings.Join(rewritten, "; "))
		}
		c.Response().Writer = &cookieSecurityWriter{ResponseWriter: c.Response().Writer, secure: true}
		return next(c)
	}
}

// rateLimiter is a small in-memory fixed-window limiter keyed by client IP or
// an explicit key. Each server instance owns its own limiters.
type rateLimiter struct {
	mu      sync.Mutex
	entries map[string]*rateWindow
	limit   int
	window  time.Duration
}

type rateWindow struct {
	count int
	reset time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{entries: make(map[string]*rateWindow), limit: limit, window: window}
}

func (l *rateLimiter) allow(key string) bool {
	return l.add(key, true)
}

func (l *rateLimiter) isBlocked(key string) bool {
	return !l.add(key, false)
}

func (l *rateLimiter) record(key string) {
	l.add(key, true)
}

func (l *rateLimiter) add(key string, increment bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.entries) > 10000 {
		for k, w := range l.entries {
			if now.After(w.reset) {
				delete(l.entries, k)
			}
		}
	}
	w, ok := l.entries[key]
	if !ok || now.After(w.reset) {
		w = &rateWindow{reset: now.Add(l.window)}
		l.entries[key] = w
	}
	if w.count >= l.limit {
		return false
	}
	if increment {
		w.count++
	}
	return true
}

func rateLimitMiddleware(limiter *rateLimiter) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			key := clientRateLimitKey(c)
			if !limiter.allow(key) {
				return ErrorResponse(c, http.StatusTooManyRequests, "too many requests, try again shortly")
			}
			return next(c)
		}
	}
}

var apiKeyFailureLimiter = newRateLimiter(120, time.Minute)

func clientRateLimitKey(c echo.Context) string {
	ip := c.RealIP()
	if ip == "" {
		ip = c.Request().RemoteAddr
	}
	return ip
}

// optionalLoginMiddleware enforces REQUIRE_LOGIN/FORCE_LOGIN on server-rendered
// API/media reads when enabled. It is a no-op by default.
// viewTracker debounces view-count increments per client/video pair so the
// unauthenticated playback-start endpoint cannot be looped to inflate counts.
type viewTracker struct {
	mu     sync.Mutex
	seen   map[string]time.Time
	window time.Duration
}

func newViewTracker(window time.Duration) *viewTracker {
	return &viewTracker{seen: make(map[string]time.Time), window: window}
}

func (v *viewTracker) allow(key string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now()
	if len(v.seen) > 10000 {
		for k, t := range v.seen {
			if now.Sub(t) > v.window {
				delete(v.seen, k)
			}
		}
	}
	if t, ok := v.seen[key]; ok && now.Sub(t) < v.window {
		return false
	}
	v.seen[key] = now
	return true
}

var playbackViewTracker = newViewTracker(10 * time.Minute)

func optionalLoginMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if !requireLoginEnabled {
			return next(c)
		}
		return AuthAPIKeyOrSessionMiddleware(next)(c)
	}
}
