-- name: ListCameraClockOffsets :many
SELECT camera, offset_seconds FROM camera_clock_offsets ORDER BY camera;

-- name: DeleteCameraClockOffset :exec
DELETE FROM camera_clock_offsets WHERE camera = ?;

-- name: UpsertCameraClockOffset :exec
INSERT INTO camera_clock_offsets (camera, offset_seconds)
VALUES (?1, ?2)
ON CONFLICT(camera) DO UPDATE SET offset_seconds = excluded.offset_seconds;

-- name: QueueCameraClockOffset :exec
INSERT INTO pending_camera_clock_offsets (camera) VALUES (?)
ON CONFLICT(camera) DO UPDATE SET after_id = 0;

-- name: NextPendingCameraClockOffset :one
SELECT camera, after_id FROM pending_camera_clock_offsets ORDER BY camera LIMIT 1;

-- name: ListClockOffsetBatch :many
WITH ids AS (
    SELECT ns.id AS id FROM media_nodes ns WHERE ns.camera_serial = sqlc.arg(camera) AND ns.id > sqlc.arg(after_id)
    UNION
    SELECT nm.id AS id FROM media_nodes nm WHERE nm.camera_model = sqlc.arg(camera) AND NULLIF(nm.camera_serial, '') IS NULL
      AND nm.id > sqlc.arg(after_id)
    UNION
    SELECT nr.id AS id FROM node_metadata mr JOIN media_nodes nr ON nr.id = mr.node_id
    WHERE mr.source = 'internal' AND mr.key = 'internal:camera_model_raw' AND mr.value = sqlc.arg(camera)
      AND NULLIF(nr.camera_serial, '') IS NULL AND nr.id > sqlc.arg(after_id)
    ORDER BY id LIMIT sqlc.arg(batch_size)
)
SELECT n.id, n.captured_at_unix, n.capture_clock_offset_seconds, o.offset_seconds
FROM ids
JOIN media_nodes n ON n.id = ids.id
JOIN v_node_clock_offsets o ON o.id = n.id
ORDER BY n.id;

-- name: ApplyNodeClockOffset :exec
-- A node whose capture time was set by hand keeps its offset (0).
UPDATE media_nodes SET capture_clock_offset_seconds = ?2 WHERE id = ?1
  AND NOT EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = media_nodes.id AND hs.source = 'internal' AND hs.key = 'internal:capture_time_source' AND hs.value = 'user');

-- name: RefreshNodeClockOffset :exec
-- A node whose camera_model differs from the file's own (internal:camera_model_raw)
-- may match a clock offset keyed by the raw model; the insert and update queries
-- see only the stored model, so the pipeline calls this once the raw row is written.
UPDATE media_nodes SET capture_clock_offset_seconds = (SELECT v.offset_seconds FROM v_node_clock_offsets v WHERE v.id = ?1)
WHERE media_nodes.id = ?1
  AND capture_clock_offset_seconds IS NOT (SELECT v.offset_seconds FROM v_node_clock_offsets v WHERE v.id = ?1)
  AND NOT EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = media_nodes.id AND hs.source = 'internal' AND hs.key = 'internal:capture_time_source' AND hs.value = 'user');

-- name: AdvanceCameraClockOffset :exec
UPDATE pending_camera_clock_offsets SET after_id = ?2 WHERE camera = ?1;

-- name: FinishCameraClockOffset :exec
DELETE FROM pending_camera_clock_offsets WHERE camera = ?;

-- name: QueueCaptureTimeResolution :exec
INSERT INTO pending_capture_time_resolution (node_id) VALUES (?) ON CONFLICT DO NOTHING;

-- name: ListPendingCaptureTimeResolutions :many
SELECT node_id FROM pending_capture_time_resolution ORDER BY node_id LIMIT ?;

-- name: FinishCaptureTimeResolution :exec
DELETE FROM pending_capture_time_resolution WHERE node_id = ?;

-- name: GetNodeDesiredClockOffset :one
SELECT offset_seconds FROM v_node_clock_offsets WHERE id = ?;

-- name: GetPendingCameraClockOffset :one
SELECT after_id FROM pending_camera_clock_offsets WHERE camera = ?;

-- name: CaptureTimesStillAligned :one
-- Recheck inside the edge transaction: a settings change or partial camera
-- backfill may have moved either clip between lookup and commit.
SELECT EXISTS (
    SELECT 1
    FROM media_nodes p
    JOIN media_nodes c ON c.id = sqlc.arg(child_id)
    JOIN v_node_clock_offsets po ON po.id = p.id AND po.offset_seconds = p.capture_clock_offset_seconds
    JOIN v_node_clock_offsets co ON co.id = c.id AND co.offset_seconds = c.capture_clock_offset_seconds
    WHERE p.id = sqlc.arg(parent_id)
      AND c.captured_at_corrected_unix - p.captured_at_corrected_unix BETWEEN -2 AND 2
);

-- name: ExpireMisalignedCaptureEdges :many
-- Wait until both endpoints reflect their desired offsets. A later batch
-- will visit the other endpoint if it has yet to be projected.
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE id IN (
    SELECT e.id
    FROM media_edges e
    JOIN media_nodes p ON p.id = e.source_node_id
    JOIN media_nodes c ON c.id = e.target_node_id
    JOIN v_node_clock_offsets po ON po.id = p.id AND po.offset_seconds = p.capture_clock_offset_seconds
    JOIN v_node_clock_offsets co ON co.id = c.id AND co.offset_seconds = c.capture_clock_offset_seconds
    WHERE e.id IN (
        SELECT outgoing.id FROM media_edges outgoing WHERE outgoing.source_node_id = sqlc.arg(affected_node_id)
        UNION
        SELECT incoming.id FROM media_edges incoming WHERE incoming.target_node_id = sqlc.arg(affected_node_id)
    )
      AND e.is_active = 1 AND e.review_state = 'NEEDS_REVIEW'
      AND e.tier = 3 AND e.resolver = 'heuristic_spatial_temporal'
      AND (c.captured_at_corrected_unix - p.captured_at_corrected_unix BETWEEN -2 AND 2) IS NOT TRUE
)
RETURNING source_node_id, target_node_id;
