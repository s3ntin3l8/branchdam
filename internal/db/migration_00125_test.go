package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00125PathOriginBackfillAndDowngrade(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "path-origin.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 124); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(context.Background(), statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES
		(1, 'master', '/m', 'TIER3_MASTER_ARCHIVE'),
		(2, 'other', '/o', 'TIER3_MASTER_ARCHIVE'),
		(3, 'exports', '/e', 'TIER2_EXPORTS')`)
	// 1 repath-proven, 2 no audit run, 3 moved before its provenance,
	// 4 not Tier 3, 5 and 6 share a window with more rows than the run moved,
	// 7 is a device's node inside a window that has room for it.
	for id, location := range map[int]int{1: 1, 2: 1, 3: 1, 4: 3, 5: 2, 6: 2, 7: 1} {
		hash := strings.Repeat(string(rune('0'+id)), 64)
		exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, full_hash)
			VALUES (?1, 'n' || ?1, ?2, '/new/' || ?1, 'f', ?3)`, id, location, hash)
		exec(`INSERT INTO full_hash_provenance (node_id, full_hash, source, recorded_at, rehash_attempts, rehash_checked_at)
			VALUES (?, ?, 'SERVER', 1000, 2, 900)`, id, hash)
	}
	for node, replacedAt := range map[int]int{1: 9990, 2: 5000, 3: 500, 4: 5000, 5: 9990, 6: 9995, 7: 9990} {
		exec(`INSERT INTO node_path_history (node_id, file_path, replaced_at) VALUES (?1, '/old/' || ?1, ?2)`, node, replacedAt)
	}
	exec(`INSERT INTO node_creators (node_uuid, agent_id) VALUES ('n7', 'phone')`)
	for location, moved := range map[string]int{"1": 2, "2": 1} {
		exec(`INSERT INTO actor_audit (actor_kind, actor_name, event, resource_type, resource_id, details_json, created_at)
			VALUES ('user', 'admin', 'repath.applied', 'storage_location', ?, json_object('moved', ?), 10000)`, location, moved)
	}

	if err := goose.UpTo(database, migrationsDir, 125); err != nil {
		t.Fatal(err)
	}

	var got string
	if err := database.QueryRow(`SELECT group_concat(r, ';') FROM (
		SELECT concat_ws('/', p.node_id, coalesce(h.origin, '-'), coalesce(h.verified, '-'), p.source,
			p.was_server, p.rehash_attempts, p.rehash_checked_at IS NULL,
			p.full_hash = n.full_hash) AS r
		FROM full_hash_provenance p
		JOIN media_nodes n ON n.id = p.node_id
		JOIN node_path_history h ON h.node_id = p.node_id
		ORDER BY p.node_id)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := "1/repath/1/SERVER/0/2/0/1;2/-/-/AGENT/1/0/1/1;3/-/-/SERVER/0/2/0/1;" +
		"4/-/-/SERVER/0/2/0/1;5/-/-/AGENT/1/0/1/1;6/-/-/AGENT/1/0/1/1;7/-/-/AGENT/1/0/1/1"
	if got != want {
		t.Fatalf("after migration = %q\nwant %q", got, want)
	}

	if err := goose.DownTo(database, migrationsDir, 124); err != nil {
		t.Fatal(err)
	}
	// Down drops the columns and leaves the downgraded rows as they are.
	var columns, downgraded int
	if err := database.QueryRow(`SELECT count(*) FROM pragma_table_info('node_path_history')
		WHERE name IN ('origin', 'verified')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT count(*) FROM full_hash_provenance
		WHERE node_id IN (2, 5, 6, 7) AND source = 'AGENT' AND was_server = 1`).Scan(&downgraded); err != nil {
		t.Fatal(err)
	}
	if columns != 0 || downgraded != 4 {
		t.Fatalf("after down: path history columns = %d, downgraded rows = %d; want 0, 4", columns, downgraded)
	}
}

// Open reports how many rows 00125 downgraded; see migrate.
func TestMigrate00125ReportsDowngradedRows(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "downgraded.db"))
	func() {
		goose.SetBaseFS(migrationsFS)
		defer goose.SetBaseFS(nil)
		if err := goose.SetDialect("sqlite3"); err != nil {
			t.Fatal(err)
		}
		if err := goose.UpTo(database, migrationsDir, 124); err != nil {
			t.Fatal(err)
		}
	}()
	hash := strings.Repeat("a", 64)
	for _, statement := range []string{
		`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'm', '/m', 'TIER3_MASTER_ARCHIVE')`,
		`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, full_hash)
			VALUES (1, 'n1', 1, '/m/new', 'new', '` + hash + `')`,
		`INSERT INTO full_hash_provenance (node_id, full_hash, source, recorded_at) VALUES (1, '` + hash + `', 'SERVER', 1000)`,
		`INSERT INTO node_path_history (node_id, file_path, replaced_at) VALUES (1, '/m/old', 2000)`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	_, downgraded, err := migrate(context.Background(), database, "", 0)
	if err != nil || downgraded != 1 {
		t.Fatalf("downgraded = %d, %v; want 1", downgraded, err)
	}
	_, downgraded, err = migrate(context.Background(), database, "", 0)
	if err != nil || downgraded != -1 {
		t.Fatalf("second run downgraded = %d, %v; want -1", downgraded, err)
	}
}
