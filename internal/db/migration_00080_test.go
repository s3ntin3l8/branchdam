package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00080ProbeFingerprint(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "probe_fingerprint.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 79); err != nil {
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

	if err := goose.UpTo(database, migrationsDir, 80); err != nil {
		t.Fatal(err)
	}

	var fp string
	if err := database.QueryRow(`SELECT probe_fingerprint FROM media_nodes WHERE id = 1`).Scan(&fp); err != nil {
		t.Fatal(err)
	}
	if fp != "" {
		t.Fatalf("pre-existing row probe_fingerprint = %q, want ''", fp)
	}

	exec(`UPDATE media_nodes SET probe_fingerprint = '1;exiftool=true;ffprobe=true' WHERE id = 1`)
	if err := database.QueryRow(`SELECT probe_fingerprint FROM media_nodes WHERE id = 1`).Scan(&fp); err != nil {
		t.Fatal(err)
	}
	if fp != "1;exiftool=true;ffprobe=true" {
		t.Fatalf("updated probe_fingerprint = %q, want '1;exiftool=true;ffprobe=true'", fp)
	}

	if err := goose.DownTo(database, migrationsDir, 79); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('media_nodes') WHERE name = 'probe_fingerprint'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("Down left probe_fingerprint column")
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM media_nodes`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("media_nodes after Down = %d, %v; want 1", n, err)
	}
}
