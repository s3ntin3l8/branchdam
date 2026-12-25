-- The downgrade of 00125 for the Tier-3 nodes it skipped (#1652): those that
-- were ARCHIVED, TRASHED or MISSING then. Such a node that a device moved
-- before #1562 still has SERVER provenance, and could authorise a purge once
-- it is live again although the server never read the file at that path.
--
-- There is no lifecycle_state filter: a skipped node may be live again by the
-- time this runs. 00125's own rows no longer match, as its downgrade moved
-- recorded_at past the move, and nor does a hash the server recorded since.
--
-- What brings each state back:
--   - TRASHED (restore) and ARCHIVED (restore): only lifecycle_state changes,
--     the vouch is neither withdrawn nor re-established.
--   - MISSING (a scan or the watcher finds the file, at its path or a new
--     one): both withdraw the vouch when they compute no full hash
--     (withdrawUnreadVouch, move detection, rebaseIfMoved), and record SERVER
--     again when the full hash they compute matches. A device move goes
--     through RebaseNodeTx, which withdraws it. A still-MISSING node is
--     downgraded all the same: until then the row claims what the server
--     never read, and rehash, a scan or the watcher restores it.
--
-- Otherwise the selection and the written values are 00125's. internal/rehash
-- reads only ACTIVE/HIDDEN nodes, so it takes the others up once they are live.

-- +goose Up
UPDATE full_hash_provenance
SET source = 'AGENT', was_server = 1, recorded_at = unixepoch(),
    rehash_state = NULL, rehash_checked_at = NULL, rehash_attempts = 0,
    rehash_computed = NULL, rehash_mismatches = 0, rehash_retry_at = NULL
WHERE source = 'SERVER'
  AND node_id IN (
    SELECT n.id
    FROM media_nodes n
    JOIN storage_locations s ON s.id = n.storage_location_id
    JOIN full_hash_provenance p ON p.node_id = n.id
    JOIN node_path_history h ON h.node_id = n.id
    WHERE s.tier = 'TIER3_MASTER_ARCHIVE'
      AND p.full_hash = n.full_hash
      AND h.replaced_at > p.recorded_at
      AND (h.origin IS NULL OR h.origin = 'agent')
  );

-- +goose Down
-- The downgrade is not undone: which rows it changed is not recorded, and
-- restoring SERVER would trust bytes the server has not read. rehash does it.
SELECT 1;
