package db

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestMigration00067AssetFields: the embedded rows are backfilled from the
// stored node_metadata (first present key per field wins, values trimmed,
// out-of-range file values kept), search reads the effective text fields,
// and Down restores the raw EXIF keys to search.
func TestMigration00067AssetFields(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "asset-fields.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 66); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string) {
		t.Helper()
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	assertMatches := func(query string, want ...int64) {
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
		if !slices.Equal(got, want) {
			t.Fatalf("MATCH %q: got %v, want %v", query, got, want)
		}
	}
	effective := func(nodeID int64, field string) string {
		t.Helper()
		var v string
		if err := database.QueryRow(`SELECT value FROM v_asset_fields_effective WHERE node_id = ? AND field = ?`, nodeID, field).Scan(&v); err != nil {
			t.Fatalf("effective %d/%s: %v", nodeID, field, err)
		}
		return v
	}

	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO users (id, username, password_hash, created_at, created_by) VALUES (7, 'bob', 'x', 0, 'test')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES
		(1, 'n1', 1, '/a/one.jpg', 'one.jpg'), (2, 'n2', 1, '/a/two.jpg', 'two.jpg'),
		(3, 'n3', 1, '/a/three.jpg', 'three.jpg'), (4, 'n4', 1, '/a/four.jpg', 'four.jpg'),
		(5, 'n5', 1, '/a/five.jpg', 'five.jpg')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES
		(1, 'exiftool', 'XMP:Rating', '-1'),
		(1, 'exiftool', 'XMP:Label', 'Approved'),
		(1, 'exiftool', 'EXIF:ImageDescription', '  Meadow  '),
		(1, 'exiftool', 'EXIF:Artist', 'Jane Roe'),
		(1, 'exiftool', 'EXIF:Copyright', 'Studio'),
		(2, 'exiftool', 'XMP:Rating', '4'),
		(2, 'exiftool', 'EXIF:ImageDescription', char(10) || '  ' || char(9)),
		(2, 'exiftool', 'EXIF:Copyright', 'Roe Photo' || char(10)),
		(2, 'internal', 'EXIF:Artist', 'Not From The File'),
		(3, 'exiftool', 'EXIF:ImageDescription', 'Exif Caption'),
		(3, 'exiftool', 'XMP:Description', 'Xmp Caption'),
		(3, 'exiftool', 'XMP:Credit', 'Credit Line'),
		(3, 'exiftool', 'EXIF:Artist', 'Exif Artist'),
		(3, 'exiftool', 'XMP:Creator', 'Xmp Creator'),
		(3, 'exiftool', 'EXIF:Copyright', 'Exif Rights'),
		(3, 'exiftool', 'XMP:Rights', 'Xmp Rights'),
		(4, 'exiftool', 'XMP:Credit', 'Agency Credit'),
		(4, 'exiftool', 'EXIF:Artist', 'Exif Artist'),
		(5, 'exiftool', 'XMP:Credit', 'Only Credit')`)

	if err := goose.UpTo(database, migrationsDir, 67); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := database.QueryRow(`SELECT count(*) FROM asset_fields`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 12 {
		t.Fatalf("asset_fields rows = %d, want 12 (five on node 1, rating and copyright on node 2, one per field on node 3, a creator on nodes 4 and 5)", n)
	}
	for _, c := range []struct {
		node        int64
		field, want string
	}{
		{1, "rating", "-1"}, {1, "label", "Approved"}, {1, "caption", "Meadow"},
		{1, "creator", "Jane Roe"}, {1, "copyright", "Studio"}, {2, "rating", "4"},
		{2, "copyright", "Roe Photo"},
		// Several keys for one field: the backfill keeps the one
		// fields.embeddedKeys ranks first (XMP over its EXIF fallback),
		// regardless of insertion order.
		{3, "caption", "Xmp Caption"}, {3, "creator", "Xmp Creator"},
		{3, "copyright", "Xmp Rights"},
		// XMP:Credit is the last resort: EXIF:Artist outranks it, and
		// it fills in only when no other creator key is present.
		{4, "creator", "Exif Artist"}, {5, "creator", "Only Credit"},
	} {
		if got := effective(c.node, c.field); got != c.want {
			t.Errorf("node %d %s = %q, want %q", c.node, c.field, got, c.want)
		}
	}
	assertMatches("meadow roe studio", 1)

	// A user caption outranks the file's, in the view and in search.
	exec(`INSERT INTO asset_fields (node_id, field, value, source, user_id) VALUES (1, 'caption', 'Orchard', 'user', 7)`)
	if got := effective(1, "caption"); got != "Orchard" {
		t.Fatalf("caption = %q, want the user's", got)
	}
	assertMatches("orchard", 1)
	assertMatches("meadow")
	exec(`DELETE FROM asset_fields WHERE node_id = 1 AND field = 'caption' AND source = 'user'`)
	assertMatches("meadow", 1)
	assertMatches("orchard")

	// A person's row needs a user; an embedded one does not.
	if _, err := database.Exec(`INSERT INTO asset_fields (node_id, field, value, source) VALUES (2, 'title', 'x', 'user')`); err == nil {
		t.Fatal("a user row without user_id was accepted")
	}

	if err := goose.DownTo(database, migrationsDir, 66); err != nil {
		t.Fatal(err)
	}
	assertMatches("meadow roe studio", 1)
}
