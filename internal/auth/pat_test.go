package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// patTestPepper is the deterministic pepper used by all PAT tests.
var patTestPepper = []byte("pat-test-pepper-not-used-anywhere-else")

// mintTestToken mints a fresh bdam_pat_<base64-url> token. The
// returned plaintext is what the test puts in the Authorization
// header; the lookup callback in each test hashes the presented
// plaintext the same way the production hashToken does.
func mintTestToken(t *testing.T) string {
	t.Helper()
	buf := make([]byte, patRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("rand: %v", err)
	}
	enc := base64.URLEncoding.WithPadding(base64.NoPadding)
	return PATPrefix + enc.EncodeToString(buf)
}

// hashTestToken mirrors production hashToken. Tests use it in their
// stub Lookup callbacks to validate the presented plaintext.
func hashTestToken(plaintext string) string {
	mac := hmac.New(sha256.New, patTestPepper)
	mac.Write([]byte("pat:" + plaintext))
	sum := mac.Sum(nil)
	const hexChars = "0123456789abcdef"
	out := make([]byte, len(sum)*2)
	for i, b := range sum {
		out[i*2] = hexChars[b>>4]
		out[i*2+1] = hexChars[b&0x0F]
	}
	return string(out)
}

// TestRequirePAT_MintUseRevokeFlow exercises the happy path: a minted
// token validates on a request, and revocation invalidates it
// thereafter. Uses an in-memory Lookup callback so the test doesn't
// need a live database; the sqlcgen integration is covered by the
// service-level tests under cmd/branchdam.
func TestRequirePAT_MintUseRevokeFlow(t *testing.T) {
	plaintext := mintTestToken(t)
	_ = hashTestToken(plaintext)
	const userID int64 = 42
	const scope = "settings:write"

	revoked := false
	mw := &PATMiddleware{
		Lookup: func(ctx context.Context, presented string) (PATLookupResult, error) {
			if revoked {
				return PATLookupResult{}, sql.ErrNoRows
			}
			if presented != plaintext {
				return PATLookupResult{}, sql.ErrNoRows
			}
			return PATLookupResult{UserID: userID, Scopes: []string{scope}}, nil
		},
		Pepper: patTestPepper,
		Scope:  scope,
		Now:    func() time.Time { return time.Unix(1_700_000_000, 0) },
	}

	handlerCalled := false
	chain := mw.RequirePAT(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerCalled = true
		p, ok := From(r.Context())
		if !ok {
			t.Error("no Principal in context")
		}
		if p.Kind != KindUser {
			t.Errorf("Kind = %q, want %q", p.Kind, KindUser)
		}
		if !p.Authenticated {
			t.Error("Authenticated = false, want true")
		}
		w.WriteHeader(http.StatusOK)
	}))

	// Request with a valid token.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	rr := httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if !handlerCalled {
		t.Error("handler was not called -- token must have validated")
	}

	// Revoke; same token must now fail closed.
	revoked = true
	req = httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	rr = httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 (revoked token must be rejected)", rr.Code)
	}
}

// TestRequirePAT_ScopeEnforcement covers the most important security
// boundary: a token with the wrong scope is rejected even if it's a
// perfectly valid token for its user. The cross-talk the relaxed
// shared-secret model allowed is precisely what scoped tokens
// prevent.
func TestRequirePAT_ScopeEnforcement(t *testing.T) {
	plaintext := mintTestToken(t)

	mw := &PATMiddleware{
		Lookup: func(ctx context.Context, presented string) (PATLookupResult, error) {
			// Token only has pairings:write -- the route asks for
			// settings:write, so this must 403.
			return PATLookupResult{UserID: 1, Scopes: []string{"pairings:write"}}, nil
		},
		Pepper: patTestPepper,
		Scope:  "settings:write",
	}

	chain := mw.RequirePAT(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler was called despite wrong scope")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	rr := httptest.NewRecorder()
	chain.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 (wrong scope must be rejected, not downgraded)", rr.Code)
	}
}

