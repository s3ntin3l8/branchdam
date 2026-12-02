-- +goose NO TRANSACTION
-- +goose Up
--
-- Capture-time zone backfill (docs/configuration.md "Capture-time zones"): an
-- admin-triggered job re-reads every zone-less capture time (node_metadata
-- internal:capture_time_source = 'exif_local') in the zone it was taken in. The
-- job is recorded in scan_jobs (the jobs list) with the new kind
-- CAPTURE_TZ_BACKFILL.
--
-- SQLite cannot ALTER a CHECK constraint, so scan_jobs is rebuilt (00032 /
-- 00061 recipe), keeping files_duplicate from 00062. Nothing references
-- scan_jobs, and it has no triggers or views. Goose runs NO TRANSACTION
-- statements one at a time through the single-connection writer pool, so the
-- PRAGMA and the explicit transaction share one session. On failure before
-- COMMIT the caller must discard the connection.
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

DROP TABLE IF EXISTS scan_jobs_new;
CREATE TABLE scan_jobs_new (
    id                   INTEGER PRIMARY KEY,
    storage_location_id  INTEGER REFERENCES storage_locations(id) ON DELETE RESTRICT,
    kind                 TEXT NOT NULL CHECK (kind IN ('FULL_SCAN','INCREMENTAL','WATCH','TAG_SUGGESTIONS','CAPTURE_TZ_BACKFILL')),
    state                TEXT NOT NULL DEFAULT 'RUNNING'
        CHECK (state IN ('RUNNING','COMPLETED','FAILED','CANCELLED')),
    files_seen    INTEGER NOT NULL DEFAULT 0,
    files_hashed  INTEGER NOT NULL DEFAULT 0,
    files_failed  INTEGER NOT NULL DEFAULT 0,
    edges_created INTEGER NOT NULL DEFAULT 0,
    started_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    finished_at   INTEGER,
    last_error    TEXT,
    updated_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    started_by_user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    files_duplicate INTEGER NOT NULL DEFAULT 0
);
INSERT INTO scan_jobs_new (id, storage_location_id, kind, state, files_seen, files_hashed, files_failed,
                           edges_created, started_at, finished_at, last_error, updated_at, started_by_user_id,
                           files_duplicate)
SELECT id, storage_location_id, kind, state, files_seen, files_hashed, files_failed,
       edges_created, started_at, finished_at, last_error, updated_at, started_by_user_id,
       files_duplicate
FROM scan_jobs;
DROP TABLE scan_jobs;
ALTER TABLE scan_jobs_new RENAME TO scan_jobs;
CREATE INDEX ix_scan_jobs_active ON scan_jobs(state, started_at DESC);

DROP TABLE IF EXISTS migration_00070_up_fk_guard;
CREATE TEMP TABLE migration_00070_up_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
-- Table-valued PRAGMA form so a violation becomes a CHECK failure; Goose
-- discards rows returned by a bare PRAGMA in NO TRANSACTION mode.
INSERT INTO migration_00070_up_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00070_up_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

-- The narrower CHECK has no room for backfill jobs: drop their rows.
DROP TABLE IF EXISTS scan_jobs_old;
CREATE TABLE scan_jobs_old (
    id                   INTEGER PRIMARY KEY,
    storage_location_id  INTEGER REFERENCES storage_locations(id) ON DELETE RESTRICT,
    kind                 TEXT NOT NULL CHECK (kind IN ('FULL_SCAN','INCREMENTAL','WATCH','TAG_SUGGESTIONS')),
    state                TEXT NOT NULL DEFAULT 'RUNNING'
        CHECK (state IN ('RUNNING','COMPLETED','FAILED','CANCELLED')),
    files_seen    INTEGER NOT NULL DEFAULT 0,
    files_hashed  INTEGER NOT NULL DEFAULT 0,
    files_failed  INTEGER NOT NULL DEFAULT 0,
    edges_created INTEGER NOT NULL DEFAULT 0,
    started_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    finished_at   INTEGER,
    last_error    TEXT,
    updated_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    started_by_user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    files_duplicate INTEGER NOT NULL DEFAULT 0
);
INSERT INTO scan_jobs_old (id, storage_location_id, kind, state, files_seen, files_hashed, files_failed,
                           edges_created, started_at, finished_at, last_error, updated_at, started_by_user_id,
                           files_duplicate)
SELECT id, storage_location_id, kind, state, files_seen, files_hashed, files_failed,
       edges_created, started_at, finished_at, last_error, updated_at, started_by_user_id,
       files_duplicate
FROM scan_jobs
WHERE kind != 'CAPTURE_TZ_BACKFILL';
DROP TABLE scan_jobs;
ALTER TABLE scan_jobs_old RENAME TO scan_jobs;
CREATE INDEX ix_scan_jobs_active ON scan_jobs(state, started_at DESC);

DROP TABLE IF EXISTS migration_00070_down_fk_guard;
CREATE TEMP TABLE migration_00070_down_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00070_down_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00070_down_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;
