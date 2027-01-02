package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Compile-time check: *sql.DB satisfies sqlcgen.DBTX.
var _ sqlcgen.DBTX = (*sql.DB)(nil)

// PATPrefix is the literal "bdam_pat_" prefix every minted token
// carries. Grep-able in logs and rotation tooling: an operator can
// `grep bdam_pat_ operator.log` to find every place a token leaked.
// The plaintext-after-prefix is base64-url, no padding, length
// ceil(32*4/3) = 43 chars, total length 51 chars including prefix.
const PATPrefix = "bdam_pat_"

// PAT token format constants -- a freshly minted plaintext looks like:
//
//	bdam_pat_<43 base64-url chars>
//
// The 43 chars encode 32 random bytes (256 bits) -- enough that a
// brute-force search against the SHA-256 lookup hash is not feasible
// regardless of pepper compromise. base64-url no-padding avoids
// reserved chars in URL paths / Authorization headers.
const (
	patRandomBytes     = 32
	patB64URLNoPadding = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
)

// PATLookupResult is what the Lookup callback returns for an
// authenticated token -- parallel shape to pairing.KeyLookupResult
// (issue #453 PR C). Kept distinct because the auth and pairing
// packages both define it; if a future PR wants one shared
// "LookupResult" shape it can be unified, but two fields and two
// different lookup tables doesn't justify the indirection yet.
type PATLookupResult struct {
	UserID int64
	Scopes []string
	// Username and Email are the owner's display fields, used for the
	// Principal's Name/Email. Empty Username falls back to "pat:<id>".
	Username string
	Email    string
	// IsAdmin is the owner's users.is_admin at lookup time. RequirePAT
	// copies it onto LocalUserView only for MCP-only tokens; every
	// other token keeps IsAdmin=true because the lookup predicate
	// already proved the owner is a live admin.
	IsAdmin bool
	// PATID is user_pats.id of the row Lookup just read. RequirePAT
	// copies it onto Principal so actor_audit can name the token.
	PATID int64
}

// PATMiddleware validates an `Authorization: Bearer bdam_pat_...`
// header, attaches the token's owner as the request Principal, and
// enforces the requested scope. Tokens that aren't presented fall
// through to the next auth chain (forward-auth / local-cookie) so
// admin routes can be reached by either path.
//
// Constructor shape mirrors pairing's KeyLookup callback: a single
// lookup function (no db dependency here, so the httpapi package wires
// the db-backed lookup). Scopes are JSON-decoded once at lookup time
// and exposed via Scopes; the middleware compares the requested scope
// against the list on every request, so a token's scopes can be
// revoked by re-minting without touching the middleware.
type PATMiddleware struct {
	Lookup func(ctx context.Context, presented string) (PATLookupResult, error)
	// Now is overridable for tests. Defaults to clock.Now.
	Now func() time.Time
	// TouchLastUsed is the optional callback for bumping
	// user_pats.last_used_at on every authenticated request. The
	// middleware calls this async (go func()) so the auth path is
	// never blocked on a write, but only after an in-process
	// per-token throttle (touchThrottleWindow) so a request burst
	// doesn't spawn a goroutine per request -- the SQL throttle in
	// TouchUserPAT remains as the backstop. A flush error is logged
	// but never propagated to the request. Nil = no-op.
	TouchLastUsed func(ctx context.Context, patHash string, at time.Time)
	// Pepper is used to HMAC-SHA256 hash the presented plaintext for
	// lookup and for the last_used_at touch key. Must be the same
	// pepper the db-backed Lookup uses, or the touch would key on a
	// hash that matches no row. Required.
	Pepper []byte
	// Scope is the scope the protected route requires. A token whose
	// scopes_json contains "*" satisfies every scope; otherwise the
	// requested scope must appear in the token's list (string-equal).
	// Empty requested scope ("any authenticated PAT") is always
	// satisfied -- the caller is opting out of scope enforcement.
	// Ignored when AnyOf is non-empty.
	Scope string
	// AnyOf, when non-empty, admits the token when scopeSatisfied holds
	// for at least one listed scope (or the token carries "*"). Used by
	// /mcp, which must be reachable by any single mcp:* grant: an
	// mcp:review-only token still has to reach the per-tool checks.
	// scopeSatisfied itself stays exact-match; a Scope of "mcp:*" would
	// admit only a token that literally holds that string.
	AnyOf []string

	// touchMu/lastTouch back the in-process last_used_at throttle:
	// a per-hashed-key timestamp of the most recent async touch, so
	// the 60s SQL throttle doesn't cost a goroutine + writer-pool tx
	// per request. Only mutated when TouchLastUsed is non-nil.
	touchMu   sync.Mutex
	lastTouch map[string]time.Time

	// touches tracks the async touches so shutdown can join them. A
	// PATService shares one group across every middleware it builds;
	// RequirePAT creates a private one when it is nil.
	touches *touchGroup
}

// touchGroup tracks the last_used_at touches that outlive their request.
// The mutex orders every wg.Add before wait sets closed, so a request still
// finishing when shutdown starts has its touch either joined or refused.
type touchGroup struct {
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// spawn runs fn on its own goroutine, or drops it once wait was called.
func (g *touchGroup) spawn(fn func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.wg.Go(fn)
}

// wait refuses further touches and blocks until the running ones end.
func (g *touchGroup) wait() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	g.wg.Wait()
}

// touchThrottleWindow is the in-process minimum interval between
// async last_used_at touches for one token. Matches the SQL-level
// throttle in TouchUserPAT so the two never disagree about when a
// write is due.
const touchThrottleWindow = 60 * time.Second