// TestRequirePAT_WildcardSatisfiesEveryScope verifies the wildcard "*"
// scope (the bootstrap PAT's only scope) satisfies every requested
// scope, including ones that don't exist yet. This is the contract
// that lets the bootstrap PAT do anything without enumerating scopes.
func TestRequirePAT_WildcardSatisfiesEveryScope(t *testing.T) {
	plaintext := mintTestToken(t)

	for _, requested := range []string{"", "settings:write", "pairings:write", "anything:future"} {
		t.Run("scope="+requested, func(t *testing.T) {
			mw := &PATMiddleware{
				Lookup: func(ctx context.Context, presented string) (PATLookupResult, error) {
					return PATLookupResult{UserID: 1, Scopes: []string{"*"}}, nil
				},
				Pepper: patTestPepper,
				Scope:  requested,
			}
			chain := mw.RequirePAT(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			req.Header.Set("Authorization", "Bearer "+plaintext)
			rr := httptest.NewRecorder()
			chain.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Errorf("status = %d, want 200 (wildcard must satisfy scope %q)", rr.Code, requested)
			}
		})
	}
}

// TestRequirePAT_NoTokenFallsThrough verifies the middleware is
// transparent when no Authorization: Bearer bdam_pat_... header is
// presented -- it must pass through to the next chain (forward-auth /
// local-cookie) instead of rejecting the request. Routes that require
// a PAT specifically should layer RequireAdmin AFTER RequirePAT so
// unauthenticated requests still see the human-cookie prompt.
func TestRequirePAT_NoTokenFallsThrough(t *testing.T) {
	chain := (&PATMiddleware{
		Lookup: func(ctx context.Context, presented string) (PATLookupResult, error) {
			t.Error("Lookup was called despite no token presented")
			return PATLookupResult{}, nil
		},
		Pepper: patTestPepper,
		Scope:  "settings:write",
	}).RequirePAT(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK) // pass-through reached
	}))

	// Request with NO Authorization header.
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	rr := httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (no-token must fall through)", rr.Code)
	}

	// Request with non-Bearer scheme -- still a fall-through.
	req = httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
	rr = httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (non-Bearer must fall through)", rr.Code)
	}

	// Request with Bearer but wrong prefix -- still a fall-through.
	req = httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Authorization", "Bearer wrong-prefix-token")
	rr = httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (non-PAT Bearer must fall through)", rr.Code)
	}
}

// TestRequirePAT_LookupDBError500s verifies a non-NoRows error from
// the lookup callback (DB trouble) is 500, not 401 -- the operator
// monitoring posture should distinguish "your token is wrong" from
// "the database is unreachable".
func TestRequirePAT_LookupDBError500s(t *testing.T) {
	plaintext := mintTestToken(t)

	mw := &PATMiddleware{
		Lookup: func(ctx context.Context, presented string) (PATLookupResult, error) {
			return PATLookupResult{}, errSimulatedDBFailure
		},
		Pepper: patTestPepper,
		Scope:  "settings:write",
	}
	chain := mw.RequirePAT(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler was called despite DB error")
	}))

	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	rr := httptest.NewRecorder()
	chain.ServeHTTP(rr, req)

	if rr.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 (DB error must surface, not 401)", rr.Code)
	}
}

var errSimulatedDBFailure = sentinelErr("simulated DB failure")

type sentinelErr string

func (e sentinelErr) Error() string { return string(e) }

// TestRequirePAT_AttachesLocalUserView pins the three consumer-facing
// side effects of a successful PAT auth:
//
//   - LocalUserView.UserID == the token owner's users.id, so
//     /api/v1/users/me/pats resolves the owner without a second query;
//   - LocalUserView.IsAdmin == true, so RequireAdmin's local-`is_admin`
//     override passes even when authz.groups is non-empty (the PAT
//     principal carries no forward-auth Groups);
//   - LocalUserView.MFAVerified == true, so MFAGate doesn't mistake the
//     token for a half-authed password-only session.
func TestRequirePAT_AttachesLocalUserView(t *testing.T) {
	plaintext := mintTestToken(t)
	const userID int64 = 42

	mw := &PATMiddleware{
		Lookup: func(ctx context.Context, presented string) (PATLookupResult, error) {
			return PATLookupResult{UserID: userID, Scopes: []string{"*"}}, nil
		},
		Pepper: patTestPepper,
	}

	chain := mw.RequirePAT(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		view, ok := FromUser(r.Context())
		if !ok {
			t.Error("no LocalUserView in context")
			return
		}
		if view.UserID != userID {
			t.Errorf("LocalUserView.UserID = %d, want %d", view.UserID, userID)
		}
		if !view.IsAdmin {
			t.Error("LocalUserView.IsAdmin = false, want true (PAT principal must pass RequireAdmin)")
		}
		if !view.MFAVerified {
			t.Error("LocalUserView.MFAVerified = false, want true (token is the second factor)")
		}
		p, ok := From(r.Context())
		if !ok {
			t.Error("no Principal in context")
			return
		}
		if p.Kind != KindUser || !p.Authenticated {
			t.Errorf("Principal = %+v, want authenticated KindUser", p)
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Authorization", "Bearer "+plaintext)
	rr := httptest.NewRecorder()
	chain.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rr.Code)
	}
}

