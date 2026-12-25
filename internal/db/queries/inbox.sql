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
-- A device upload may have recorded the file since the poller listed its
-- rows; that row stays.
INSERT INTO inbox_items (file_name, path, size_bytes, mtime_ns)
VALUES (?1, ?2, ?3, ?4)
ON CONFLICT DO NOTHING;

-- name: UpsertDeviceInboxItem :one
-- Records a file a paired device uploaded. agent_id must be the authenticated
-- principal. An open row already at this path describes a file that is gone
-- (the name was free on disk) or is the poller's own sighting of this one, so
-- the upload replaces it.
INSERT INTO inbox_items (file_name, path, origin_kind, agent_id, size_bytes, mtime_ns, full_hash)
VALUES (
    sqlc.arg(file_name),
    sqlc.arg(path),
    COALESCE((SELECT CASE k.kind WHEN 'PHONE' THEN 'mobile' ELSE 'agent' END
              FROM device_pairing_kind k WHERE k.agent_id = CAST(sqlc.arg(agent_id) AS TEXT)), 'agent'),
    CAST(sqlc.arg(agent_id) AS TEXT),
    sqlc.arg(size_bytes),
    sqlc.arg(mtime_ns),
    sqlc.arg(full_hash)
)
ON CONFLICT (path) WHERE state <> 'FILED' DO UPDATE SET
    file_name = excluded.file_name, origin_kind = excluded.origin_kind, agent_id = excluded.agent_id,
    size_bytes = excluded.size_bytes, mtime_ns = excluded.mtime_ns, full_hash = excluded.full_hash,
    state = 'WAITING', reason = NULL, candidates_json = NULL, filed_node_id = NULL,
    created_at = unixepoch(), updated_at = unixepoch()
RETURNING id;

-- name: ListInboxItemsByHash :many
SELECT id, file_name, path, origin_kind, agent_id, size_bytes, mtime_ns, full_hash, state, reason, candidates_json, filed_node_id, created_at, updated_at
FROM inbox_items
WHERE full_hash = ?1
ORDER BY id DESC;

-- name: ListInboxItemsByAgent :many
-- One device's own items, open ones first.
SELECT i.id, i.file_name, i.size_bytes, i.full_hash, i.state, i.reason, n.node_uuid, i.created_at, i.updated_at
FROM inbox_items i
LEFT JOIN media_nodes n ON n.id = i.filed_node_id
WHERE i.agent_id = CAST(sqlc.arg(agent_id) AS TEXT)
ORDER BY i.state = 'FILED', i.id DESC
LIMIT sqlc.arg(max_rows);

-- name: ResetChangedInboxItem :exec
-- The file changed, so nothing known about the old bytes applies, the device
-- that sent them included. A row that already describes the new file (a device
-- upload since the poller read it) stays as it is.
UPDATE inbox_items
SET size_bytes = ?2, mtime_ns = ?3, state = 'WAITING', reason = NULL, full_hash = NULL,
    candidates_json = NULL, filed_node_id = NULL, origin_kind = 'share', agent_id = NULL,
    updated_at = unixepoch()
WHERE id = ?1 AND state <> 'FILED' AND (size_bytes <> ?2 OR mtime_ns <> ?3);

-- name: SettleInboxItem :execrows
-- Records the outcome of processing a WAITING item. The size and mtime guard
-- drops an outcome for bytes the row no longer describes, and the state guard
-- one for an item a person dismissed while it was being hashed.
UPDATE inbox_items
SET state = sqlc.arg(state), reason = sqlc.arg(reason), full_hash = sqlc.arg(full_hash),
    filed_node_id = sqlc.arg(filed_node_id), candidates_json = sqlc.arg(candidates_json), updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND state = 'WAITING'
  AND size_bytes = sqlc.arg(size_bytes) AND mtime_ns = sqlc.arg(mtime_ns);

-- name: FileInboxItem :execrows
-- Marks an item filed as an edit, only while it is still in the state and
-- describes the bytes that were filed.
UPDATE inbox_items
SET state = 'FILED', reason = sqlc.arg(reason), full_hash = sqlc.arg(full_hash),
    filed_node_id = sqlc.arg(filed_node_id), candidates_json = NULL, updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND state = sqlc.arg(from_state)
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
SET state = 'WAITING', reason = NULL, filed_node_id = NULL, candidates_json = NULL, updated_at = unixepoch()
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
SELECT n.id, n.node_uuid, n.lifecycle_state, n.file_path, n.size_bytes, n.mtime_unix, n.full_hash,
       n.ingest_full_hash, n.ingest_size_bytes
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