// maxLastTouchEntries bounds the per-token last-touch map. It's a
// soft cap: when exceeded, stale entries (older than the throttle
// window, i.e. no longer suppressing anything) are evicted, and only
// genuinely active tokens refill the map. A long-lived server mints
// and retires tokens over months; without eviction the map would
// hold one entry per token ever seen.
const maxLastTouchEntries = 4096

// shouldTouch reports whether enough time has passed since the last
// async touch for this token to bother spawning the goroutine. Records
// "now" as the new last-touch when it returns true, so concurrent
// requests within the same window collapse to one touch.
func (m *PATMiddleware) shouldTouch(hash string, now time.Time) bool {
	m.touchMu.Lock()
	defer m.touchMu.Unlock()
	if m.lastTouch == nil {
		m.lastTouch = make(map[string]time.Time)
	}
	if len(m.lastTouch) >= maxLastTouchEntries {
		for k, v := range m.lastTouch {
			if now.Sub(v) >= touchThrottleWindow {
				delete(m.lastTouch, k)
			}
		}
	}
	if last, ok := m.lastTouch[hash]; ok && now.Sub(last) < touchThrottleWindow {
		return false
	}
	m.lastTouch[hash] = now
	return true
}

// RequirePAT returns an http.Handler middleware that authenticates a
// Bearer-token PAT and attaches the owner as the Principal, OR passes
// through (no rejection) to next if no token is presented. Routes that
// require a PAT to even consider the request should call RequirePAT
// *before* RequireAdmin in the route composition; a missing token
// passes through and the downstream auth chain handles the human/cookie
// path the same way it does today.
func (m *PATMiddleware) RequirePAT(next http.Handler) http.Handler {
	if m.Now == nil {
		m.Now = clock.Now
	}
	if m.touches == nil {
		m.touches = &touchGroup{}
	}
	if len(m.Pepper) == 0 {
		panic("auth: PATMiddleware.Pepper is required (use the pairing pepper)")
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented := extractBearerPAT(r)
		if presented == "" {
			next.ServeHTTP(w, r)
			return
		}

		hash := hashToken(m.Pepper, presented)
		result, err := m.Lookup(r.Context(), presented)
		if err != nil {
			if errors.Is(err, ErrAccountDisabled) {
				WriteAccountDisabled(w)
				return
			}
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "invalid personal access token", http.StatusUnauthorized)
				return
			}
			if isCancelledLookupError(r.Context(), err) {
				slogDefault().Debug("auth: PAT lookup cancelled", "err", err.Error())
			} else {
				// Real DB failure -- log and 500. Deliberately no request-derived
				// fields (method/path): CodeQL flags log entries built from user
				// input, and the lookup error already carries the diagnostic value.
				slogDefault().Error("auth: PAT lookup failed", "err", err.Error())
			}
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		// Build a Principal for the token's OWNER. AuthProvider=pat
		// plus UserID is what internal/users.ResolveOrCreate keys on:
		// it returns the owner's existing users row by id and never
		// provisions one, so uploads, pairings, scans and actor_audit
		// rows made with a PAT are attributed to the person who minted
		// it. ExternalUID stays a per-token "pat:<hash prefix>" so the
		// non-empty-ExternalUID guards downstream hold and logs can
		// tell two tokens of the same owner apart; it is never used as
		// a users lookup key for this provider.
		name := result.Username
		if name == "" {
			name = fmt.Sprintf("pat:%d", result.UserID)
		}
		principal := Principal{
			Kind:          KindUser,
			Name:          name,
			Email:         result.Email,
			ExternalUID:   fmt.Sprintf("pat:%s", HashPrefix(hash)),
			AuthProvider:  AuthProviderPAT,
			UserID:        result.UserID,
			PATID:         result.PATID,
			Authenticated: true,
		}
		if !scopeAdmitted(result.Scopes, m.Scope, m.AnyOf) {
			if len(m.AnyOf) > 0 {
				http.Error(w, "token lacks any of scopes "+strings.Join(m.AnyOf, ", "), http.StatusForbidden)
				return
			}
			http.Error(w, fmt.Sprintf("token lacks scope %q", m.Scope), http.StatusForbidden)
			return
		}

		// Best-effort last_used_at bump -- never blocks the request
		// and never propagates a write failure. The in-process
		// throttle (touchThrottleWindow) runs before the goroutine so
		// a request burst doesn't spawn one goroutine + writer-pool tx
		// per request; the SQL throttle in TouchUserPAT remains as a
		// backstop for the same window.
		if m.TouchLastUsed != nil {
			at := m.Now()
			if m.shouldTouch(hash, at) {
				bg := context.WithoutCancel(r.Context())
				m.touches.spawn(func() {
					ctx, cancel := context.WithTimeout(bg, 5*time.Second)
					defer cancel()
					m.TouchLastUsed(ctx, hash, at)
				})
			}
		}

		// Attach a LocalUserView alongside the Principal. Three
		// consumers depend on it:
		//
		//   - RequireAdmin/IsAdmin: the PAT principal carries no
		//     forward-auth Groups, so without the local-`is_admin`
		//     override every write route would 403 the moment
		//     authz.groups is non-empty. Non-MCP tokens keep
		//     IsAdmin=true: Lookup has already verified the owner is
		//     a live admin. MCP-only tokens copy the owner's actual
		//     is_admin, so a non-admin assistant credential does not
		//     pass RequireAdmin anywhere.
		//   - MFAGate: MFAVerified=true so a PAT-authenticated
		//     request isn't mistaken for a half-authed password-only
		//     session -- the token itself is the second factor.
		//   - Handlers: LocalUserView.UserID is the token owner's
		//     users.id, letting /api/v1/users/me/pats resolve the
		//     owner without a second lookup.
		isAdmin := true
		if MCPOnlyScopes(result.Scopes) {
			isAdmin = result.IsAdmin
		}
		ctx := withPrincipal(r.Context(), principal)
		ctx = withPATScopes(ctx, result.Scopes)
		ctx = WithLocalUserView(ctx, LocalUserView{
			UserID:      result.UserID,
			IsAdmin:     isAdmin,
			MFAVerified: true,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// PATPresented reports whether the request carries a bdam_pat_ Bearer
// token. Exported for the HTTP layer's routing decision: when true
// (and the path isn't an agent route), the request is handed to the
// PAT-authenticated chain directly, bypassing auth.Route's
// forward/local identity extraction -- BrowserChain would otherwise
// overwrite the PAT principal with an unauthenticated empty one.
func PATPresented(r *http.Request) bool { return extractBearerPAT(r) != "" }

// patScopesKey is the context key under which RequirePAT stores the
// scopes the presented token carries. It lets scope-gated handlers
// (e.g. POST /api/v1/users/me/pats) cap what a narrower token may
// mint -- without it a "pats:write" token could mint itself a "*"
// token, making every scoped token a full-admin credential.
type patScopesKey struct{}

func withPATScopes(ctx context.Context, scopes []string) context.Context {
	return context.WithValue(ctx, patScopesKey{}, scopes)
}

// PATScopesFrom returns the scope list of the PAT that authenticated
// this request. The second return is false when the request was not
// PAT-authenticated (session cookie or forward-auth) -- those callers
// carry their authority in the Principal/LocalUserView instead, and
// handlers should treat them as unrestricted for scope-capping
// purposes.
func PATScopesFrom(ctx context.Context) ([]string, bool) {
	scopes, ok := ctx.Value(patScopesKey{}).([]string)
	return scopes, ok
}

// HasScope reports whether the PAT or OAuth token that authenticated
// this request satisfies scope. It is false when no such token is on
// the context (a session or forward-auth principal), so callers cannot
// treat a human click as an assistant grant. "*" on a PAT satisfies
// every scope, matching scopeSatisfied; the helper does not treat
// "mcp:*" as a prefix match. OAuth scopes are stored on the same
// context key and are only ever mcp:read, mcp:review or mcp:enrich.
func HasScope(ctx context.Context, scope string) bool {
	scopes, ok := PATScopesFrom(ctx)
	if !ok {
		return false
	}
	return scopeSatisfied(scopes, scope)
}

// extractBearerPAT pulls the bdam_pat_ token out of the Authorization
// header (if present). Returns empty string for any other auth scheme
// (basic auth, no header, malformed header) -- callers treat empty as
// "no PAT presented, pass through to next chain".
func extractBearerPAT(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return ""
	}
	const prefix = "Bearer "
	if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return ""
	}
	token := strings.TrimSpace(auth[len(prefix):])
	if !strings.HasPrefix(token, PATPrefix) {
		return ""
	}
	return token
}

// hashToken returns the hex-encoded HMAC-SHA256 of plaintext under
// pepper. Shared with pairing.Service.hashKey (HMAC under the pairing
// pepper) -- different label prefix on the input side; same pepper
// means a DB-only compromise can't recover either without the pepper.
func hashToken(pepper []byte, plaintext string) string {
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte("pat:" + plaintext))
	return hex.EncodeToString(mac.Sum(nil))
}

