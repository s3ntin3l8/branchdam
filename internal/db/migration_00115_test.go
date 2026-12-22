package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00115FoldsCameraPairCompanions(t *testing.T) {
	writerDB := openRawWriter(t, filepath.Join(t.TempDir(), "companion-camera-pair.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(writerDB, migrationsDir, 114); err != nil {
		t.Fatalf("migrate to 114: %v", err)
	}
	exec := func(stmt string) {
		t.Helper()
		if _, err := writerDB.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	query := func(q string) string {
		t.Helper()
		var got sql.NullString
		if err := writerDB.QueryRow(q).Scan(&got); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return got.String
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER2_EXPORTS')`)
	for _, n := range []struct{ id, ext string }{
		{"1", "arw"},
		{"2", "jpg"},
		{"3", "jpg"},
		{"4", "heic"},
		{"5", "jpg"},
		{"6", "png"},
		{"7", "jpg"},
		{"8", "jpg"},
	} {
		exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, file_ext, captured_at_unix)
			VALUES (` + n.id + `, '018f0000-0000-7000-8000-00000000000` + n.id + `', 1, '/a/` + n.id + `.` + n.ext + `', '` + n.id + `.` + n.ext + `', '` + n.ext + `', 1000)`)
	}
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver, review_state)
		VALUES (1, 2, 'CAMERA_PAIR', 0.9, 2, 'filename_stem', 'AUTO_ACCEPTED')`)
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver, review_state)
		VALUES (1, 3, 'CAMERA_PAIR', 0.7, 2, 'filename_stem', 'NEEDS_REVIEW')`)
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver, review_state, reviewed_at)
		VALUES (1, 4, 'CAMERA_PAIR', 0.9, 2, 'filename_stem', 'CONFIRMED', 100)`)
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver, review_state, reviewed_at)
		VALUES (1, 5, 'CAMERA_PAIR', 0.9, 2, 'filename_stem', 'REJECTED', 100)`)
	// Non-JPEG/HEIC target and non-RAW source must not fold as CAMERA_PAIR companions.
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver, review_state)
		VALUES (1, 6, 'CAMERA_PAIR', 0.9, 2, 'manual', 'AUTO_ACCEPTED')`)
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver, review_state)
		VALUES (7, 8, 'CAMERA_PAIR', 0.9, 2, 'manual', 'AUTO_ACCEPTED')`)

	const folded = `SELECT coalesce(group_concat(node_id, ','), '') FROM (SELECT node_id FROM companion_nodes ORDER BY node_id)`
	const versions = `SELECT coalesce(group_concat(parent_id || '>' || node_id, ','), '') FROM (SELECT parent_id, node_id FROM version_edges ORDER BY parent_id, node_id)`

	if got := query(folded); got != "" {
		t.Fatalf("before 00115: companion_nodes = %q, want empty", got)
	}
	if err := goose.Up(writerDB, migrationsDir); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	if got := query(folded); got != "2,4" {
		t.Errorf("after up: companion_nodes = %q, want 2,4", got)
	}
	if got := query(versions); got != "1>6,7>8" {
		t.Errorf("after up: version_edges = %q, want 1>6,7>8", got)
	}
	if err := goose.DownTo(writerDB, migrationsDir, 114); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if got := query(folded); got != "" {
		t.Errorf("after down: companion_nodes = %q, want empty", got)
	}
	if err := goose.Up(writerDB, migrationsDir); err != nil {
		t.Fatalf("migrate up again: %v", err)
	}
	if got := query(folded); got != "2,4" {
		t.Errorf("after up again: companion_nodes = %q, want 2,4", got)
	}
}
