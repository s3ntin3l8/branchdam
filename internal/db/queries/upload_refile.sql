-- name: ListUploadRefileCandidates :many
-- Live nodes in a writable, active, non-virtual Tier 3 location that the
-- upload engine may have dated or placed: the engine's naming marker
-- (upload_captured_at_unix) or an uploader. The caller applies the
-- finer rules; this is only the cheap pre-filter. Keyset on id.
SELECT n.id, n.storage_location_id, n.file_path, n.file_name,
       n.captured_at_unix, n.upload_captured_at_unix, n.capture_clock_offset_seconds,
       n.camera_make, n.camera_model, n.camera_serial, n.upload_camera_model,
       n.lens_model, n.created_at, n.uploaded_by_user_id,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal'
                        AND m.key = 'internal:capture_time_source'), '') AS TEXT) AS capture_time_source,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal'
                        AND m.key = 'internal:camera_model_raw'), '') AS TEXT) AS camera_model_raw,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'exiftool'
                        AND m.key = 'Composite:GPSLatitude'), '') AS TEXT) AS own_lat,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'exiftool'
                        AND m.key = 'Composite:GPSLongitude'), '') AS TEXT) AS own_lon,
       CAST(EXISTS (SELECT 1 FROM companion_nodes c WHERE c.node_id = n.id) AS INTEGER) AS is_companion
FROM media_nodes n
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.id > sqlc.arg(after_id)
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND l.tier = 'TIER3_MASTER_ARCHIVE'
  AND l.read_only = 0
  AND l.is_active = 1
  AND l.is_virtual = 0
  AND (n.upload_captured_at_unix IS NOT NULL OR n.uploaded_by_user_id IS NOT NULL)
ORDER BY n.id
LIMIT sqlc.arg(page_size);

-- name: ListLiveCompanionsForRefile :many
-- Live companion files folded under a parent, with how many parents each has.
SELECT n.id, n.storage_location_id, n.file_path, n.file_name,
       CAST((SELECT COUNT(*) FROM companion_nodes c2 WHERE c2.node_id = n.id) AS INTEGER) AS parent_count
FROM companion_nodes c
JOIN media_nodes n ON n.id = c.node_id
WHERE c.parent_id = sqlc.arg(parent_id)
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
GROUP BY n.id
ORDER BY n.id;

-- name: RedateUploadedNode :execrows
-- Sets the capture time and the naming marker together. Guarded on the capture
-- time the plan read, so a node a scan or a person changed meanwhile matches no
-- row.
UPDATE media_nodes
SET captured_at_unix = sqlc.arg(new_captured_at_unix),
    upload_captured_at_unix = sqlc.arg(new_marker_unix),
    updated_at = unixepoch()
WHERE id = sqlc.arg(id)
  AND captured_at_unix IS sqlc.arg(old_captured_at_unix)
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND NOT EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = media_nodes.id AND hs.source = 'internal' AND hs.key = 'internal:capture_time_source' AND hs.value = 'user');

-- name: UpdateNodePathAndNameForUploadRefile :execrows
-- Moves a node and keeps its file name and stem in step with the path (a
-- collision move renames the file). Guarded like UpdateNodePathForRepath.
UPDATE media_nodes
SET file_path = sqlc.arg(new_path), file_name = sqlc.arg(new_name),
    filename_stem = sqlc.arg(new_stem), last_seen_at = unixepoch(), updated_at = unixepoch()
WHERE id = sqlc.arg(id)
  AND file_path = sqlc.arg(old_path)
  AND storage_location_id = sqlc.arg(storage_location_id)
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN');
