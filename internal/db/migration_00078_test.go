package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00078RepathMoves(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "repath.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 77); err != nil {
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

	if err := goose.UpTo(database, migrationsDir, 78); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO repath_moves (storage_location_id, node_id, from_path, to_path, size_bytes, mtime_ns) VALUES (1, 1, '/a/1.jpg', '/a/b/1.jpg', 1, 1)`)
	exec(`INSERT INTO repath_runs (storage_location_id) VALUES (1)`)

	if err := goose.DownTo(database, migrationsDir, 77); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name LIKE '%repath%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("Down left %d re-path objects", n)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM media_nodes`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("media_nodes after Down = %d, %v; want 1", n, err)
	}
}