// HashPrefix returns the first 8 hex chars of the hashed key -- enough
// to make two PATs distinguishable in logs and actor_audit
// details_json without leaking the full hash. Guards short input so a
// truncated hash never panics a handler.
func HashPrefix(hash string) string {
	if len(hash) < 8 {
		return hash
	}
	return hash[:8]
}

// scopeSatisfied reports whether the token's scopes list covers the
// requested scope. The wildcard "*" satisfies every scope; otherwise
// the requested scope must appear as an exact match in the token's
// list. Empty requested scope ("any authenticated PAT") is always
// satisfied -- the caller is opting out of scope enforcement.
func scopeSatisfied(scopes []string, requested string) bool {
	if requested == "" {
		return true
	}
	for _, s := range scopes {
		if s == "*" || s == requested {
			return true
		}
	}
	return false
}

// scopeAdmitted is the route gate. AnyOf, when non-empty, passes when
// scopeSatisfied holds for at least one listed scope. Otherwise it
// falls through to the single-scope check, including the empty-scope
// "any authenticated PAT" opt-out.
func scopeAdmitted(scopes []string, requested string, anyOf []string) bool {
	if len(anyOf) == 0 {
		return scopeSatisfied(scopes, requested)
	}
	for _, s := range anyOf {
		if scopeSatisfied(scopes, s) {
			return true
		}
	}
	return false
}

// MCPOnlyScopes reports whether scopes is a non-empty list in which
// every entry is an MCP grant (the "mcp:" prefix). A mixed list such
// as mcp:read plus admin is not MCP-only: it keeps the live-admin
// mint and lookup rule. The prefix is case-sensitive, matching the
// GLOB 'mcp:*' predicate in GetUserPATByHash.
func MCPOnlyScopes(scopes []string) bool {
	if len(scopes) == 0 {
		return false
	}
	for _, s := range scopes {
		if !strings.HasPrefix(s, "mcp:") {
			return false
		}
	}
	return true
}

