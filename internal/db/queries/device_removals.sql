-- device_removals: removals queued to devices by a server trash that applies
-- everywhere (migration 00105).

-- name: QueueCreatorRemovals :exec
-- One pending removal for the active pairing that created the node, unless it
-- is the device whose own event trashed the node. The partial unique index
-- turns a repeat into a no-op.
INSERT OR IGNORE INTO device_removals (agent_id, node_id, device_node_uuid, created_at, state)
SELECT c.agent_id, n.id, c.node_uuid, unixepoch(), 'pending'
FROM media_nodes AS n
JOIN node_creators AS c ON c.node_uuid = n.node_uuid
JOIN device_pairings AS p ON p.agent_id = c.agent_id AND p.revoked_at IS NULL
LEFT JOIN node_trash_times AS t ON t.node_id = n.id
WHERE n.id = ?1
  AND (t.trashed_by_agent_id IS NULL OR t.trashed_by_agent_id <> c.agent_id);

-- name: QueueAliasRemovals :exec
-- Same for each active pairing holding an alias of the node. Run after
-- QueueCreatorRemovals: a device that is both creator and alias holder keeps
-- the creator's uuid (the unique index drops the second row).
INSERT OR IGNORE INTO device_removals (agent_id, node_id, device_node_uuid, created_at, state)
SELECT a.agent_id, n.id, a.alias_uuid, unixepoch(), 'pending'
FROM media_nodes AS n
JOIN node_uuid_aliases AS a ON a.node_uuid = n.node_uuid
JOIN device_pairings AS p ON p.agent_id = a.agent_id AND p.revoked_at IS NULL
LEFT JOIN node_trash_times AS t ON t.node_id = n.id
WHERE n.id = ?1
  AND (t.trashed_by_agent_id IS NULL OR t.trashed_by_agent_id <> a.agent_id);

-- name: CancelPendingRemovalsForNode :exec
-- A restore cancels removals the device has not carried out yet.
UPDATE device_removals SET state = 'cancelled', resolved_at = unixepoch()
WHERE node_id = ?1 AND state = 'pending';

-- name: ListPendingDeviceRemovals :many
-- One keyset page (newest first by id) of the caller's pending removals.
SELECT r.id, r.device_node_uuid, n.file_name, COALESCE(t.trashed_at, 0) AS trashed_at
FROM device_removals AS r
JOIN media_nodes AS n ON n.id = r.node_id
LEFT JOIN node_trash_times AS t ON t.node_id = r.node_id
WHERE r.agent_id = sqlc.arg(agent_id)
  AND r.state = 'pending'
  AND r.id > sqlc.arg(after_id)
ORDER BY r.id ASC
LIMIT sqlc.arg(row_limit);

-- name: CountPendingDeviceRemovals :one
SELECT COUNT(*) FROM device_removals WHERE agent_id = ?1 AND state = 'pending';

-- name: ResolveDeviceRemoval :execrows
-- Moves one of the caller's pending removals to a final state. Zero rows
-- means the id is not the caller's, or is not pending.
UPDATE device_removals SET state = sqlc.arg(state), resolved_at = unixepoch()
WHERE id = sqlc.arg(id) AND agent_id = sqlc.arg(agent_id) AND state = 'pending';

-- name: ListDeviceRemovalsForNode :many
-- Read-back for tests and diagnostics.
SELECT id, agent_id, node_id, device_node_uuid, created_at, state, resolved_at
FROM device_removals WHERE node_id = ?1 ORDER BY id;
