package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"syscall"

	"github.com/pressly/goose/v3"

	"github.com/s3ntin3l8/branchdam/internal/clock"
)

// DefaultPreMigrationBackups is how many pre-migration snapshots Open keeps
// unless WithPreMigrationBackups says otherwise.
const DefaultPreMigrationBackups = 3

// backupDirName is the directory, next to the database file, that holds both
// pre-migration snapshots and on-demand backups.
const backupDirName = "backups"

// partialSuffix marks a copy VACUUM INTO has not finished writing.
const partialSuffix = ".partial"

// upgradeMarker names, inside the backups directory, the snapshot taken
// before an upgrade that has not finished yet. It outlives a failed start.
const upgradeMarker = "unfinished-upgrade"

// ErrBackupInProgress is returned by Backup while another Backup is running.
var ErrBackupInProgress = errors.New("a database backup is already running")

// preMigrationName matches pre-migration snapshots only: retention never
// deletes any other file.
var preMigrationName = regexp.MustCompile(`^branchdam-pre-v(\d+)-to-v(\d+)-(\d+)\.db$`)

// Option adjusts how Open opens the database.
type Option func(*openOptions)

type openOptions struct {
	preMigrationBackups int
}

// WithPreMigrationBackups sets how many pre-migration snapshots to keep
// (database.preMigrationBackups). 0 takes no snapshot and prunes none.
func WithPreMigrationBackups(n int) Option {
	return func(o *openOptions) { o.preMigrationBackups = n }
}

// BackupFile describes a finished backup.
type BackupFile struct {
	Name      string
	SizeBytes int64
}

// Backup writes a consistent copy of the live database into the backups
// directory with VACUUM INTO. It holds the single writer connection until the
// copy is finished, so writes wait; it must not be called inside InTx. Only
// one Backup runs at a time (ErrBackupInProgress).
func (d *DB) Backup(ctx context.Context) (BackupFile, error) {
	if !d.backupMu.TryLock() {
		return BackupFile{}, ErrBackupInProgress
	}
	defer d.backupMu.Unlock()

	return vacuumInto(ctx, d.writer, d.backupDir, func(unix int64) string {
		return fmt.Sprintf("branchdam-manual-%d.db", unix)
	})
}

// vacuumInto copies the database behind writerDB to a new file in dir. name
// builds the file name from a unix time, which is bumped until the name is
// free. The copy is written under a .partial name and renamed once it is
// complete and synced, so a finished name is always a whole database.
func vacuumInto(ctx context.Context, writerDB *sql.DB, dir string, name func(unix int64) string) (BackupFile, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return BackupFile{}, fmt.Errorf("create backup directory %q: %w", dir, err)
	}

	var final, partial string
	for unix := clock.Unix(); ; unix++ {
		final = filepath.Join(dir, name(unix))
		if _, err := os.Lstat(final); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return BackupFile{}, fmt.Errorf("check backup path: %w", err)
		}
		partial = final + partialSuffix
		// VACUUM INTO accepts an existing empty file. Creating it here
		// keeps the copy (password hashes included) private to the server.
		f, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return BackupFile{}, fmt.Errorf("create backup file: %w", err)
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(partial)
			return BackupFile{}, fmt.Errorf("create backup file: %w", err)
		}
		break
	}

	size, err := writeBackup(ctx, writerDB, partial, final)
	if err != nil {
		_ = os.Remove(partial)
		return BackupFile{}, err
	}
	return BackupFile{Name: filepath.Base(final), SizeBytes: size}, nil
}

func writeBackup(ctx context.Context, writerDB *sql.DB, partial, final string) (int64, error) {
	if _, err := writerDB.ExecContext(ctx, "VACUUM INTO ?", partial); err != nil {
		return 0, fmt.Errorf("vacuum into %q: %w", partial, err)
	}
	if err := syncPath(partial); err != nil {
		return 0, fmt.Errorf("sync backup: %w", err)
	}
	info, err := os.Stat(partial)
	if err != nil {
		return 0, fmt.Errorf("stat backup: %w", err)
	}
	if err := os.Rename(partial, final); err != nil {
		return 0, fmt.Errorf("rename backup: %w", err)
	}
	if err := syncPath(filepath.Dir(final)); err != nil {
		return 0, fmt.Errorf("sync backup directory: %w", err)
	}
	return info.Size(), nil
}

func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// removePartialBackups deletes copies left behind by a process that died
// mid-backup. Only called from Open, before anything can be backing up.
func removePartialBackups(dir string) {
	stale, err := filepath.Glob(filepath.Join(dir, "branchdam-*.db"+partialSuffix))
	if err != nil {
		return
	}
	for _, p := range stale {
		if err := os.Remove(p); err != nil {
			slog.Warn("remove unfinished database backup", "path", p, "err", err)
		}
	}
}

// preMigrationSnapshot is one snapshot file, parsed from its name.
type preMigrationSnapshot struct {
	name           string
	from, to, unix int64
}