// slogDefault returns the package-default logger. Extracted so the
// middleware can be constructed without an explicit logger -- admin
// route wiring doesn't carry one through, and the auth-failure log
// is rare enough that the package default suffices. The AgentChain
// pattern (explicit *slog.Logger) would be a future refinement if
// operator-facing logs become a problem.
func slogDefault() *slog.Logger { return slog.Default() }

// PATService is the higher-level wrapper that mints, revokes, and
// looks up tokens. It lives here (not in httpapi) so the cmd/branchdam
// bootstrap mechanism can construct it directly without a circular
// import with the routes that consume it.
//
// Lifecycle: created at server startup with the *db.DB handle and
// the pairing pepper; passed to the HTTP layer (which wires
// RequirePAT) and to the cmd-layer bootstrap code.
//
// All writes route through db.InTx -- the service never exposes a
// write-capable queries handle, preserving the
// TestNoWriteCapableQueriesAccessorOutsideInTx invariant. Single-
// statement writes (mint, revoke, touch) get their own one-shot tx;
// that's slightly heavier than a bare exec but keeps every write on
// the single-connection writer pool's transaction path, identical to
// the rest of the codebase.
type PATService struct {
	db     *db.DB
	pepper []byte
	now    func() int64
	// adminConfirmMaxAge is authz.adminConfirmMaxAge; 0 disables it.
	adminConfirmMaxAge time.Duration
	// touches tracks the last_used_at writes of every middleware built
	// from this service; see Wait.
	touches *touchGroup
}

// Wait refuses further last_used_at touches and blocks until those in
// flight end (each is bounded by its own timeout). Shutdown calls it after
// the HTTP server stopped and before the database closes.
func (s *PATService) Wait() { s.touches.wait() }

// WithAdminConfirmMaxAge sets how long a forward-auth owner stays an
// admin for their tokens after the last browser request that asserted an
// admin group. 0 (the default) never expires it. Call before serving.
func (s *PATService) WithAdminConfirmMaxAge(d time.Duration) *PATService {
	s.adminConfirmMaxAge = d
	return s
}

// LiveAdmin reports whether an account currently counts as an admin for a
// credential that does not re-prove it to the identity provider: is_admin,
// not lost at the IdP and, for a forward-auth account, confirmed within
// maxAge (0 never expires it). now is in Unix seconds. It does not look at
// disabled_at.
func LiveAdmin(status sqlcgen.GetUserAdminStatusRow, maxAge time.Duration, now int64) bool {
	return status.IsAdmin == 1 && !status.IdpAdminLostAt.Valid &&
		!confirmationStale(maxAge, now, status.Source, status.AuthProvider, status.IdpAdminConfirmedAt)
}

// confirmationStale reports whether a forward-auth owner's admin status
// is too old to count. Local accounts have no identity provider, and the
// server's own service accounts (auth_provider "system", which share
// source "forward-link") never make browser requests.
func confirmationStale(maxAge time.Duration, now int64, source, authProvider string, confirmedAt sql.NullInt64) bool {
	if maxAge <= 0 || authProvider == "system" ||
		(source != "forward-link" && source != "forward-jit") {
		return false
	}
	return !confirmedAt.Valid || now-confirmedAt.Int64 > int64(maxAge/time.Second)
}

// NewPATService constructs a PATService backed by database. pepper
// must be the same pepper pairing.Service uses for HMAC-SHA256 --
// shared pepper is the point: a DB-only compromise can't recover any
// token without it.
func NewPATService(database *db.DB, pepper []byte) *PATService {
	if database == nil {
		panic("auth: NewPATService requires non-nil db")
	}
	if len(pepper) == 0 {
		panic("auth: NewPATService requires non-empty pepper (same as pairing.Service)")
	}
	return &PATService{db: database, pepper: pepper, now: timeNowUnix, touches: &touchGroup{}}
}

// Middleware builds a PATMiddleware bound to this service's lookup,
// touch callback, and pepper. scope is the scope the protected route
// requires ("" = any authenticated PAT; "*" is satisfied by every
// token, including the bootstrap PAT).
func (s *PATService) Middleware(scope string) *PATMiddleware {
	return &PATMiddleware{
		Lookup:        s.Lookup,
		TouchLastUsed: s.TouchLastUsed,
		Pepper:        s.pepper,
		Scope:         scope,
		touches:       s.touches,
	}
}

// MiddlewareAnyOf builds a PATMiddleware that admits a token holding
// any one of scopes (or "*"). See PATMiddleware.AnyOf.
func (s *PATService) MiddlewareAnyOf(scopes ...string) *PATMiddleware {
	return &PATMiddleware{
		Lookup:        s.Lookup,
		TouchLastUsed: s.TouchLastUsed,
		Pepper:        s.pepper,
		AnyOf:         scopes,
		touches:       s.touches,
	}
}

// timeNowUnix indirection so tests can override "now" without
// touching the clock globally.
var timeNowUnix = func() int64 { return clock.Now().Unix() }

// ErrPATOwnerNotAdmin is returned by Mint when the owner has no users
// row, is disabled, or is a non-admin asking for a scope outside
// nonAdminScopes. Such a token would be refused on use. The HTTP layer
// maps this to 403.
var ErrPATOwnerNotAdmin = errors.New("PAT owner is not a live admin")

// ErrPATInvalidScope is returned by Mint when a requested scope is
// not in PATGrantableScopes. The route-group wiring (httpapi's
// patScopeFor) only ever consults a fixed set of scopes; a token
// carrying anything else would authenticate but pass no scope gate
// -- the silent-dead-credential shape the mint-time checks exist to
// prevent. The HTTP layer maps this to 400.
var ErrPATInvalidScope = errors.New("scope is not grantable")

