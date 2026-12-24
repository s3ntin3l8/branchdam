package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00126DowngradesDormantLegacyMoves(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "dormant-moves.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 125); err != nil {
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
		(2, 'exports', '/e', 'TIER2_EXPORTS')`)
	// 1-3 have a move of unknown origin, one per dormant state, and 4 a device
	// move. 9 was dormant at 00125 and restored before 00126. 5 was moved by repath, 6 moved before its provenance, 7 is not
	// Tier 3 and 8 vouches for another hash than the node's.
	for _, n := range []struct {
		id, location int
		state        string
		origin       any
		replacedAt   int
	}{
		{1, 1, "ARCHIVED", nil, 2000},
		{2, 1, "TRASHED", nil, 2000},
		{3, 1, "MISSING", nil, 2000},
		{4, 1, "TRASHED", "agent", 2000},
		{5, 1, "ARCHIVED", "repath", 2000},
		{6, 1, "ARCHIVED", nil, 500},
		{7, 2, "ARCHIVED", nil, 2000},
		{8, 1, "ARCHIVED", nil, 2000},
		{9, 1, "ARCHIVED", nil, 2000},
	} {
		hash := strings.Repeat(string(rune('0'+n.id)), 64)
		vouched := hash
		if n.id == 8 {
			vouched = strings.Repeat("f", 64)
		}
		exec(`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, full_hash, lifecycle_state)
			VALUES (?1, 'n' || ?1, ?2, '/new/' || ?1, 'f', ?3, ?4)`, n.id, n.location, hash, n.state)
		exec(`INSERT INTO full_hash_provenance (node_id, full_hash, source, recorded_at, rehash_attempts, rehash_checked_at)
			VALUES (?, ?, 'SERVER', 1000, 2, 900)`, n.id, vouched)
		exec(`INSERT INTO node_path_history (node_id, file_path, replaced_at, origin) VALUES (?1, '/old/' || ?1, ?2, ?3)`,
			n.id, n.replacedAt, n.origin)
	}

	exec(`UPDATE media_nodes SET lifecycle_state = 'ACTIVE' WHERE id = 9`)

	if err := goose.UpTo(database, migrationsDir, 126); err != nil {
		t.Fatal(err)
	}

	var got string
	if err := database.QueryRow(`SELECT group_concat(r, ';') FROM (
		SELECT concat_ws('/', node_id, source, was_server, rehash_attempts, rehash_checked_at IS NULL) AS r
		FROM full_hash_provenance ORDER BY node_id)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := "1/AGENT/1/0/1;2/AGENT/1/0/1;3/AGENT/1/0/1;4/AGENT/1/0/1;" +
		"5/SERVER/0/2/0;6/SERVER/0/2/0;7/SERVER/0/2/0;8/SERVER/0/2/0;9/AGENT/1/0/1"
	if got != want {
		t.Fatalf("after migration = %q\nwant %q", got, want)
	}
	for id := 1; id <= 9; id++ {
		var hash string
		if err := database.QueryRow(`SELECT full_hash FROM media_nodes WHERE id = ?`, id).Scan(&hash); err != nil {
			t.Fatal(err)
		}
		if hash != strings.Repeat(string(rune('0'+id)), 64) {
			t.Errorf("node %d full_hash = %q, want it unchanged", id, hash)
		}
	}

	if err := goose.DownTo(database, migrationsDir, 125); err != nil {
		t.Fatal(err)
	}
}
