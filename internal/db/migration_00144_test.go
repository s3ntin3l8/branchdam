package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00144MarksUnmovedConfirmedSuggestions(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "estimates.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 143); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string) {
		t.Helper()
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO users (id, username, password_hash, created_at, created_by) VALUES (7, 'bob', 'x', 0, 'test')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES
		(1, 'n1', 1, '/a/1', '1'), (2, 'n2', 1, '/a/2', '2'), (3, 'n3', 1, '/a/3', '3'), (4, 'n4', 1, '/a/4', '4')`)
	exec(`INSERT INTO node_location_suggestions (id, node_id, lat, lon, basis_node_id, state, reviewed_by_user_id, reviewed_at) VALUES
		(10, 2, 38.7223, -9.1393, 1, 'CONFIRMED', 7, 5),
		(11, 3, 38.7223, -9.1393, 1, 'CONFIRMED', 7, 5),
		(12, 4, 38.7223, -9.1393, 1, 'REJECTED', 7, 5)`)
	// 2 is where it was proposed, 3 was moved, 4 was placed there by hand.
	exec(`INSERT INTO node_locations (node_id, lat, lon, source, geocoder_version, set_by_user_id) VALUES
		(1, 38.7223, -9.1393, 'exif', 1, NULL), (2, 38.7223, -9.1393, 'user', 1, 7),
		(3, 38.73, -9.1393, 'user', 1, 7), (4, 38.7223, -9.1393, 'user', 1, 7)`)
	if err := goose.UpTo(database, migrationsDir, 144); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]sql.NullInt64{1: {}, 2: {Int64: 10, Valid: true}, 3: {}, 4: {}} {
		var got sql.NullInt64
		if err := database.QueryRow(`SELECT suggestion_id FROM node_locations WHERE node_id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("node %d suggestion_id = %+v, want %+v", id, got, want)
		}
	}
	if err := goose.DownTo(database, migrationsDir, 143); err != nil {
		t.Fatal(err)
	}
}
