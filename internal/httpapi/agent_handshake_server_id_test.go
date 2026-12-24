package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// handshakeServerID opens the database at path, pairs a device, handshakes
// twice and returns the serverId both answers carried.
func handshakeServerID(t *testing.T, path string) string {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, database.Close()) }()

	pairSvc := pairing.NewService(database, nil, nil, nil)
	srv := New(Deps{
		Config:  &config.Config{},
		DB:      database,
		Guard:   storage.NewGuard(nil),
		Prober:  probe.New(),
		Engine:  graph.NewEngine(database, nil),
		Hub:     sse.New(),
		Version: "test",
		Pairing: pairSvc,
	})
	p, key, err := pairSvc.CreatePairing(ctx, "iPhone", "test", 0, func(string, string) []byte {
		return []byte("branchdam://pair")
	})
	require.NoError(t, err)

	handshake := func() string {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake",
			bytes.NewBufferString(`{"agentId":"`+p.AgentID+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", key.Plaintext)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		var out struct {
			ServerID string `json:"serverId"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.ServerID
	}
	first := handshake()
	assert.Equal(t, first, handshake())
	return first
}

func TestAgentHandshake_ServerIDStablePerDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.db")

	id := handshakeServerID(t, path)
	_, err := uuid.Parse(id)
	require.NoError(t, err, "serverId %q", id)

	assert.Equal(t, id, handshakeServerID(t, path), "reopening must keep the id")
	assert.NotEqual(t, id, handshakeServerID(t, filepath.Join(t.TempDir(), "b.db")),
		"a new empty database gets its own id")
}
