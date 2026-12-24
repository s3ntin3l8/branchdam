-- +goose Up
--
-- The inbox (docs/curation.md 5.1): one storage location that finished exports
-- are dropped into, and one inbox_items row per file seen there.
ALTER TABLE storage_locations ADD COLUMN inbox INTEGER NOT NULL DEFAULT 0 CHECK (inbox IN (0, 1));

-- size_bytes and mtime_ns are the last observation: a file is ready once a
-- second poll sees the same values, and a settled row (held, dismissed,
-- failed) goes back to WAITING once they differ.
CREATE TABLE inbox_items (
    id              INTEGER PRIMARY KEY,
    file_name       TEXT    NOT NULL,
    path            TEXT    NOT NULL,
    origin_kind     TEXT    NOT NULL DEFAULT 'share',
    agent_id        TEXT,
    size_bytes      INTEGER NOT NULL,
    mtime_ns        INTEGER NOT NULL,
    full_hash       TEXT    CHECK (full_hash IS NULL OR length(full_hash) = 64),
    state           TEXT    NOT NULL DEFAULT 'WAITING'
                    CHECK (state IN ('WAITING', 'HELD', 'FILED', 'DISMISSED', 'FAILED')),
    reason          TEXT,
    candidates_json TEXT,
    filed_node_id   INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    created_at      INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at      INTEGER NOT NULL DEFAULT (unixepoch())
);

-- One open row per path. FILED rows are history and do not count.
CREATE UNIQUE INDEX ux_inbox_items_open_path ON inbox_items (path) WHERE state <> 'FILED';

-- +goose Down
DROP TABLE inbox_items;
ALTER TABLE storage_locations DROP COLUMN inbox;
