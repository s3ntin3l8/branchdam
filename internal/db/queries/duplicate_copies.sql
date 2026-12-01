-- name: UpsertDuplicateCopy :exec
INSERT INTO duplicate_copies (storage_location_id, file_path, size_bytes, mtime_unix, full_hash, holder_node_id)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (storage_location_id, file_path) DO UPDATE SET
    size_bytes = excluded.size_bytes,
    mtime_unix = excluded.mtime_unix,
    full_hash = excluded.full_hash,
    holder_node_id = excluded.holder_node_id,
    last_seen_unix = excluded.last_seen_unix,
    seen_revision = duplicate_copies.seen_revision + 1,
    missing = 0;

-- name: ListPresentDuplicateCopiesForLocation :many
SELECT * FROM duplicate_copies WHERE storage_location_id = ? AND missing = 0;

-- name: TouchDuplicateCopy :one
-- Check the holder and any node at the copy path on the writer. A shallow
-- node may reuse the copy check but still needs to reconcile metadata. A
-- node with its own hash or a MISSING node needs the normal hash policy.
UPDATE duplicate_copies
SET last_seen_unix = unixepoch(), seen_revision = seen_revision + 1
WHERE duplicate_copies.id = sqlc.arg(id) AND duplicate_copies.missing = 0
  AND duplicate_copies.size_bytes = sqlc.arg(size_bytes) AND duplicate_copies.mtime_unix = sqlc.arg(mtime_unix)
  AND EXISTS (
      SELECT 1 FROM media_nodes AS holder
      WHERE holder.id = duplicate_copies.holder_node_id
        AND holder.full_hash = duplicate_copies.full_hash
        AND holder.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  )
  AND NOT EXISTS (
      SELECT 1 FROM media_nodes AS at_path
      WHERE at_path.file_path = duplicate_copies.file_path
        AND at_path.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
        AND (at_path.lifecycle_state = 'MISSING' OR at_path.full_hash IS NOT NULL)
  )
RETURNING (SELECT COUNT(*) FROM media_nodes AS at_path
           WHERE at_path.file_path = duplicate_copies.file_path
             AND at_path.lifecycle_state IN ('ACTIVE', 'HIDDEN')) AS live_node_count;

-- name: InvalidateChangedDuplicateCopy :exec
UPDATE duplicate_copies SET missing = 1
WHERE storage_location_id = sqlc.arg(storage_location_id) AND file_path = sqlc.arg(file_path)
  AND missing = 0
  AND (size_bytes <> sqlc.arg(size_bytes) OR mtime_unix <> sqlc.arg(mtime_unix)
       OR (full_hash <> sqlc.arg(computed_hash) AND sqlc.arg(computed_hash) <> ''));

-- name: MarkUnseenDuplicateCopyMissing :execrows
-- Guard against concurrent observations, including within the same second.
UPDATE duplicate_copies SET missing = 1
WHERE id = ? AND missing = 0 AND seen_revision = ?;

-- name: ListAssetDuplicateCopies :many
SELECT storage_locations.name AS storage_location, copies.file_path, copies.last_seen_unix
FROM duplicate_copies AS copies
JOIN storage_locations ON storage_locations.id = copies.storage_location_id
JOIN media_nodes AS holder ON holder.id = copies.holder_node_id
WHERE copies.holder_node_id = ? AND copies.missing = 0
  AND holder.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND holder.full_hash = copies.full_hash
  AND holder.file_path <> copies.file_path
ORDER BY storage_locations.name, copies.file_path;
