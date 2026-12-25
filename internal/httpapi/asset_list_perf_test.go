package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/sse"
)

// benchmarkListLibrary seeds n nodes, half of them folded under another one
// (stacks of three in every group of four), and returns a server over them.
func benchmarkListLibrary(b *testing.B, n int) (http.Handler, *db.DB) {
	b.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(b.TempDir(), "list-perf.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = database.Close() })
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'bench', '/bench', 'TIER1_LOCAL_SCRATCH')`, nil},
		{`WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM s WHERE i < ?)
		  INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, file_ext,
		    size_bytes, mtime_unix, indexing_status, graph_status, lifecycle_state)
		  SELECT i, printf('00000000-0000-7000-8000-%012d', i), 1, printf('/bench/%d.mp4', i),
		    printf('%d.mp4', i), '.mp4', i, i, 'INDEXED_SHALLOW', 'UNLINKED', 'ACTIVE' FROM s`, []any{n}},
		{`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier,
		    resolver, evidence_json, review_state)
		  SELECT m.id - (m.id - 1) % 4, m.id, 'DERIVED_FROM', 0.95, 2, 'bench', '{}', 'AUTO_ACCEPTED'
		  FROM media_nodes m WHERE (m.id - 1) % 4 IN (1, 2)`, nil},
	} {
		if _, err := database.ExecInTx(ctx, stmt.sql, stmt.args...); err != nil {
			b.Fatal(err)
		}
	}
	srv := New(Deps{Config: &config.Config{}, DB: database, Hub: sse.New(), Version: "bench"})
	return srv.Handler(), database
}

// BenchmarkAssetList times the default list request (stacking on) over a
// 20,000-asset library. "changed" commits a write before every request, so no
// total can be reused; "unchanged" is scrolling a library at rest.
func BenchmarkAssetList(b *testing.B) {
	handler, database := benchmarkListLibrary(b, 20_000)
	get := func(b *testing.B) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets", nil)
		req.Header.Set("X-Authentik-Username", "bench")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			b.Fatalf("status %d: %s", rr.Code, rr.Body.String())
		}
	}
	b.Run("changed", func(b *testing.B) {
		for b.Loop() {
			b.StopTimer()
			if _, err := database.ExecInTx(context.Background(), `UPDATE media_nodes SET size_bytes = size_bytes + 1 WHERE id = 1`); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			get(b)
		}
	})
	b.Run("unchanged", func(b *testing.B) {
		for b.Loop() {
			get(b)
		}
	})
}