// TestExtractBearerPAT covers the bearer-extraction helper
// independently of the rest of the middleware: the wrong-prefix case
// (Bearer but not bdam_pat_) must be transparent, not a 401, because
// the middleware's contract is pass-through on no-token.
func TestExtractBearerPAT(t *testing.T) {
	cases := []struct {
		name   string
		header string
		want   string
	}{
		{"no header", "", ""},
		{"basic auth", "Basic dXNlcjpwYXNz", ""},
		{"bearer non-PAT prefix", "Bearer wrong-prefix-token", ""},
		{"bearer with bdam_pat_ prefix", "Bearer bdam_pat_abcdef", "bdam_pat_abcdef"},
		{"case insensitive", "bearer bdam_pat_xyz", "bdam_pat_xyz"},
		{"bearer with trailing whitespace", "Bearer   bdam_pat_q   ", "bdam_pat_q"},
		{"malformed -- no Bearer", "xyz bdam_pat_q", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			if c.header != "" {
				req.Header.Set("Authorization", c.header)
			}
			got := extractBearerPAT(req)
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestMintPATPlaintextFormat locks in the literal shape of a minted
// token so future refactors don't accidentally change the
// "bdam_pat_<base64-url-no-padding>" contract that the parser
// depends on.
func TestMintPATPlaintextFormat(t *testing.T) {
	plaintext, err := mintPATPlaintext()
	if err != nil {
		t.Fatalf("mintPATPlaintext: %v", err)
	}
	if !strings.HasPrefix(plaintext, PATPrefix) {
		t.Errorf("plaintext %q missing prefix %q", plaintext, PATPrefix)
	}
	body := strings.TrimPrefix(plaintext, PATPrefix)
	if len(body) != 43 {
		t.Errorf("body length = %d, want 43 (32 random bytes base64-url-no-padding)", len(body))
	}
	// base64-url-no-padding alphabet only.
	for _, r := range body {
		if !strings.ContainsRune(patB64URLNoPadding, r) {
			t.Errorf("body contains non-alphabet char %q in %q", r, body)
		}
	}
}

// TestRequirePAT_TouchThrottledInProcess pins the per-request
// goroutine finding: within touchThrottleWindow only the first request
// spawns the async touch; after the window passes, the next request
// touches again. The SQL throttle remains as a backstop, but the
// goroutine + writer-pool tx must not be paid per request.
func TestRequirePAT_TouchThrottledInProcess(t *testing.T) {
	plaintext := mintTestToken(t)

	var mu sync.Mutex
	var touches []time.Time
	touched := make(chan struct{}, 8)
	now := time.Unix(1_700_000_000, 0)
	mw := &PATMiddleware{
		Lookup: func(ctx context.Context, presented string) (PATLookupResult, error) {
			return PATLookupResult{UserID: 1, Scopes: []string{"*"}}, nil
		},
		TouchLastUsed: func(ctx context.Context, patHash string, at time.Time) {
			mu.Lock()
			touches = append(touches, at)
			mu.Unlock()
			touched <- struct{}{}
		},
		Pepper: patTestPepper,
		Scope:  "admin",
		Now:    func() time.Time { return now },
	}

	chain := mw.RequirePAT(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	doRequest := func() {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Authorization", "Bearer "+plaintext)
		rr := httptest.NewRecorder()
		chain.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr.Code)
		}
	}
	// waitForTouches blocks until exactly n async touches have landed
	// (or fails the test after a generous window).
	waitForTouches := func(n int) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			mu.Lock()
			got := len(touches)
			mu.Unlock()
			if got >= n {
				return
			}
			select {
			case <-touched:
			case <-deadline:
				t.Fatalf("timed out waiting for %d touches (have %d)", n, got)
			}
		}
	}

	doRequest()
	waitForTouches(1)
	doRequest() // same window: must not touch
	mu.Lock()
	if got := len(touches); got != 1 {
		mu.Unlock()
		t.Fatalf("touches = %d, want 1 (second request in window must be throttled)", got)
	}
	mu.Unlock()

	now = now.Add(touchThrottleWindow + time.Second)
	doRequest()
	waitForTouches(2)
}

