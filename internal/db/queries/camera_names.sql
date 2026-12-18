-- name: ListCameraNameBatch :many
-- Live nodes with a camera model after the cursor id, with the model the file
-- itself reported (internal:camera_model_raw, empty when camera_model is it).
-- Backs the camera-name worker's keyset batches (internal/cameranames).
SELECT n.id, n.camera_make, n.camera_model, n.upload_camera_model,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:camera_model_raw'), '') AS TEXT) AS camera_model_raw
FROM media_nodes n
WHERE n.id > sqlc.arg(after_id)
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND NULLIF(n.camera_model, '') IS NOT NULL
ORDER BY n.id
LIMIT sqlc.arg(batch_size);

-- name: SetNodeCameraModel :exec
UPDATE media_nodes SET camera_model = ?2, upload_camera_model = ?3, updated_at = unixepoch() WHERE id = ?1;

-- name: ListCameraModelCounts :many
-- One row per distinct (make, file's own model) among live nodes.
SELECT CAST(COALESCE(n.camera_make, '') AS TEXT) AS camera_make,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:camera_model_raw'),
                     n.camera_model) AS TEXT) AS raw_model,
       COUNT(*) AS node_count
FROM media_nodes n
WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND NULLIF(n.camera_model, '') IS NOT NULL
GROUP BY 1, 2;

-- name: QueueCameraNameReapply :exec
-- Restart the re-apply of the camera name table from the first node.
INSERT INTO pending_camera_name_reapply (id, after_id) VALUES (1, 0)
ON CONFLICT (id) DO UPDATE SET after_id = 0;

-- name: GetCameraNameReapplyCursor :one
SELECT after_id FROM pending_camera_name_reapply WHERE id = 1;

-- name: AdvanceCameraNameReapply :exec
UPDATE pending_camera_name_reapply SET after_id = ?1 WHERE id = 1;

-- name: FinishCameraNameReapply :exec
DELETE FROM pending_camera_name_reapply WHERE id = 1;
