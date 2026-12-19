package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00100ClipScanSampling(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "clip_scan_sampling.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 99); err != nil {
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
	exec(`INSERT INTO clip_scan_state (node_id, state, reason, attempts, model, stamp, version, frames) VALUES (1, 'DONE', '', 0, 'ViT-B-32', '100:10', '1', 8)`)

	if err := goose.UpTo(database, migrationsDir, 100); err != nil {
		t.Fatal(err)
	}

	// A row from before the migration has no recorded sampling, so it
	// differs from every current setting and its video is re-embedded once.
	var sampling string
	if err := database.QueryRow(`SELECT sampling FROM clip_scan_state WHERE node_id = 1`).Scan(&sampling); err != nil {
		t.Fatal(err)
	}
	if sampling != "" {
		t.Fatalf("sampling = %q, want ''", sampling)
	}
	var version string
	if err := database.QueryRow(`SELECT version FROM clip_scan_state WHERE node_id = 1`).Scan(&version); err != nil || version != "1" {
		t.Fatalf("version = %q, %v; want it untouched", version, err)
	}

	if err := goose.DownTo(database, migrationsDir, 99); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('clip_scan_state') WHERE name = 'sampling'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("Down left the sampling column")
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM clip_scan_state`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("clip_scan_state after Down = %d, %v; want 1", n, err)
	}
}
