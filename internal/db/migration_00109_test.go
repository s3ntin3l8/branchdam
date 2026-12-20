package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00109FaceScanSampling(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "face_scan_sampling.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 108); err != nil {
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

	if err := goose.UpTo(database, migrationsDir, 109); err != nil {
		t.Fatal(err)
	}

	// A row from before the migration has no recorded sampling, so it
	// differs from every current setting and its video is rescanned once.
	var sampling string
	if err := database.QueryRow(`SELECT sampling FROM face_scan_state WHERE node_id = 1`).Scan(&sampling); err != nil {
		t.Fatal(err)
	}
	if sampling != "" {
		t.Fatalf("sampling = %q, want ''", sampling)
	}
	var model string
	if err := database.QueryRow(`SELECT model FROM face_scan_state WHERE node_id = 1`).Scan(&model); err != nil || model != "buffalo_l" {
		t.Fatalf("model = %q, %v; want it untouched", model, err)
	}

	if err := goose.DownTo(database, migrationsDir, 108); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('face_scan_state') WHERE name = 'sampling'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("Down left the sampling column")
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM face_scan_state`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("face_scan_state after Down = %d, %v; want 1", n, err)
	}
}
