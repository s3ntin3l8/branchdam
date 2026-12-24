package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/auth/session"
	"github.com/s3ntin3l8/branchdam/internal/auth/users"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

const (
	gateProxyAddr  = "192.0.2.1:1234"
	gateAdminGroup = "branchdam-admins"
	gateJITGroup   = "branchdam-jit"
	disabledDetail = "account is disabled"
)

type gateEnv struct {
	handler http.Handler
	db      *db.DB
	users   *users.Service
	pats    *auth.PATService
}

// newGateEnv builds a server in the given auth mode with the pieces
// cmd/branchdam wires: attribution, PATs, sessions and forward-JIT.
func newGateEnv(t *testing.T, mode auth.AuthMode, mutate ...func(*config.Config)) gateEnv {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "gate.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	cfg := &config.Config{
		HTTP:  config.HTTP{TrustedProxies: []string{"192.0.2.0/24"}},
		Authz: config.Authz{Groups: []string{gateAdminGroup}},
		Auth: config.Auth{
			Mode:    string(mode),
			Forward: config.AuthForward{AdminGroups: []string{gateJITGroup}, RequireEmailForJIT: true},
		},
	}
	for _, m := range mutate {
		m(cfg)
	}
	attr := attributionusers.NewService(database).WithAdminGroups(func() []string { return cfg.Authz.Groups })
	_, err = attr.EnsureSystemUser(ctx)
	require.NoError(t, err)
	userSvc := users.NewService(database, usersCookieTestBase64, users.ServiceOptions{CookieKey: usersCookieTestKey})
	patSvc := auth.NewPATService(database, patTestPepper).WithAdminConfirmMaxAge(time.Duration(cfg.Authz.AdminConfirmMaxAge))
	deps := Deps{
		Config: cfg, DB: database, Hub: sse.New(), Version: "test",
		PAT: patSvc, Attribution: attr,
		Audit:          audit.NewService(database, attr),
		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey),
	}
	if mode != auth.AuthModeForward {
		deps.LocalAuth = &LocalAuthDeps{
			Users:     userSvc,
			SessionMw: session.New(userSvc, session.Config{CookieName: "branchdam_session"}),
			AuthMode:  mode,
			JIT:       users.JITProvisioner(userSvc, cfg.Auth.Forward.AdminGroups, cfg.Auth.Forward.RequireEmailForJIT, slog.New(slog.DiscardHandler)),
		}
	}
	return gateEnv{handler: New(deps).Handler(), db: database, users: userSvc, pats: patSvc}
}

type forwardIdentity struct{ name, uid, email, groups string }

func (e gateEnv) do(req *http.Request) *httptest.ResponseRecorder {
	req.RemoteAddr = gateProxyAddr
	rr := httptest.NewRecorder()
	e.handler.ServeHTTP(rr, req)
	return rr
}

func (e gateEnv) forward(method, path, body string, id forwardIdentity) *httptest.ResponseRecorder {
	req := withForwardAuthHeaders(httptest.NewRequest(method, path, strings.NewReader(body)), id.name, id.email, id.groups)
	req.Header.Set("Content-Type", "application/json")
	if id.uid != "" {
		req.Header.Set("X-Authentik-Uid", id.uid)
	}
	return e.do(req)
}

func (e gateEnv) bearer(method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return e.do(req)
}

func (e gateEnv) userByName(t *testing.T, name string) sqlcgen.GetUserByUsernameRow {
	t.Helper()
	row, err := e.db.Reader.GetUserByUsername(context.Background(), name)
	require.NoError(t, err)
	return row
}

func (e gateEnv) setDisabled(t *testing.T, id int64, disabled bool) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if !disabled {
			return q.ReenableUser(ctx, id)
		}
		return q.DisableUser(ctx, sqlcgen.DisableUserParams{
			ID: id, DisabledAt: sql.NullInt64{Int64: time.Now().Unix(), Valid: true},
		})
	}))
}

func assertDisabled(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), disabledDetail)
}

