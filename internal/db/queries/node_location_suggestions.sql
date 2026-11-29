-- name: ListCameraClockOffsets :many
SELECT camera, offset_seconds
FROM camera_clock_offsets
ORDER BY camera;

-- name: ClearCameraClockOffsets :exec
DELETE FROM camera_clock_offsets;

-- name: UpsertCameraClockOffset :exec
INSERT INTO camera_clock_offsets (camera, offset_seconds)
VALUES (?1, ?2)
ON CONFLICT(camera) DO UPDATE SET offset_seconds = excluded.offset_seconds;

-- name: ListLocationSuggestionCandidates :many
-- Live nodes a location could be suggested for: no location row yet, a
-- capture time to match on, and no own GPS fix (a node with its own GPS
-- is located by the geotag pass, not by a suggestion). A node whose own
-- GPS never locked ((0, 0)) counts as having no fix: the camera wrote a
-- GPS tag, but there is no point in it.
-- Keyset-paged by node id, like the geotag pass.
-- A node with a pending suggestion is not a candidate: one proposal per
-- asset, until a person decides.
-- A node with no clip shot alongside it that has a point of its own is
-- not a candidate either: no neighbour can be matched, so the proposal
-- would never be written. That keeps the candidate set draining -- an
-- asset whose neighbours never arrive leaves it, instead of being
-- examined on every pass forever.
-- Per-camera clock offsets (keyed by camera_serial, falling back to
-- camera_model) are added to both the candidate's and each neighbour's
-- captured_at_unix before the window comparison.
SELECT n.id AS node_id,
       n.captured_at_unix,
       CAST(COALESCE(co.offset_seconds, 0) AS INTEGER) AS offset_seconds,
       n.uploaded_by_user_id
FROM media_nodes n
LEFT JOIN camera_clock_offsets co
  ON co.camera = COALESCE(NULLIF(n.camera_serial, ''), n.camera_model)
WHERE n.id > sqlc.arg('after_id')
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
  AND n.captured_at_unix IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM node_locations l WHERE l.node_id = n.id)
  AND NOT EXISTS (SELECT 1 FROM node_location_suggestions s
                  WHERE s.node_id = n.id AND s.state = 'NEEDS_REVIEW')
  AND NOT EXISTS (
      SELECT 1 FROM node_metadata mlat
      JOIN node_metadata mlon ON mlon.node_id = mlat.node_id
                              AND mlon.source = 'exiftool'
                              AND mlon.key = 'Composite:GPSLongitude'
      WHERE mlat.node_id = n.id
        AND mlat.source = 'exiftool'
        AND mlat.key = 'Composite:GPSLatitude'
        AND CAST(mlat.value AS REAL) BETWEEN -90 AND 90
        AND CAST(mlon.value AS REAL) BETWEEN -180 AND 180
        AND NOT (CAST(mlat.value AS REAL) = 0 AND CAST(mlon.value AS REAL) = 0))
  AND EXISTS (
      SELECT 1 FROM media_nodes m
      JOIN node_locations ml ON ml.node_id = m.id
      LEFT JOIN camera_clock_offsets mo
        ON mo.camera = COALESCE(NULLIF(m.camera_serial, ''), m.camera_model)
      -- Load-bearing for idx_media_nodes_captured_at: the widened range on
      -- bare m.captured_at_unix keeps the planner on an index range scan
      -- before applying the exact per-neighbour offset filter below.
      WHERE m.captured_at_unix >= n.captured_at_unix + COALESCE(co.offset_seconds, 0) - sqlc.arg('window_seconds') - sqlc.arg('max_offset_seconds')
        AND m.captured_at_unix <= n.captured_at_unix + COALESCE(co.offset_seconds, 0) + sqlc.arg('window_seconds') + sqlc.arg('max_offset_seconds')
        AND m.captured_at_unix + COALESCE(mo.offset_seconds, 0) >= n.captured_at_unix + COALESCE(co.offset_seconds, 0) - sqlc.arg('window_seconds')
        AND m.captured_at_unix + COALESCE(mo.offset_seconds, 0) <= n.captured_at_unix + COALESCE(co.offset_seconds, 0) + sqlc.arg('window_seconds')
        AND m.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
        AND m.superseded_by IS NULL
        AND ml.source IN ('exif', 'dji_srt', 'user'))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: ListLocationSuggestionNeighbours :many
