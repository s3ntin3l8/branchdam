-- name: RecordTrashCascade :exec
-- pipeline.TrashAssetQueueRemovals records each export or companion it cascade-trashes
-- with its parent (for exports, keepExports=false; for companions, always),
-- in the same transaction as the cascaded node's MarkNodeTrashed.
INSERT INTO trash_cascades (parent_node_id, export_node_id)
VALUES (?1, ?2);

-- name: ListOpenTrashCascadeExports :many
-- Exports or companions cascade-trashed with parent ?1 that have not been
-- restored since. pipeline.RestoreTrashedAsset restores only these, so an
-- export or companion the user trashed on its own stays in the trash when
-- its parent comes back.
SELECT DISTINCT export_node_id
FROM trash_cascades
WHERE parent_node_id = ?1 AND restored_at IS NULL
ORDER BY export_node_id;

-- name: CloseTrashCascadesForExport :exec
-- Marks every open cascade row for export or companion ?1 restored. Called
-- whenever the node leaves TRASHED (restored with its parent, or restored on
-- its own) or is purged, so a stale row can never resurrect a later,
-- independent trash of it.
UPDATE trash_cascades
SET restored_at = unixepoch()
WHERE export_node_id = ?1 AND restored_at IS NULL;
