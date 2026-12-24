package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

const routeTestAgentKey = "01234567890123456789012345678901" // 32 chars

// fullTestServer builds a Server with a live worker pool and a real,
// running goroutine set -- unlike testServer(t) in server_test.go, which
// deliberately skips Pool.Run since the four basic tests never submit
// work. Route tests that trigger a scan need the pool actually consuming
// jobs.
func fullTestServer(t *testing.T) (*Server, *db.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "routes.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	pool := workers.New[string](2, 16)
	pool.Run(ctx)

	srv := New(Deps{
		Config: &config.Config{HTTP: config.HTTP{AccessLog: true}},
		DB:     database, Prober: probe.New(), Pool: pool,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(),
		Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	return srv, database
}

// doJSON simulates the happy-path browser request: a real deployment always
// sits behind Traefik's ForwardAuth, which asserts X-Authentik-Username
// (see docs/forward-auth.md), so every request that reaches this server has
// one. #164: since RequireAdmin now fails closed on a mutating route when
// that header is absent (Principal.Authenticated), a doJSON call carrying
// no headers at all would no longer represent normal browser traffic.
// Tests that specifically exercise absent-header or non-admin behavior
// (TestMutatingRoutesAuthorization, TestOpenAPIEndpointExposure,
// TestSyncRetryRequiresAdmin) build their requests directly instead of
// through doJSON, so they are unaffected by this default.
func doJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Authentik-Username", "doJSON-test-user")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// fakeExiftoolOnPath puts a do-nothing "exiftool" first on PATH so a
// probe.New() built afterwards reports exiftool as available. Only for
// paths that never run it (the dry run plans from stored metadata).
func fakeExiftoolOnPath(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake exiftool: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
