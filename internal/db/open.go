// Package db owns the two SQLite connection pools (writer, reader), the
// per-connection pragma setup, and the embedded goose migration runner.
// Nothing outside this package gets a raw *sql.DB — see DB.InTx and
// DB.Reader.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/mattn/go-sqlite3"
	"github.com/pressly/goose/v3"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

const (
	driverRW = "sqlite3_branchdam_rw"
	driverRO = "sqlite3_branchdam_ro"
)

var registerOnce sync.Once

// registerDrivers registers the two named SQLite drivers exactly once per
// process. sql.Register panics on a duplicate name, and Open may reasonably
// be called more than once in tests.
func registerDrivers() {
	registerOnce.Do(func() {
		sql.Register(driverRW, &sqlite3.SQLiteDriver{ConnectHook: applyCommonPragmas})
		sql.Register(driverRO, &sqlite3.SQLiteDriver{ConnectHook: applyReaderPragmas})
	})
}

// pragmas applied on every pooled connection, both writer and reader. This is
// the Go analogue of the SQLAlchemy connect-event pragma block in
// runway-ai-usage-tracker/app/core/db.py: pragmas are connection-scoped in
// SQLite (unlike journal_mode, which persists in the DB header), so they
// must be reapplied on every new connection, not just once at startup.
//
//   - journal_mode=WAL / synchronous=NORMAL: readers proceed alongside a
//     writer instead of serializing through the same lock as every write.
//   - foreign_keys=ON: fix #6 (docs/schema.md) — every FK in the schema is
//     RESTRICT rather than CASCADE, but that constraint is INERT without
//     this pragma, which defaults OFF. Verified by TestForeignKeysEnforced.
//   - busy_timeout=10000: concurrent access waits up to 10s for the writer's
//     lock instead of failing immediately with "database is locked".
//   - temp_store=MEMORY / cache_size / mmap_size: read-performance pragmas,
//     values matched to runway's documented reasoning.
var commonPragmas = []string{
	"PRAGMA journal_mode=WAL",
	"PRAGMA synchronous=NORMAL",
	"PRAGMA foreign_keys=ON",
	"PRAGMA busy_timeout=10000",
	"PRAGMA temp_store=MEMORY",
	"PRAGMA cache_size=-20000",
	"PRAGMA mmap_size=268435456",
}

// registerClock replaces SQLite's built-in unixepoch() on this connection with
// the server's clock (internal/clock), so a DEFAULT (unixepoch()) and an
// `updated_at = unixepoch()` agree with the time the Go code reads, and a frozen
// demo clock (clock.fixed) reaches every timestamp the database writes. Every
// call site in the schema and the queries uses the zero-argument form.
//
// Unlike the built-in, which is constant within a statement, this is read at
// each call: a single statement that sets two columns from unixepoch() can
// straddle a second boundary.
func registerClock(conn *sqlite3.SQLiteConn) error {
	if err := conn.RegisterFunc("unixepoch", clock.Unix, false); err != nil {
		return fmt.Errorf("register unixepoch: %w", err)
	}
	return nil
}

