package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00054And00055Faces(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "faces.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 53); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := database.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	fts := func(match string) int {
		return count(`SELECT COUNT(*) FROM media_nodes_fts WHERE media_nodes_fts MATCH ?`, match)
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'n1', 1, '/a/x.mov', 'x.mov')`)
	exec(`INSERT INTO node_people (node_id, person_name, source, immich_person_id) VALUES (1, 'Immichperson', 'immich', 'p1')`)
	exec(`INSERT INTO node_people_hidden (node_id, person_name) VALUES (1, 'Gone')`)
	if _, err := database.Exec(`INSERT INTO node_people (node_id, person_name, source) VALUES (1, 'Early', 'faces')`); err == nil {
		t.Fatal("faces source accepted before 00055")
	}

	if err := goose.UpTo(database, migrationsDir, 55); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM node_people WHERE source = 'immich' AND immich_person_id = 'p1'`) != 1 {
		t.Fatal("rebuild lost a node_people row")
	}
	if fts("immichperson") != 1 {
		t.Fatal("rebuild lost the FTS entry")
	}
	exec(`INSERT INTO node_people (node_id, person_name, source) VALUES (1, 'Facefound', 'faces')`)
	exec(`INSERT INTO node_people (node_id, person_name, source, source_node_id) VALUES (1, 'Proxied', 'faces_proxy', 1)`)
	if fts("facefound") != 1 {
		t.Fatal("node_people FTS trigger missing after the rebuild")
	}
	if _, err := database.Exec(`INSERT INTO node_people (node_id, person_name, source) VALUES (1, 'X', 'robot')`); err == nil {
		t.Fatal("unknown source accepted")
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_node_people_name'`) != 1 {
		t.Fatal("idx_node_people_name not recreated")
	}

	// 00054 tables and constraints.
	exec(`INSERT INTO face_clusters (person_name, embedding_sum, n) VALUES ('Anna', x'00', 1)`)
	if _, err := database.Exec(`INSERT INTO face_clusters (person_name, embedding_sum) VALUES ('anna', x'00')`); err == nil {
		t.Fatal("duplicate name (case-insensitive) accepted")
	}
	exec(`INSERT INTO face_appearances (node_id, cluster_id, embedding, best_score, best_frame_ms, x1, y1, x2, y2,
	      first_ms, last_ms, frames, state, assigned_by, model) VALUES (1, 1, x'00', 0.9, 0, 0, 0, 1, 1, 0, 0, 1, 'ASSIGNED', 'auto', 'buffalo_l')`)
	if _, err := database.Exec(`INSERT INTO face_appearances (node_id, cluster_id, embedding, best_score, best_frame_ms, x1, y1, x2, y2,
	      first_ms, last_ms, frames, state, model) VALUES (1, 1, x'00', 0.9, 0, 0, 0, 1, 1, 0, 0, 1, 'ASSIGNED', 'm')`); err == nil {
		t.Fatal("ASSIGNED without assigned_by accepted")
	}
	exec(`DELETE FROM face_appearances`)
	exec(`INSERT INTO face_appearances (node_id, cluster_id, embedding, best_score, best_frame_ms, x1, y1, x2, y2,
	      first_ms, last_ms, frames, state, model) VALUES (1, 1, x'00', 0.9, 0, 0, 0, 1, 1, 0, 0, 1, 'UNNAMED', 'm')`)
	if count(`SELECT id FROM face_appearances`) != 2 {
		t.Fatal("appearance id reused after delete (AUTOINCREMENT missing)")
	}

	if err := goose.DownTo(database, migrationsDir, 53); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'face_%'`) != 0 {
		t.Fatal("Down left face tables")
	}
	if count(`SELECT COUNT(*) FROM node_people WHERE source IN ('faces', 'faces_proxy')`) != 0 ||
		count(`SELECT COUNT(*) FROM node_people WHERE source = 'immich'`) != 1 {
		t.Fatal("Down did not drop exactly the face rows")
	}
	if fts("facefound") != 0 || fts("immichperson") != 1 {
		t.Fatal("FTS not rebuilt on Down")
	}
	if count(`SELECT COUNT(*) FROM node_people_hidden`) != 1 {
		t.Fatal("hidden rows lost")
	}
}