func (e gateEnv) mintForward(t *testing.T, id forwardIdentity, scope string) string {
	t.Helper()
	rr := e.forward(http.MethodPost, "/api/v1/users/me/pats", fmt.Sprintf(`{"name":"cli","scopes":[%q]}`, scope), id)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out struct{ Plaintext string }
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	return out.Plaintext
}

func TestAccountGate_ForwardAuth(t *testing.T) {
	t.Parallel()
	ids := map[string]forwardIdentity{
		"stable uid":        {name: "alice", uid: "uid-alice", email: "alice@example.com", groups: gateAdminGroup},
		"username fallback": {name: "alice", email: "alice@example.com", groups: gateAdminGroup},
		"non-admin":         {name: "alice", uid: "uid-alice", email: "alice@example.com", groups: "viewers"},
	}
	for _, mode := range []auth.AuthMode{auth.AuthModeForward, auth.AuthModeBoth} {
		for name, id := range ids {
			t.Run(string(mode)+"/"+name, func(t *testing.T) {
				t.Parallel()
				e := newGateEnv(t, mode)
				require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
				row := e.userByName(t, "alice")

				e.setDisabled(t, row.ID, true)
				assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", id))
				assertDisabled(t, e.forward(http.MethodGet, "/api/v1/users/me/pats", "", id))
				assertDisabled(t, e.forward(http.MethodPost, "/api/v1/users/me/pats", `{"name":"x","scopes":["mcp:read"]}`, id))

				other := forwardIdentity{name: "bob", uid: "uid-bob", email: "bob@example.com", groups: "viewers"}
				assert.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", other).Code)

				e.setDisabled(t, row.ID, false)
				assert.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
			})
		}
	}
}

// The row was created before the proxy forwarded a stable uid, or while
// it did and no longer does.
func TestAccountGate_ForwardAuthUIDHeaderChange(t *testing.T) {
	t.Parallel()
	with := forwardIdentity{name: "alice", uid: "uid-alice", email: "alice@example.com", groups: "viewers"}
	without := with
	without.uid = ""
	for name, pair := range map[string][2]forwardIdentity{"added": {without, with}, "removed": {with, without}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newGateEnv(t, auth.AuthModeForward)
			require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", pair[0]).Code)
			e.setDisabled(t, e.userByName(t, "alice").ID, true)
			assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", pair[1]))
		})
	}
}

func TestAccountGate_ForwardJIT(t *testing.T) {
	t.Parallel()
	e := newGateEnv(t, auth.AuthModeBoth)
	id := forwardIdentity{name: "jay", uid: "uid-jay", email: "jay@example.com", groups: gateJITGroup}
	require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
	row := e.userByName(t, "jay")
	require.Equal(t, "forward-jit", row.Source)

	e.setDisabled(t, row.ID, true)
	assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", id))
	id.groups = "viewers"
	assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", id))
}

func TestAccountGate_LocalSession(t *testing.T) {
	t.Parallel()
	for _, mode := range []auth.AuthMode{auth.AuthModeLocal, auth.AuthModeBoth} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			e := newGateEnv(t, mode)
			cookie, id := mintSessionForUser(t, e.db, e.users, "lena", true, "local")
			get := func() *httptest.ResponseRecorder {
				return e.do(withSessionCookie(http.MethodGet, "/api/v1/me", cookie, nil))
			}
			require.Equal(t, http.StatusOK, get().Code)
			e.setDisabled(t, id, true)
			assertDisabled(t, get())
			assertDisabled(t, e.do(withSessionCookie(http.MethodPost, "/api/v1/users/me/pats", cookie, []byte(`{}`))))

			// Signing out, or in as somebody else, stays possible.
			assert.Equal(t, http.StatusOK, e.do(withSessionCookie(http.MethodGet, "/api/v1/setup/status", cookie, nil)).Code)
			assert.NotEqual(t, http.StatusForbidden, e.do(withSessionCookie(http.MethodDelete, "/api/v1/session", cookie, nil)).Code)

			e.setDisabled(t, id, false)
			assert.NotContains(t, get().Body.String(), disabledDetail)
		})
	}
}

