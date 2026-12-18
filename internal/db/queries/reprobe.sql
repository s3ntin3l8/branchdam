-- name: ListReprobeCandidates :many
-- internal/reprobe's claim query: up to batch_limit live nodes, in id order
-- after after_id, whose probe_fingerprint is not the current prober's
-- (fingerprint) -- an older probe.Version or a different exiftool/ffprobe
-- availability. Live means ACTIVE or HIDDEN and not superseded, on an
-- active, non-virtual storage location. The location's sweep and watch
-- settings are deliberately not consulted: a location nobody ever scans
-- again is exactly the one that needs this.
SELECT n.id, n.node_uuid, n.file_path, n.size_bytes, n.mtime_unix, n.probe_fingerprint
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND n.id > sqlc.arg(after_id)
  AND s.is_virtual = 0
  AND s.is_active = 1
  AND n.probe_fingerprint <> sqlc.arg(fingerprint)
ORDER BY n.id
LIMIT sqlc.arg(batch_limit);

-- name: CountReprobeBacklog :one
-- Nodes ListReprobeCandidates would ever return: the pass log's "remaining".
SELECT COUNT(*)
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND s.is_virtual = 0
  AND s.is_active = 1
  AND n.probe_fingerprint <> sqlc.arg(fingerprint);
