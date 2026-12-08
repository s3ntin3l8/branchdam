-- +goose Up
-- Archive re-path (docs/operations.md "Applying an archive re-path").

-- repath_moves is the move journal: one row per file, written before the
-- filesystem is touched and deleted once the file has exactly one name again.
-- PENDING means the media_nodes path was not updated yet, so recovery rolls
-- the new name back; COMMITTED means it was, so recovery removes the old name.
-- node_id is NULL for a companion file that has no media_nodes row.
CREATE TABLE repath_moves (
    id                  INTEGER PRIMARY KEY,
    storage_location_id INTEGER NOT NULL REFERENCES storage_locations(id) ON DELETE RESTRICT,
    node_id             INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    from_path           TEXT NOT NULL,
    to_path             TEXT NOT NULL,
    size_bytes          INTEGER NOT NULL,
    mtime_ns            INTEGER NOT NULL,
    state               TEXT NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING', 'COMMITTED')),
    created_at          INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX ix_repath_moves_location ON repath_moves(storage_location_id);

-- repath_runs holds the location of the apply run in progress, so that no scan
-- of it can start. Startup clears rows a crash left behind.
CREATE TABLE repath_runs (
    storage_location_id INTEGER PRIMARY KEY REFERENCES storage_locations(id) ON DELETE RESTRICT,
    started_at          INTEGER NOT NULL DEFAULT (unixepoch())
);

-- +goose Down
DROP TABLE repath_runs;
DROP INDEX ix_repath_moves_location;
DROP TABLE repath_moves;
