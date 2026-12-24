-- Who changed each path (#1578). Hash trust depends on it: a move the server
-- performed, or matched by full hash, keeps a full_hash server-verified, a
-- device-asserted move does not. verified records whether the server verified
-- the bytes at the new path. Both are NULL for rows written before this.

-- +goose Up
ALTER TABLE node_path_history ADD COLUMN origin TEXT CHECK (origin IN ('repath', 'refile', 'watcher', 'scan', 'agent'));
ALTER TABLE node_path_history ADD COLUMN verified INTEGER CHECK (verified IN (0, 1));

-- Backfill the one origin an old row can be proven to have. A repath run
-- writes its repath.applied audit event when it ends, so the rows it wrote in
-- a location are those replaced_at within the 5 minutes before that event.
-- A row of a longer run that falls outside stays NULL, which only costs a
-- re-hash below. An event whose window holds more rows than the run moved
-- files has something else mixed in, such as a device move, and nothing in
-- it is attributed by that event.
--
-- The count alone leaves room: a run also counts unindexed files, which write
-- no row, and a device move could take such a place. So a node a device
-- created is never attributed. Devices can move only their own nodes
-- (node_creators), a rule enforced since before node_path_history existed, so
-- no device move can be among the rest.
WITH runs AS (
    SELECT a.id AS event_id,
           a.created_at AS ended_at,
           CAST(a.resource_id AS INTEGER) AS location_id,
           json_extract(a.details_json, '$.moved') AS moved
    FROM actor_audit a
    WHERE a.event = 'repath.applied' AND a.resource_type = 'storage_location'
),
window_rows AS (
    SELECT r.event_id AS event_id, r.moved AS moved, h.id AS history_id, n.node_uuid AS node_uuid
    FROM runs r
    JOIN node_path_history h ON h.replaced_at BETWEEN r.ended_at - 300 AND r.ended_at
    JOIN media_nodes n ON n.id = h.node_id AND n.storage_location_id = r.location_id
),
proven AS (
    SELECT event_id FROM window_rows GROUP BY event_id HAVING count(*) <= max(moved)
)
UPDATE node_path_history
SET origin = 'repath', verified = 1
WHERE id IN (
    SELECT w.history_id
    FROM window_rows w
    JOIN proven p ON p.event_id = w.event_id
    WHERE NOT EXISTS (SELECT 1 FROM node_creators c WHERE c.node_uuid = w.node_uuid)
);

-- Downgrade SERVER hashes of Tier-3 nodes that moved after the server recorded
-- them, unless the move is proven to be the server's: before #1562 a device
-- move or rebase left provenance at SERVER, though the server never read the
-- file at the new path. Selected: a live (ACTIVE or HIDDEN) Tier-3 node whose
-- row vouches for its current full_hash and which has a path change newer
-- than that row with origin NULL (unknown after the backfill) or 'agent'.
-- internal/rehash re-reads them at its normal pace and a match restores
-- SERVER; full_hash itself is not touched. was_server = 1 as in
-- MarkFullHashUnverified: the server did compute this value once.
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
      AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND p.full_hash = n.full_hash
      AND h.replaced_at > p.recorded_at
      AND (h.origin IS NULL OR h.origin = 'agent')
  );

-- +goose Down
-- The downgrade is not undone: which rows it changed is not recorded, and
-- restoring SERVER would trust bytes the server has not read. rehash does it.
ALTER TABLE node_path_history DROP COLUMN verified;
ALTER TABLE node_path_history DROP COLUMN origin;