// TestShouldTouchEvictsStaleEntries pins the lastTouch bound: when
// the map hits maxLastTouchEntries, entries older than the throttle
// window (which no longer suppress anything) are evicted, so a
// long-lived server doesn't accumulate one entry per token ever seen.
func TestShouldTouchEvictsStaleEntries(t *testing.T) {
	mw := &PATMiddleware{}
	now := time.Unix(1_700_000_000, 0)

	// Fill the map past the cap: maxLastTouchEntries stale entries
	// (older than the window, so they suppress nothing) plus one fresh
	// entry (inside the window).
	mw.touchMu.Lock()
	mw.lastTouch = make(map[string]time.Time, maxLastTouchEntries+1)
	for i := 0; i < maxLastTouchEntries; i++ {
		mw.lastTouch["stale"+string(rune(i))] = now.Add(-2 * touchThrottleWindow)
	}
	fresh := "fresh-token"
	mw.lastTouch[fresh] = now.Add(-time.Second)
	mw.touchMu.Unlock()

	if got := len(mw.lastTouch); got != maxLastTouchEntries+1 {
		t.Fatalf("setup: len = %d, want %d", got, maxLastTouchEntries+1)
	}

	// A touch for a new token at `now` must evict the stale entries
	// and record the new one, while the fresh entry stays throttled.
	if !mw.shouldTouch("new-token", now) {
		t.Error("shouldTouch(new) = false, want true")
	}
	mw.touchMu.Lock()
	defer mw.touchMu.Unlock()
	if _, ok := mw.lastTouch[fresh]; !ok {
		t.Error("fresh entry was evicted despite being inside the window")
	}
	if got := len(mw.lastTouch); got > 3 {
		t.Errorf("len after eviction = %d, want <= 3 (new + fresh + any still-active)", got)
	}
	if last, ok := mw.lastTouch["new-token"]; !ok || !last.Equal(now) {
		t.Errorf("new-token lastTouch = %v (present %v), want %v", last, ok, now)
	}
}

