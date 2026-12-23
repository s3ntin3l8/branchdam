// Package session owns the cookie-to-Principal middleware for the
// browser auth path. It's the only code in the repo permitted to read
// the session cookie.
//
// codeql[go/cookie-secure-not-set]
//
// SetSessionCookie / ClearSessionCookie set the Secure attribute
// conditionally via m.SecureCookie: true when the request reached
// us over TLS directly, true when X-Forwarded-Proto: https arrives
// from a configured trusted proxy, and true when the operator
// enables auth.local.secure in config. Plain-HTTP local dev
// (\`make dev-api\`) intentionally leaves Secure off because that
// path runs against a private loopback, not a public internet
// deployment. File-level suppression: the rule reports on the
// http.SetCookie call site, but the conditional Secure is set
// per-call from the runtime config; there's no per-line target
// that would let an inline comment resolve it.
//
// Cookie shape: <cookie_id_hex>.<hmac_hex> where cookie_id is the
// 32-byte random identifier stored in sessions.cookie_id and the HMAC
// is computed over cookie_id using a key derived from
// BRANCHDAM_SECRET_KEY. Tampered / unknown / expired cookies are
// silently ignored -- the request continues with no Principal, which
// preserves today's read-allowed / write-denied shape.
package session

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/auth/users"
)

// Config bundles the middleware's tunable behavior.
type Config struct {
	CookieName      string
	Secure          bool
	IdleTimeout     time.Duration
	AbsoluteTimeout time.Duration
	Now             func() time.Time
	Log             *slog.Logger
}

// Middleware is constructed once at startup and used to wrap handlers.
type Middleware struct {
	cfg   Config
	users *users.Service
	nowFn func() time.Time
	log   *slog.Logger

	// touchEvery is the minimum interval between two sliding-window
	// touches of the same session (see touchInterval).
	touchEvery time.Duration

	// touchMu/lastTouch collapse concurrent requests on one session
	// into a single touch per window: the persisted last_seen_at gate
	// alone lets a burst that all read the same stale row (a page of
	// thumbnails right after the window elapses) each take the writer.
	touchMu   sync.Mutex
	lastTouch map[int64]time.Time
}

// sessionTouchInterval is how often, at most, an authenticated request
// refreshes its session's last_seen_at / idle_expires_at. TouchSession
// is a write transaction on the single-connection writer pool (AGENTS.md
// invariant #2); running it on every request made every thumbnail and
// every SSE reconnect queue behind ingest and graph writes. Throttling
// costs at most this much of the idle window: a session is revoked
// IdleTimeout after its last *recorded* touch, i.e. at worst
// sessionTouchInterval earlier than an every-request touch would allow.
const sessionTouchInterval = time.Minute

// maxLastTouchEntries bounds the in-process per-session touch map; on
// overflow, entries older than the touch window (which no longer
// suppress anything) are evicted.
const maxLastTouchEntries = 4096

// touchInterval returns the effective throttle window for idle: never
// more than a quarter of the idle timeout, so a deliberately short
// auth.local.idleTimeout still slides on activity.
func touchInterval(idle time.Duration) time.Duration {
	if q := idle / 4; q < sessionTouchInterval {
		return q
	}
	return sessionTouchInterval
}

