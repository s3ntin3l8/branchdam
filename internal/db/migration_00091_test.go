package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// Migration 00091 creates node_path_history and idx_node_path_history_file_path
// with ON DELETE RESTRICT against media_nodes, and rolls back cleanly.
func TestMigration00091NodePathHistory(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "path-history.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 90); err != nil {
		t.Fatal(err)
	}

	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	exec(`INSERT INTO storage_locations(id,name,root_path,tier) VALUES(1,'a','/a','TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO media_nodes(id,node_uuid,storage_location_id,file_path,file_name,file_ext,lifecycle_state)
 VALUES(1,'uuid-1',1,'/a/new.mp4','new.mp4','mp4','ACTIVE')`)

	if err := goose.UpTo(database, migrationsDir, 91); err != nil {
		t.Fatal(err)
	}

	objectExists := func(objType, name string) bool {
		t.Helper()
		var count int
		if err := database.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?`,
			objType, name,
		).Scan(&count); err != nil {
			t.Fatalf("sqlite_master %s %s: %v", objType, name, err)
		}
		return count > 0
	}

	if !objectExists("table", "node_path_history") {
		t.Fatal("expected table node_path_history after up migration")
	}
	if !objectExists("index", "idx_node_path_history_file_path") {
		t.Fatal("expected index idx_node_path_history_file_path after up migration")
	}

	exec(`INSERT INTO node_path_history(node_id,file_path,replaced_at) VALUES(1,'/a/old.mp4',1700000000)`)

	if err := goose.DownTo(database, migrationsDir, 90); err != nil {
		t.Fatal(err)
	}

	if objectExists("table", "node_path_history") {
		t.Fatal("expected table node_path_history to be dropped after down migration")
	}
	if objectExists("index", "idx_node_path_history_file_path") {
		t.Fatal("expected index idx_node_path_history_file_path to be dropped after down migration")
	}

	var nodeCount int
	if err := database.QueryRow(`SELECT COUNT(*) FROM media_nodes WHERE id = 1`).Scan(&nodeCount); err != nil {
		t.Fatalf("query media_nodes: %v", err)
	}
	if nodeCount != 1 {
		t.Fatalf("media_nodes count = %d, want 1", nodeCount)
	}

	fkRows, err := database.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	defer func() { _ = fkRows.Close() }()
	if fkRows.Next() {
		t.Fatal("expected PRAGMA foreign_key_check to return no violations")
	}
	if err := fkRows.Err(); err != nil {
		t.Fatalf("PRAGMA foreign_key_check rows: %v", err)
	}

	if err := goose.UpTo(database, migrationsDir, 91); err != nil {
		t.Fatal(err)
	}
}
