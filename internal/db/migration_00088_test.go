package db

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00088AddsFrameOfEdge(t *testing.T) {
	writerDB := openRawWriter(t, filepath.Join(t.TempDir(), "frame-of.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(writerDB, migrationsDir, 87); err != nil {
		t.Fatalf("migrate to 87: %v", err)
	}
	exec := func(stmt string) {
		t.Helper()
		if _, err := writerDB.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER2_EXPORTS')`)
	for _, n := range []string{"1", "2", "3"} {
		exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, file_ext)
			VALUES (` + n + `, '018f0000-0000-7000-8000-00000000000` + n + `', 1, '/a/` + n + `.jpg', '` + n + `.jpg', 'jpg')`)
	}
	exec(`INSERT INTO media_edges (id, source_node_id, target_node_id, relationship_type, confidence, tier,
		resolver, evidence_json, review_state, reviewed_at, reviewed_by, created_at, updated_at, is_active, review_source)
		VALUES (7, 1, 2, 'DERIVED_FROM', 0.7, 2, 'manual', '{"a":1}', 'CONFIRMED', 11, 'admin', 12, 13, 0, 'human')`)

	const snapshot = `SELECT group_concat(id || '|' || source_node_id || '|' || target_node_id || '|' ||
		relationship_type || '|' || confidence || '|' || tier || '|' || resolver || '|' || evidence_json || '|' ||
		review_state || '|' || reviewed_at || '|' || reviewed_by || '|' || created_at || '|' || updated_at || '|' ||
		is_active || '|' || review_source) FROM media_edges WHERE relationship_type <> 'FRAME_OF'`
	const schema = `SELECT group_concat(name, ',') FROM (SELECT name FROM sqlite_master
		WHERE tbl_name = 'media_edges' OR name IN ('v_media_edges_resolved', 'companion_edges', 'companion_nodes')
		ORDER BY name)`
	query := func(q string) string {
		t.Helper()
		var got sql.NullString
		if err := writerDB.QueryRow(q).Scan(&got); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return got.String
	}
	rows, objects := query(snapshot), query(schema)
	check := func(stage string) {
		t.Helper()
		if got := query(snapshot); got != rows {
			t.Errorf("%s: edges = %q, want %q", stage, got, rows)
		}
		if got := query(schema); got != objects {
			t.Errorf("%s: indexes and views = %q, want %q", stage, got, objects)
		}
		if got := query(`SELECT count(*) FROM pragma_foreign_key_check`); got != "0" {
			t.Errorf("%s: %s foreign key violations", stage, got)
		}
		if got := query(`SELECT count(*) FROM pragma_foreign_key_list('media_edges') WHERE on_delete = 'RESTRICT'`); got != "2" {
			t.Errorf("%s: %s RESTRICT foreign keys, want 2", stage, got)
		}
	}
	const insertFrame = `INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver)
		VALUES (1, 3, 'FRAME_OF', 1, 1, 'frame_set')`
	const accept = `UPDATE media_edges SET review_state = 'AUTO_ACCEPTED' WHERE relationship_type = 'FRAME_OF'`

	if _, err := writerDB.Exec(insertFrame); err == nil {
		t.Fatal("FRAME_OF accepted before the migration")
	}
	if err := goose.Up(writerDB, migrationsDir); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	check("up")
	// Down and up again with only pre-existing types.
	if err := goose.DownTo(writerDB, migrationsDir, 87); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("down")
	if err := goose.Up(writerDB, migrationsDir); err != nil {
		t.Fatalf("migrate up again: %v", err)
	}

	const folded = `SELECT count(*) FROM companion_nodes WHERE node_id = 3`
	exec(insertFrame)
	if got := query(folded); got != "0" {
		t.Errorf("unreviewed frame folded %s times, want 0", got)
	}
	exec(accept)
	if got := query(folded); got != "1" {
		t.Errorf("accepted frame folded %s times, want 1", got)
	}
	err := goose.DownTo(writerDB, migrationsDir, 87)
	if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("down with a FRAME_OF row: err = %v, want a refusal", err)
	}
	if got := query(`SELECT count(*) FROM media_edges`); got != "2" {
		t.Errorf("edges after the refused down = %s, want 2", got)
	}
}
