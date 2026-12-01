package db

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00066SearchableMetadataKeys(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "searchable-keys.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 65); err != nil {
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

	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES
		(1, 'n1', 1, '/a/portrait.jpg', 'portrait.jpg'), (2, 'n2', 1, '/a/second.jpg', 'second.jpg')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES
		(1, 'exiftool', 'EXIF:Artist', 'Jane Roe'),
		(1, 'exiftool', 'EXIF:ImageDescription', 'Meadow'),
		(1, 'exiftool', 'EXIF:Copyright', 'Studio'),
		(1, 'exiftool', 'XMP:Subject', '["seagull"]'),
		(1, 'exiftool', 'XMP:HierarchicalSubject', '["Places|Lisbon"]'),
		(1, 'exiftool', 'IPTC:Keywords', '["lighthouse"]'),
		(2, 'exiftool', 'EXIF:Example', 'Waterfall')`)
	assertMatches(`"Roe"*`)

	if err := goose.UpTo(database, migrationsDir, 66); err != nil {
		t.Fatal(err)
	}
	assertMatches(`"Roe"*`, 1)
	assertMatches("portrait meadow studio seagull lisbon lighthouse", 1)
	assertMatches("waterfall")

	exec(`INSERT INTO searchable_metadata_keys (key) VALUES ('EXIF:Example')`)
	assertMatches("waterfall")
	exec(`INSERT OR REPLACE INTO media_nodes_fts(rowid, file_name, relative_path, meta)
		SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search
		WHERE rowid IN (SELECT node_id FROM node_metadata WHERE key = 'EXIF:Example')`)
	assertMatches("waterfall second", 2)

	// A newly registered key also participates in all three metadata triggers.
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (1, 'internal', 'EXIF:Example', 'Harbour')`)
	assertMatches("harbour", 1)
	exec(`UPDATE node_metadata SET node_id = 2, key = 'EXIF:Unused' WHERE node_id = 1 AND key = 'EXIF:Example'`)
	assertMatches("harbour")
	exec(`UPDATE node_metadata SET key = 'EXIF:Example', value = 'Marina' WHERE node_id = 2 AND key = 'EXIF:Unused'`)
	assertMatches("marina", 2)
	exec(`UPDATE node_metadata SET node_id = 1 WHERE node_id = 2 AND source = 'internal' AND key = 'EXIF:Example'`)
	assertMatches("marina", 1)
	exec(`DELETE FROM node_metadata WHERE node_id = 1 AND key = 'EXIF:Example'`)
	assertMatches("marina")
	assertMatches("waterfall", 2)

	if err := goose.DownTo(database, migrationsDir, 65); err != nil {
		t.Fatal(err)
	}
	assertMatches("Roe")
	assertMatches("meadow")
	assertMatches("studio")
	assertMatches("waterfall")
	assertMatches("portrait seagull lisbon lighthouse", 1)
	exec(`UPDATE node_metadata SET value = '["heron"]' WHERE node_id = 1 AND key = 'XMP:Subject'`)
	assertMatches("seagull")
	assertMatches("heron", 1)
}
