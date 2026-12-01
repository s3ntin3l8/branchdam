package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00062DuplicateCopies(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "duplicates.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 61); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO scan_jobs (id, kind, state, files_seen, files_hashed)
		VALUES (1, 'FULL_SCAN', 'COMPLETED', 7, 5)`); err != nil {
		t.Fatal(err)
	}

	if err := goose.UpTo(database, migrationsDir, 62); err != nil {
		t.Fatal(err)
	}
	var duplicates int
	if err := database.QueryRow(`SELECT files_duplicate FROM scan_jobs
		WHERE id = 1 AND state = 'COMPLETED' AND files_seen = 7 AND files_hashed = 5`).Scan(&duplicates); err != nil {
		t.Fatal(err)
	}
	if duplicates != 0 {
		t.Fatalf("preexisting job's duplicate count = %d, want 0", duplicates)
	}

	if err := goose.DownTo(database, migrationsDir, 61); err != nil {
		t.Fatal(err)
	}
	var seen int
	if err := database.QueryRow("SELECT files_seen FROM scan_jobs WHERE id = 1").Scan(&seen); err != nil || seen != 7 {
		t.Fatalf("rollback did not preserve job: files_seen = %d, err = %v", seen, err)
	}
}
