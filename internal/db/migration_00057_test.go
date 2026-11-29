package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00057AssetTagSources(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "tags.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 56); err != nil {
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
	fts := func(match string) int {
		return count(`SELECT COUNT(*) FROM media_nodes_fts WHERE media_nodes_fts MATCH ?`, match)
	}
	exec(`INSERT INTO users (id, auth_provider, external_uid, username, email, source, created_by, created_at, last_seen_at) VALUES (1, 'system', 'system', 'system', '', 'forward-link', 'test', 1, 1)`)
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (1, 'n1', 1, '/a/x.mov', 'x.mov')`)
	exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES (2, 'n2', 1, '/a/y.mov', 'y.mov')`)
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id, created_at) VALUES (1, 'sunset', 'user', 1, 100)`)
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id, created_at) VALUES (1, 'beach', 'assistant', 1, 200)`)
	if _, err := database.Exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id) VALUES (1, 'early', 'embedded', 1)`); err == nil {
		t.Fatal("embedded source accepted before 00057")
	}

	if err := goose.UpTo(database, migrationsDir, 57); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM asset_tags WHERE node_id = 1 AND tag = 'sunset' AND source = 'user' AND created_at = 100`) != 1 ||
		count(`SELECT COUNT(*) FROM asset_tags WHERE node_id = 1 AND tag = 'beach' AND source = 'assistant' AND created_at = 200`) != 1 {
		t.Fatal("rebuild lost an asset_tags row")
	}
	if fts("sunset") != 1 || fts("beach") != 1 {
		t.Fatal("rebuild lost the FTS entry")
	}
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id) VALUES (1, 'lisbon', 'embedded', 1)`)
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id, source_node_id) VALUES (2, 'sunset', 'lineage', 1, 1)`)
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id, confidence, model) VALUES (2, 'dog', 'auto', 1, 0.82, 'clip')`)
	if fts("lisbon") != 1 || fts("dog") != 1 || fts("sunset") != 2 {
		t.Fatal("asset_tags FTS triggers missing after the rebuild")
	}
	if _, err := database.Exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id) VALUES (1, 'x', 'robot', 1)`); err == nil {
		t.Fatal("unknown source accepted")
	}
	if _, err := database.Exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id, source_node_id) VALUES (1, 'y', 'lineage', 1, 99)`); err == nil {
		t.Fatal("dangling source_node_id accepted")
	}
	if _, err := database.Exec(`INSERT INTO asset_tags (node_id, tag, source) VALUES (1, 'z', 'embedded')`); err == nil {
		t.Fatal("NULL created_by_user_id accepted")
	}
	for _, idx := range []string{"idx_asset_tags_tag", "idx_asset_tags_revert", "idx_asset_tags_source_node"} {
		if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, idx) != 1 {
			t.Fatalf("%s missing", idx)
		}
	}
	exec(`INSERT INTO asset_tags_hidden (node_id, tag) VALUES (2, 'gone')`)
	if _, err := database.Exec(`INSERT INTO asset_tags_hidden (node_id, tag) VALUES (2, 'gone')`); err == nil {
		t.Fatal("duplicate hidden row accepted")
	}

	if err := goose.DownTo(database, migrationsDir, 56); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM asset_tags WHERE source NOT IN ('user', 'assistant')`) != 0 ||
		count(`SELECT COUNT(*) FROM asset_tags`) != 2 {
		t.Fatal("Down did not drop exactly the projected rows")
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'asset_tags_hidden'`) != 0 {
		t.Fatal("Down left asset_tags_hidden")
	}
	if fts("lisbon") != 0 || fts("dog") != 0 || fts("sunset") != 1 || fts("beach") != 1 {
		t.Fatal("FTS not rebuilt on Down")
	}
	exec(`INSERT INTO asset_tags (node_id, tag, source, created_by_user_id) VALUES (2, 'after', 'user', 1)`)
	if fts("after") != 1 {
		t.Fatal("asset_tags FTS trigger missing after Down")
	}
}
