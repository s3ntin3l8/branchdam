package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00061TagRuleSuggestions(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "suggestions.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 60); err != nil {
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
	exec(`INSERT INTO storage_locations (id, name, root_path, tier) VALUES (1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO scan_jobs (id, storage_location_id, kind, state, files_seen) VALUES (1, 1, 'FULL_SCAN', 'COMPLETED', 7)`)
	exec(`INSERT INTO scan_jobs (id, storage_location_id, kind) VALUES (2, 1, 'WATCH')`)
	if _, err := database.Exec(`INSERT INTO scan_jobs (kind) VALUES ('TAG_SUGGESTIONS')`); err == nil {
		t.Fatal("TAG_SUGGESTIONS accepted before 00061")
	}

	if err := goose.UpTo(database, migrationsDir, 61); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM scan_jobs WHERE id = 1 AND kind = 'FULL_SCAN' AND state = 'COMPLETED' AND files_seen = 7`) != 1 ||
		count(`SELECT COUNT(*) FROM scan_jobs WHERE id = 2 AND kind = 'WATCH' AND state = 'RUNNING'`) != 1 {
		t.Fatal("rebuild lost a scan_jobs row")
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'ix_scan_jobs_active'`) != 1 {
		t.Fatal("ix_scan_jobs_active missing")
	}
	if count(`SELECT foreign_keys FROM pragma_foreign_keys`) != 1 {
		t.Fatal("foreign_keys left off")
	}
	exec(`INSERT INTO scan_jobs (id, kind) VALUES (3, 'TAG_SUGGESTIONS')`)
	if _, err := database.Exec(`INSERT INTO scan_jobs (kind) VALUES ('BOGUS')`); err == nil {
		t.Fatal("unknown kind accepted")
	}
	exec(`INSERT INTO tag_rule_suggestions (prompt, tag, threshold, match_count, model) VALUES ('beach', 'strand', 0.25, 3, 'clip')`)
	if _, err := database.Exec(`INSERT INTO tag_rule_suggestions (prompt, tag, threshold, match_count, model) VALUES ('x', 'Upper', 0.25, 3, 'clip')`); err == nil {
		t.Fatal("non-normalized tag accepted")
	}

	// Re-runnable: a crash between the migration's own COMMIT and goose's
	// version row must not wedge every following boot.
	exec(`DELETE FROM goose_db_version WHERE version_id = 61`)
	if err := goose.UpTo(database, migrationsDir, 61); err != nil {
		t.Fatalf("re-running 00061: %v", err)
	}
	if count(`SELECT COUNT(*) FROM scan_jobs`) != 3 {
		t.Fatal("re-run lost a scan_jobs row")
	}

	if err := goose.DownTo(database, migrationsDir, 60); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM scan_jobs WHERE id = 3`) != 0 {
		t.Fatal("down kept a TAG_SUGGESTIONS row")
	}
	if count(`SELECT COUNT(*) FROM scan_jobs WHERE id IN (1, 2)`) != 2 {
		t.Fatal("down lost a scan job")
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'tag_rule_suggestions'`) != 0 {
		t.Fatal("down kept tag_rule_suggestions")
	}
	if _, err := database.Exec(`INSERT INTO scan_jobs (kind) VALUES ('TAG_SUGGESTIONS')`); err == nil {
		t.Fatal("narrow CHECK not restored")
	}
	if count(`SELECT foreign_keys FROM pragma_foreign_keys`) != 1 {
		t.Fatal("foreign_keys left off after down")
	}
}
