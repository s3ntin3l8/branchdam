package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00059KeywordSearch(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "keywords.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 58); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	fts := func(match string) int {
		t.Helper()
		var n int
		if err := database.QueryRow(`SELECT COUNT(*) FROM media_nodes_fts WHERE media_nodes_fts MATCH ?`, match).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'n1', 1, '/a/x.jpg', 'x.jpg')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (1, 'exiftool', 'EXIF:Make', 'Fujifilm')`)
	// A legacy row (fmt.Sprint of an array) written before the migration.
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (1, 'exiftool', 'XMP:Subject', '[seagull harbour]')`)
	if fts("seagull") != 0 {
		t.Fatal("keywords searchable before 00059")
	}

	if err := goose.UpTo(database, migrationsDir, 59); err != nil {
		t.Fatal(err)
	}
	if fts("fujifilm") != 1 || fts("x") != 1 {
		t.Fatal("00059 lost existing FTS content")
	}
	if fts("seagull") != 1 || fts("harbour") != 1 {
		t.Fatal("legacy keyword row not indexed by the rebuild")
	}
	exec(`UPDATE node_metadata SET value = '["sunset","old town"]' WHERE node_id = 1 AND key = 'XMP:Subject'`)
	if fts("seagull") != 0 || fts(`"old town"`) != 1 {
		t.Fatal("keyword update not reindexed")
	}
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (1, 'exiftool', 'IPTC:Keywords', '["lighthouse"]')`)
	exec(`INSERT INTO node_metadata (node_id, source, key, value) VALUES (1, 'exiftool', 'XMP:HierarchicalSubject', '["Places|Portugal|Lisbon"]')`)
	if fts("lighthouse") != 1 || fts("lisbon") != 1 {
		t.Fatal("IPTC or hierarchical keywords not indexed on insert")
	}
	exec(`DELETE FROM node_metadata WHERE node_id = 1 AND key = 'IPTC:Keywords'`)
	if fts("lighthouse") != 0 {
		t.Fatal("keyword delete not reindexed")
	}

	if err := goose.DownTo(database, migrationsDir, 58); err != nil {
		t.Fatal(err)
	}
	if fts("sunset") != 0 || fts("fujifilm") != 1 {
		t.Fatal("down did not restore the 00058 index")
	}
	exec(`UPDATE node_metadata SET value = 'Canon' WHERE node_id = 1 AND key = 'EXIF:Make'`)
	if fts("canon") != 1 {
		t.Fatal("down left metadata triggers broken")
	}
}
