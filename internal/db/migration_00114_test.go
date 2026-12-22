package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00114AddsCameraPairEdge(t *testing.T) {
	writerDB := openRawWriter(t, filepath.Join(t.TempDir(), "camera-pair.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(writerDB, migrationsDir, 113); err != nil {
		t.Fatalf("migrate to 113: %v", err)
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
	for _, n := range []struct{ id, ext string }{{"1", "arw"}, {"2", "jpg"}, {"3", "jpg"}} {
		exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, file_ext, captured_at_unix)
			VALUES (` + n.id + `, '018f0000-0000-7000-8000-00000000000` + n.id + `', 1, '/a/` + n.id + `.` + n.ext + `', '` + n.id + `.` + n.ext + `', '` + n.ext + `', 1000)`)
	}
	exec(`INSERT INTO media_edges (id, source_node_id, target_node_id, relationship_type, confidence, tier,
		resolver, evidence_json, review_state, reviewed_at, reviewed_by, created_at, updated_at, is_active, review_source)
		VALUES (7, 1, 2, 'DERIVED_FROM', 0.7, 2, 'manual', '{"a":1}', 'CONFIRMED', 11, 'admin', 12, 13, 0, 'human')`)

	const snapshot = `SELECT group_concat(id || '|' || source_node_id || '|' || target_node_id || '|' ||
		relationship_type || '|' || confidence || '|' || tier || '|' || resolver || '|' || evidence_json || '|' ||
		review_state || '|' || reviewed_at || '|' || reviewed_by || '|' || created_at || '|' || updated_at || '|' ||
		is_active || '|' || review_source) FROM media_edges WHERE relationship_type <> 'CAMERA_PAIR'`
	const schema = `SELECT group_concat(name, ',') FROM (SELECT name FROM sqlite_master
		WHERE tbl_name = 'media_edges' OR type = 'view' ORDER BY name)`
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
		for _, v := range []string{"v_media_edges_resolved", "companion_edges", "companion_nodes",
			"version_edges", "version_edges_cover", "version_edges_rest", "preview_clip_candidates"} {
			query(`SELECT count(*) FROM ` + v)
		}
	}
	const insertPair = `INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver, review_state)
		VALUES (1, 3, 'CAMERA_PAIR', 0.9, 2, 'filename_stem', 'AUTO_ACCEPTED')`

	if _, err := writerDB.Exec(insertPair); err == nil {
		t.Fatal("CAMERA_PAIR accepted before the migration")
	}
	if err := goose.UpTo(writerDB, migrationsDir, 114); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	check("up")
	if err := goose.DownTo(writerDB, migrationsDir, 113); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("down")
	if err := goose.UpTo(writerDB, migrationsDir, 114); err != nil {
		t.Fatalf("migrate up again: %v", err)
	}

	exec(insertPair)
	// The pair is still a version stack: the JPEG covers, the RAW folds under it.
	if got := query(`SELECT parent_id || '>' || node_id FROM version_edges`); got != "3>1" {
		t.Errorf("version_edges = %q, want 3>1", got)
	}

	// Down converts the pair to DERIVED_FROM; node 1 -> 2 already has a
	// DERIVED_FROM row (id 7), which keeps the lineage over the duplicate.
	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, resolver, review_state)
		VALUES (1, 2, 'CAMERA_PAIR', 0.9, 2, 'filename_stem', 'AUTO_ACCEPTED')`)
	if err := goose.DownTo(writerDB, migrationsDir, 113); err != nil {
		t.Fatalf("migrate down with CAMERA_PAIR rows: %v", err)
	}
	if got := query(`SELECT group_concat(source_node_id || '>' || target_node_id || ':' || relationship_type, ',')
		FROM (SELECT * FROM media_edges ORDER BY id)`); got != "1>2:DERIVED_FROM,1>3:DERIVED_FROM" {
		t.Errorf("edges after down = %q", got)
	}
	if got := query(`SELECT count(*) FROM pragma_foreign_key_check`); got != "0" {
		t.Errorf("down: %s foreign key violations", got)
	}
}
