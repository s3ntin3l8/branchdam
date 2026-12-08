-- name: InsertRepathMove :one
INSERT INTO repath_moves (storage_location_id, node_id, from_path, to_path, size_bytes, mtime_ns)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetRepathMove :one
SELECT * FROM repath_moves WHERE id = ?;

-- name: ListRepathMoves :many
SELECT * FROM repath_moves ORDER BY id;

-- name: CommitRepathMove :exec
UPDATE repath_moves SET state = 'COMMITTED' WHERE id = ?;

-- name: DeleteRepathMove :exec
DELETE FROM repath_moves WHERE id = ?;

-- name: UpdateNodePathForRepath :execrows
-- Moves a node's path and nothing else: id, uuid, hashes and lifecycle_state
-- (a HIDDEN node stays HIDDEN) are kept. Guarded on the old path and on a live
-- state, so a node trashed, superseded or moved meanwhile matches no row.
UPDATE media_nodes
SET file_path = sqlc.arg(new_path), last_seen_at = unixepoch(), updated_at = unixepoch()
WHERE id = sqlc.arg(id)
  AND file_path = sqlc.arg(old_path)
  AND storage_location_id = sqlc.arg(storage_location_id)
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- name: CountNodesAtPathForRepath :one
SELECT COUNT(*) FROM media_nodes WHERE file_path = ? AND lifecycle_state <> 'ARCHIVED';

-- name: InsertRepathRun :exec
INSERT OR REPLACE INTO repath_runs (storage_location_id) VALUES (?);

-- name: DeleteRepathRun :exec
DELETE FROM repath_runs WHERE storage_location_id = ?;

-- name: DeleteAllRepathRuns :exec
DELETE FROM repath_runs;

-- name: CountRepathBlocks :one
-- Non-zero while a re-path run holds the location or has unfinished moves on it.
SELECT COUNT(*) FROM (
    SELECT r.storage_location_id FROM repath_runs r WHERE r.storage_location_id = sqlc.arg(storage_location_id)
    UNION ALL
    SELECT m.storage_location_id FROM repath_moves m WHERE m.storage_location_id = sqlc.arg(storage_location_id)
) AS blocks;

-- name: CountRunningScanJobsForLocation :one
SELECT COUNT(*) FROM scan_jobs WHERE storage_location_id = ? AND state = 'RUNNING';

-- name: MoveDuplicateCopyForRepath :exec
-- A moved file without a node may be a recorded byte-identical copy. A row
-- already at the new path wins; the next scan retires the old one.
UPDATE OR IGNORE duplicate_copies SET file_path = sqlc.arg(new_path)
WHERE storage_location_id = sqlc.arg(storage_location_id) AND file_path = sqlc.arg(old_path);
