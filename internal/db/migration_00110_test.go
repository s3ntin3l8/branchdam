package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00110FaceAppearanceFrames(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "face_appearance_frames.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 109); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'u1', 1, '/a/1.mp4', '1.mp4')`)
	exec(`INSERT INTO face_scan_state (node_id, state, reason, attempts, model, stamp, frames) VALUES (1, 'DONE', '', 0, 'buffalo_l', '100:10', 8)`)

	if err := goose.UpTo(database, migrationsDir, 110); err != nil {
		t.Fatal(err)
	}

	// An existing scan row has no recorded step.
	var step int64
	if err := database.QueryRow(`SELECT sample_step_ms FROM face_scan_state WHERE node_id = 1`).Scan(&step); err != nil || step != 0 {
		t.Fatalf("sample_step_ms = %d, %v; want 0", step, err)
	}

	exec(`INSERT INTO face_clusters (id, embedding_sum, n) VALUES (1, x'00', 0)`)
	exec(`INSERT INTO face_appearances (id, node_id, cluster_id, embedding, best_score, best_frame_ms, x1, y1, x2, y2, first_ms, last_ms, frames, state, similarity, model)
		VALUES (1, 1, 1, x'00', 0.9, 0, 0, 0, 1, 1, 0, 0, 1, 'UNNAMED', 0, 'm')`)
	exec(`INSERT INTO face_appearance_frames (appearance_id, frame_ms, x1, y1, x2, y2, score) VALUES (1, 5000, 0.1, 0.1, 0.5, 0.5, 0.9)`)

	// The primary key is one row per appearance and frame time.
	if _, err := database.Exec(`INSERT INTO face_appearance_frames (appearance_id, frame_ms, x1, y1, x2, y2, score) VALUES (1, 5000, 0, 0, 1, 1, 0.5)`); err == nil {
		t.Fatal("duplicate (appearance_id, frame_ms) accepted")
	}
	// RESTRICT: an appearance with frame rows cannot be deleted.
	if _, err := database.Exec(`DELETE FROM face_appearances WHERE id = 1`); err == nil {
		t.Fatal("appearance with frame rows deleted; want a foreign-key failure")
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'face_appearance_frames'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("triggers on face_appearance_frames = %d, %v; want none", n, err)
	}

	if err := goose.DownTo(database, migrationsDir, 109); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'face_appearance_frames'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("Down left face_appearance_frames (%d, %v)", n, err)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('face_scan_state') WHERE name = 'sample_step_ms'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("Down left sample_step_ms (%d, %v)", n, err)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM face_scan_state`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("face_scan_state after Down = %d, %v; want 1", n, err)
	}
}
