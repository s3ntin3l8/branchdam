-- node_purges: trashed nodes whose bytes are gone for good (migration
-- 00068). Purged nodes stay TRASHED, drop out of every asset list and
-- cannot be restored.

-- name: RecordNodePurged :exec
-- pipeline.PurgeTrashedAsset and the retention purge's reconcile pass call
-- this in the writer transaction that re-checked the node is TRASHED.
-- A second purge of the same node keeps the first record.
INSERT INTO node_purges (node_id, purged_at, purged_by_user_id)
VALUES (sqlc.arg(node_id), unixepoch(), sqlc.narg(purged_by_user_id))
ON CONFLICT (node_id) DO NOTHING;

-- name: IsNodePurged :one
SELECT EXISTS (SELECT 1 FROM node_purges WHERE node_id = ?1) AS purged;

-- name: ListPurgeableTrashedNodes :many
-- Every TRASHED, not yet purged node, oldest trash first: the candidates
-- of "empty trash". The handler filters them by who may purge each one.
SELECT n.id, n.uploaded_by_user_id
FROM media_nodes AS n
WHERE n.lifecycle_state = 'TRASHED'
  AND NOT EXISTS (SELECT 1 FROM node_purges AS p WHERE p.node_id = n.id)
ORDER BY n.id;

-- name: ListExpiredUnpurgedTrashedNodes :many
-- The retention purge's reconcile pass: TRASHED, not purged nodes whose
-- recorded trash time is before the cutoff. The worker marks one purged
-- only when its bytes are verifiably gone (see prune.ReconcilePurged).
SELECT n.id, n.node_uuid, n.file_path
FROM media_nodes AS n
JOIN node_trash_times AS t ON t.node_id = n.id
WHERE n.lifecycle_state = 'TRASHED'
  AND t.trashed_at IS NOT NULL
  AND t.trashed_at < sqlc.arg(cutoff)
  AND NOT EXISTS (SELECT 1 FROM node_purges AS p WHERE p.node_id = n.id)
ORDER BY n.id;
