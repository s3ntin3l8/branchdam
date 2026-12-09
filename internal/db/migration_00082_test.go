package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00082ClipScanVersion(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "clip_scan_version.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 81); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'u1', 1, '/a/1.jpg', '1.jpg')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (2, 'u2', 1, '/a/2.jpg', '2.jpg')`)
	exec(`INSERT INTO clip_scan_state (node_id, state, reason, attempts, model, stamp, frames) VALUES (1, 'DONE', '', 0, 'ViT-B-32', '100:10', 1)`)
	exec(`INSERT INTO clip_scan_state (node_id, state, reason, attempts, model, stamp, frames) VALUES (2, 'FAILED', 'boom', 3, 'ViT-B-32', '100:10', 0)`)

	if err := goose.UpTo(database, migrationsDir, 82); err != nil {
		t.Fatal(err)
	}

	for _, id := range []int64{1, 2} {
		var version string
		if err := database.QueryRow(`SELECT version FROM clip_scan_state WHERE node_id = ?`, id).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != "1" {
			t.Fatalf("node %d version = %q, want '1'", id, version)
		}
	}

	if err := goose.DownTo(database, migrationsDir, 81); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('clip_scan_state') WHERE name = 'version'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("Down left version column")
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM clip_scan_state`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("clip_scan_state after Down = %d, %v; want 2", n, err)
	}
}
