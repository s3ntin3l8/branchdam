package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// seedAtVersion builds a database migrated only as far as version.
func seedAtVersion(t *testing.T, path string, version int64) {
	t.Helper()
	registerDrivers()
	writer, err := sql.Open(driverRW, "file:"+path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = writer.Close() }()

	gooseMu.Lock()
	defer gooseMu.Unlock()
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatalf("SetDialect: %v", err)
	}
	if err := goose.UpTo(writer, migrationsDir, version); err != nil {
		t.Fatalf("UpTo %d: %v", version, err)
	}
}

func gooseVersionOf(t *testing.T, path string) int64 {
	t.Helper()
	registerDrivers()
	conn, err := sql.Open(driverRO, "file:"+path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = conn.Close() }()
	var v int64
	if err := conn.QueryRow(`SELECT max(version_id) FROM goose_db_version WHERE is_applied = 1`).Scan(&v); err != nil {
		t.Fatalf("read version of %s: %v", path, err)
	}
	return v
}

func backupNames(t *testing.T, dbPath string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(dbPath), backupDirName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read backups: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func openAndClose(t *testing.T, path string, opts ...Option) {
	t.Helper()
	d, err := Open(context.Background(), path, opts...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func latestVersion(t *testing.T) int64 {
	t.Helper()
	path := filepath.Join(t.TempDir(), "latest.db")
	openAndClose(t, path)
	return gooseVersionOf(t, path)
}

// An old version on each side of the special ingest hash backfill step.
func TestOpenSnapshotsBeforeMigrating(t *testing.T) {
	t.Parallel()
	for _, old := range []int64{ingestHashBackfillVersion - 2, ingestHashBackfillVersion + 1} {
		path := filepath.Join(t.TempDir(), "old.db")
		seedAtVersion(t, path, old)
		openAndClose(t, path)

		names := backupNames(t, path)
		if len(names) != 1 || !preMigrationName.MatchString(names[0]) {
			t.Fatalf("backups = %v, want one pre-migration snapshot", names)
		}
		snapshot := filepath.Join(filepath.Dir(path), backupDirName, names[0])
		if got := gooseVersionOf(t, snapshot); got != old {
			t.Errorf("snapshot version = %d, want %d", got, old)
		}
		if got, want := gooseVersionOf(t, path), latestVersion(t); got != want {
			t.Errorf("database version = %d, want %d", got, want)
		}
		info, err := os.Stat(snapshot)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("snapshot mode = %v, want 0600", info.Mode().Perm())
		}
	}
}

func TestOpenTakesNoSnapshotWithoutPendingMigrations(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "fresh.db")
	openAndClose(t, path)
	openAndClose(t, path)
	if names := backupNames(t, path); len(names) != 0 {
		t.Fatalf("backups = %v, want none", names)
	}
}

func writeOldBackups(t *testing.T, dbPath string, names ...string) {
	t.Helper()
	dir := filepath.Join(filepath.Dir(dbPath), backupDirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenKeepsNewestSnapshots(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	seedAtVersion(t, path, ingestHashBackfillVersion)
	writeOldBackups(t, path,
		"branchdam-pre-v1-to-v2-100.db", "branchdam-pre-v2-to-v3-200.db",
		"branchdam-pre-v3-to-v4-300.db", "branchdam-pre-v4-to-v5-400.db",
		"branchdam-manual-50.db", "mine.db", "branchdam-manual-60.db.partial")

	openAndClose(t, path, WithPreMigrationBackups(3))

	names := backupNames(t, path)
	for _, gone := range []string{"branchdam-pre-v1-to-v2-100.db", "branchdam-pre-v2-to-v3-200.db", "branchdam-manual-60.db.partial"} {
		if slices.Contains(names, gone) {
			t.Errorf("%s still present in %v", gone, names)
		}
	}
	for _, kept := range []string{"branchdam-pre-v3-to-v4-300.db", "branchdam-pre-v4-to-v5-400.db", "branchdam-manual-50.db", "mine.db"} {
		if !slices.Contains(names, kept) {
			t.Errorf("%s missing from %v", kept, names)
		}
	}
	if len(names) != 5 {
		t.Errorf("backups = %v, want the new snapshot, two old ones and two other files", names)
	}
}

func TestOpenZeroKeepTakesAndDeletesNothing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	seedAtVersion(t, path, ingestHashBackfillVersion)
	writeOldBackups(t, path, "branchdam-pre-v1-to-v2-100.db")

	openAndClose(t, path, WithPreMigrationBackups(0))

	if names := backupNames(t, path); !slices.Equal(names, []string{"branchdam-pre-v1-to-v2-100.db"}) {
		t.Fatalf("backups = %v, want the old file only", names)
	}
}

func TestOpenRefusesToMigrateWhenSnapshotFails(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	const old = ingestHashBackfillVersion - 2
	seedAtVersion(t, path, old)
	// A file where the backups directory belongs makes the snapshot fail.
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), backupDirName), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	d, err := Open(context.Background(), path)
	if err == nil {
		_ = d.Close()
		t.Fatal("Open succeeded without a snapshot")
	}
	if !strings.Contains(err.Error(), "database.preMigrationBackups") {
		t.Errorf("error %q does not name the key that skips the snapshot", err)
	}
	if got := gooseVersionOf(t, path); got != old {
		t.Errorf("database version = %d, want %d", got, old)
	}
}