-- The located live nodes whose capture time falls inside the window around
-- a candidate's, with the point each one carries. Only first-hand points
-- count (the node's own GPS, its own DJI telemetry, a point a person set
-- on it): a point copied from a parent is the parent's location, not the
-- clip's, and is never used to suggest one.
-- The candidate set is the same as ListLocationSuggestionCandidates',
-- restricted to the id range of one batch.
-- Plain comparisons, not BETWEEN: sqlc drops the parameters of a second
-- BETWEEN in one statement (see ListLocatedNodesInBox).
SELECT c.id AS candidate_id,
       c.captured_at_unix AS candidate_captured_at,
       c.uploaded_by_user_id AS candidate_uploader,
       n.id AS neighbour_id,
       n.captured_at_unix AS neighbour_captured_at,
       CAST(COALESCE(no.offset_seconds, 0) AS INTEGER) AS neighbour_offset_seconds,
       n.uploaded_by_user_id AS neighbour_uploader,
       l.lat AS lat,
       l.lon AS lon
FROM media_nodes c
LEFT JOIN camera_clock_offsets co
  ON co.camera = COALESCE(NULLIF(c.camera_serial, ''), c.camera_model)
JOIN media_nodes n
  ON n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
 AND n.superseded_by IS NULL
LEFT JOIN camera_clock_offsets no
  ON no.camera = COALESCE(NULLIF(n.camera_serial, ''), n.camera_model)
JOIN node_locations l ON l.node_id = n.id
WHERE c.id > sqlc.arg('after_id')
  AND c.id <= sqlc.arg('max_id')
  AND c.captured_at_unix IS NOT NULL
  AND c.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND c.superseded_by IS NULL
  -- Load-bearing for idx_media_nodes_captured_at: the widened range on
  -- bare n.captured_at_unix keeps the planner on an index range scan
  -- before applying the exact per-neighbour offset filter below.
  AND n.captured_at_unix >= c.captured_at_unix + COALESCE(co.offset_seconds, 0) - sqlc.arg('window_seconds') - sqlc.arg('max_offset_seconds')
  AND n.captured_at_unix <= c.captured_at_unix + COALESCE(co.offset_seconds, 0) + sqlc.arg('window_seconds') + sqlc.arg('max_offset_seconds')
  AND n.captured_at_unix + COALESCE(no.offset_seconds, 0) >= c.captured_at_unix + COALESCE(co.offset_seconds, 0) - sqlc.arg('window_seconds')
  AND n.captured_at_unix + COALESCE(no.offset_seconds, 0) <= c.captured_at_unix + COALESCE(co.offset_seconds, 0) + sqlc.arg('window_seconds')
  AND NOT EXISTS (SELECT 1 FROM node_locations cl WHERE cl.node_id = c.id)
  AND NOT EXISTS (SELECT 1 FROM node_location_suggestions cs
                  WHERE cs.node_id = c.id AND cs.state = 'NEEDS_REVIEW')
  AND NOT EXISTS (
      SELECT 1 FROM node_metadata mlat
      JOIN node_metadata mlon ON mlon.node_id = mlat.node_id
                              AND mlon.source = 'exiftool'
                              AND mlon.key = 'Composite:GPSLongitude'
      WHERE mlat.node_id = c.id
        AND mlat.source = 'exiftool'
        AND mlat.key = 'Composite:GPSLatitude'
        AND CAST(mlat.value AS REAL) BETWEEN -90 AND 90
        AND CAST(mlon.value AS REAL) BETWEEN -180 AND 180
        AND NOT (CAST(mlat.value AS REAL) = 0 AND CAST(mlon.value AS REAL) = 0))
  AND l.source IN ('exif', 'dji_srt', 'user')
