package db

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigration00127IdPAdminConfirmedBackfill(t *testing.T) {
	database := openRawWriter(t, filepath.Join(t.TempDir(), "confirmed.db"))
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 126); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO users
		(username, source, password_hash, is_admin, idp_admin_lost_at, created_at, created_by, external_uid) VALUES
		('link', 'forward-link', NULL, 1, NULL, 1, 't', 'link'),
		('jit', 'forward-jit', NULL, 1, NULL, 1, 't', 'jit'),
		('lost', 'forward-jit', NULL, 1, 5, 1, 't', 'lost'),
		('viewer', 'forward-link', NULL, 0, NULL, 1, 't', 'viewer'),
		('local', 'local', 'x', 1, NULL, 1, 't', 'local')`); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(database, migrationsDir, 127); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := database.QueryRow(`SELECT group_concat(username) FROM (
		SELECT username FROM users WHERE idp_admin_confirmed_at > 1 ORDER BY username)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "jit,link"; got != want {
		t.Fatalf("backfilled = %q, want %q", got, want)
	}
	if err := goose.DownTo(database, migrationsDir, 126); err != nil {
		t.Fatal(err)
	}
	var columns int
	if err := database.QueryRow(`SELECT count(*) FROM pragma_table_info('users') WHERE name = 'idp_admin_confirmed_at'`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 0 {
		t.Fatal("column still present after Down")
	}
}
