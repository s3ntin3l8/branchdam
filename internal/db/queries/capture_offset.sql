-- name: SetNodeCaptureUTCOffset :exec
UPDATE media_nodes SET capture_utc_offset_min = sqlc.narg('capture_utc_offset_min')
WHERE id = sqlc.arg('id') AND capture_utc_offset_min IS NOT sqlc.narg('capture_utc_offset_min')
  AND NOT EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = media_nodes.id AND hs.source = 'internal' AND hs.key = 'internal:capture_time_source' AND hs.value = 'user');

-- name: QueueCaptureOffset :exec
INSERT INTO pending_capture_offset (node_id) VALUES (?) ON CONFLICT DO NOTHING;

-- name: ListPendingCaptureOffsets :many
SELECT node_id FROM pending_capture_offset ORDER BY node_id LIMIT ?;

-- name: FinishCaptureOffset :exec
DELETE FROM pending_capture_offset WHERE node_id = ?;

-- name: GetCaptureOffsetInputs :one
-- What the offset resolution reads for one node: its corrected capture
-- instant, its own first-hand position (an EXIF fix before a DJI sidecar fix:
-- the view's priority; one row per node and source, so the join is one row),
-- the zone and source recorded for a zone-less capture time, the offset the
-- file itself states, and whether a camera clock offset applies.
SELECT n.id,
       n.captured_at_corrected_unix,
       n.capture_clock_offset_seconds,
       n.capture_utc_offset_min,
       n.uploaded_by_user_id,
       n.lifecycle_state,
       CAST(coalesce((SELECT m.value FROM node_metadata m WHERE m.node_id = n.id AND m.source = 'internal'
                      AND m.key = 'internal:capture_time_source'), '') AS TEXT) AS capture_time_source,
       CAST(coalesce((SELECT m.value FROM node_metadata m WHERE m.node_id = n.id AND m.source = 'internal'
                      AND m.key = 'internal:capture_tz'), '') AS TEXT) AS capture_tz,
       CAST(coalesce((SELECT m.value FROM node_metadata m WHERE m.node_id = n.id AND m.source = 'internal'
                      AND m.key = 'internal:capture_tz_source'), '') AS TEXT) AS capture_tz_source,
       CAST(coalesce((SELECT m.value FROM node_metadata m WHERE m.node_id = n.id AND m.source = 'internal'
                      AND m.key = 'internal:capture_file_offset_min'), '') AS TEXT) AS file_offset_min,
       CAST(coalesce(own.lat, 0) AS REAL) AS own_lat,
       CAST(coalesce(own.lon, 0) AS REAL) AS own_lon,
       own.node_id IS NOT NULL AS has_own
FROM media_nodes n
LEFT JOIN v_node_first_hand_position own ON own.node_id = n.id
  AND own.priority = (SELECT min(p.priority) FROM v_node_first_hand_position p WHERE p.node_id = n.id)
WHERE n.id = ?;

-- name: ListCaptureOffsetNeighbours :many
-- Live nodes with a first-hand position whose corrected capture instant is
-- within window seconds of instant. The uploader's own neighbours come first,
-- then nearest in time, so a row limit never drops them for other uploaders'.
-- A node never lists itself. same_uploader is 1 when the node and the
-- neighbour share an uploader.
SELECT p.lat AS lat, p.lon AS lon, n.captured_at_corrected_unix AS captured_at,
       CAST(coalesce(n.uploaded_by_user_id = a.uploader, 0) AS INTEGER) AS same_uploader
FROM (SELECT CAST(sqlc.arg('instant') AS INTEGER) AS instant,
             CAST(sqlc.arg('window') AS INTEGER) AS win,
             CAST(sqlc.arg('self_id') AS INTEGER) AS self_id,
             CAST(sqlc.narg('uploader') AS INTEGER) AS uploader) AS a
CROSS JOIN media_nodes n
JOIN v_node_first_hand_position p ON p.node_id = n.id
  AND p.priority = (SELECT min(q.priority) FROM v_node_first_hand_position q WHERE q.node_id = n.id)
WHERE n.id <> a.self_id
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.captured_at_corrected_unix BETWEEN a.instant - a.win AND a.instant + a.win
ORDER BY same_uploader DESC, abs(n.captured_at_corrected_unix - a.instant), n.id
LIMIT sqlc.arg('max_rows');

-- name: QueueCaptureOffsetNeighbours :exec
-- A node with a first-hand position arrived or moved: the dated nodes within
-- window seconds of instant may take their offset from it. Only nodes that
-- have no first-hand position of their own are queued (a node with one never
-- takes a neighbour's offset).
INSERT INTO pending_capture_offset (node_id)
SELECT n.id
FROM (SELECT CAST(sqlc.arg('instant') AS INTEGER) AS instant,
             CAST(sqlc.arg('window') AS INTEGER) AS win,
             CAST(sqlc.arg('self_id') AS INTEGER) AS self_id) AS a
CROSS JOIN media_nodes n
WHERE n.id <> a.self_id
  AND n.captured_at_corrected_unix BETWEEN a.instant - a.win AND a.instant + a.win
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND NOT EXISTS (SELECT 1 FROM v_node_first_hand_position p WHERE p.node_id = n.id)
ON CONFLICT DO NOTHING;

-- name: QueueUnresolvedCaptureOffsets :exec
-- Dated nodes with no offset yet: the startup pass. A node whose offset stays
-- NULL is queued once per boot, not per tick.
INSERT INTO pending_capture_offset (node_id)
SELECT id FROM media_nodes WHERE captured_at_unix IS NOT NULL AND capture_utc_offset_min IS NULL
ON CONFLICT DO NOTHING;
