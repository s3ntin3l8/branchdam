package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestMigration00120AssetFieldsPick: every asset_fields row survives the
// rebuild, catalog picks and ratings of -1 are backfilled, search still
// follows field writes through the recreated triggers, and Down drops only
// the pick rows.
func TestMigration00120AssetFieldsPick(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "pick.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 119); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string) {
		t.Helper()
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	dump := func(where string) string {
		t.Helper()
		var v string
		if err := database.QueryRow(`SELECT coalesce(group_concat(r, ';'), '') FROM (
			SELECT concat_ws('/', node_id, field, value, source) AS r FROM asset_fields
			WHERE ` + where + ` ORDER BY node_id, field, source)`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO users (id, username, password_hash, created_at, created_by) VALUES (7, 'bob', 'x', 0, 'test')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES
		(1, 'n1', 1, '/a/one.jpg', 'one.jpg'), (2, 'n2', 1, '/a/two.jpg', 'two.jpg'), (3, 'n3', 1, '/a/three.jpg', 'three.jpg')`)
	exec(`INSERT INTO asset_fields (id, node_id, field, value, source, user_id, updated_at) VALUES
		(10, 1, 'rating', '-1', 'embedded', NULL, 100), (11, 2, 'title', 'Harbour', 'user', 7, 200), (12, 3, 'label', 'Red', 'catalog', NULL, 300)`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES
		(1, 'exiftool', 'XMP:Rating', '-1'), (2, 'exiftool', 'XMP:Rating', '4')`)
	exec(`INSERT INTO catalog_annotations (app, catalog_key, node_id, pick, revision) VALUES
		('luminar-neo', 'old', 2, 'reject', 1), ('luminar-neo', 'new', 2, 'pick', 2), ('luminar-neo', 'newest', 2, NULL, 3),
		('luminar-neo', 'old', 3, 'reject', 4)`)

	if err := goose.UpTo(database, migrationsDir, 120); err != nil {
		t.Fatal(err)
	}
	if got, want := dump("field <> 'pick'"), "1/rating/-1/embedded;2/title/Harbour/user;3/label/Red/catalog"; got != want {
		t.Errorf("rows after rebuild = %q, want %q", got, want)
	}
	var kept int
	if err := database.QueryRow(`SELECT count(*) FROM asset_fields
		WHERE (id, updated_at) IN (VALUES (10, 100), (11, 200), (12, 300))`).Scan(&kept); err != nil || kept != 3 {
		t.Errorf("rows keeping id and updated_at = %d, %v; want 3", kept, err)
	}
	if got, want := dump("field = 'pick'"), "1/pick/reject/embedded;2/pick/pick/catalog;3/pick/reject/catalog"; got != want {
		t.Errorf("backfill = %q, want %q", got, want)
	}
	var indexed string
	if err := database.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'idx_asset_fields_field'`).Scan(&indexed); err != nil {
		t.Errorf("index missing: %v", err)
	}
	exec(`INSERT INTO asset_fields (node_id, field, value, source, user_id) VALUES (3, 'title', 'lighthouse', 'user', 7)`)
	var hit int64
	if err := database.QueryRow(`SELECT rowid FROM media_nodes_fts WHERE media_nodes_fts MATCH 'lighthouse'`).Scan(&hit); err != nil || hit != 3 {
		t.Errorf("search after rebuild = %d, %v; want node 3", hit, err)
	}
	if _, err := database.Exec(`INSERT INTO asset_fields (node_id, field, value, source) VALUES (99, 'pick', 'pick', 'catalog')`); err == nil {
		t.Error("the node_id foreign key was lost")
	}

	if err := goose.DownTo(database, migrationsDir, 119); err != nil {
		t.Fatal(err)
	}
	if got, want := dump("1"), "1/rating/-1/embedded;2/title/Harbour/user;3/label/Red/catalog;3/title/lighthouse/user"; got != want {
		t.Errorf("rows after Down = %q, want %q", got, want)
	}
}
