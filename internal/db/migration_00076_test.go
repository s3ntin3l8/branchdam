package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00076WorkerFingerprints(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "fp.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 75); err != nil {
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

	// Populate existing tables before migrating up to 76.
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'u1', 1, '/a/1.mp4', '1.mp4')`)

	if err := goose.UpTo(database, migrationsDir, 76); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO worker_fingerprints (worker, fingerprint) VALUES ('transcription', 'abc123')`)
	if count(`SELECT COUNT(*) FROM worker_fingerprints WHERE worker = 'transcription' AND fingerprint = 'abc123'`) != 1 {
		t.Fatal("worker_fingerprints row not stored")
	}

	if err := goose.DownTo(database, migrationsDir, 75); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'worker_fingerprints'`) != 0 {
		t.Fatal("Down left worker_fingerprints table")
	}
	if count(`SELECT COUNT(*) FROM media_nodes WHERE id = 1`) != 1 {
		t.Fatal("Down affected media_nodes")
	}
}