// TestScopeSatisfied covers the scope-matching helper directly so the
// rules are explicit (test names document the contract).
func TestScopeSatisfied(t *testing.T) {
	cases := []struct {
		name      string
		scopes    []string
		requested string
		want      bool
	}{
		{"empty requested always satisfied", []string{"x"}, "", true},
		{"exact match", []string{"x", "y"}, "x", true},
		{"wildcard satisfies any single", []string{"*"}, "x", true},
		{"wildcard satisfies any multi", []string{"*"}, "x:y:z", true},
		{"missing exact", []string{"x", "y"}, "z", false},
		{"empty scopes + non-empty request", nil, "x", false},
		{"empty scopes + wildcard request", nil, "*", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := scopeSatisfied(c.scopes, c.requested)
			if got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// TestRequirePAT_PrincipalIsTokenOwner pins the attribution half of the
// PAT principal: it names the owner (username/email from Lookup), carries
// the owner's users.id and AuthProviderPAT so internal/users resolves it
// by id instead of provisioning a phantom user, and keeps a per-token
// ExternalUID. An owner with no username falls back to "pat:<id>".
func TestRequirePAT_PrincipalIsTokenOwner(t *testing.T) {
	plaintext := mintTestToken(t)
	for _, tc := range []struct {
		username, wantName string
	}{
		{"alice", "alice"},
		{"", "pat:42"},
	} {
		mw := &PATMiddleware{
			Lookup: func(context.Context, string) (PATLookupResult, error) {
				return PATLookupResult{UserID: 42, PATID: 7, Scopes: []string{"*"}, Username: tc.username, Email: "a@example.com"}, nil
			},
			Pepper: patTestPepper,
		}
		var got Principal
		var view LocalUserView
		mw.RequirePAT(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got, _ = From(r.Context())
			view, _ = FromUser(r.Context())
		})).ServeHTTP(httptest.NewRecorder(), func() *http.Request {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
			req.Header.Set("Authorization", "Bearer "+plaintext)
			return req
		}())

		if got.UserID != 42 || got.AuthProvider != AuthProviderPAT || got.PATID != 7 {
			t.Errorf("principal (UserID, AuthProvider, PATID) = (%d, %q, %d), want (42, %q, 7)", got.UserID, got.AuthProvider, got.PATID, AuthProviderPAT)
		}
		if got.Name != tc.wantName || got.Email != "a@example.com" {
			t.Errorf("principal (Name, Email) = (%q, %q), want (%q, a@example.com)", got.Name, got.Email, tc.wantName)
		}
		if want := "pat:" + HashPrefix(hashTestToken(plaintext)); got.ExternalUID != want {
			t.Errorf("ExternalUID = %q, want %q", got.ExternalUID, want)
		}
		if view.UserID != 42 {
			t.Errorf("LocalUserView.UserID = %d, want 42", view.UserID)
		}
	}
}

func TestRequirePAT_CancelledContextLogging(t *testing.T) {
	plaintext := mintTestToken(t)
	for _, tc := range []struct {
		name      string
		cancelReq bool
		deadline  bool
		lookupErr error
		wantError int
		wantDebug int
	}{
		{
			name:      "cancelled context with context.Canceled logs debug not error",
			cancelReq: true,
			lookupErr: fmt.Errorf("lookup pat: %w", context.Canceled),
			wantError: 0,
			wantDebug: 1,
		},
		{
			name:      "deadline exceeded context with DeadlineExceeded logs debug not error",
			deadline:  true,
			lookupErr: fmt.Errorf("lookup pat: %w", context.DeadlineExceeded),
			wantError: 0,
			wantDebug: 1,
		},
		{
			name:      "cancelled context with real DB error still logs error",
			cancelReq: true,
			lookupErr: errors.New("simulated DB failure"),
			wantError: 1,
			wantDebug: 0,
		},
		{
			name:      "live context with real DB error logs error",
			lookupErr: errors.New("simulated DB failure"),
			wantError: 1,
			wantDebug: 0,
		},
		{
			name:      "live context with context.Canceled still logs error",
			lookupErr: context.Canceled,
			wantError: 1,
			wantDebug: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := &capturedLogHandler{}
			prev := slog.Default()
			slog.SetDefault(slog.New(handler))
			t.Cleanup(func() { slog.SetDefault(prev) })

			nextCalled := false
			mw := &PATMiddleware{
				Lookup: func(context.Context, string) (PATLookupResult, error) {
					return PATLookupResult{}, tc.lookupErr
				},
				Pepper: patTestPepper,
			}
			chain := mw.RequirePAT(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				nextCalled = true
			}))

			ctx := context.Background()
			if tc.cancelReq {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			} else if tc.deadline {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
			}

			req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil).WithContext(ctx)
			req.Header.Set("Authorization", "Bearer "+plaintext)
			rr := httptest.NewRecorder()
			chain.ServeHTTP(rr, req)

			if rr.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", rr.Code)
			}
			if nextCalled {
				t.Error("next was called despite a Lookup error")
			}
			if got := handler.countLevel(slog.LevelError); got != tc.wantError {
				t.Errorf("ERROR log count = %d, want %d", got, tc.wantError)
			}
			if got := handler.countLevel(slog.LevelDebug); got != tc.wantDebug {
				t.Errorf("DEBUG log count = %d, want %d", got, tc.wantDebug)
			}
		})
	}
}

// TestTouchGroupWaitRacesSpawn pins the shutdown ordering: a touch spawned
// while wait starts is either joined or refused, never left running.
func TestTouchGroupWaitRacesSpawn(t *testing.T) {
	for range 200 {
		g := &touchGroup{}
		var waited, late atomic.Bool
		var spawners sync.WaitGroup
		for range 8 {
			spawners.Go(func() {
				g.spawn(func() {
					runtime.Gosched()
					if waited.Load() {
						late.Store(true)
					}
				})
			})
		}
		g.wait()
		waited.Store(true)
		spawners.Wait()
		g.wg.Wait()
		if late.Load() {
			t.Fatal("a touch ran after wait returned")
		}
	}
}