func applyCommonPragmas(conn *sqlite3.SQLiteConn) error {
	if err := registerClock(conn); err != nil {
		return err
	}
	if err := conn.RegisterFunc("frame_file_kind", mediatype.FrameFileKind, true); err != nil {
		return fmt.Errorf("register frame_file_kind: %w", err)
	}
	for _, p := range commonPragmas {
		if _, err := conn.Exec(p, nil); err != nil {
			return fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}
	return nil
}

// applyReaderPragmas additionally sets query_only=ON, so the reader pool
// rejects writes at the SQLite connection level. Deliberately NOT `?mode=ro`
// in the DSN: a mode=ro handle can't create the -wal/-shm files if the DB
// hasn't already been opened for writing, which turns a fresh install into a
// confusing failure. query_only gives the same "readers can't write"
// guarantee without that first-boot ordering dependency.
func applyReaderPragmas(conn *sqlite3.SQLiteConn) error {
	if err := applyCommonPragmas(conn); err != nil {
		return err
	}
	if _, err := conn.Exec("PRAGMA query_only=ON", nil); err != nil {
		return fmt.Errorf("apply pragma query_only: %w", err)
	}
	return nil
}

// DB bundles the writer and reader pools. Every write goes through InTx (one
// transaction, the single writer connection); every read goes through
// Reader directly.
type DB struct {
	writer *sql.DB
	reader *sql.DB

	// Reader is bound to the reader pool. Safe for concurrent use by many
	// goroutines -- SetMaxOpenConns is sized to allow it.
	Reader *sqlcgen.Queries

	backupDir string
	backupMu  sync.Mutex // held for the length of one Backup

	version versionWatch

	commitSeq atomic.Int64
	onCommit  atomic.Pointer[func()]
}

// CommitSeq returns the number of write transactions committed through this
// DB. Callers that load a snapshot on the reader pool can compare CommitSeq
// before the read against CommitSeq inside a subsequent InTx to detect a
// writer that was uncommitted when the reader took its WAL snapshot.
func (d *DB) CommitSeq() int64 { return d.commitSeq.Load() }

// OnCommit sets the one function InTx and InTxResult call after a successful
// commit, outside the transaction. It must not block. It has a single consumer
// (publish.Worker.Start): a second call replaces the first function, which
// stays installed for the life of the DB.
func (d *DB) OnCommit(fn func()) { d.onCommit.Store(&fn) }

func (d *DB) committed() {
	d.commitSeq.Add(1)
	if fn := d.onCommit.Load(); fn != nil {
		(*fn)()
	}
}

// Open opens both pools against the same SQLite file at path, applies pending
// migrations on the writer pool, and returns a ready DB. Callers must call
// Close when done (see cmd/branchdam/main.go's shutdown sequence). Test
// binaries may opt in to seeding a new file from a migrated template
// (EnableMigratedTemplate); that is a no-op otherwise.
//
// An existing database with migrations pending is snapshotted into
// <dir of path>/backups first; see WithPreMigrationBackups.
func Open(ctx context.Context, path string, opts ...Option) (*DB, error) {
	if err := seedFromTemplate(path); err != nil {
		return nil, err
	}
	d, err := open(ctx, path, opts...)
	if err != nil {
		return nil, err
	}
	if err := d.ensureServerID(ctx); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

func open(ctx context.Context, path string, opts ...Option) (*DB, error) {
	registerDrivers()

	o := openOptions{preMigrationBackups: DefaultPreMigrationBackups}
	for _, opt := range opts {
		opt(&o)
	}
	backupDir := filepath.Join(filepath.Dir(path), backupDirName)

	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("create database directory %q: %w", dir, err)
		}
	}

	writer, err := sql.Open(driverRW, fmt.Sprintf("file:%s?_txlock=immediate", path))
	if err != nil {
		return nil, fmt.Errorf("open writer pool: %w", err)
	}
	// SQLite is single-writer. One connection is what makes the
	// read-then-write cycle check in internal/graph (PR 7) sound without any
	// additional application-level locking -- there is no second writer
	// connection that could interleave between the check and the insert.
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	writer.SetConnMaxLifetime(0)

	reader, err := sql.Open(driverRO, fmt.Sprintf("file:%s", path))
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("open reader pool: %w", err)
	}
	readerConns := runtime.NumCPU()
	if readerConns < 4 {
		readerConns = 4
	}
	reader.SetMaxOpenConns(readerConns)

	if err := writer.PingContext(ctx); err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, fmt.Errorf("ping writer pool: %w", err)
	}

	removePartialBackups(backupDir)
	recovered, downgraded, err := migrate(ctx, writer, backupDir, o.preMigrationBackups)
	if err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	if recovered >= 0 {
		slog.Info("ingest hash backfill (migration 00097) finished", "nodes_recovered", recovered)
	}
	if downgraded >= 0 {
		slog.Info("unproven legacy moves downgraded for re-hashing (migration 00125)", "rows_downgraded", downgraded)
	}

	// Its own one-connection pool: PRAGMA data_version is only comparable
	// between reads on the same connection, and the watch must never queue
	// behind list queries for a reader.
	versionPool, err := sql.Open(driverRO, fmt.Sprintf("file:%s", path))
	if err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, fmt.Errorf("open version pool: %w", err)
	}
	versionPool.SetMaxOpenConns(1)

	return &DB{
		writer: writer,
		reader: reader,
		Reader: sqlcgen.New(reader),

		backupDir: backupDir,
		version:   versionWatch{pool: versionPool},
	}, nil
}

