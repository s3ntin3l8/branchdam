package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00121NodeOriginsBackfill(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "origins.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 120); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`,
		`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name) VALUES
			(1, 'n1', 1, '/a/1', '1'), (2, 'n2', 1, '/a/2', '2'), (3, 'n3', 1, '/a/3', '3'), (4, 'n4', 1, '/a/4', '4')`,
		`INSERT INTO node_creators (node_uuid, agent_id) VALUES ('n1', 'phone'), ('n2', 'desk'), ('n3', 'quiet')`,
		`INSERT INTO device_pairing_kind (agent_id, kind) VALUES ('phone', 'PHONE'), ('desk', 'WORKSTATION')`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := goose.UpTo(database, migrationsDir, 121); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := database.QueryRow(`SELECT group_concat(r, ';') FROM (
		SELECT concat_ws('/', node_id, coalesce(kind, '-'), agent_id) AS r FROM node_origins ORDER BY node_id)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "1/mobile/phone;2/agent/desk;3/-/quiet"; got != want {
		t.Fatalf("backfill = %q, want %q", got, want)
	}
}
