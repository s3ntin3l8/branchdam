package db

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestMigration00108CatalogAnnotations: existing asset_fields and asset_tags
// rows survive the rebuilds with the same effective values, the catalog
// source is accepted and outranked by user in the effective view, search still follows tag and
// field writes through the recreated triggers, and Down drops the catalog
// rows and the table.
func TestMigration00108CatalogAnnotations(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "catalog.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 107); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string) {
		t.Helper()
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	matches := func(query string) []int64 {
		t.Helper()
		rows, err := database.Query(`SELECT rowid FROM media_nodes_fts WHERE media_nodes_fts MATCH ? ORDER BY rowid`, query)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var got []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			got = append(got, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return got
	}
	effective := func(node int64, field string) string {
		t.Helper()
		var v string
		if err := database.QueryRow(`SELECT value || '/' || source FROM v_asset_fields_effective WHERE node_id = ? AND field = ?`, node, field).Scan(&v); err != nil {
			t.Fatalf("effective %d/%s: %v", node, field, err)
		}
		return v
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO users (id, username, password_hash, created_at, created_by) VALUES (7, 'bob', 'x', 0, 'test')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES
		(1, 'n1', 1, '/a/one.jpg', 'one.jpg'), (2, 'n2', 1, '/a/two.jpg', 'two.jpg')`)
	exec(`INSERT INTO asset_fields (node_id, field, value, source, user_id) VALUES
		(1, 'rating', '2', 'embedded', NULL), (1, 'label', 'Red', 'assistant', 7), (2, 'rating', '5', 'user', 7), (2, 'rating', '1', 'embedded', NULL)`)
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id) VALUES (1, 'harbour', 'user', 7), (2, 'dusk', 'embedded', 7)`)
	if got := matches("harbour"); !slices.Equal(got, []int64{1}) {
		t.Fatalf("harbour before = %v", got)
	}

	if err := goose.UpTo(database, migrationsDir, 108); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		node        int64
		field, want string
	}{{1, "rating", "2/embedded"}, {1, "label", "Red/assistant"}, {2, "rating", "5/user"}} {
		if got := effective(c.node, c.field); got != c.want {
			t.Errorf("node %d %s = %q, want %q", c.node, c.field, got, c.want)
		}
	}
	// The revision index keeps the MAX(revision) subqueries of the upsert a lookup.
	var idx string
	if err := database.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'ix_catalog_annotations_revision'`).Scan(&idx); err != nil {
		t.Fatalf("ix_catalog_annotations_revision missing: %v", err)
	}
	var n int
	if err := database.QueryRow(`SELECT count(*) FROM asset_tags`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("asset_tags rows = %d, %v", n, err)
	}

	// catalog outranks embedded and assistant, never user.
	exec(`INSERT INTO asset_fields (node_id, field, value, source) VALUES (1, 'rating', '5', 'catalog'), (1, 'label', 'Blue', 'catalog'), (2, 'rating', '3', 'catalog')`)
	for _, c := range []struct {
		node        int64
		field, want string
	}{{1, "rating", "5/catalog"}, {1, "label", "Blue/catalog"}, {2, "rating", "5/user"}} {
		if got := effective(c.node, c.field); got != c.want {
			t.Errorf("with catalog: node %d %s = %q, want %q", c.node, c.field, got, c.want)
		}
	}
	if _, err := database.Exec(`INSERT INTO asset_fields (node_id, field, value, source) VALUES (1, 'title', 'x', 'assistant')`); err == nil {
		t.Error("an assistant field row without a user_id was accepted")
	}

	// The recreated FTS triggers keep search in step with tag rows.
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id) VALUES (2, 'pick', 'catalog', 7)`)
	if got := matches("pick"); !slices.Equal(got, []int64{2}) {
		t.Fatalf("pick = %v, want node 2", got)
	}
	exec(`DELETE FROM asset_tags WHERE tag = 'pick'`)
	if got := matches("pick"); len(got) != 0 {
		t.Fatalf("pick after delete = %v", got)
	}
	exec(`INSERT INTO catalog_annotations (app, catalog_key, node_id, rating) VALUES ('luminar-neo', 'k', 1, 5)`)

	if err := goose.DownTo(database, migrationsDir, 107); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT count(*) FROM asset_fields WHERE source = 'catalog'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("catalog field rows after Down = %d, %v", n, err)
	}
	if got := effective(1, "rating"); got != "2/embedded" {
		t.Errorf("rating after Down = %q", got)
	}
	if got := matches("harbour"); !slices.Equal(got, []int64{1}) {
		t.Fatalf("harbour after Down = %v", got)
	}
}
