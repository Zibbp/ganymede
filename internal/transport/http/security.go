package http

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/rs/zerolog/log"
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
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob: http: https:; media-src 'self' blob: http: https:; connect-src 'self' http: https: ws: wss:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline' 'unsafe-eval' https://www.gstatic.com http://www.gstatic.com; font-src 'self' data:; frame-ancestors 'none'; object-src 'none'; base-uri 'self'")
		if isSecureRequest(c.Request()) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		return next(c)
	}
}

// rewriteSecureResponseCookies rewrites the scs session cookie on HTTPS
// responses to a host-only, Secure __Host- prefixed cookie so a sibling
// subdomain cannot overwrite it via cookie tossing.
func rewriteSecureResponseCookies(h http.Header) {
	headers := h.Values("Set-Cookie")
	if len(headers) == 0 {
		return
	}
	h.Del("Set-Cookie")
	for _, raw := range headers {
		if strings.HasPrefix(raw, "session=") {
			raw = "__Host-session=" + strings.TrimPrefix(raw, "session=")
			lower := strings.ToLower(raw)
			if !strings.Contains(lower, "; secure") {
				raw += "; Secure"
			}
		}
		h.Add("Set-Cookie", raw)
	}
}

// cookieSecurityRequestMiddleware maps __Host-session cookies to scs's
// configured session cookie name on secure requests. Plain HTTP
// development/local deployments continue using the unprefixed cookie.
func cookieSecurityRequestMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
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
		return next(c)
	}
}

// cookieSecurityResponseMiddleware registers the Set-Cookie rewriting hook
// after the session middleware's own Before hook so the session cookie is
// committed before it is rewritten. No ResponseWriter wrapper is needed,
// preserving streaming, hijacking, and file-serving behavior.
func cookieSecurityResponseMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if isSecureRequest(c.Request()) {
			c.Response().Before(func() {
				rewriteSecureResponseCookies(c.Response().Header())
			})
		}
		return next(c)
	}
}

func parseTrustedProxyRanges(raw string) []*net.IPNet {
	var ranges []*net.IPNet
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			_, ipNet, err := net.ParseCIDR(entry)
			if err != nil {
				log.Warn().Err(err).Str("entry", entry).Msg("ignoring invalid TRUSTED_PROXIES CIDR")
				continue
			}
			ranges = append(ranges, ipNet)
			continue
		}
		ip := net.ParseIP(entry)
		if ip == nil {
			log.Warn().Str("entry", entry).Msg("ignoring invalid TRUSTED_PROXIES address")
			continue
		}
		bits := 128
		if ip4 := ip.To4(); ip4 != nil {
			ip = ip4
			bits = 32
		}
		ranges = append(ranges, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return ranges
}

// configureTrustedProxies enables X-Forwarded-For extraction only for the
// explicitly configured proxy addresses, preserving direct socket-peer
// identity for all other requests.
func configureTrustedProxies(e *echo.Echo, raw string) {
	ranges := parseTrustedProxyRanges(raw)
	if len(ranges) == 0 {
		e.IPExtractor = echo.ExtractIPDirect()
		return
	}
	options := []echo.TrustOption{
		echo.TrustLoopback(false),
		echo.TrustLinkLocal(false),
		echo.TrustPrivateNet(false),
	}
	for _, ipNet := range ranges {
		options = append(options, echo.TrustIPRange(ipNet))
	}
	e.IPExtractor = echo.ExtractIPFromXFFHeader(options...)
}

// rateLimiter is a small in-memory fixed-window limiter keyed by client IP or
// an explicit key. Each server instance owns its own limiters.
const maxTrackedClients = 10000

type rateLimiter struct {
	mu          sync.Mutex
	entries     map[string]*rateWindow
	limit       int
	window      time.Duration
	nextCleanup time.Time
	maxEntries  int
}

type rateWindow struct {
	count int
	reset time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		entries:    make(map[string]*rateWindow),
		limit:      limit,
		window:     window,
		maxEntries: maxTrackedClients,
	}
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
	if l.nextCleanup.IsZero() || now.After(l.nextCleanup) {
		for k, w := range l.entries {
			if !now.Before(w.reset) {
				delete(l.entries, k)
			}
		}
		l.nextCleanup = now.Add(l.window)
	}
	w, ok := l.entries[key]
	if !ok || now.After(w.reset) {
		if !ok && len(l.entries) >= l.maxEntries {
			// Bounded work: evict one entry instead of scanning the map on
			// every new key once the cardinality limit is reached.
			for evictKey := range l.entries {
				delete(l.entries, evictKey)
				break
			}
		}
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
	mu          sync.Mutex
	seen        map[string]time.Time
	window      time.Duration
	nextCleanup time.Time
	maxEntries  int
}

func newViewTracker(window time.Duration) *viewTracker {
	return &viewTracker{
		seen:       make(map[string]time.Time),
		window:     window,
		maxEntries: maxTrackedClients,
	}
}

func (v *viewTracker) allow(key string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now()
	if v.nextCleanup.IsZero() || now.After(v.nextCleanup) {
		for k, t := range v.seen {
			if now.Sub(t) >= v.window {
				delete(v.seen, k)
			}
		}
		v.nextCleanup = now.Add(v.window)
	}
	if t, ok := v.seen[key]; ok && now.Sub(t) < v.window {
		return false
	}
	if _, exists := v.seen[key]; !exists && len(v.seen) >= v.maxEntries {
		// Bound cardinality even under UUID spam; evicting one entry keeps the
		// tracking map from growing without scanning on every request.
		for evictKey := range v.seen {
			delete(v.seen, evictKey)
			break
		}
	}
	v.seen[key] = now
	return true
}

func (v *viewTracker) release(key string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.seen, key)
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
