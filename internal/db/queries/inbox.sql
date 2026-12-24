-- name: ListInboxItems :many
-- Open items first, so a long FILED history never pushes one out of the page.
SELECT id, file_name, path, origin_kind, agent_id, size_bytes, mtime_ns, full_hash, state, reason, candidates_json, filed_node_id, created_at, updated_at
FROM inbox_items
ORDER BY state = 'FILED', id DESC
LIMIT ?1;

-- name: ListOpenInboxItems :many
SELECT id, file_name, path, origin_kind, agent_id, size_bytes, mtime_ns, full_hash, state, reason, candidates_json, filed_node_id, created_at, updated_at
FROM inbox_items
WHERE state <> 'FILED'
ORDER BY id;

-- name: GetInboxItem :one
SELECT id, file_name, path, origin_kind, agent_id, size_bytes, mtime_ns, full_hash, state, reason, candidates_json, filed_node_id, created_at, updated_at
FROM inbox_items
WHERE id = ?1;

-- name: InsertInboxItem :exec
INSERT INTO inbox_items (file_name, path, size_bytes, mtime_ns)
VALUES (?1, ?2, ?3, ?4);

-- name: ResetChangedInboxItem :exec
-- The file changed, so nothing known about the old bytes applies.
UPDATE inbox_items
SET size_bytes = ?2, mtime_ns = ?3, state = 'WAITING', reason = NULL, full_hash = NULL,
    candidates_json = NULL, filed_node_id = NULL, updated_at = unixepoch()
WHERE id = ?1 AND state <> 'FILED';

-- name: SettleInboxItem :execrows
-- Records the outcome of processing a WAITING item. The size and mtime guard
-- drops an outcome for bytes the row no longer describes, and the state guard
-- one for an item a person dismissed while it was being hashed.
UPDATE inbox_items
SET state = sqlc.arg(state), reason = sqlc.arg(reason), full_hash = sqlc.arg(full_hash),
    filed_node_id = sqlc.arg(filed_node_id), updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND state = 'WAITING'
  AND size_bytes = sqlc.arg(size_bytes) AND mtime_ns = sqlc.arg(mtime_ns);

-- name: MarkInboxRemoveFailed :exec
UPDATE inbox_items
SET state = 'FAILED', reason = ?2, updated_at = unixepoch()
WHERE id = ?1 AND state = 'FILED';

-- name: DismissInboxItem :execrows
UPDATE inbox_items
SET state = 'DISMISSED', reason = NULL, updated_at = unixepoch()
WHERE id = ?1 AND state <> 'FILED';

-- name: RetryInboxItem :execrows
UPDATE inbox_items
SET state = 'WAITING', reason = NULL, filed_node_id = NULL, updated_at = unixepoch()
WHERE id = ?1 AND state <> 'FILED';

-- name: CloseInboxItem :exec
-- The file is gone. A DISMISSED row is kept, so a share that drops out for a
-- moment does not forget a person's decision.
DELETE FROM inbox_items
WHERE id = ?1 AND state IN ('WAITING', 'HELD', 'FAILED');

-- name: ListArchiveNodesByContentHash :many
-- Live nodes on an active physical Tier-3 location that hold, or held on
-- arrival, these bytes. Only a candidate list: internal/inbox checks the file on
-- disk before it removes anything. An ingest_full_hash match does not count when
-- another node records the hash as its own (migration 00097 guessed some ingest
-- hashes from such copies) or when a device only asserted it.
SELECT n.id, n.file_path, n.size_bytes, n.mtime_unix, n.full_hash, n.ingest_full_hash, n.ingest_size_bytes
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE (n.full_hash = ?1 OR (n.ingest_full_hash = ?1
        AND NOT EXISTS (SELECT 1 FROM media_nodes o WHERE o.full_hash = ?1 AND o.id <> n.id)
        AND NOT EXISTS (SELECT 1 FROM full_hash_provenance p WHERE p.full_hash = ?1 AND p.source = 'AGENT')))
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND s.tier = 'TIER3_MASTER_ARCHIVE' AND s.is_virtual = 0 AND s.is_active = 1
ORDER BY n.full_hash IS ?1 DESC, n.id;

-- name: CountLiveNodesAtPath :one
SELECT COUNT(*) FROM media_nodes
WHERE file_path = ?1 AND lifecycle_state IN ('ACTIVE', 'HIDDEN');
