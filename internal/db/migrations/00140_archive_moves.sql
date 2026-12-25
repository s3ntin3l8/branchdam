-- +goose Up
-- "Move to archive" for a render that is only in exports (docs/curation.md
-- 5.4). A row is the pending removal of the exports file: it is removed once
-- the archive copy is published, and only while it is still the file that was
-- copied. Paths, sizes, mtimes and hashes are recorded so that the removal
-- survives a restart and never takes a file that changed.
CREATE TABLE archive_moves (
    id                  INTEGER PRIMARY KEY,
    source_node_id      INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    archive_node_id     INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    path                TEXT    NOT NULL,
    size_bytes          INTEGER NOT NULL,
    mtime_ns            INTEGER NOT NULL,
    full_hash           TEXT    NOT NULL,
    archive_hash        TEXT    NOT NULL,
    -- The render manifest beside the file; all empty or zero without one.
    manifest_node_id    INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    manifest_path       TEXT    NOT NULL DEFAULT '',
    manifest_size_bytes INTEGER NOT NULL DEFAULT 0,
    manifest_mtime_ns   INTEGER NOT NULL DEFAULT 0,
    manifest_hash       TEXT    NOT NULL DEFAULT '',
    manifest_copy_path  TEXT    NOT NULL DEFAULT '',
    -- PENDING: still to remove. REMOVED: gone. KEPT: left in exports for
    -- good, see note.
    state               TEXT    NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING', 'REMOVED', 'KEPT')),
    note                TEXT    NOT NULL DEFAULT '',
    created_at          INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at          INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE UNIQUE INDEX ux_archive_moves_pending ON archive_moves(source_node_id) WHERE state = 'PENDING';
CREATE INDEX ix_archive_moves_source ON archive_moves(source_node_id);

-- +goose Down
DROP TABLE archive_moves;
