package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

// jitOAuthEnv is a server in auth.mode both with MCP OAuth on, and a
// function that signs an access token carrying the given extra claims and
// the mcp:read and mcp:review grants. Its groups include the forward-JIT
// admin group unless extra replaces them.
func jitOAuthEnv(t *testing.T, requireEmail bool) (gateEnv, func(sub string, extra map[string]any) string) {
	t.Helper()
	key := oauthTestKey(t)
	const kid, audience = "k1", "https://dam.example.com/mcp"
	issuer, closeIssuer := oauthTestIssuer(t, kid, key)
	t.Cleanup(closeIssuer)
	e := newGateEnv(t, auth.AuthModeBoth, func(c *config.Config) {
		c.Auth.Forward.RequireEmailForJIT = requireEmail
		c.Authz.AdminConfirmMaxAge = config.MaxAge(24 * time.Hour)
		c.MCP = config.MCP{Enabled: true, OAuth: config.MCPOAuth{
			Issuer: issuer, Audience: audience,
			ScopeClaims: map[string]map[string][]string{"groups": {"team": {"mcp:read", "mcp:review"}}},
		}}
	})
	return e, func(sub string, extra map[string]any) string {
		claims := map[string]any{
			"iss": issuer, "sub": sub, "aud": audience,
			"exp": time.Now().Add(time.Hour).Unix(), "groups": []string{"team", gateJITGroup},
		}
		for k, v := range extra {
			claims[k] = v
		}
		return oauthSign(t, key, kid, claims)
	}
}

func (e gateEnv) addJITUser(t *testing.T, name, email string) int64 {
	t.Helper()
	row, err := e.users.CreateForwardJITUser(context.Background(), name, email, true, time.Now().Unix(), "test")
	require.NoError(t, err)
	// As the browser request that provisions the account does.
	_, err = e.db.ExecInTx(context.Background(), "UPDATE users SET idp_admin_confirmed_at = ?1 WHERE id = ?2", time.Now().Unix(), row.ID)
	require.NoError(t, err)
	return row.ID
}

func assertNotProvisioned(t *testing.T, e gateEnv, raw string) {
	t.Helper()
	rr := postBearer(e.handler, raw)
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "not provisioned")
}

// confirmEdge has the token holder confirm a fresh edge and returns the
// tool's error text ("" on success) and the edge id.
func confirmEdge(t *testing.T, e gateEnv, raw string) (string, int64) {
	t.Helper()
	edgeID, _ := seedReviewEdge(t, e.db, seedAuditLocation(t, e.db), reviewEdgeSeed{tier: 2, resolver: "stem", confidence: 0.7})
	res := callMCP(t, dialMCP(t, e.handler, raw), "confirm_edge", map[string]any{"id": edgeID})
	if res.IsError {
		return mcpText(res), edgeID
	}
	return "", edgeID
}

func assertActor(t *testing.T, e gateEnv, edgeID, userID int64) {
	t.Helper()
	ctx := context.Background()
	svc := audit.NewService(e.db, attributionusers.NewService(e.db))
	entries, _, err := svc.ListActivity(ctx, audit.Filter{Event: audit.EventEdgeReviewConfirmed}, 20, 0)
	require.NoError(t, err)
	for _, entry := range entries {
		if entry.ResourceID.String == strconv.FormatInt(edgeID, 10) {
			assert.Equal(t, userID, entry.ActorUserID.Int64)
			return
		}
	}
	t.Fatalf("no audit entry for edge %d", edgeID)
}