// Close closes both pools. Safe to call once; matches the shutdown order in
// cmd/branchdam/main.go (HTTP server first, then the DB).
func (d *DB) Close() error {
	d.version.close()
	writerErr := d.writer.Close()
	readerErr := d.reader.Close()
	if writerErr != nil {
		return writerErr
	}
	return readerErr
}

// InTx runs fn inside a single write transaction on the writer pool's one
// connection. fn's error rolls the transaction back; a nil error commits.
// This is the ONLY way to write to the database -- see the package doc.
func (d *DB) InTx(ctx context.Context, fn func(*sqlcgen.Queries) error) error {
	tx, err := d.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	// Safety net for a panic in fn (or anything else that skips the paths
	// below): an unreleased transaction would hold the writer's ONE
	// connection forever and wedge every later write. Rollback after a
	// completed Commit/Rollback just returns sql.ErrTxDone, which is ignored.
	defer func() { _ = tx.Rollback() }()

	if err := fn(sqlcgen.New(tx)); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return fmt.Errorf("%w (rollback also failed: %v)", err, rbErr)
		}
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	d.committed()
	return nil
}

// ReadTx runs fn inside one deferred read transaction on the reader pool:
// every query in fn sees the same WAL snapshot (a page and its count stay
// consistent) without taking the single writer connection or its write lock.
// The reader pool is query_only, so fn cannot write. Always rolled back.
func (d *DB) ReadTx(ctx context.Context, fn func(*sqlcgen.Queries) error) error {
	tx, err := d.reader.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin read transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return fn(sqlcgen.New(tx))
}

// InTxResult is the value-returning variant of InTx: callers that
// need the closure's int64 (typically a sqlc :execrows rows-affected
// count for a conditional UPDATE) use this. Mirrors InTx's contract:
// fn's error rolls back, fn's return value is propagated after a
// successful commit. Single-writer-connection semantics identical
// to InTx -- same atomicity, same serialization point.
func (d *DB) InTxResult(ctx context.Context, fn func(*sqlcgen.Queries) (int64, error)) (int64, error) {
	tx, err := d.writer.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // panic safety net, see InTx

	res, err := fn(sqlcgen.New(tx))
	if err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return 0, fmt.Errorf("%w (rollback also failed: %v)", err, rbErr)
		}
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit transaction: %w", err)
	}
	d.committed()
	return res, nil
}

// ExecInTx runs a raw SQL statement inside a single write transaction on
// the writer pool's one connection, returning the sql.Result so callers can
// read RowsAffected. Test fixtures that need to set columns no sqlc query
// writes use this; production code should prefer a named query. Error
// handling mirrors InTx: an Exec error rolls the transaction back (surfacing
// a rollback failure), a Commit error is wrapped with its context.
func (d *DB) ExecInTx(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tx, err := d.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}

	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return nil, fmt.Errorf("%w (rollback also failed: %v)", err, rbErr)
		}
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit transaction: %w", err)
	}
	d.commitSeq.Add(1)
	return res, nil
}

// ingestHashBackfillVersion is the migration that recovers ingest hashes from
// collision-renamed copies in plain SQL, which cannot log (#1269).
const ingestHashBackfillVersion = 97

// pathOriginVersion is the migration that downgrades the hash provenance of
// unproven legacy moves in plain SQL, which cannot log (#1578).
const pathOriginVersion = 125

// gooseMu guards goose's package-level dialect and base filesystem.
var gooseMu sync.Mutex

