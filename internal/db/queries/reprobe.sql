-- name: ListReprobeCandidates :many
-- internal/reprobe's claim query: up to batch_limit live nodes, in id order
-- after after_id, whose probe_fingerprint is not the current prober's
-- (fingerprint) -- an older probe.Version or a different exiftool/ffprobe
-- availability. Live means ACTIVE or HIDDEN and not superseded, on an
-- active, non-virtual storage location. The location's sweep and watch
-- settings are deliberately not consulted: a location nobody ever scans
-- again is exactly the one that needs this. A node that failed to re-read
-- waits for its reprobe_attempts row's retry_at; a row recorded for another
-- size, mtime or fingerprint is ignored.
SELECT n.id, n.node_uuid, n.file_path, n.size_bytes, n.mtime_unix, n.probe_fingerprint
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND n.id > sqlc.arg(after_id)
  AND s.is_virtual = 0
  AND s.is_active = 1
  AND n.probe_fingerprint <> sqlc.arg(fingerprint)
  AND NOT EXISTS (
      SELECT 1 FROM reprobe_attempts a
      WHERE a.node_id = n.id
        AND a.size_bytes = n.size_bytes
        AND a.mtime_unix = n.mtime_unix
        AND a.fingerprint = sqlc.arg(fingerprint)
        AND a.retry_at > unixepoch()
  )
ORDER BY n.id
LIMIT sqlc.arg(batch_limit);

-- name: CountReprobeBacklog :one
-- Nodes ListReprobeCandidates would ever return: the pass log's "remaining".
-- Includes the ones waiting out a retry.
SELECT COUNT(*)
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND s.is_virtual = 0
  AND s.is_active = 1
  AND n.probe_fingerprint <> sqlc.arg(fingerprint);

-- name: GetReprobeAttempt :one
SELECT node_id, size_bytes, mtime_unix, fingerprint, attempts, retry_at, last_error, checked_at
FROM reprobe_attempts
WHERE node_id = ?1;

-- name: UpsertReprobeAttempt :exec
-- Records a failed re-read. The caller computes attempts and retry_at.
INSERT INTO reprobe_attempts (node_id, size_bytes, mtime_unix, fingerprint, attempts, retry_at, last_error, checked_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    size_bytes = excluded.size_bytes,
    mtime_unix = excluded.mtime_unix,
    fingerprint = excluded.fingerprint,
    attempts = excluded.attempts,
    retry_at = excluded.retry_at,
    last_error = excluded.last_error,
    checked_at = excluded.checked_at;

-- name: DeleteReprobeAttempt :exec
DELETE FROM reprobe_attempts WHERE node_id = ?1;

-- name: DeleteStaleReprobeAttempts :exec
-- Rows that describe nothing any more: the node's size or mtime moved, the
-- prober's fingerprint changed, or something else (a scan) has re-read the
-- node since.
DELETE FROM reprobe_attempts
WHERE node_id IN (
    SELECT a.node_id
    FROM reprobe_attempts a
    JOIN media_nodes n ON n.id = a.node_id
    WHERE a.size_bytes <> n.size_bytes
       OR a.mtime_unix <> n.mtime_unix
       OR a.fingerprint <> sqlc.arg(fingerprint)
       OR n.probe_fingerprint = sqlc.arg(fingerprint));