// A migration that keeps failing restarts the server again and again: the
// first snapshot of that version pair and the newest one stay, the rest go.
func TestSnapshotRetriesDoNotAccumulate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	const old = ingestHashBackfillVersion
	seedAtVersion(t, path, old)
	registerDrivers()
	writer, err := sql.Open(driverRW, "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	dir := filepath.Join(filepath.Dir(path), backupDirName)

	gooseMu.Lock()
	defer gooseMu.Unlock()
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)
	var taken []string
	for range 4 {
		name, err := snapshotBeforeMigration(context.Background(), writer, dir, old, 3)
		if err != nil {
			t.Fatal(err)
		}
		taken = append(taken, name)
	}
	want := []string{taken[0], taken[3], upgradeMarker}
	if got := backupNames(t, path); !slices.Equal(got, want) {
		t.Fatalf("backups = %v, want %v", got, want)
	}
}

// A first start applies some migrations and fails; the start that finishes the
// upgrade must not prune the only copy of the state from before it.
func TestOpenKeepsSnapshotFromBeforeAFailedUpgrade(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	const before = "branchdam-pre-v95-to-v200-100.db"
	seedAtVersion(t, path, ingestHashBackfillVersion) // where the failed start stopped
	writeOldBackups(t, path, before)
	dir := filepath.Join(filepath.Dir(path), backupDirName)
	if err := os.WriteFile(filepath.Join(dir, upgradeMarker), []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}

	openAndClose(t, path, WithPreMigrationBackups(1))

	if got := backupNames(t, path); !slices.Equal(got, []string{before}) {
		t.Fatalf("backups = %v, want only %s", got, before)
	}
}

func TestBackup(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "live.db")
	d, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()

	first, err := d.Backup(context.Background())
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	second, err := d.Backup(context.Background())
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if first.Name == second.Name || first.SizeBytes == 0 {
		t.Errorf("backups = %+v and %+v, want two distinct non-empty files", first, second)
	}
	if got := backupNames(t, path); len(got) != 2 {
		t.Errorf("backups = %v, want two files and no .partial", got)
	}

	d.backupMu.Lock()
	_, err = d.Backup(context.Background())
	d.backupMu.Unlock()
	if !errors.Is(err, ErrBackupInProgress) {
		t.Errorf("concurrent Backup error = %v, want ErrBackupInProgress", err)
	}
}
