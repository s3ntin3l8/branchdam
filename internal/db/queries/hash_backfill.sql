-- name: ListHashBackfillCandidates :many
-- internal/hashbackfill's claim query (#740): up to batch_limit live nodes,
-- in id order after after_id, that carry no full_hash although the full
-- hash policy wants one -- every node on an active, non-virtual
-- TIER3_MASTER_ARCHIVE location, or every node on any active, non-virtual
-- location when all_tiers = 1 (policy "always"). A node with a
-- hash_backfill_attempts row for its CURRENT size and mtime waits until
-- that row's retry_at; a row recorded for other size/mtime values describes
-- bytes the node no longer has and is ignored. Driven from the partial
-- index ix_media_nodes_missing_full_hash (00064).
SELECT n.id, n.node_uuid, n.file_path, n.size_bytes, n.mtime_unix
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.full_hash IS NULL
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.id > sqlc.arg(after_id)
  AND s.is_virtual = 0
  AND s.is_active = 1
  AND (s.tier = 'TIER3_MASTER_ARCHIVE' OR CAST(sqlc.arg(all_tiers) AS INTEGER) = 1)
  AND NOT EXISTS (
      SELECT 1 FROM hash_backfill_attempts a
      WHERE a.node_id = n.id
        AND a.size_bytes = n.size_bytes
        AND a.mtime_unix = n.mtime_unix
        AND a.retry_at > sqlc.arg(now_unix)
  )
ORDER BY n.id
LIMIT sqlc.arg(batch_limit);

-- name: CountHashBackfillBacklog :one
-- Storage health's backlog: every node ListHashBackfillCandidates would
-- ever claim, including the ones waiting out a retry -- they block pruning
-- just the same.
SELECT COUNT(*)
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.full_hash IS NULL
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND s.is_virtual = 0
  AND s.is_active = 1
  AND (s.tier = 'TIER3_MASTER_ARCHIVE' OR CAST(sqlc.arg(all_tiers) AS INTEGER) = 1);

-- name: SetBackfilledFullHash :execrows
-- Stores the full hash the backfill worker computed from the bytes.
-- Conditional on the node still having no hash, still being live, and
-- still recording the path, size and mtime the worker read against: zero rows
-- means the node changed while the file was being read (a scan stored a
-- hash or saw new bytes, the node was trashed), and the newer state
-- stands. The caller records SERVER provenance in the same transaction.
UPDATE media_nodes
SET full_hash = sqlc.arg(full_hash), indexing_status = 'INDEXED_FULL', updated_at = unixepoch()
WHERE id = sqlc.arg(id)
  AND full_hash IS NULL
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND file_path = sqlc.arg(file_path)
  AND size_bytes = sqlc.arg(size_bytes)
  AND mtime_unix = sqlc.arg(mtime_unix);

-- name: RecordHashBackfillAttempt :exec
-- Records a backfill read that stored no hash (CHANGED, ERROR or
-- DUPLICATE) for node ?1 at size ?3 / mtime ?4, not to be read again
-- before ?5 (unix seconds) unless its size or mtime changes. attempts
-- counts consecutive failures in the same state on the same size/mtime
-- (the worker's CHANGED/DUPLICATE backoff reads it) and starts over at 1
-- when any of them differs.
INSERT INTO hash_backfill_attempts (node_id, state, size_bytes, mtime_unix, retry_at, checked_at, attempts)
VALUES (?1, ?2, ?3, ?4, ?5, unixepoch(), 1)
ON CONFLICT (node_id) DO UPDATE SET
    state = excluded.state,
    size_bytes = excluded.size_bytes,
    mtime_unix = excluded.mtime_unix,
    retry_at = excluded.retry_at,
    checked_at = excluded.checked_at,
    attempts = CASE
        WHEN hash_backfill_attempts.size_bytes = excluded.size_bytes
         AND hash_backfill_attempts.mtime_unix = excluded.mtime_unix
         AND hash_backfill_attempts.state = excluded.state
        THEN hash_backfill_attempts.attempts + 1
        ELSE 1
    END;

-- name: DeleteHashBackfillAttempt :exec
-- The node's hash is stored; its earlier failed attempts describe nothing.
DELETE FROM hash_backfill_attempts WHERE node_id = ?1;

-- name: GetHashBackfillAttempt :one
-- The worker's backoff reads the attempt count before recording the next.
SELECT node_id, state, size_bytes, mtime_unix, retry_at, checked_at, attempts
FROM hash_backfill_attempts
WHERE node_id = ?1;