// listPreMigrationSnapshots returns dir's snapshots, oldest first.
func listPreMigrationSnapshots(dir string) ([]preMigrationSnapshot, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []preMigrationSnapshot
	for _, e := range entries {
		m := preMigrationName.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		var n [3]int64
		for i := range n {
			if n[i], err = strconv.ParseInt(m[i+1], 10, 64); err != nil {
				break
			}
		}
		if err != nil {
			continue
		}
		out = append(out, preMigrationSnapshot{name: e.Name(), from: n[0], to: n[1], unix: n[2]})
	}
	slices.SortFunc(out, func(a, b preMigrationSnapshot) int {
		if a.unix != b.unix {
			return int(min(max(a.unix-b.unix, -1), 1))
		}
		return int(min(max(a.from-b.from, -1), 1))
	})
	return out, nil
}

// pendingMigrations returns the newest version goose.Up would apply on a
// database at current, and false when nothing is pending. The caller holds
// gooseMu with the base filesystem set.
func pendingMigrations(current int64) (int64, bool, error) {
	pending, err := goose.CollectMigrations(migrationsDir, current, math.MaxInt64)
	if errors.Is(err, goose.ErrNoMigrationFiles) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("collect migrations: %w", err)
	}
	if len(pending) == 0 {
		return 0, false, nil
	}
	return pending[len(pending)-1].Version, true, nil
}

// snapshotBeforeMigration snapshots an existing database that has migrations
// pending and returns the name of the snapshot retention must keep (see
// upgradeOrigin), or "" when none was needed.
//
// A migration that keeps failing restarts the server over and over, so
// besides the new one only the oldest snapshot of the same version pair is
// kept: the oldest is the state before the first attempt, and the disk does
// not fill with copies.
func snapshotBeforeMigration(ctx context.Context, writerDB *sql.DB, dir string, current int64, keep int) (string, error) {
	if current <= 0 || keep <= 0 {
		return "", nil
	}
	to, ok, err := pendingMigrations(current)
	if err != nil || !ok {
		return "", err
	}

	file, err := vacuumInto(ctx, writerDB, dir, func(unix int64) string {
		return fmt.Sprintf("branchdam-pre-v%d-to-v%d-%d.db", current, to, unix)
	})
	if err != nil {
		return "", fmt.Errorf("pre-migration snapshot failed, refusing to migrate "+
			"(free space in %s, or set database.preMigrationBackups: 0 to migrate without a snapshot): %w", dir, err)
	}
	slog.Info("database snapshot taken before migrating",
		"file", filepath.Join(dir, file.Name), "sizeBytes", file.SizeBytes, "from", current, "to", to)

	origin, err := upgradeOrigin(dir, file.Name, current)
	if err != nil {
		return "", err
	}

	snapshots, err := listPreMigrationSnapshots(dir)
	if err != nil {
		slog.Warn("list database snapshots", "dir", dir, "err", err)
		return origin, nil
	}
	var samePair []string
	for _, s := range snapshots {
		if s.from == current && s.to == to && s.name != file.Name {
			samePair = append(samePair, s.name)
		}
	}
	if len(samePair) > 1 {
		removeSnapshots(dir, samePair[1:])
	}
	return origin, nil
}

// upgradeOrigin returns the snapshot that holds the database as it was before
// the running upgrade, and records it until finishUpgrade. That is latest (the
// one this start took) unless an earlier start failed partway: then the
// database is already at a higher version than the recorded snapshot's.
func upgradeOrigin(dir, latest string, current int64) (string, error) {
	marker := filepath.Join(dir, upgradeMarker)
	recorded, err := os.ReadFile(marker)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", marker, err)
	}
	if m := preMigrationName.FindStringSubmatch(string(recorded)); m != nil {
		from, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil && from < current {
			if _, err := os.Stat(filepath.Join(dir, m[0])); err == nil {
				return m[0], nil
			}
		}
	}
	if err := os.WriteFile(marker, []byte(latest), 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", marker, err)
	}
	return latest, nil
}

// finishUpgrade forgets the recorded snapshot once every migration applied.
func finishUpgrade(dir string) {
	err := os.Remove(filepath.Join(dir, upgradeMarker))
	// ENOTDIR: something that is not a directory sits where backups/ belongs,
	// which only gets this far with snapshots turned off.
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		slog.Warn("remove unfinished upgrade marker", "dir", dir, "err", err)
	}
}

// pruneSnapshots keeps keep snapshots: origin (see upgradeOrigin) and the
// newest others. It runs only after a successful migration, so a failed
// upgrade never deletes an earlier snapshot.
func pruneSnapshots(dir, origin string, keep int) {
	snapshots, err := listPreMigrationSnapshots(dir)
	if err != nil {
		slog.Warn("list database snapshots", "dir", dir, "err", err)
		return
	}
	var older []string
	for _, s := range snapshots {
		if s.name != origin {
			older = append(older, s.name)
		}
	}
	if excess := len(older) - (keep - 1); excess > 0 {
		removeSnapshots(dir, older[:excess])
	}
}

func removeSnapshots(dir string, names []string) {
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			slog.Warn("remove old database snapshot", "file", name, "err", err)
		}
	}
}