// PATGrantableScopes is the allowlist of scope strings a minted token
// may carry. It must stay in sync with the route-group scopes in
// httpapi (patScopeFor) -- a scope no route group consults is a
// permanently dead grant. "*" is the wildcard the bootstrap PAT
// carries; "admin" is the catch-all every unscoped admin route group
// requires. The mcp:* scopes are independent grants (mcp:review does
// not imply mcp:read); /mcp admits any one of them via MiddlewareAnyOf.
var PATGrantableScopes = []string{
	"admin", "pats:write", "pairings:write", "metrics:read",
	"mcp:read", "mcp:review", "mcp:enrich",
	"*",
}

// nonAdminScopes is what a non-admin may put on a token. It is an
// allowlist so that a new scope is admin-only until listed here.
// mcp:review is not: its tools do what admin-only REST routes do.
var nonAdminScopes = []string{"mcp:read", "mcp:enrich"}

func nonAdminMintable(scopes []string) bool {
	return !slices.ContainsFunc(scopes, func(s string) bool {
		return !slices.Contains(nonAdminScopes, s)
	})
}

// Mint creates a new PAT. Returns (plaintext, row, error). The
// plaintext is shown to the operator exactly once via the API
// response; the row carries the hashed_key. ExpiresAt is unix-seconds
// for expiry timestamps; pass 0 for a non-expiring token.
//
// Scopes is a list drawn from PATGrantableScopes, e.g.
// `["pairings:write", "admin"]`. Pass `["*"]` for the bootstrap PAT.
// An empty list is rejected: the token would authenticate but pass
// no route group's scope gate (a silent dead credential).
//
// A live non-admin may mint only the scopes in nonAdminScopes. Anything
// else needs a live admin owner: the lookup query authenticates non-MCP
// tokens only when is_admin = 1 AND disabled_at IS NULL, and the MCP
// review tools check the owner's is_admin on every call. Mint checks the
// owner's status in the SAME
// transaction as the insert -- a demotion or disable racing the mint
// fails the mint, not the other way around. A failed check returns
// ErrPATOwnerNotAdmin; the HTTP layer maps it to 403.
func (s *PATService) Mint(ctx context.Context, userID int64, name string, scopes []string, expiresAt int64) (string, *sqlcgen.UserPat, error) {
	plaintext, err := mintPATPlaintext()
	if err != nil {
		return "", nil, fmt.Errorf("mint token: %w", err)
	}
	hashed := hashToken(s.pepper, plaintext)
	scopesJSON, err := json.Marshal(scopes)
	if err != nil {
		return "", nil, fmt.Errorf("marshal scopes: %w", err)
	}
	// Scope allowlist: patScopeFor only ever consults
	// PATGrantableScopes, so a token carrying anything else would
	// authenticate but pass no scope gate -- a silent dead
	// credential. Reject at mint time instead. An empty list is
	// equally dead (it satisfies no scope), so reject it too.
	if len(scopes) == 0 {
		return "", nil, fmt.Errorf("%w: at least one scope is required", ErrPATInvalidScope)
	}
	for _, s := range scopes {
		if !slices.Contains(PATGrantableScopes, s) {
			return "", nil, fmt.Errorf("%w: %q", ErrPATInvalidScope, s)
		}
	}
	var expiresAtArg sql.NullInt64
	if expiresAt > 0 {
		expiresAtArg = sql.NullInt64{Int64: expiresAt, Valid: true}
	}
	var row sqlcgen.UserPat
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Owner authority check, in-tx with the insert, so that no
		// token is minted that would be refused on use (a silent dead
		// credential). See ErrPATOwnerNotAdmin.
		status, err := q.GetUserAdminStatus(ctx, userID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrPATOwnerNotAdmin
			}
			return fmt.Errorf("check owner admin status: %w", err)
		}
		// Disabled owners fail closed for every scope list. A live
		// non-admin may mint only the scopes in nonAdminScopes.
		admin := LiveAdmin(status, s.adminConfirmMaxAge, s.now())
		if status.DisabledAt.Valid || (!admin && !nonAdminMintable(scopes)) {
			return ErrPATOwnerNotAdmin
		}
		r, err := q.CreateUserPAT(ctx, sqlcgen.CreateUserPATParams{
			UserID:     userID,
			Name:       name,
			HashedKey:  hashed,
			ScopesJson: string(scopesJSON),
			ExpiresAt:  expiresAtArg,
		})
		if err != nil {
			return fmt.Errorf("insert token: %w", err)
		}
		row = r
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	return plaintext, &row, nil
}

// Revoke soft-deletes the token by setting revoked_at. Returns
// revoked=false (nil error) when no live row matched (id, user_id) --
// the caller maps that to a 404 so a nonexistent or foreign token id
// can't present as a silent success. The (id, user_id) scoping means
// one admin can't revoke another's token.
func (s *PATService) Revoke(ctx context.Context, patID, userID int64) (bool, error) {
	var rows int64
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.RevokeUserPAT(ctx, sqlcgen.RevokeUserPATParams{
			ID:     patID,
			UserID: userID,
		})
		if err != nil {
			return err
		}
		rows = n
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("revoke token: %w", err)
	}
	return rows > 0, nil
}

