-- +goose Up
-- internal/reprobe's bookkeeping for a file it failed to re-read, keyed by
-- node, so a deleted or unreadable file is retried with backoff instead of
-- on every pass. size_bytes/mtime_unix are the node's values and
-- fingerprint the prober's at the attempt: a row that no longer matches
-- them says nothing about the node, which is a candidate again at once.
-- attempts counts consecutive failures on the same three values; retry_at
-- (unix seconds) is when the node may be read again. The row is deleted
-- when the node refreshes or any of the three changes. Auxiliary table: the
-- FK is RESTRICT like every other, no trigger, no CASCADE.
CREATE TABLE reprobe_attempts (
    node_id     INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    size_bytes  INTEGER NOT NULL,
    mtime_unix  INTEGER NOT NULL,
    fingerprint TEXT    NOT NULL,
    attempts    INTEGER NOT NULL DEFAULT 1,
    retry_at    INTEGER NOT NULL,
    last_error  TEXT    NOT NULL DEFAULT '',
    checked_at  INTEGER NOT NULL DEFAULT (unixepoch())
);

-- +goose Down
DROP TABLE IF EXISTS reprobe_attempts;
