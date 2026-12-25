-- +goose Up
-- The files the publish reconciler wrote into exports (docs/curation.md 4).
-- One row per source file: path is rendered at the first publish, stored,
-- and reused after an unpublish. source_hash, size_bytes and mtime_unix
-- describe what was written; a file that no longer matches them is never
-- removed. copy_node_id is NULL until the file was first published.
CREATE TABLE published_copies (
    id              INTEGER PRIMARY KEY,
    source_node_id  INTEGER NOT NULL UNIQUE REFERENCES media_nodes(id) ON DELETE RESTRICT,
    copy_node_id    INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    path            TEXT NOT NULL UNIQUE,
    method          TEXT NOT NULL CHECK (method IN ('LINK', 'COPY', 'PREVIEW')),
    source_hash     TEXT NOT NULL DEFAULT '',
    size_bytes      INTEGER NOT NULL DEFAULT 0,
    mtime_unix      INTEGER NOT NULL DEFAULT 0,
    state           TEXT NOT NULL
        CHECK (state IN ('PENDING', 'PUBLISHED', 'REMOVING', 'REMOVED', 'CONFLICT', 'FAILED')),
    error           TEXT NOT NULL DEFAULT '',
    retry_count     INTEGER NOT NULL DEFAULT 0,
    next_retry_unix INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at      INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX published_copies_state_idx ON published_copies (state);
CREATE INDEX published_copies_copy_idx ON published_copies (copy_node_id);

-- Files whose publish group must be evaluated again. generation counts the
-- marks, so the worker only clears a mark it has seen.
CREATE TABLE publish_dirty (
    node_id    INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    generation INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);

-- +goose Down
DROP TABLE publish_dirty;
DROP TABLE published_copies;
