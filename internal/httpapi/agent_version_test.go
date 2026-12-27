package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/tusupload"
)

// Every advertised capability names a route the mux really has.
func TestAgentCapabilitiesMatchRoutes(t *testing.T) {
	t.Parallel()
	srv, _, _ := newPairingTestServer(t)
	store, err := tusupload.NewStore(tusupload.Config{Root: filepath.Join(t.TempDir(), "tus")})
	require.NoError(t, err)
	srv.tus = store
	logs := &bytes.Buffer{}
	srv.cfg().HTTP.AccessLog = true
	srv.log = slog.New(slog.NewJSONHandler(logs, nil))
	handler := srv.Handler()

	// Literal names, not the cap* constants: clients match on these strings.
	routes := map[string]string{
		"upload":          "POST /api/v1/agent/upload",
		"tusUpload":       "POST " + tusAgentBasePath,
		"removals":        "GET /api/v1/agent/removals",
		"rebase":          "POST /api/v1/agent/rebase",
		"nodeStatus":      "POST /api/v1/agent/node-status",
		"catalogSnapshot": "POST /api/v1/agent/catalog-snapshot",
		"resolveSnapshot": "POST /api/v1/agent/resolve-snapshot",
		"checkContent":    "GET /api/v1/agent/check-content",
		"telemetry":       "POST /api/v1/agent/telemetry",
		"imports":         "PUT /api/v1/agent/imports/{runId}",
		// A field-level capability of the resolve-snapshot route.
		"resolveClipMatching": "POST /api/v1/agent/resolve-snapshot",
		"resolveRenders":      "POST /api/v1/agent/resolve-snapshot",
	}
	caps := srv.agentCapabilities()
	assert.Len(t, caps, len(routes))
	for _, name := range caps {
		route, ok := routes[name]
		require.True(t, ok, "capability %q has no route in this test", name)
		method, path, _ := strings.Cut(route, " ")
		logs.Reset()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, path, nil))
		assert.Contains(t, logs.String(), `"pattern":"`+route+`"`, "capability %q", name)
	}

	srv.tus = nil
	assert.NotContains(t, srv.agentCapabilities(), capTUSUpload)
}

func TestAgentHandshake_OutdatedClient(t *testing.T) {
	t.Parallel()
	srv, _, pairSvc := newPairingTestServer(t)
	srv.cfg().Agent.MinClientVersion = "v2.0.0"
	logs := &bytes.Buffer{}
	srv.log = slog.New(slog.NewJSONHandler(logs, nil))
	p, key, err := pairSvc.CreatePairing(context.Background(), "iPhone", "test", 0, func(agentID, apiKey string) []byte {
		return []byte("branchdam://server=http://test&key=" + apiKey + "&agent=" + agentID)
	})
	require.NoError(t, err)
	handler := srv.Handler()

	handshake := func(clientVersion string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"agentId": p.AgentID, "clientVersion": clientVersion})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", key.Plaintext)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		var hs struct {
			OK               bool     `json:"ok"`
			APIVersion       int      `json:"apiVersion"`
			Capabilities     []string `json:"capabilities"`
			MinClientVersion string   `json:"minClientVersion"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &hs))
		assert.True(t, hs.OK)
		assert.Equal(t, agentAPIVersion, hs.APIVersion)
		assert.Contains(t, hs.Capabilities, capRemovals)
		assert.Equal(t, "2.0.0", hs.MinClientVersion)
	}
	listed := func() pairingListItemDTO {
		t.Helper()
		rec := doAdmin(t, srv, http.MethodGet, "/api/v1/companion/pairings", nil)
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		var out ListPairingsOutput
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out.Body))
		require.Len(t, out.Body.Pairings, 1)
		return out.Body.Pairings[0]
	}

	before := srv.hub.Generation()
	handshake("1.0.0")
	handshake("1.0.0")
	assert.Equal(t, before+1, srv.hub.Generation(), "broadcast only when the version changes")
	assert.Equal(t, 1, strings.Count(logs.String(), "older than agent.minClientVersion"), "warned once")
	assert.Contains(t, logs.String(), `"level":"WARN","msg":"agent client is older`)
	got := listed()
	assert.Equal(t, "1.0.0", got.ClientVersion)
	assert.True(t, got.ClientOutdated)

	handshake("2.0.0")
	got = listed()
	assert.Equal(t, "2.0.0", got.ClientVersion)
	assert.False(t, got.ClientOutdated)
}

func TestBoundClientVersion(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "1.2.3", boundClientVersion(" 1.2.3\n"))
	assert.Equal(t, strings.Repeat("a", 63), boundClientVersion(strings.Repeat("a", 63)+"é"))
}
