package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00049NodeLocations(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "locations.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 48); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO users (username, email, is_admin, source, created_at, created_by, auth_provider, external_uid, password_hash)
		VALUES ('alice', 'alice@example.com', 1, 'local', unixepoch(), 'test', 'local', 'uid:alice', 'hash')`)
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'archive', '/archive', 'TIER1_LOCAL_SCRATCH')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'node-1', 1, '/archive/plain.jpg', 'plain.jpg')`)
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id) VALUES (1, 'zebrastripe', 'user', 1)`)

	if err := goose.UpTo(database, migrationsDir, 49); err != nil {
		t.Fatal(err)
	}
	count := func(match string) int {
		t.Helper()
		var n int
		if err := database.QueryRow(`SELECT COUNT(*) FROM media_nodes_fts WHERE media_nodes_fts MATCH ?`, match).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The rebuilt index keeps what 00048 indexed.
	if count("zebrastripe") != 1 || count("plain") != 1 {
		t.Fatal("00049 lost existing FTS content")
	}

	exec(`INSERT INTO node_locations (node_id, lat, lon, source, country_code, country, admin1, city, geocoder_version)
		VALUES (1, 38.72, -9.14, 'exif', 'PT', 'Portugal', 'Lisbon', 'Lisbon', 1)`)
	if count("portugal") != 1 {
		t.Fatal("country not searchable after insert")
	}
	exec(`UPDATE node_locations SET city = 'Sintra', country = 'Portugal' WHERE node_id = 1`)
	if count("sintra") != 1 {
		t.Fatal("city not refreshed after update")
	}

	exec(`INSERT INTO places (id, name, lat, lon, radius_m, created_by_user_id) VALUES (1, 'Quintaestudio', 38.72, -9.14, 500, 1)`)
	exec(`INSERT INTO node_places (node_id, place_id) VALUES (1, 1)`)
	if count("quintaestudio") != 1 {
		t.Fatal("place not searchable")
	}
	exec(`UPDATE places SET name = 'Riverloft' WHERE id = 1`)
	if count("riverloft") != 1 || count("quintaestudio") != 0 {
		t.Fatal("place rename did not refresh the index")
	}
	exec(`DELETE FROM node_places WHERE node_id = 1`)
	if count("riverloft") != 0 {
		t.Fatal("place still indexed after membership removed")
	}
	exec(`DELETE FROM node_locations WHERE node_id = 1`)
	if count("sintra") != 0 {
		t.Fatal("city still indexed after location removed")
	}

	// Constraints.
	for _, bad := range []string{
		`INSERT INTO node_locations (node_id, lat, lon, source, geocoder_version) VALUES (1, 91, 0, 'exif', 1)`,
		`INSERT INTO node_locations (node_id, lat, lon, source, geocoder_version) VALUES (1, 1, 1, 'robot', 1)`,
		`INSERT INTO node_locations (node_id, lat, lon, source, geocoder_version) VALUES (1, 1, 1, 'user', 1)`,
		`INSERT INTO node_locations (node_id, lat, lon, source, geocoder_version) VALUES (1, 1, 1, 'lineage', 1)`,
		`INSERT INTO places (name, lat, lon, radius_m, created_by_user_id) VALUES ('riverloft', 0, 0, 100, 1)`,
		`INSERT INTO places (name, lat, lon, radius_m, created_by_user_id) VALUES ('Tiny', 0, 0, 5, 1)`,
		`INSERT INTO places (name, lat, lon, radius_m, created_by_user_id) VALUES (' Padded', 0, 0, 100, 1)`,
		`DELETE FROM media_nodes WHERE id = 1 AND EXISTS (SELECT 1 FROM node_locations)`,
	} {
		if bad == `DELETE FROM media_nodes WHERE id = 1 AND EXISTS (SELECT 1 FROM node_locations)` {
			exec(`INSERT INTO node_locations (node_id, lat, lon, source, geocoder_version) VALUES (1, 1, 1, 'exif', 1)`)
		}
		if _, err := database.Exec(bad); err == nil {
			t.Fatalf("accepted: %s", bad)
		}
	}

	if err := goose.DownTo(database, migrationsDir, 48); err != nil {
		t.Fatal(err)
	}
	var leftover int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('node_locations', 'places', 'node_places')`).Scan(&leftover); err != nil {
		t.Fatal(err)
	}
	if leftover != 0 {
		t.Fatalf("Down left location tables (%d)", leftover)
	}
	if count("zebrastripe") != 1 || count("plain") != 1 {
		t.Fatal("Down lost the 00048 index")
	}
	// The 00048 triggers are back.
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id) VALUES (1, 'afterdown', 'user', 1)`)
	if count("afterdown") != 1 {
		t.Fatal("asset_tags trigger missing after Down")
	}
}
