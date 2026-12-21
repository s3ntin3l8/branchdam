-- +goose NO TRANSACTION
-- +goose Up
-- Rebuild the table to widen its state CHECK. Existing DONE rows start
-- unchecked so the worker can apply the speech rule once. Nothing references
-- transcript_summaries, and it has no triggers or views.
-- In both directions, Goose runs NO TRANSACTION statements through the
-- single-connection writer pool. If a statement fails before COMMIT, Goose
-- does not roll back the transaction or re-enable foreign keys. The caller
-- must discard the connection.
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

DROP TABLE IF EXISTS transcript_summaries_new;
CREATE TABLE transcript_summaries_new (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    summary TEXT NOT NULL DEFAULT '',
    chapters TEXT NOT NULL DEFAULT '[]',
    model TEXT NOT NULL DEFAULT '',
    stamp TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('DONE', 'FAILED', 'DELETED', 'SKIPPED')),
    error TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    speech_checked INTEGER NOT NULL DEFAULT 0 CHECK (speech_checked IN (0, 1))
);
INSERT INTO transcript_summaries_new (node_id, summary, chapters, model, stamp, state, error, attempts, created_at)
SELECT node_id, summary, chapters, model, stamp, state, error, attempts, created_at
FROM transcript_summaries;
DROP TABLE transcript_summaries;
ALTER TABLE transcript_summaries_new RENAME TO transcript_summaries;
CREATE INDEX idx_transcript_summaries_model_state ON transcript_summaries (model, state);

CREATE TEMP TABLE migration_00112_up_fk_guard (ok INTEGER NOT NULL CHECK (ok = 1));
INSERT INTO migration_00112_up_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00112_up_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
-- The narrower CHECK cannot store SKIPPED outcomes.
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

DROP TABLE IF EXISTS transcript_summaries_new;
CREATE TABLE transcript_summaries_new (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    summary TEXT NOT NULL DEFAULT '',
    chapters TEXT NOT NULL DEFAULT '[]',
    model TEXT NOT NULL DEFAULT '',
    stamp TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('DONE', 'FAILED', 'DELETED')),
    error TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);
INSERT INTO transcript_summaries_new (node_id, summary, chapters, model, stamp, state, error, attempts, created_at)
SELECT node_id, summary, chapters, model, stamp, state, error, attempts, created_at
FROM transcript_summaries
WHERE state <> 'SKIPPED';
DROP TABLE transcript_summaries;
ALTER TABLE transcript_summaries_new RENAME TO transcript_summaries;
CREATE INDEX idx_transcript_summaries_model_state ON transcript_summaries (model, state);

CREATE TEMP TABLE migration_00112_down_fk_guard (ok INTEGER NOT NULL CHECK (ok = 1));
INSERT INTO migration_00112_down_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00112_down_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;