// migrate applies pending goose migrations against db (the writer pool).
// goose's package-level API carries global dialect/baseFS state; gooseMu
// serialises it so tests that open many databases in parallel do not race on
// it (a real process opens exactly one database, so it never contends).
//
// Before the first pending migration of an existing database it writes a
// snapshot into backupDir and keeps the newest keep of them (0: none). A
// failed snapshot returns an error with no migration applied.
//
// When the ingest hash backfill (00097) is among the pending migrations it
// returns how many nodes that migration gave an ingest hash, counted as the
// change in nodes carrying one around that single step (the migration only
// fills NULL ingest hashes, and nothing else runs concurrently on a database
// being opened). It returns -1 when 00097 was not applied by this call or the
// database is brand new (goose version 0: nothing to recover, so a fresh
// install stays quiet), so the count is reported once, on the startup that
// ran it on an existing database, with no done-flag. A database already at
// 00097 or later has no recoverable "before" and reports nothing.
//
// downgraded is the same kind of count for 00125: how many provenance rows it
// turned from SERVER back to AGENT, or -1 under the same conditions.
func migrate(ctx context.Context, writerDB *sql.DB, backupDir string, keep int) (recovered, downgraded int64, err error) {
	gooseMu.Lock()
	defer gooseMu.Unlock()
	goose.SetBaseFS(migrationsFS)
	defer goose.SetBaseFS(nil)

	if err := goose.SetDialect("sqlite3"); err != nil {
		return -1, -1, fmt.Errorf("set goose dialect: %w", err)
	}

	current, err := goose.GetDBVersion(writerDB)
	if err != nil {
		return -1, -1, fmt.Errorf("read goose version: %w", err)
	}
	snapshot, err := snapshotBeforeMigration(ctx, writerDB, backupDir, current, keep)
	if err != nil {
		return -1, -1, err
	}
	recovered = -1
	if current > 0 && current < ingestHashBackfillVersion {
		if err := goose.UpTo(writerDB, migrationsDir, ingestHashBackfillVersion-1); err != nil {
			return -1, -1, fmt.Errorf("goose up: %w", err)
		}
		before, err := countIngestHashes(writerDB)
		if err != nil {
			return -1, -1, err
		}
		if err := goose.UpTo(writerDB, migrationsDir, ingestHashBackfillVersion); err != nil {
			return -1, -1, fmt.Errorf("goose up: %w", err)
		}
		after, err := countIngestHashes(writerDB)
		if err != nil {
			return -1, -1, err
		}
		recovered = after - before
	}

	downgraded = -1
	if current > 0 && current < pathOriginVersion {
		if err := goose.UpTo(writerDB, migrationsDir, pathOriginVersion-1); err != nil {
			return -1, -1, fmt.Errorf("goose up: %w", err)
		}
		before, err := countUnverifiedServerHashes(ctx, writerDB)
		if err != nil {
			return -1, -1, err
		}
		if err := goose.UpTo(writerDB, migrationsDir, pathOriginVersion); err != nil {
			return -1, -1, fmt.Errorf("goose up: %w", err)
		}
		after, err := countUnverifiedServerHashes(ctx, writerDB)
		if err != nil {
			return -1, -1, err
		}
		downgraded = after - before
	}

	if err := goose.Up(writerDB, migrationsDir); err != nil {
		return -1, -1, fmt.Errorf("goose up: %w", err)
	}
	if backupDir != "" {
		finishUpgrade(backupDir)
	}
	if snapshot != "" {
		pruneSnapshots(backupDir, snapshot, keep)
	}
	return recovered, downgraded, nil
}

func countIngestHashes(writerDB *sql.DB) (int64, error) {
	var n int64
	if err := writerDB.QueryRow(`SELECT count(*) FROM media_nodes WHERE ingest_full_hash IS NOT NULL`).Scan(&n); err != nil { //nolint:noctx // migration path, like the goose calls around it: no context
		return 0, fmt.Errorf("count ingest hashes: %w", err)
	}
	return n, nil
}

// countUnverifiedServerHashes counts the provenance rows that are AGENT only
// because the server has not read the file they now point at (was_server).
func countUnverifiedServerHashes(ctx context.Context, writerDB *sql.DB) (int64, error) {
	var n int64
	if err := writerDB.QueryRowContext(ctx, `SELECT count(*) FROM full_hash_provenance WHERE source = 'AGENT' AND was_server = 1`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count unverified server hashes: %w", err)
	}
	return n, nil
}