func TestAccountGate_PAT(t *testing.T) {
	t.Parallel()
	e := newGateEnv(t, auth.AuthModeLocal)
	ctx := context.Background()
	_, id := mintSessionForUser(t, e.db, e.users, "pat-owner", true, "local")
	admin, _, err := e.pats.Mint(ctx, id, "all", []string{"*"}, 0)
	require.NoError(t, err)
	mcpOnly, _, err := e.pats.Mint(ctx, id, "mcp", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", admin).Code)
	require.Equal(t, http.StatusNotFound, e.bearer(http.MethodGet, "/mcp", mcpOnly).Code)

	e.setDisabled(t, id, true)
	assertDisabled(t, e.bearer(http.MethodGet, "/api/v1/me", admin))
	assertDisabled(t, e.bearer(http.MethodPost, "/api/v1/restart", admin))
	assertDisabled(t, e.bearer(http.MethodPost, "/mcp", mcpOnly))
	assert.Equal(t, http.StatusUnauthorized, e.bearer(http.MethodGet, "/api/v1/me", auth.PATPrefix+"unknown").Code)
}

func TestAccountGate_MCPOAuth(t *testing.T) {
	t.Parallel()
	key := oauthTestKey(t)
	const audience = "https://dam.example.com/mcp"
	issuer, closeIssuer := oauthTestIssuer(t, "k1", key)
	t.Cleanup(closeIssuer)
	e := newGateEnv(t, auth.AuthModeBoth, func(c *config.Config) {
		c.MCP = config.MCP{Enabled: true, OAuth: config.MCPOAuth{
			Issuer: issuer, Audience: audience,
			ScopeClaims: map[string]map[string][]string{"groups": {"readers": {"mcp:read"}}},
		}}
	})
	id := forwardIdentity{name: "alice", uid: "uid-alice", email: "alice@example.com", groups: "viewers"}
	require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
	raw := oauthSign(t, key, "k1", map[string]any{
		"iss": issuer, "sub": "uid-alice", "aud": audience, "exp": time.Now().Add(time.Hour).Unix(),
		"groups": []string{"readers"},
	})
	listed, err := dialMCP(t, e.handler, raw).ListTools(context.Background(), nil)
	require.NoError(t, err)
	require.NotEmpty(t, listed.Tools)

	e.setDisabled(t, e.userByName(t, "alice").ID, true)
	assertDisabled(t, e.bearer(http.MethodPost, "/mcp", raw))
	assert.Equal(t, http.StatusOK, e.do(httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil)).Code)
}

// An IdP admin who loses the group loses the admin power of tokens minted
// earlier. The demoting request is any ordinary browser request.
func TestPAT_IdPDemotedOwner(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mode  auth.AuthMode
		group string
	}{
		"forward-link": {auth.AuthModeForward, gateAdminGroup},
		"forward-jit":  {auth.AuthModeBoth, gateJITGroup},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newGateEnv(t, tc.mode)
			id := forwardIdentity{name: "alice", uid: "uid-alice", email: "alice@example.com", groups: tc.group}
			token := e.mintForward(t, id, "*")
			require.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", token).Code)
			require.Equal(t, tc.mode == auth.AuthModeBoth, e.userByName(t, "alice").Source == "forward-jit")

			id.groups = "viewers"
			e.forward(http.MethodGet, "/api/v1/storage-locations", "", id)
			assert.Equal(t, http.StatusUnauthorized, e.bearer(http.MethodGet, "/api/v1/me", token).Code)

			// Regaining the group restores it.
			id.groups = tc.group
			require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
			assert.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", token).Code)
		})
	}
}

// A branchDAM admin's own demotion of a forward-jit account is not undone
// by the IdP group.
func TestPAT_ManualJITDemotionSticks(t *testing.T) {
	t.Parallel()
	e := newGateEnv(t, auth.AuthModeBoth)
	id := forwardIdentity{name: "jay", uid: "uid-jay", email: "jay@example.com", groups: gateJITGroup}
	token := e.mintForward(t, id, "*")
	require.NoError(t, e.users.SetAdmin(context.Background(), e.userByName(t, "jay").ID, false))
	for _, groups := range []string{gateJITGroup, "viewers", gateJITGroup} {
		id.groups = groups
		require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
		assert.Equal(t, http.StatusUnauthorized, e.bearer(http.MethodGet, "/api/v1/me", token).Code)
	}
}

