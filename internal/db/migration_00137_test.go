package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00137FinalsKeepsEveryEdge(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "finals.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 136); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string) {
		t.Helper()
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES
		(1, 'n1', 1, '/a/1', '1'), (2, 'n2', 1, '/a/2', '2'), (3, 'n3', 1, '/a/3', '3')`)
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver,
		evidence_json, review_state, reviewed_at, reviewed_by, is_active, review_source) VALUES
		(1, 2, 'DERIVED_FROM', 0.9, 2, 'r', '{"a":1}', 'CONFIRMED', 5, 'me', 1, 'human'),
		(1, 3, 'FINAL_EXPORT', 0.6, 2, 'r', '{}', 'REJECTED', 6, 'bot', 0, 'assistant'),
		(2, 3, 'PROXY_OF', 0.7, 3, 'r', '{}', 'NEEDS_REVIEW', NULL, NULL, 1, NULL)`)
	const dump = `SELECT group_concat(r, ';') FROM (SELECT concat_ws('/', id, source_node_id, target_node_id,
		relationship_type, confidence, tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
		created_at, updated_at, is_active, review_source) AS r FROM media_edges ORDER BY id)`
	read := func() (got string) {
		t.Helper()
		if err := database.QueryRow(dump).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := read()
	if err := goose.UpTo(database, migrationsDir, 137); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != want {
		t.Fatalf("edges changed:\n got %s\nwant %s", got, want)
	}
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver)
		VALUES (1, 2, 'USED_IN', 1, 1, 'r')`)
	for _, bad := range []string{
		// The unique constraint and the foreign keys survive the rebuild.
		`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver)
			VALUES (1, 2, 'USED_IN', 1, 1, 'r')`,
		`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver)
			VALUES (1, 99, 'USED_IN', 1, 1, 'r')`,
		`INSERT INTO finals (node_id, rendered_at) VALUES (99, 1)`,
	} {
		if _, err := database.Exec(bad); err == nil {
			t.Fatalf("accepted: %s", bad)
		}
	}
	var n int
	for view, wantRows := range map[string]int{"version_edges": 1, "v_media_edges_resolved": 3, "companion_edges": 0} {
		if err := database.QueryRow(`SELECT COUNT(*) FROM ` + view).Scan(&n); err != nil || n != wantRows {
			t.Fatalf("%s = %d rows (%v), want %d", view, n, err, wantRows)
		}
	}
	if err := goose.DownTo(database, migrationsDir, 136); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != want {
		t.Fatalf("edges after down:\n got %s\nwant %s", got, want)
	}
}