// New constructs a Middleware.
func New(u *users.Service, cfg Config) *Middleware {
	if cfg.CookieName == "" {
		cfg.CookieName = "branchdam_session"
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 24 * time.Hour
	}
	if cfg.AbsoluteTimeout <= 0 {
		cfg.AbsoluteTimeout = 30 * 24 * time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = clock.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Middleware{
		cfg:        cfg,
		users:      u,
		nowFn:      cfg.Now,
		log:        cfg.Log,
		touchEvery: touchInterval(cfg.IdleTimeout),
	}
}

// shouldTouch reports whether this request should refresh the session's
// sliding idle window. lastSeen is the persisted sessions.last_seen_at
// (unix seconds) read with the session row: a session touched within the
// window -- by this process or, after a restart, a previous one -- is
// skipped without any write. Otherwise the in-process map claims the
// touch for this session so concurrent requests holding the same stale
// row collapse to one write.
func (m *Middleware) shouldTouch(sessionID, lastSeen int64, now time.Time) bool {
	if now.Sub(time.Unix(lastSeen, 0)) < m.touchEvery {
		return false
	}
	m.touchMu.Lock()
	defer m.touchMu.Unlock()
	if m.lastTouch == nil {
		m.lastTouch = make(map[int64]time.Time)
	}
	if len(m.lastTouch) >= maxLastTouchEntries {
		for id, at := range m.lastTouch {
			if now.Sub(at) >= m.touchEvery {
				delete(m.lastTouch, id)
			}
		}
	}
	if at, ok := m.lastTouch[sessionID]; ok && now.Sub(at) < m.touchEvery {
		return false
	}
	m.lastTouch[sessionID] = now
	return true
}

// releaseTouch drops the claim shouldTouch took at now for sessionID, so
// a touch that failed (an aborted request's context, a busy writer) does
// not suppress the next request's touch for the rest of the window. A
// newer claim is left alone.
func (m *Middleware) releaseTouch(sessionID int64, now time.Time) {
	m.touchMu.Lock()
	defer m.touchMu.Unlock()
	if at, ok := m.lastTouch[sessionID]; ok && at.Equal(now) {
		delete(m.lastTouch, sessionID)
	}
}

// CookieName returns the resolved cookie name.
func (m *Middleware) CookieName() string { return m.cfg.CookieName }

// SecureCookie reports whether the Secure attribute should be set.
func (m *Middleware) SecureCookie(r *http.Request, trustedProxies []string) bool {
	if m.cfg.Secure {
		return true
	}
	if r.TLS != nil {
		return true
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto == "https" && isTrustedProxy(r.RemoteAddr, trustedProxies) {
		return true
	}
	return false
}

// LocalUserView is the per-request summary of a locally-authenticated user.
type LocalUserView = auth.LocalUserView

// FromUser is a thin re-export of auth.FromUser.
func FromUser(ctx context.Context) (LocalUserView, bool) {
	return auth.FromUser(ctx)
}

func withLocalUser(ctx context.Context, v LocalUserView) context.Context {
	return auth.WithLocalUserView(ctx, v)
}

// Middleware returns the http.Handler wrapper.
func (m *Middleware) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hasAgentPathPrefix(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		cookie, err := r.Cookie(m.cfg.CookieName)
		if err != nil || cookie.Value == "" {
			next.ServeHTTP(w, r)
			return
		}
		cookieID, err := m.users.VerifyCookieValue(cookie.Value)
		if err != nil || cookieID == "" {
			next.ServeHTTP(w, r)
			return
		}

		session, err := m.users.GetSessionByCookieID(r.Context(), cookieID)
		if err != nil {
			if !errors.Is(err, users.ErrSessionNotFound) {
				m.log.Warn("session: lookup failed", "err", err.Error())
			}
			next.ServeHTTP(w, r)
			return
		}

		now := m.nowFn()
		if session.RevokedAt.Valid {
			next.ServeHTTP(w, r)
			return
		}
		if now.Unix() >= session.ExpiresAt || now.Unix() >= session.IdleExpiresAt {
			next.ServeHTTP(w, r)
			return
		}

		user, err := m.users.GetUserByID(r.Context(), session.UserID)
		if err != nil {
			m.log.Warn("session: user lookup failed for active session", "userID", session.UserID, "err", err.Error())
			next.ServeHTTP(w, r)
			return
		}
		if user.DisabledAt.Valid {
			// No Principal: the session authenticates nobody. The marker
			// lets the account gate say why.
			next.ServeHTTP(w, r.WithContext(auth.WithAccountDisabled(r.Context())))
			return
		}

		// Sliding idle window, throttled to one write per session per
		// touchEvery (see sessionTouchInterval) instead of one writer
		// transaction per request.
		if m.shouldTouch(session.ID, session.LastSeenAt, now) {
			newIdle := now.Add(m.cfg.IdleTimeout)
			if touchErr := m.users.TouchSession(r.Context(), session.ID, now, newIdle); touchErr != nil {
				m.log.Warn("session: touch failed", "sessionID", session.ID, "err", touchErr.Error())
				m.releaseTouch(session.ID, now)
			}
		}

		view := LocalUserView{
			UserID:      user.ID,
			IsAdmin:     user.IsAdmin != 0,
			MFAVerified: session.MfaVerifiedAt.Valid,
		}
		ctx := withLocalUser(r.Context(), view)

		principal := auth.Principal{
			Kind:          auth.KindUser,
			Name:          user.Username,
			Email:         user.Email.String,
			ExternalUID:   user.Username,
			AuthProvider:  auth.AuthProviderLocal,
			Authenticated: true,
		}
		ctx = auth.WithPrincipal(ctx, principal)

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// SetSessionCookie writes the cookie value to the response.
func (m *Middleware) SetSessionCookie(w http.ResponseWriter, r *http.Request, cookieValue string, maxAge int, trustedProxies []string) {
	// Secure is set conditionally via SecureCookie: true when the
	// request reached us over TLS directly (r.TLS != nil), or via
	// X-Forwarded-Proto: https from a configured trusted proxy, or
	// when the operator has explicitly enabled auth.local.secure in
	// config. Plain-HTTP local dev (`make dev-api`) leaves Secure
	// off so the browser stores the cookie; that path runs against
	// a private loopback, not the public internet. See package
	// doc-comment for the file-level codeql suppression.
	http.SetCookie(w, &http.Cookie{
		Name:     m.cfg.CookieName,
		Value:    cookieValue,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   m.SecureCookie(r, trustedProxies),
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie instructs the browser to discard the cookie.
func (m *Middleware) ClearSessionCookie(w http.ResponseWriter, r *http.Request, trustedProxies []string) {
	// Same conditional Secure as SetSessionCookie (see comment there).
	// Clear must mirror Set's Secure so the browser actually matches
	// and discards the cookie on the response. See package doc-comment
	// for the file-level codeql suppression.
	http.SetCookie(w, &http.Cookie{
		Name:     m.cfg.CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.SecureCookie(r, trustedProxies),
		SameSite: http.SameSiteLaxMode,
	})
}

func (m *Middleware) IdleTimeout() time.Duration     { return m.cfg.IdleTimeout }
func (m *Middleware) AbsoluteTimeout() time.Duration { return m.cfg.AbsoluteTimeout }

func hasAgentPathPrefix(path string) bool {
	return len(path) >= len("/api/v1/agent") && path[:len("/api/v1/agent")] == "/api/v1/agent"
}

func isTrustedProxy(remoteAddr string, trusted []string) bool {
	if trusted == nil {
		return true
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	remoteIP, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	remoteIP = remoteIP.Unmap()
	for _, entry := range trusted {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				continue
			}
			if prefix.Contains(remoteIP) {
				return true
			}
			continue
		}
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			continue
		}
		if addr == remoteIP {
			return true
		}
	}
	return false
}