// Lookup is the lookup callback the middleware uses. Returns the
// user_id + scopes for the token's plaintext (after HMAC lookup);
// sql.ErrNoRows when no live row matches. Reads go through the
// reader pool -- the hot auth path never touches the writer.
//
// Authority is checked here, not frozen at mint. The query joins the
// owner and requires either a live admin (is_admin = 1, and for a
// forward-jit owner the IdP admin group not lost) or an MCP-only scope
// list. Demoting the owner invalidates their non-MCP tokens. Disabling
// the owner invalidates every token: Lookup returns ErrAccountDisabled,
// which the middleware answers with 403 (a token the query already
// rejects, such as a demoted owner's, stays 401). The Go check repeats the admin-or-MCP-only half so a loosened query
// cannot admit a non-admin's admin token. Any other rejection surfaces
// as sql.ErrNoRows -> 401, matching a revoked token.
func (s *PATService) Lookup(ctx context.Context, presented string) (PATLookupResult, error) {
	hashed := hashToken(s.pepper, presented)
	row, err := s.db.Reader.GetUserPATByHash(ctx, hashed)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PATLookupResult{}, sql.ErrNoRows
		}
		return PATLookupResult{}, fmt.Errorf("lookup token: %w", err)
	}
	// Expiry check -- expired tokens fail closed (401 from the
	// middleware). We don't filter at the SQL level because most rows
	// have expires_at = NULL (non-expiring); an in-Go check on every
	// lookup is cheap.
	if row.ExpiresAt.Valid && row.ExpiresAt.Int64 < s.now() {
		return PATLookupResult{}, sql.ErrNoRows
	}
	scopes, err := decodeScopes(row.ScopesJson)
	if err != nil {
		return PATLookupResult{}, fmt.Errorf("decode scopes: %w", err)
	}
	if row.OwnerDisabledAt.Valid {
		return PATLookupResult{}, ErrAccountDisabled
	}
	admin := row.OwnerIsAdmin == 1 && !row.OwnerIdpAdminLostAt.Valid &&
		!confirmationStale(s.adminConfirmMaxAge, s.now(), row.OwnerSource, row.OwnerAuthProvider, row.OwnerIdpAdminConfirmedAt)
	if !admin && !MCPOnlyScopes(scopes) {
		return PATLookupResult{}, sql.ErrNoRows
	}
	return PATLookupResult{
		UserID:   row.UserID,
		PATID:    row.ID,
		Scopes:   scopes,
		Username: row.OwnerUsername,
		Email:    row.OwnerEmail.String,
		IsAdmin:  admin,
	}, nil
}

// TouchLastUsed bumps the last_used_at column. Used as the
// PATMiddleware.TouchLastUsed callback. Throttled to once per 60s per
// token (the middleware's in-process shouldTouch gate runs first; the
// SQL WHERE below is the backstop) so a flood of requests doesn't
// generate a flood of writes. Runs on the writer pool inside a
// one-shot tx. Errors are logged but never propagated -- best-effort
// bookkeeping, per the middleware contract.
func (s *PATService) TouchLastUsed(ctx context.Context, hashedKey string, at time.Time) {
	if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.TouchUserPAT(ctx, sqlcgen.TouchUserPATParams{
			HashedKey:  hashedKey,
			LastUsedAt: sql.NullInt64{Int64: at.Unix(), Valid: true},
		})
	}); err != nil {
		slogDefault().Error("auth: touch user_pats.last_used_at failed", "err", err.Error())
	}
}

// decodeScopes parses the JSON-encoded scopes array. Empty array is
// the no-scopes case -- tokens with [] satisfy no scope (so any
// scope-gated route returns 403), which is the safe default.
func decodeScopes(s string) ([]string, error) {
	if s == "" {
		return nil, nil
	}
	var scopes []string
	if err := json.Unmarshal([]byte(s), &scopes); err != nil {
		return nil, err
	}
	return scopes, nil
}

// mintPATPlaintext generates the plaintext token shown to the
// operator. 32 random bytes from crypto/rand, encoded as
// base64-url-no-padding (43 chars). The bdam_pat_ prefix is added by
// the caller so the literal is grep-able.
func mintPATPlaintext() (string, error) {
	buf := make([]byte, patRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	// base64.URLEncoding without padding produces 43 chars from 32
	// bytes (no '=' padding chars). URLEncoding uses '-' and '_' which
	// is what the server-side validator matches on.
	enc := base64.URLEncoding.WithPadding(base64.NoPadding)
	return PATPrefix + enc.EncodeToString(buf), nil
}

// BootstrapMintsPAT, when non-empty, is the env-var name the boot
// sequence reads to decide whether to mint a one-shot admin PAT.
// Exported so cmd/branchdam/main.go's bootstrap call site can read
// it without hardcoding the string in two places.
const BootstrapMintsPAT = "ADMIN_BOOTSTRAP_PAT"

// bootstrapLockTimeout bounds how long RunBootstrapPAT waits for a
// concurrent boot to release the bootstrap lock before failing with
// a clear error. A crashed peer releases the kernel lock with its fd,
// so exceeding this means a genuinely wedged peer -- parking startup
// forever would be worse. A var (not a const) so tests can shrink it.
var bootstrapLockTimeout = 10 * time.Second

const bootstrapLockRetryInterval = 100 * time.Millisecond

// flockExclusive acquires an exclusive flock on f, retrying for up to
// timeout. LOCK_NB keeps a wedged peer from parking the caller
// indefinitely: the acquire either succeeds or fails loud with a
// descriptive error within the bound.
func flockExclusive(f *os.File, timeout time.Duration) error {
	deadline := clock.Real().Add(timeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("acquire bootstrap lock: %w", err)
		}
		if clock.Real().After(deadline) {
			return fmt.Errorf("acquire bootstrap lock: timed out after %s waiting for a concurrent boot to finish (the peer is wedged, not dead -- investigate before retrying)", timeout)
		}
		time.Sleep(bootstrapLockRetryInterval)
	}
}

