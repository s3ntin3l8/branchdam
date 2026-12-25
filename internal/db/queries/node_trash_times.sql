-- node_trash_times: when each node was trashed (migration 00040). The
-- trash purge worker ages .trash/ copies by this value instead of by file
-- mtime, which a failed os.Chtimes in pipeline.moveToTrashLogged left at the
-- file's original (old) time.

-- name: RecordNodeTrashedAt :exec
-- pipeline.trashAssetTx calls this right after MarkNodeTrashed, in the
-- same transaction, for the master and for every export/companion the trash
-- cascades over. Passing the same trashed_at guarantees they expire in the
-- same retention purge pass. Upsert: a node restored and trashed again restarts
-- its retention window.
-- A fresh trash also clears trashed_by_agent_id: only SetNodeTrashedByAgent
-- (the agent drainer) marks a trash as device-caused.
INSERT INTO node_trash_times (node_id, trashed_at)
VALUES (?1, ?2)
ON CONFLICT (node_id) DO UPDATE SET trashed_at = excluded.trashed_at, trashed_by_agent_id = NULL;

-- name: SetNodeTrashedByAgent :exec
-- The agent drainer calls this right after trashing a node for a device
-- EVENT_NODE_DELETED, in the same transaction.
UPDATE node_trash_times SET trashed_by_agent_id = ?2 WHERE node_id = ?1;

-- name: ClearNodeTrashed :exec
-- pipeline.restoreTrashedAssetTx calls this next to UntrashNode. The row
-- stays (rows are never deleted); a NULL trashed_at means "not trashed".
UPDATE node_trash_times SET trashed_at = NULL, trashed_by_agent_id = NULL WHERE node_id = ?1;

-- name: GetTrashedNodeTrashTime :one
-- Purge-time lookup for one .trash/ copy, keyed on the node_uuid embedded
-- in its file name. Only a node that is TRASHED right now and has a
-- recorded trash time matches; anything else is sql.ErrNoRows and the
-- purge falls back to the file's mtime.
SELECT n.id AS id, n.file_path AS file_path, t.trashed_at AS trashed_at
FROM media_nodes AS n
JOIN node_trash_times AS t ON t.node_id = n.id
WHERE n.node_uuid = ?1
  AND n.lifecycle_state = 'TRASHED'
  AND t.trashed_at IS NOT NULL;

-- name: GetNodeTrashTime :one
-- Read-back for tests and diagnostics.
SELECT node_id, trashed_at, trashed_by_agent_id FROM node_trash_times WHERE node_id = ?1;

-- name: ListPrunedNodesHeldByCopy :many
-- The purge guard: the pruned Tier-1 nodes (MISSING on local scratch) for
-- which node ?1, a Tier-3 file with a server-verified full_hash, is a
-- verified master and no live verified Tier-3 master is left. The bytes of
-- ?1 are then the only verified copy, and no purge may delete them. The
-- walks follow ListPrunableNodes' edges: CONFIRMED or AUTO_ACCEPTED cache
-- relationships. Unlike there, a node on the walk need not be live.
-- The seed is empty unless ?1 is such a file, so any other node walks no edge.
WITH RECURSIVE below(id) AS (
    SELECT t.id AS id
    FROM media_nodes t
    JOIN storage_locations ts ON ts.id = t.storage_location_id
    JOIN full_hash_provenance tp ON tp.node_id = t.id
    WHERE t.id = CAST(sqlc.arg(node_id) AS INTEGER)
      AND ts.tier = 'TIER3_MASTER_ARCHIVE'
      AND tp.source = 'SERVER' AND tp.full_hash = t.full_hash
    UNION
    SELECT e.target_node_id AS id
    FROM media_edges e
    JOIN below b ON e.source_node_id = b.id
    WHERE e.is_active = 1 AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND e.relationship_type IN ('PROXY_OF', 'DERIVED_FROM', 'DUPLICATE_OF')
),
above(root, id) AS (
    SELECT n.id AS root, n.id AS id
    FROM below b
    JOIN media_nodes n ON n.id = b.id
    JOIN storage_locations s ON s.id = n.storage_location_id
    WHERE s.tier = 'TIER1_LOCAL_SCRATCH' AND n.lifecycle_state = 'MISSING'
    UNION
    SELECT a.root AS root, e.source_node_id AS id
    FROM media_edges e
    JOIN above a ON e.target_node_id = a.id
    WHERE e.is_active = 1 AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND e.relationship_type IN ('PROXY_OF', 'DERIVED_FROM', 'DUPLICATE_OF')
)
SELECT p.id
FROM media_nodes p
WHERE p.id IN (SELECT root FROM above)
  AND NOT EXISTS (
    SELECT 1
    FROM above a
    JOIN media_nodes m ON m.id = a.id
    JOIN storage_locations s ON s.id = m.storage_location_id
    JOIN full_hash_provenance fp ON fp.node_id = m.id
    WHERE a.root = p.id AND a.id <> p.id
      AND s.tier = 'TIER3_MASTER_ARCHIVE'
      AND m.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND fp.source = 'SERVER' AND fp.full_hash = m.full_hash
  )
ORDER BY p.id;
