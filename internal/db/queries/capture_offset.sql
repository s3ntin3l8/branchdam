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
-- within window seconds of instant, grouped by uploader match and position
-- rounded to 2 decimals. Each row returns a real position from the group
-- (the lowest node id in it), the number of files in the group, and the
-- earliest and latest corrected capture instants. The uploader's own groups
-- come first, then nearest in time, so a row limit never drops them for other
-- uploaders'. A node never lists itself. same_uploader is 1 when the node and
-- the group share an uploader.
WITH matched AS (
    SELECT n.id AS node_id,
           p.lat AS lat,
           p.lon AS lon,
           n.captured_at_corrected_unix AS captured_at,
           abs(n.captured_at_corrected_unix - a.instant) AS delta,
           CAST(coalesce(n.uploaded_by_user_id = a.uploader, 0) AS INTEGER) AS same_uploader,
           round(p.lat, 2) AS lat_bucket,
           round(p.lon, 2) AS lon_bucket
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
    LIMIT -1 -- Prevent flattening (sqlc does not support AS MATERIALIZED).
),
grouped AS (
    SELECT same_uploader,
           lat_bucket,
           lon_bucket,
           min(node_id) AS rep_id,
           CAST(count(*) AS INTEGER) AS file_count,
           CAST(min(captured_at) AS INTEGER) AS min_captured_at,
           CAST(max(captured_at) AS INTEGER) AS max_captured_at,
           min(delta) AS min_delta
    FROM matched
    GROUP BY same_uploader, lat_bucket, lon_bucket
)
SELECT CAST(r.lat AS REAL) AS lat,
       CAST(r.lon AS REAL) AS lon,
       g.file_count AS file_count,
       g.min_captured_at AS min_captured_at,
       g.max_captured_at AS max_captured_at,
       g.same_uploader AS same_uploader
FROM grouped g
JOIN matched r ON r.node_id = g.rep_id
ORDER BY g.same_uploader DESC, g.min_delta, g.rep_id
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
