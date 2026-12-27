package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00145RecordsRejectedGaps(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "gaps.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 144); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`,
		`INSERT INTO users (id, username, password_hash, created_at, created_by) VALUES (7, 'bob', 'x', 0, 'test')`,
		`INSERT INTO media_nodes (id, node_uuid, storage_location_id, file_path, file_name, captured_at_unix, capture_clock_offset_seconds) VALUES
			(1, 'n1', 1, '/a/1', '1', 1000, 0), (2, 'n2', 1, '/a/2', '2', 1500, 100), (3, 'n3', 1, '/a/3', '3', 1900, 0),
			(4, 'n4', 1, '/a/4', '4', 1900, 0), (5, 'n5', 1, '/a/5', '5', 1900, 0)`,
		`UPDATE media_nodes SET lifecycle_state = 'ARCHIVED', superseded_by = 4 WHERE id = 3`,
		`UPDATE media_nodes SET lifecycle_state = 'ARCHIVED', superseded_by = 5 WHERE id = 4`,
		`INSERT INTO node_location_suggestions (id, node_id, lat, lon, basis_node_id, basis_after_node_id, state, reviewed_by_user_id, reviewed_at, evidence_json) VALUES
			(10, 2, 1, 1, 1, NULL, 'REJECTED', 7, 5, '{"windowMinutes":30}'),
			(11, 2, 2, 2, 1, 3, 'REJECTED', 7, 5, '{}'),
			(12, 2, 3, 3, 1, NULL, 'CONFIRMED', 7, 5, '{}'),
			(15, 2, 6, 6, 1, NULL, 'REJECTED', 7, 5, '{}'),
			(13, 3, 4, 4, 3, NULL, 'REJECTED', 7, 5, '{}'),
			(14, 3, 5, 5, 1, NULL, 'CONFIRMED', 7, 5, '{}')`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	check := func(want map[int]string) {
		t.Helper()
		for id, evidence := range want {
			var got string
			if err := database.QueryRow(`SELECT evidence_json FROM node_location_suggestions WHERE id = ?`, id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != evidence {
				t.Errorf("suggestion %d evidence = %s, want %s", id, got, evidence)
			}
		}
	}
	if err := goose.UpTo(database, migrationsDir, 145); err != nil {
		t.Fatal(err)
	}
	check(map[int]string{
		10: `{"windowMinutes":30,"rejectedGapSeconds":600}`,
		11: `{"rejectedGapSeconds":600,"rejectedAfterGapSeconds":-300}`,
		12: `{}`,
	})
	// Rejections follow replaced files to their last version.
	for id, want := range map[int][3]int64{10: {2, 1, 0}, 11: {2, 1, 5}, 13: {5, 5, 0}, 14: {3, 1, 0}} {
		var got [3]int64
		if err := database.QueryRow(`SELECT node_id, basis_node_id, COALESCE(basis_after_node_id, 0)
			FROM node_location_suggestions WHERE id = ?`, id).Scan(&got[0], &got[1], &got[2]); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("suggestion %d nodes = %v, want %v", id, got, want)
		}
	}
	if _, err := database.Exec(`UPDATE node_location_suggestions SET evidence_json = 'broken' WHERE id = 15`); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(database, migrationsDir, 144); err != nil {
		t.Fatal(err)
	}
	check(map[int]string{10: `{"windowMinutes":30}`, 11: `{}`})
}
