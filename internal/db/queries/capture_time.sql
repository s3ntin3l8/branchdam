-- name: SetNodeUserCaptureTime :execrows
-- A person's capture time for one asset. The camera clock offset is 0 (the
-- typed time is the true time), and a naming marker already present follows the
-- time, so the maintenance re-file renders the folder from the typed time.
UPDATE media_nodes
SET captured_at_unix = sqlc.arg(captured_at_unix),
    capture_clock_offset_seconds = 0,
    capture_utc_offset_min = sqlc.arg(capture_utc_offset_min),
    upload_captured_at_unix = CASE WHEN upload_captured_at_unix IS NOT NULL THEN sqlc.arg(captured_at_unix) END,
    updated_at = unixepoch()
WHERE id = sqlc.arg(id)
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- name: RestoreNodeCaptureTime :execrows
-- Puts back the capture time a hand-set one replaced. The clock offset comes
-- from the camera again and the UTC offset is dropped for the resolver to
-- derive afresh.
UPDATE media_nodes
SET captured_at_unix = sqlc.narg(captured_at_unix),
    capture_clock_offset_seconds = COALESCE((SELECT v.offset_seconds FROM v_node_clock_offsets v WHERE v.id = sqlc.arg(id)), 0),
    capture_utc_offset_min = NULL,
    upload_captured_at_unix = CASE WHEN upload_captured_at_unix IS NOT NULL THEN sqlc.narg(captured_at_unix) END,
    updated_at = unixepoch()
WHERE id = sqlc.arg(id)
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- name: StampNodeUploadMarker :execrows
-- Records the capture time the upload engine rendered a legacy upload's folder
-- from (an upload from before the naming marker existed), so a later move
-- still recognises the file as engine-placed once its capture time changes.
UPDATE media_nodes
SET upload_captured_at_unix = sqlc.arg(marker_unix)
WHERE id = sqlc.arg(id)
  AND (upload_captured_at_unix IS NULL OR upload_captured_at_unix = 0);