func TestMCPOAuthForwardJITByEmail(t *testing.T) {
	t.Parallel()
	e, sign := jitOAuthEnv(t, true)
	jit := e.addJITUser(t, "bob", "bob@example.com")
	bob := sign("sub-bob", map[string]any{"email": "bob@example.com", "preferred_username": "bob"})

	failure, edgeID := confirmEdge(t, e, bob)
	require.Empty(t, failure)
	assertActor(t, e, edgeID, jit)

	// Same username, another person.
	assertNotProvisioned(t, e, sign("sub-2", map[string]any{"email": "other@example.com", "preferred_username": "bob"}))
	assertNotProvisioned(t, e, sign("sub-2", map[string]any{"preferred_username": "bob"}))
	// Same email, another account at the identity provider.
	assertNotProvisioned(t, e, sign("sub-2", map[string]any{"email": "bob@example.com", "preferred_username": "mallory"}))
	assertNotProvisioned(t, e, sign("sub-2", map[string]any{"email": "bob@example.com"}))
	// Outside the forward-JIT admin groups.
	assertNotProvisioned(t, e, sign("sub-bob", map[string]any{
		"email": "bob@example.com", "preferred_username": "bob", "groups": []string{"team"},
	}))

	// A confirmation older than authz.adminConfirmMaxAge no longer counts.
	_, err := e.db.ExecInTx(context.Background(), "UPDATE users SET idp_admin_confirmed_at = 1 WHERE id = ?1", jit)
	require.NoError(t, err)
	failure, _ = confirmEdge(t, e, bob)
	assert.Contains(t, failure, "admin")
	_, err = e.db.ExecInTx(context.Background(), "UPDATE users SET idp_admin_confirmed_at = ?1 WHERE id = ?2", time.Now().Unix(), jit)
	require.NoError(t, err)

	_, err = e.db.ExecInTx(context.Background(), "UPDATE users SET idp_admin_lost_at = ?1 WHERE id = ?2", time.Now().Unix(), jit)
	require.NoError(t, err)
	failure, _ = confirmEdge(t, e, bob)
	assert.Contains(t, failure, "admin")

	e.setDisabled(t, jit, true)
	assertDisabled(t, postBearer(e.handler, bob))
}

// A local account with the email is a separate account and is never
// selected.
func TestMCPOAuthForwardJITSkipsLocalAccount(t *testing.T) {
	t.Parallel()
	e, sign := jitOAuthEnv(t, false)
	_, err := e.db.ExecInTx(context.Background(),
		"INSERT INTO users (username, email, password_hash, is_admin, source, created_at, created_by, auth_provider, external_uid) VALUES ('bob', 'bob@example.com', 'x', 1, 'local', ?1, 'test', 'local', 'bob')",
		time.Now().Unix())
	require.NoError(t, err)
	assertNotProvisioned(t, e, sign("sub-bob", map[string]any{"email": "bob@example.com", "preferred_username": "bob"}))
	assertNotProvisioned(t, e, sign("sub-bob", map[string]any{"preferred_username": "bob"}))
}

// A username alone never selects a row that has an email, even where
// forward-JIT does not require one.
func TestMCPOAuthForwardJITUsernameSkipsRowWithEmail(t *testing.T) {
	t.Parallel()
	e, sign := jitOAuthEnv(t, false)
	e.addJITUser(t, "bob", "bob@example.com")
	assertNotProvisioned(t, e, sign("sub-2", map[string]any{"preferred_username": "bob"}))
}

func TestMCPOAuthForwardJITByUsername(t *testing.T) {
	t.Parallel()
	for name, requireEmail := range map[string]bool{"email required": true, "email optional": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, sign := jitOAuthEnv(t, requireEmail)
			jit := e.addJITUser(t, "kim", "")
			kim := sign("sub-kim", map[string]any{"preferred_username": "kim"})

			// A token with an email never falls back to the username.
			assertNotProvisioned(t, e, sign("sub-2", map[string]any{"email": "kim@example.com", "preferred_username": "kim"}))
			assertNotProvisioned(t, e, sign("sub-kim", map[string]any{"preferred_username": "kim", "groups": []string{"team"}}))
			if requireEmail {
				assertNotProvisioned(t, e, kim)
				return
			}
			failure, edgeID := confirmEdge(t, e, kim)
			require.Empty(t, failure)
			assertActor(t, e, edgeID, jit)

			e.setDisabled(t, jit, true)
			assertDisabled(t, postBearer(e.handler, kim))
		})
	}
}