// BootstrapPATFileName is the filename (within the data directory)
// the bootstrap plaintext is written to. Mode 0600 on creation; the
// file's existence is the "already minted" sentinel -- a second boot
// that finds the file present refuses to honor the env var again,
// matching the consume-once model documented on Config.Admin.BootstrapPAT.
const BootstrapPATFileName = "bootstrap-pat.txt"

// ErrBootstrapAlreadyMinted is returned by RunBootstrap when the
// plaintext file already exists on disk -- a sign the env var was
// honored once and the operator wants to re-bootstrap. The caller
// (cmd/branchdam/main.go) treats this as a soft skip: continuing to
// run with a stale env var is fine if the file is present (the
// operator already has the previous mint). The env var's "consume-once"
// lifetime is enforced by the file's presence, not by the var itself.
var ErrBootstrapAlreadyMinted = errors.New("bootstrap PAT already minted (file exists; clear the env var or delete the file to re-bootstrap)")

// RunBootstrapPAT runs the one-shot bootstrap mint if the env var is
// non-empty AND the plaintext file doesn't already exist. Idempotent:
// re-runs on an existing file return ErrBootstrapAlreadyMinted
// without minting or overwriting. The minted PAT carries scopes=["*"]
// so it satisfies every scope-gated admin route.
//
// Returns nil when:
//   - the env var is empty (operator doesn't use bootstrap), OR
//   - the file already exists (consume-once: previous run minted it).
//
// Returns the plaintext when a new PAT was minted (so the caller can
// log its hash prefix and the file path, never the plaintext itself).
//
// `dataDir` is the directory the bootstrap file is written under; the
// caller passes filepath.Dir(cfg.Database.Path) so the file lives
// alongside the SQLite db.
//
// Routes the writes through db.InTx rather than exposing a
// write-capable queries handle, preserving the
// TestNoWriteCapableQueriesAccessorOutsideInTx invariant. The whole
// "ensure user + promote to admin + mint PAT" sequence is one
// transaction; if any step fails the row work is rolled back and the
// claimed (still empty) sentinel file is removed, so a
// partial-failure scenario can't leave a half-minted PAT behind or
// block re-bootstrap with an empty sentinel.
func RunBootstrapPAT(ctx context.Context, database *db.DB, pepper []byte, envValue, dataDir string, log *slog.Logger) (string, error) {
	if envValue == "" {
		return "", nil
	}
	if len(pepper) == 0 {
		return "", errors.New("auth: RunBootstrapPAT requires non-empty pepper")
	}
	if dataDir == "" {
		return "", errors.New("auth: RunBootstrapPAT requires non-empty dataDir")
	}
	if database == nil {
		return "", errors.New("auth: RunBootstrapPAT requires non-nil *db.DB")
	}

	// Serialize concurrent boots. Without this, two processes racing
	// RunBootstrapPAT interleave on the sentinel: boot A's fresh claim
	// is a zero-byte file while its DB transaction runs, so boot B's
	// crashed-claim recovery removes and re-claims it -- A's plaintext
	// then lands on an unlinked inode (probe-verified in the round-4
	// review) while BOTH mint wildcard PATs, one unrecoverable. An
	// exclusive flock on a stable sibling lock file held for the whole
	// sequence closes the race: B waits until A finishes, then sees
	// the completed sentinel and takes the consume-once path. The
	// kernel releases the lock when a crashed boot's fd dies, so a
	// dead process can't wedge the next boot; and the acquire is
	// bounded (LOCK_NB + retry, bootstrapLockTimeout) so a peer boot
	// wedged mid-sequence fails this boot with a clear error instead
	// of parking startup forever.
	lockPath := filepath.Join(dataDir, ".bootstrap-pat.lock")
	lockF, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", fmt.Errorf("open bootstrap lock: %w", err)
	}
	defer func() { _ = lockF.Close() }()
	if err := flockExclusive(lockF, bootstrapLockTimeout); err != nil {
		return "", err
	}
	defer func() { _ = syscall.Flock(int(lockF.Fd()), syscall.LOCK_UN) }()

	path := filepath.Join(dataDir, BootstrapPATFileName)
	// Claim the path BEFORE touching the DB: O_CREATE|O_EXCL atomically
	// fails with fs.ErrExist when anything (file, symlink -- dangling
	// or not) already sits at the path, and O_NOFOLLOW refuses to
	// traverse one, so a symlink planted at <dataDir>/bootstrap-pat.txt
	// can't redirect the (non-expiring, wildcard) plaintext elsewhere.
	// Two concurrent boots therefore can't both mint: exactly one open
	// succeeds, the other sees the EEXIST branch below.
	claim := func() (*os.File, error) {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	}
	f, err := claim()
	if err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("open bootstrap file: %w", err)
		}
		// Something already sits at the path -- Lstat (never Stat, so
		// a symlink reports itself) distinguishes three cases:
		info, lerr := os.Lstat(path)
		if lerr != nil {
			return "", fmt.Errorf("lstat bootstrap file: %w", lerr)
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			return "", fmt.Errorf("bootstrap file %s is a symlink; refusing to write the plaintext through it", path)
		case info.Mode().IsRegular() && info.Size() == 0:
			// A zero-byte sentinel is a crashed claim: SIGKILL or a
			// reboot between the exclusive create and the DB commit
			// skips the cleanup defer, and the empty file would
			// otherwise block every future bootstrap while holding
			// no token. Remove it and re-claim; if a second crashed
			// boot left a non-empty file, that's a real sentinel and
			// the next loop refusal applies.
			if rerr := os.Remove(path); rerr != nil {
				return "", fmt.Errorf("remove crashed bootstrap claim: %w", rerr)
			}
			f, err = claim()
			if err != nil {
				if errors.Is(err, fs.ErrExist) {
					return "", ErrBootstrapAlreadyMinted
				}
				return "", fmt.Errorf("open bootstrap file: %w", err)
			}
		default:
			// Non-empty regular file (or an unexpected non-symlink
			// type): a real sentinel -- consume-once, refuse.
			return "", ErrBootstrapAlreadyMinted
		}
	}
	// From here on, a failure must not leave the empty claim file
	// behind: its existence is the consume-once sentinel, so a
	// half-failed boot would otherwise block re-bootstrap forever.
	// (A crash, as opposed to a returned error, still can -- that's
	// the zero-byte case handled above on the next boot.) The success
	// path closes the handle explicitly after Sync; this defer only
	// runs on the failure paths.
	committed := false
	defer func() {
		if !committed {
			_ = f.Close()
			_ = os.Remove(path)
		}
	}()

	// One transaction wraps all three writes (ensure user, promote
	// to admin, insert PAT). If anything fails the work is rolled
	// back and the file isn't written, so a partial-failure scenario
	// can't leave a half-minted PAT behind.
	var plaintext string
	var hashed string
	var userID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		uid, err := q.EnsureBootstrapUser(ctx)
		if err != nil {
			return fmt.Errorf("ensure bootstrap user: %w", err)
		}
		if err := q.PromoteBootstrapUserToAdmin(ctx, uid); err != nil {
			return fmt.Errorf("promote bootstrap user to admin: %w", err)
		}
		// Crash-recovery hygiene: a previous boot killed between the
		// commit and the file write left a live name='bootstrap'
		// wildcard row whose plaintext never reached disk. Revoke any
		// such prior rows in the same tx so re-minting after a crash
		// keeps exactly one live bootstrap token.
		if _, err := q.RevokeLiveBootstrapPATs(ctx, uid); err != nil {
			return fmt.Errorf("revoke prior live bootstrap PATs: %w", err)
		}
		userID = uid
		plain, h, err := mintBootstrapToken(pepper)
		if err != nil {
			return err
		}
		hashed = h
		scopes := []string{"*"}
		scopesJSON, err := json.Marshal(scopes)
		if err != nil {
			return fmt.Errorf("marshal scopes: %w", err)
		}
		_, err = q.CreateUserPAT(ctx, sqlcgen.CreateUserPATParams{
			UserID:     uid,
			Name:       "bootstrap",
			HashedKey:  hashed,
			ScopesJson: string(scopesJSON),
			ExpiresAt:  sql.NullInt64{},
		})
		if err != nil {
			return fmt.Errorf("insert bootstrap PAT: %w", err)
		}
		plaintext = plain
		return nil
	})
	if err != nil {
		return "", err
	}

	// fail wraps a post-commit file error: the mint row is now committed
	// but its plaintext never reaches disk, so revoke it (soft-delete --
	// the no-hard-delete audit invariant holds) and leave no orphan
	// live wildcard PAT behind. Best-effort: a revoke failure is logged,
	// not substituted for the original error.
	fail := func(err error) (string, error) {
		// The revoke must land even if ctx is already cancelled.
		rctx := context.WithoutCancel(ctx)
		if rerr := database.InTx(rctx, func(q *sqlcgen.Queries) error {
			_, rerr := q.RevokeUserPATByHash(rctx, hashed)
			return rerr
		}); rerr != nil {
			log.Error("bootstrap: revoke orphaned PAT after file write failure", "err", rerr.Error())
		}
		return "", err
	}

	// The plaintext is written to the already-claimed handle, so the
	// sentinel and the secret appear atomically from the operator's
	// point of view: no window where the file exists but is empty.
	// (The DB commit above is the other half of the ordering problem
	// -- see the comment before the tx.)
	if _, err := f.WriteString(plaintext + "\n"); err != nil {
		return fail(fmt.Errorf("write bootstrap file: %w", err))
	}
	// Sync before Close: without it a power loss right after a
	// successful boot could leave a zero-byte or torn sentinel on
	// disk despite the DB commit having succeeded -- and the
	// zero-byte file is exactly the crash case the next boot now
	// recovers, at the cost of re-minting. Pushing the plaintext to
	// stable storage makes "file present" mean "token recoverable".
	if err := f.Sync(); err != nil {
		return fail(fmt.Errorf("sync bootstrap file: %w", err))
	}
	if err := f.Close(); err != nil {
		return fail(fmt.Errorf("close bootstrap file: %w", err))
	}
	committed = true

	log.Info("bootstrap PAT minted", "path", path, "user_id", userID, "scopes", []string{"*"})
	return plaintext, nil
}

// mintBootstrapToken generates the bootstrap PAT plaintext + its
// HMAC-SHA256(pepper, ...) hash. Standalone function (not a method
// on PATService) because the bootstrap path doesn't construct a
// PATService -- the service is constructed later in main.go and
// doesn't need to be on the bootstrap hot path.
func mintBootstrapToken(pepper []byte) (plaintext, hashed string, err error) {
	plaintext, err = mintPATPlaintext()
	if err != nil {
		return "", "", fmt.Errorf("mint token: %w", err)
	}
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte("pat:" + plaintext))
	hashed = hex.EncodeToString(mac.Sum(nil))
	return plaintext, hashed, nil
}
