-- Queries for the one-off rewrite of non-canonical stored paths
-- (internal/pipeline.RepairNonCanonicalPaths). Keep this file ASCII-only.

-- name: ListNodePathsForRepair :many
SELECT id, node_uuid, file_path, lifecycle_state
FROM media_nodes
WHERE id > sqlc.arg(after_id)
ORDER BY id
LIMIT sqlc.arg(batch_size);

-- name: RewriteNodeFilePath :execrows
-- Changes the spelling of one path only. file_name, filename_stem, the
-- location, the lifecycle state and the hashes stay as they are.
UPDATE media_nodes SET file_path = sqlc.arg(new_path), updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND file_path = sqlc.arg(old_path);

-- name: ListPathHistoryForRepair :many
SELECT id, node_id, file_path
FROM node_path_history
WHERE id > sqlc.arg(after_id)
ORDER BY id
LIMIT sqlc.arg(batch_size);

-- name: RewritePathHistoryFilePath :execrows
-- OR IGNORE: when the node already has a row for the clean spelling, the old
-- row is left as it is rather than deleted.
UPDATE OR IGNORE node_path_history SET file_path = sqlc.arg(new_path)
WHERE id = sqlc.arg(id);