func TestAccountGate_ForwardAdminCannotDisableSelf(t *testing.T) {
	t.Parallel()
	e := newGateEnv(t, auth.AuthModeBoth)
	id := forwardIdentity{name: "alice", uid: "uid-alice", email: "alice@example.com", groups: gateAdminGroup}
	require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", id).Code)
	rr := e.forward(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/disable", e.userByName(t, "alice").ID), "", id)
	assert.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())

	other := forwardIdentity{name: "bob", uid: "uid-bob", email: "bob@example.com", groups: "viewers"}
	require.Equal(t, http.StatusOK, e.forward(http.MethodGet, "/api/v1/me", "", other).Code)
	rr = e.forward(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/disable", e.userByName(t, "bob").ID), "", id)
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assertDisabled(t, e.forward(http.MethodGet, "/api/v1/me", "", other))
}

// The loss of the IdP group is recorded even when a local session is the
// acting identity of the same request.
func TestPAT_IdPDemotionSeenBesideLocalSession(t *testing.T) {
	t.Parallel()
	e := newGateEnv(t, auth.AuthModeBoth)
	id := forwardIdentity{name: "jay", uid: "uid-jay", email: "jay@example.com", groups: gateJITGroup}
	token := e.mintForward(t, id, "*")
	cookie, _ := mintSessionForUser(t, e.db, e.users, "lena", false, "local")

	for _, tc := range []struct {
		groups string
		want   int
	}{{"viewers", http.StatusUnauthorized}, {gateJITGroup, http.StatusOK}} {
		req := withForwardAuthHeaders(withSessionCookie(http.MethodGet, "/api/v1/me", cookie, nil), id.name, id.email, tc.groups)
		req.Header.Set("X-Authentik-Uid", id.uid)
		require.Equal(t, http.StatusOK, e.do(req).Code)
		assert.Equal(t, tc.want, e.bearer(http.MethodGet, "/api/v1/me", token).Code, tc.groups)
	}
}

// A username that now belongs to somebody else does not give the earlier
// account its admin status back.
func TestPAT_ReassignedUsernameDoesNotRestoreAdmin(t *testing.T) {
	t.Parallel()
	e := newGateEnv(t, auth.AuthModeBoth)
	id := forwardIdentity{name: "jay", uid: "uid-1", email: "jay@example.com", groups: gateJITGroup}
	token := e.mintForward(t, id, "*")
	id.groups = "viewers"
	e.forward(http.MethodGet, "/api/v1/me", "", id)
	require.Equal(t, http.StatusUnauthorized, e.bearer(http.MethodGet, "/api/v1/me", token).Code)

	other := forwardIdentity{name: "jay", uid: "uid-2", email: "other@example.com", groups: gateJITGroup}
	e.forward(http.MethodGet, "/api/v1/me", "", other)
	assert.Equal(t, http.StatusUnauthorized, e.bearer(http.MethodGet, "/api/v1/me", token).Code)
}

// A forward-jit account kept from auth.mode both follows authz.groups
// once the server runs in forward mode.
func TestPAT_JITOwnerInForwardMode(t *testing.T) {
	t.Parallel()
	e := newGateEnv(t, auth.AuthModeForward)
	ctx := context.Background()
	row, err := e.users.CreateForwardJITUser(ctx, "jay", "jay@example.com", true, time.Now().Unix(), "test")
	require.NoError(t, err)
	token, _, err := e.pats.Mint(ctx, row.ID, "all", []string{"*"}, 0)
	require.NoError(t, err)
	id := forwardIdentity{name: "jay", uid: "uid-jay", email: "jay@example.com", groups: gateAdminGroup}
	e.forward(http.MethodGet, "/api/v1/me", "", id)
	require.Equal(t, http.StatusOK, e.bearer(http.MethodGet, "/api/v1/me", token).Code)
	id.groups = "viewers"
	e.forward(http.MethodGet, "/api/v1/me", "", id)
	assert.Equal(t, http.StatusUnauthorized, e.bearer(http.MethodGet, "/api/v1/me", token).Code)
}