ORDER BY c.id, n.id;

-- name: InsertLocationSuggestion :one
-- One proposal per asset while it awaits review: the partial unique index
-- on (node_id) WHERE state = 'NEEDS_REVIEW' refuses a second one, and
-- the conflict makes this statement return no row.
-- A point a person rejected is never proposed again. The guard sits in
-- the statement rather than in the caller, so it is evaluated on the
-- writer inside the transaction: a rejection that lands between the
-- candidate read and the write cannot slip a duplicate through.
INSERT INTO node_location_suggestions (node_id, lat, lon, basis_node_id, state, evidence_json)
SELECT ?1, ?2, ?3, ?4, 'NEEDS_REVIEW', ?5
WHERE NOT EXISTS (
    SELECT 1 FROM node_location_suggestions r
    WHERE r.node_id = ?1 AND r.state = 'REJECTED'
      AND r.lat = ?2 AND r.lon = ?3)
ON CONFLICT DO NOTHING
RETURNING id;

-- name: ListUnstampedConfirmedSuggestions :many
-- The assets whose confirmed suggestion has not been stamped into their
-- file yet. The worker re-queues them when it starts: the stamp queue
-- lives in memory, so a restart between a confirm and the pass that
-- would have drained it loses the pending stamps, and stamped_at IS NULL
-- is the exact durable record of what is still outstanding.
-- Bounded by lim so a large backlog of un-stampable rows (e.g. standalone
-- clips whose stamped_at stays NULL) cannot grow the startup queue without limit.
SELECT node_id
FROM node_location_suggestions
WHERE state = 'CONFIRMED'
  AND stamped_at IS NULL
ORDER BY id
LIMIT sqlc.arg('lim');

-- name: ListLocationSuggestions :many
-- The review queue: the proposals awaiting review first, then the ones
-- already decided, newest first.
-- node_located says whether the asset carries a location now. A proposal
-- whose asset was located since it was made is stale: the confirm would
-- be refused, so the row offers only a rejection.
SELECT s.id, s.node_id, s.lat, s.lon, s.basis_node_id, s.state, s.evidence_json,
       s.reviewed_by_user_id, s.reviewed_at, s.created_at,
       n.file_name, n.file_path, n.thumb_state, n.captured_at_unix, n.camera_model,
       b.file_name AS basis_file_name, b.file_path AS basis_file_path,
       b.thumb_state AS basis_thumb_state, b.captured_at_unix AS basis_captured_at_unix,
       EXISTS (SELECT 1 FROM node_locations nl WHERE nl.node_id = s.node_id) AS node_located
FROM node_location_suggestions s
JOIN media_nodes n ON n.id = s.node_id
JOIN media_nodes b ON b.id = s.basis_node_id
ORDER BY (s.state = 'NEEDS_REVIEW') DESC, s.created_at DESC, s.id DESC
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountLocationSuggestions :one
SELECT COUNT(*) FROM node_location_suggestions;

-- name: GetLocationSuggestion :one
SELECT id, node_id, lat, lon, basis_node_id, state, evidence_json,
       reviewed_by_user_id, reviewed_at, created_at, stamped_at
FROM node_location_suggestions
WHERE id = ?1;

-- name: ConfirmLocationSuggestion :execrows
UPDATE node_location_suggestions
SET state = 'CONFIRMED', reviewed_by_user_id = ?2, reviewed_at = unixepoch()
WHERE id = ?1 AND state = 'NEEDS_REVIEW';

-- name: MarkLocationSuggestionStamped :exec
UPDATE node_location_suggestions
SET stamped_at = unixepoch()
WHERE node_id = ?1
  AND state = 'CONFIRMED'
  AND stamped_at IS NULL;

-- name: RejectLocationSuggestion :execrows
UPDATE node_location_suggestions
SET state = 'REJECTED', reviewed_by_user_id = ?2, reviewed_at = unixepoch()
WHERE id = ?1 AND state = 'NEEDS_REVIEW';
