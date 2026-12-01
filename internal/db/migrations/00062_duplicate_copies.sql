-- +goose Up
CREATE TABLE duplicate_copies (
    id                  INTEGER PRIMARY KEY,
    storage_location_id INTEGER NOT NULL REFERENCES storage_locations(id) ON DELETE RESTRICT,
    file_path           TEXT NOT NULL,
    size_bytes          INTEGER NOT NULL,
    mtime_unix          INTEGER NOT NULL,
    full_hash           TEXT NOT NULL,
    holder_node_id      INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    first_seen_unix     INTEGER NOT NULL DEFAULT (unixepoch()),
    last_seen_unix      INTEGER NOT NULL DEFAULT (unixepoch()),
    seen_revision       INTEGER NOT NULL DEFAULT 0,
    missing             INTEGER NOT NULL DEFAULT 0 CHECK (missing IN (0, 1)),
    UNIQUE (storage_location_id, file_path)
);
CREATE INDEX ix_duplicate_copies_present_by_holder ON duplicate_copies(holder_node_id) WHERE missing = 0;

ALTER TABLE scan_jobs ADD COLUMN files_duplicate INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE scan_jobs DROP COLUMN files_duplicate;
DROP TABLE duplicate_copies;
