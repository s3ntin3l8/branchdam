package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00079UploadNamingMetadata(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "upload_naming.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 78); err != nil {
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

	if err := goose.UpTo(database, migrationsDir, 79); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE media_nodes SET upload_camera_model = 'Pixel 9 Pro', upload_captured_at_unix = 1787998200 WHERE id = 1`)

	var model string
	var ts int64
	if err := database.QueryRow(`SELECT upload_camera_model, upload_captured_at_unix FROM media_nodes WHERE id = 1`).Scan(&model, &ts); err != nil {
		t.Fatal(err)
	}
	if model != "Pixel 9 Pro" || ts != 1787998200 {
		t.Fatalf("got (%q, %d), want ('Pixel 9 Pro', 1787998200)", model, ts)
	}

	if err := goose.DownTo(database, migrationsDir, 78); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('media_nodes') WHERE name IN ('upload_camera_model', 'upload_captured_at_unix')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("Down left %d upload naming columns", n)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM media_nodes`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("media_nodes after Down = %d, %v; want 1", n, err)
	}
}
