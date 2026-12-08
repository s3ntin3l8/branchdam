package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00077CameraMake(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "camera_make.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 76); err != nil {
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
	queryMake := func(id int64) sql.NullString {
		t.Helper()
		var v sql.NullString
		if err := database.QueryRow(`SELECT camera_make FROM media_nodes WHERE id = ?1`, id).Scan(&v); err != nil {
			t.Fatalf("select camera_make for %d: %v", id, err)
		}
		return v
	}

	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	// 1: no EXIF:Make row
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'u1', 1, '/a/1.jpg', '1.jpg')`)
	// 2: empty/whitespace EXIF:Make row
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (2, 'u2', 1, '/a/2.jpg', '2.jpg')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (2, 'exiftool', 'EXIF:Make', '   ')`)
	// 3: several EXIF:Make rows (empty exiftool + valid ffprobe; plus valid exiftool + internal on node 4)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (3, 'u3', 1, '/a/3.jpg', '3.jpg')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (3, 'exiftool', 'EXIF:Make', '')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (3, 'ffprobe', 'EXIF:Make', '  DJI  ')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (4, 'u4', 1, '/a/4.jpg', '4.jpg')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (4, 'internal', 'EXIF:Make', 'FallbackMake')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (4, 'exiftool', 'EXIF:Make', 'SONY')`)

	if err := goose.UpTo(database, migrationsDir, 77); err != nil {
		t.Fatal(err)
	}

	if v := queryMake(1); v.Valid {
		t.Fatalf("node 1 camera_make = %q, want NULL", v.String)
	}
	if v := queryMake(2); v.Valid {
		t.Fatalf("node 2 camera_make = %q, want NULL", v.String)
	}
	if v := queryMake(3); !v.Valid || v.String != "DJI" {
		t.Fatalf("node 3 camera_make = %+v, want DJI", v)
	}
	if v := queryMake(4); !v.Valid || v.String != "SONY" {
		t.Fatalf("node 4 camera_make = %+v, want SONY", v)
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'ix_media_nodes_camera_make'`) != 1 {
		t.Fatal("ix_media_nodes_camera_make index missing")
	}

	if err := goose.DownTo(database, migrationsDir, 76); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'ix_media_nodes_camera_make'`) != 0 {
		t.Fatal("Down left ix_media_nodes_camera_make index")
	}
	if count(`SELECT COUNT(*) FROM pragma_table_info('media_nodes') WHERE name = 'camera_make'`) != 0 {
		t.Fatal("Down left camera_make column")
	}
}
