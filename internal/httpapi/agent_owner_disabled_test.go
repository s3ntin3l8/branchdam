package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
)

// TestAgentOwnerDisabled drives signed requests from real pairing keys
// through the real AgentChain: a disabled owner suspends the device, and
// re-enabling restores the same key.
func TestAgentOwnerDisabled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "owner.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	var ownerID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		ownerID, err = q.CreateAttributionUser(ctx, sqlcgen.CreateAttributionUserParams{
			AuthProvider: "authentik", ExternalUid: "uid-owner", Username: "owner",
		})
		return err
	}))
	setDisabled := func(disabled bool) {
		t.Helper()
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			if !disabled {
				return q.ReenableUser(ctx, ownerID)
			}
			return q.DisableUser(ctx, sqlcgen.DisableUserParams{
				ID: ownerID, DisabledAt: sql.NullInt64{Int64: time.Now().Unix(), Valid: true},
			})
		}))
	}

	pairSvc := pairing.NewService(database, nil, nil, nil)
	qr := func(agentID, apiKey string) []byte { return []byte("branchdam://?key=" + apiKey + "&agent=" + agentID) }
	owned, ownedKey, err := pairSvc.CreatePairing(ctx, "Owned", "user:owner", ownerID, qr)
	require.NoError(t, err)
	ownerless, ownerlessKey, err := pairSvc.CreatePairing(ctx, "Legacy", "user:legacy", 0, qr)
	require.NoError(t, err)
	revoked, revokedKey, err := pairSvc.CreatePairing(ctx, "Revoked", "user:owner", ownerID, qr)
	require.NoError(t, err)
	_, err = pairSvc.RevokePairing(ctx, revoked.ID, "user:owner")
	require.NoError(t, err)

	srv := New(Deps{
		Config: &config.Config{Agent: config.Agent{SignedRequests: true, ReplayWindowSecs: 300}},
		DB:     database, Prober: probe.New(), Engine: graph.NewEngine(database, nil),
		Hub: sse.New(), Version: "test", Pairing: pairSvc,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	handshake := func(agentID, key, signKey string) (int, string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"agentId": agentID, "clientVersion": "test"})
		require.NoError(t, err)
		return agentStyleDo(t, ts.URL, http.MethodPost, "/api/v1/agent/handshake", key, signKey, body)
	}
	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/agent/handshake"},
		{http.MethodPost, "/api/v1/agent/events"},
		{http.MethodPost, "/api/v1/agent/node-status"},
		{http.MethodPost, "/api/v1/agent/upload"},
		{http.MethodPost, "/api/v1/agent/uploads/tus"},
		{http.MethodPatch, "/api/v1/agent/uploads/tus/abc"},
	}
	assertAccountDisabled := func(code int, body, route string) {
		t.Helper()
		assert.Equal(t, http.StatusForbidden, code, "%s: %s", route, body)
		assert.Contains(t, body, `"code":"ACCOUNT_DISABLED"`, route)
	}

	setDisabled(true)
	for _, r := range routes {
		code, body := agentStyleDo(t, ts.URL, r.method, r.path, ownedKey.Plaintext, ownedKey.Plaintext, []byte("{}"))
		assertAccountDisabled(code, body, r.method+" "+r.path)
	}

	// The owner's state is only told to a caller that signed correctly.
	code, body := handshake(owned.AgentID, ownedKey.Plaintext, "wrong-signing-key")
	assert.Equal(t, http.StatusUnauthorized, code, body)
	assert.Contains(t, body, "AUTH_INVALID_SIGNATURE")

	code, body = handshake(ownerless.AgentID, ownerlessKey.Plaintext, ownerlessKey.Plaintext)
	assert.Equal(t, http.StatusOK, code, "a pairing with no owner is unaffected: %s", body)
	code, body = handshake(revoked.AgentID, revokedKey.Plaintext, revokedKey.Plaintext)
	assert.Equal(t, http.StatusUnauthorized, code, body)
	assert.Contains(t, body, "AUTH_INVALID_KEY")

	// A rotation minted while suspended is not adopted: adoption would
	// revoke the key the device holds.
	rotated, _, err := pairSvc.RotateKey(ctx, owned.ID, "user:admin", 60, qr)
	require.NoError(t, err)
	code, body = handshake(owned.AgentID, rotated.Plaintext, rotated.Plaintext)
	assertAccountDisabled(code, body, "rotated key")
	keys, err := pairSvc.ListKeys(ctx, owned.ID)
	require.NoError(t, err)
	for _, k := range keys {
		assert.False(t, k.RevokedAt.Valid, "key %d revoked while suspended", k.ID)
	}

	listed := func() map[int64]bool {
		t.Helper()
		rec := doAdmin(t, srv, http.MethodGet, "/api/v1/companion/pairings", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Pairings []pairingListItemDTO `json:"pairings"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		got := map[int64]bool{}
		for _, p := range out.Pairings {
			got[p.ID] = p.OwnerDisabled
		}
		return got
	}
	assert.Equal(t, map[int64]bool{owned.ID: true, ownerless.ID: false, revoked.ID: true}, listed())
	detail := func(id int64) bool {
		t.Helper()
		rec := doAdmin(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/companion/pairings/%d", id), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			OwnerDisabled bool `json:"ownerDisabled"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.OwnerDisabled
	}
	assert.True(t, detail(owned.ID))
	assert.False(t, detail(ownerless.ID))

	setDisabled(false)
	code, body = handshake(owned.AgentID, ownedKey.Plaintext, ownedKey.Plaintext)
	assert.Equal(t, http.StatusOK, code, "same key works again: %s", body)
	for _, r := range routes {
		code, body := agentStyleDo(t, ts.URL, r.method, r.path, ownedKey.Plaintext, ownedKey.Plaintext, []byte("{}"))
		assert.NotContains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, code, "%s %s: %s", r.method, r.path, body)
	}
	assert.False(t, listed()[owned.ID])
}
