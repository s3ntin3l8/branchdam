-- +goose Up
-- Background backfill of missing full hashes (#740). A differential scan
-- never computes a full_hash after the fact, so a live Tier-3 master that
-- was indexed without one (a failed BLAKE3 pass, an older build, a policy
-- change) silently blocks Tier-1 pruning of every proxy and cache hanging
-- off it. internal/hashbackfill reads such files through
-- storage.Guard.OpenRead and stores the hash with provenance SERVER.
--
-- hash_backfill_attempts is that worker's bookkeeping for a read that did
-- not end in a stored hash, keyed by node:
--   CHANGED   the file's size or mtime did not match the row (or moved
--             while it was read), so the digest described no stable bytes;
--   ERROR     the file could not be read (unmounted share, permissions);
--   DUPLICATE another live node already holds the computed hash, which
--             ux_media_nodes_live_full_hash forbids storing twice.
-- size_bytes/mtime_unix are the row's values at the attempt: a node whose
-- recorded size or mtime has since changed (a scan saw new bytes) is a
-- candidate again at once, whatever retry_at says. retry_at (unix seconds)
-- is when an unchanged node may be read again; attempts counts consecutive
-- failures in the same state on the same size/mtime, and the worker
-- doubles a CHANGED or DUPLICATE wait per attempt (capped at a week);
-- ERROR always waits the base hour. The row is deleted once the
-- hash is stored. Auxiliary table: the FK is RESTRICT like every other, no
-- trigger, no CASCADE.
CREATE TABLE hash_backfill_attempts (
    node_id     INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    state       TEXT    NOT NULL CHECK (state IN ('CHANGED', 'ERROR', 'DUPLICATE')),
    size_bytes  INTEGER NOT NULL,
    mtime_unix  INTEGER NOT NULL,
    retry_at    INTEGER NOT NULL,
    checked_at  INTEGER NOT NULL DEFAULT (unixepoch()),
    attempts    INTEGER NOT NULL DEFAULT 1
);

-- The claim and backlog queries walk live nodes without a full hash in id
-- order; on a fully hashed library this is an empty index range.
CREATE INDEX ix_media_nodes_missing_full_hash
    ON media_nodes(id)
    WHERE full_hash IS NULL AND lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- +goose Down
DROP INDEX IF EXISTS ix_media_nodes_missing_full_hash;
DROP TABLE IF EXISTS hash_backfill_attempts;
