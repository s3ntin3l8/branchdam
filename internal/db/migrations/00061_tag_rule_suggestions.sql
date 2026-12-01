-- +goose NO TRANSACTION
-- +goose Up
--
-- Tag-rule suggestions (docs/smart-search.md "Tag rule suggestions"): an
-- admin-triggered job scores a built-in vocabulary of prompts against the
-- CLIP index and proposes the ones that match a useful share of the
-- library. The job is recorded in scan_jobs (the jobs list) with the new
-- kind TAG_SUGGESTIONS, and its result replaces tag_rule_suggestions.
--
-- SQLite cannot ALTER a CHECK constraint, so scan_jobs is rebuilt (00032
-- recipe). Nothing references scan_jobs, and it has no triggers or views.
-- Goose runs NO TRANSACTION statements one at a time through the
-- single-connection writer pool, so the PRAGMA and the explicit transaction
-- share one session. On failure before COMMIT the caller must discard the
-- connection.
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

DROP TABLE IF EXISTS scan_jobs_new;
CREATE TABLE scan_jobs_new (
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
    started_by_user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT
);
INSERT INTO scan_jobs_new (id, storage_location_id, kind, state, files_seen, files_hashed, files_failed,
                           edges_created, started_at, finished_at, last_error, updated_at, started_by_user_id)
SELECT id, storage_location_id, kind, state, files_seen, files_hashed, files_failed,
       edges_created, started_at, finished_at, last_error, updated_at, started_by_user_id
FROM scan_jobs;
DROP TABLE scan_jobs;
ALTER TABLE scan_jobs_new RENAME TO scan_jobs;
CREATE INDEX ix_scan_jobs_active ON scan_jobs(state, started_at DESC);

-- The last suggestion job's proposals, best first by match_count. A row is
-- a vocabulary prompt (ASCII, see internal/smartsearch/vocabulary.txt) with
-- its German tag name, the threshold it was counted at, and up to five
-- sample node ids (a JSON array, best score first). Replaced wholesale by
-- each completed job; accepting one deletes its row. Dropped first so a
-- re-run after a crash between COMMIT and goose's version row succeeds.
DROP TABLE IF EXISTS tag_rule_suggestions;
CREATE TABLE tag_rule_suggestions (
    prompt TEXT PRIMARY KEY CHECK (length(prompt) BETWEEN 1 AND 256),
    tag TEXT NOT NULL CHECK (length(tag) BETWEEN 1 AND 64 AND tag = lower(trim(tag))),
    threshold REAL NOT NULL CHECK (threshold >= 0 AND threshold <= 1),
    match_count INTEGER NOT NULL CHECK (match_count >= 0),
    sample_node_ids TEXT NOT NULL DEFAULT '[]',
    model TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);

DROP TABLE IF EXISTS migration_00061_up_fk_guard;
CREATE TEMP TABLE migration_00061_up_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
-- Table-valued PRAGMA form so a violation becomes a CHECK failure; Goose
-- discards rows returned by a bare PRAGMA in NO TRANSACTION mode.
INSERT INTO migration_00061_up_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00061_up_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

DROP TABLE IF EXISTS tag_rule_suggestions;

-- The narrower CHECK has no room for suggestion jobs: drop their rows.
DROP TABLE IF EXISTS scan_jobs_old;
CREATE TABLE scan_jobs_old (
    id                   INTEGER PRIMARY KEY,
    storage_location_id  INTEGER REFERENCES storage_locations(id) ON DELETE RESTRICT,
    kind                 TEXT NOT NULL CHECK (kind IN ('FULL_SCAN','INCREMENTAL','WATCH')),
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
    started_by_user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT
);
INSERT INTO scan_jobs_old (id, storage_location_id, kind, state, files_seen, files_hashed, files_failed,
                           edges_created, started_at, finished_at, last_error, updated_at, started_by_user_id)
SELECT id, storage_location_id, kind, state, files_seen, files_hashed, files_failed,
       edges_created, started_at, finished_at, last_error, updated_at, started_by_user_id
FROM scan_jobs
WHERE kind != 'TAG_SUGGESTIONS';
DROP TABLE scan_jobs;
ALTER TABLE scan_jobs_old RENAME TO scan_jobs;
CREATE INDEX ix_scan_jobs_active ON scan_jobs(state, started_at DESC);

DROP TABLE IF EXISTS migration_00061_down_fk_guard;
CREATE TEMP TABLE migration_00061_down_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00061_down_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00061_down_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;
