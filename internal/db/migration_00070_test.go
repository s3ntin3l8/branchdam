package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00070CaptureTZBackfillJob(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "tzjob.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 69); err != nil {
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
	exec(`INSERT INTO scan_jobs (id, storage_location_id, kind, state, files_seen, files_duplicate) VALUES (1, 1, 'FULL_SCAN', 'COMPLETED', 7, 3)`)
	exec(`INSERT INTO scan_jobs (id, kind) VALUES (2, 'TAG_SUGGESTIONS')`)
	if _, err := database.Exec(`INSERT INTO scan_jobs (kind) VALUES ('CAPTURE_TZ_BACKFILL')`); err == nil {
		t.Fatal("CAPTURE_TZ_BACKFILL accepted before 00070")
	}

	if err := goose.UpTo(database, migrationsDir, 70); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM scan_jobs WHERE id = 1 AND kind = 'FULL_SCAN' AND files_seen = 7 AND files_duplicate = 3`) != 1 ||
		count(`SELECT COUNT(*) FROM scan_jobs WHERE id = 2 AND kind = 'TAG_SUGGESTIONS'`) != 1 {
		t.Fatal("rebuild lost a scan_jobs row or column")
	}
	if count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'ix_scan_jobs_active'`) != 1 {
		t.Fatal("ix_scan_jobs_active missing")
	}
	if count(`SELECT foreign_keys FROM pragma_foreign_keys`) != 1 {
		t.Fatal("foreign_keys left off")
	}
	exec(`INSERT INTO scan_jobs (id, kind) VALUES (3, 'CAPTURE_TZ_BACKFILL')`)
	if _, err := database.Exec(`INSERT INTO scan_jobs (kind) VALUES ('BOGUS')`); err == nil {
		t.Fatal("unknown kind accepted")
	}

	// Re-runnable after a crash between the migration's COMMIT and goose's
	// version row.
	exec(`DELETE FROM goose_db_version WHERE version_id = 70`)
	if err := goose.UpTo(database, migrationsDir, 70); err != nil {
		t.Fatalf("re-running 00070: %v", err)
	}
	if count(`SELECT COUNT(*) FROM scan_jobs`) != 3 {
		t.Fatal("re-run lost a scan_jobs row")
	}

	if err := goose.DownTo(database, migrationsDir, 69); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT COUNT(*) FROM scan_jobs WHERE id = 3`) != 0 {
		t.Fatal("down kept a CAPTURE_TZ_BACKFILL row")
	}
	if count(`SELECT COUNT(*) FROM scan_jobs WHERE id IN (1, 2) AND files_duplicate IN (0, 3)`) != 2 {
		t.Fatal("down lost a scan job")
	}
	if _, err := database.Exec(`INSERT INTO scan_jobs (kind) VALUES ('CAPTURE_TZ_BACKFILL')`); err == nil {
		t.Fatal("narrow CHECK not restored")
	}
	if count(`SELECT foreign_keys FROM pragma_foreign_keys`) != 1 {
		t.Fatal("foreign_keys left off after down")
	}
}
