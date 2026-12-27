-- name: ListLocationSuggestionCandidates :many
-- Live photo and video nodes (extension set from mediatype.LocatableExtensions
-- as a JSON array) a location could be suggested for: no location row yet, a
-- capture time to match on, no own GPS fix (a node with its own GPS is located
-- by the geotag pass, not by a suggestion), and no lineage parent edge
-- (active, AUTO_ACCEPTED/CONFIRMED, tier 1-2, DERIVED_FROM/FINAL_EXPORT/CAMERA_PAIR/PROXY_OF/FRAME_OF
-- targeting the node from a locatable photo or video source -- its location
-- comes from that parent; an export of a project file stays a candidate
-- because project files are not located automatically, so the export has
-- nothing to inherit unless a person locates the project by hand). A trashed,
-- archived or superseded parent without a location does not count: nobody is
-- asked to review it, so it would never pass one on. A node whose own
-- GPS never locked ((0, 0)) counts as having no fix: the camera wrote a GPS
-- tag, but there is no point in it.
-- A frame of a timelapse or panorama set (FRAME_OF from the set's first
-- frame) is not a candidate: it takes the anchor's location, so a person
-- reviews the set once.
-- Keyset-paged by node id, like the geotag pass.
-- A node with a pending suggestion is a candidate too, with that proposal's
-- point and clips (pending_*, 0 when there is none), so the pass can replace
-- it once other clips give a different answer.
-- A node with no clip shot alongside it that has a point of its own is
-- not a candidate either: no neighbour can be matched, so the proposal
-- would never be written. That keeps the candidate set draining -- an
-- asset whose neighbours never arrive leaves it, instead of being
-- examined on every pass forever.
SELECT n.id AS node_id,
       n.captured_at_corrected_unix,
       n.capture_clock_offset_seconds AS offset_seconds,
       n.uploaded_by_user_id,
       CAST(coalesce(p.id, 0) AS INTEGER) AS pending_id,
       CAST(coalesce(p.lat, 0) AS REAL) AS pending_lat,
       CAST(coalesce(p.lon, 0) AS REAL) AS pending_lon,
       CAST(coalesce(p.basis_node_id, 0) AS INTEGER) AS pending_basis_node_id,
       CAST(coalesce(p.basis_after_node_id, 0) AS INTEGER) AS pending_basis_after_node_id
FROM media_nodes n
LEFT JOIN node_location_suggestions p
  ON p.node_id = n.id AND p.state = 'NEEDS_REVIEW' AND p.expired_at IS NULL
WHERE NOT EXISTS (SELECT 1 FROM pending_camera_clock_offsets)
  AND n.id > sqlc.arg('after_id')
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.superseded_by IS NULL
  AND n.captured_at_corrected_unix IS NOT NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (SELECT 1 FROM node_locations l WHERE l.node_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      JOIN media_nodes src ON src.id = e.source_node_id
      WHERE e.target_node_id = n.id
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.is_active = 1
        AND e.tier IN (1, 2)
        AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR', 'PROXY_OF', 'FRAME_OF')
        AND lower(ltrim(src.file_ext, '.')) IN (
            SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
        AND ((src.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND src.superseded_by IS NULL)
             OR EXISTS (SELECT 1 FROM node_locations sl WHERE sl.node_id = src.id)))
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
      WHERE m.captured_at_corrected_unix >= n.captured_at_corrected_unix - sqlc.arg('window_seconds')
        AND m.captured_at_corrected_unix <= n.captured_at_corrected_unix + sqlc.arg('window_seconds')
        AND m.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
        AND m.superseded_by IS NULL
        AND ml.source IN ('exif', 'dji_srt', 'user')
        AND ml.suggestion_id IS NULL
        AND NOT EXISTS (SELECT 1 FROM published_copies pc WHERE pc.copy_node_id = m.id))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: ListLocationSuggestionNeighbours :many
-- The located live nodes whose capture time falls inside the window around
-- a candidate's, with the point each one carries. Only first-hand points
-- count (the node's own GPS, its own DJI telemetry, a point a person set
-- on it): a point copied from a parent is the parent's location, not the
-- clip's, and is never used to suggest one. Neither is a confirmed
-- suggestion's (suggestion_id): estimates must not build on estimates. A
-- published copy never counts: its GPS tags were written from its source's
-- location, which may be an estimate, and the source itself counts anyway.
-- The candidate set (c) is the same as ListLocationSuggestionCandidates'
-- (photos and videos in mediatype.LocatableExtensions, no own location, no
-- lineage parent edge from a locatable source, no own
-- GPS), restricted to the id
-- range of one batch.
-- Plain comparisons, not BETWEEN: sqlc drops the parameters of a second
-- BETWEEN in one statement (see ListLocatedNodesInBox).
SELECT c.id AS candidate_id,
       c.captured_at_corrected_unix AS candidate_captured_at,
       c.uploaded_by_user_id AS candidate_uploader,
       n.id AS neighbour_id,
       n.captured_at_corrected_unix AS neighbour_captured_at,
       n.capture_clock_offset_seconds AS neighbour_offset_seconds,
       n.uploaded_by_user_id AS neighbour_uploader,
       l.lat AS lat,
       l.lon AS lon
FROM media_nodes c
JOIN media_nodes n
  ON n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
 AND n.superseded_by IS NULL
JOIN node_locations l ON l.node_id = n.id
WHERE NOT EXISTS (SELECT 1 FROM pending_camera_clock_offsets)
  AND c.id > sqlc.arg('after_id')
  AND c.id <= sqlc.arg('max_id')
  AND c.captured_at_corrected_unix IS NOT NULL
  AND c.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND c.superseded_by IS NULL
  AND lower(ltrim(c.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND n.captured_at_corrected_unix >= c.captured_at_corrected_unix - sqlc.arg('window_seconds')
  AND n.captured_at_corrected_unix <= c.captured_at_corrected_unix + sqlc.arg('window_seconds')
  AND NOT EXISTS (SELECT 1 FROM node_locations cl WHERE cl.node_id = c.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges ce
      JOIN media_nodes src ON src.id = ce.source_node_id
      WHERE ce.target_node_id = c.id
        AND ce.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND ce.is_active = 1
        AND ce.tier IN (1, 2)
        AND ce.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR', 'PROXY_OF', 'FRAME_OF')
        AND lower(ltrim(src.file_ext, '.')) IN (
            SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
        AND ((src.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND src.superseded_by IS NULL)
             OR EXISTS (SELECT 1 FROM node_locations sl WHERE sl.node_id = src.id)))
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
  AND l.suggestion_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM published_copies pc WHERE pc.copy_node_id = n.id)
ORDER BY c.id, n.id;

-- name: ExpireSupersededPendingSuggestions :exec
-- A proposal for or based on a superseded node can no longer be decided: a
-- rejection would stay behind on the old version. The next pass proposes
-- again for the live nodes.
UPDATE node_location_suggestions SET expired_at = unixepoch()
WHERE state = 'NEEDS_REVIEW' AND expired_at IS NULL
  AND (node_id = sqlc.arg('superseded_id') OR basis_node_id = sqlc.arg('superseded_id')
       OR basis_after_node_id = sqlc.arg('superseded_id'));

-- name: MoveRejectedSuggestionsNode :exec
-- The rejections of a superseded asset now answer for its successor. Moving
-- its file's bytes along corrects nothing.
UPDATE node_location_suggestions SET node_id = sqlc.arg('successor_id')
WHERE node_id = sqlc.arg('superseded_id') AND state = 'REJECTED';

-- name: MoveRejectedSuggestionsBasis :exec
-- A rejection follows the clip it was based on to its new version, so that a
-- location or time corrected in the file shows.
UPDATE node_location_suggestions SET basis_node_id = sqlc.arg('successor_id')
WHERE basis_node_id = sqlc.arg('superseded_id') AND state = 'REJECTED';

-- name: MoveRejectedSuggestionsBasisAfter :exec
UPDATE node_location_suggestions SET basis_after_node_id = sqlc.arg('successor_id')
WHERE basis_after_node_id = sqlc.arg('superseded_id') AND state = 'REJECTED';

-- name: ListRejectedLocationSuggestions :many
-- The rejected proposals of one batch's nodes, with where their clips are now
-- and how many seconds after each clip the asset was shot, for the pass to
-- tell whether the evidence a person turned down still stands.
SELECT r.node_id, r.lat, r.lon, r.evidence_json, r.basis_after_node_id,
       n.captured_at_corrected_unix AS node_captured_at,
       b.captured_at_corrected_unix AS basis_captured_at,
       a.captured_at_corrected_unix AS after_captured_at,
       bl.lat AS basis_lat, bl.lon AS basis_lon,
       al.lat AS after_lat, al.lon AS after_lon
FROM node_location_suggestions r
JOIN media_nodes n ON n.id = r.node_id
JOIN media_nodes b ON b.id = r.basis_node_id
LEFT JOIN media_nodes a ON a.id = r.basis_after_node_id
LEFT JOIN node_locations bl ON bl.node_id = r.basis_node_id
LEFT JOIN node_locations al ON al.node_id = r.basis_after_node_id
WHERE r.state = 'REJECTED'
  AND r.node_id > sqlc.arg('after_id')
  AND r.node_id <= sqlc.arg('max_id')
ORDER BY r.id;

-- name: InsertLocationSuggestion :one
-- One proposal per asset while it awaits review: the partial unique index
-- on (node_id) WHERE state = 'NEEDS_REVIEW' refuses a second one, and
-- the conflict makes this statement return no row. The offset comparison
-- also drops suggestions computed against an older clock setting. It reads the
-- offset stored on the node, not v_node_clock_offsets: a hand-set time keeps
-- offset 0 whatever its camera's setting is.
-- A point a person rejected is never proposed again. The guard sits in
-- the statement rather than in the caller, so it is evaluated on the
-- writer inside the transaction: a rejection that lands between the
-- candidate read and the write cannot slip a duplicate through.
INSERT INTO node_location_suggestions (node_id, lat, lon, basis_node_id, state, evidence_json, basis_after_node_id)
SELECT ?1, ?2, ?3, ?4, 'NEEDS_REVIEW', ?5, ?6
WHERE NOT EXISTS (SELECT 1 FROM pending_camera_clock_offsets)
AND EXISTS (
    SELECT 1 FROM media_nodes c
    JOIN media_nodes b ON b.id = ?4
    WHERE c.id = ?1
      AND c.capture_clock_offset_seconds = COALESCE(json_extract(?5, '$.offsetSeconds'), 0)
      AND b.capture_clock_offset_seconds = COALESCE(json_extract(?5, '$.basisOffsetSeconds'), 0)
)
AND (?6 IS NULL OR EXISTS (
    SELECT 1 FROM media_nodes a
    WHERE a.id = ?6
      AND a.capture_clock_offset_seconds = COALESCE(json_extract(?5, '$.basisAfterOffsetSeconds'), 0)
))
AND NOT EXISTS (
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
-- The review queue defaults to pending proposals. The decided filter
-- sorts by review time, and all keeps pending proposals first and sorts
-- each group by creation time. sort = 'delta' orders each group by the
-- capture-time gap between the asset and its basis instead, smallest
-- first, with an undated pair last and id DESC as the tie-break. An
-- interpolated proposal uses the smaller of its two gaps (before and
-- after). The COALESCEs make an undated side drop out (a bare scalar min()
-- returns NULL when any argument is NULL), and a pair with no dated side
-- sorts last.
-- node_located says whether the asset carries a location now. A proposal
-- whose asset was located since it was made is stale: the confirm would
-- be refused, so the row offers only a rejection.
-- Proposals whose asset, basis, or after-basis is trashed or archived are
-- left out (a read-side hide: the rows are untouched, so a restore brings
-- them back). MISSING stays listed, matching the edge audit queue.
WITH f(sort, state) AS (
    SELECT CAST(sqlc.arg('sort') AS TEXT) AS sort, CAST(sqlc.arg('state') AS TEXT) AS state
)
SELECT s.id, s.node_id, s.lat, s.lon, s.basis_node_id, s.basis_after_node_id, s.state, s.evidence_json,
       s.reviewed_by_user_id, s.reviewed_at, s.created_at,
       n.file_name, n.file_path, n.thumb_state, n.thumb_version, n.updated_at AS node_updated_at, n.captured_at_corrected_unix AS captured_at_unix, n.capture_utc_offset_min, n.camera_model,
       b.file_name AS basis_file_name, b.file_path AS basis_file_path,
       b.thumb_state AS basis_thumb_state, b.thumb_version AS basis_thumb_version, b.updated_at AS basis_updated_at, b.captured_at_corrected_unix AS basis_captured_at_unix, b.capture_utc_offset_min AS basis_capture_utc_offset_min,
       a.file_name AS basis_after_file_name, a.file_path AS basis_after_file_path,
       a.thumb_state AS basis_after_thumb_state, a.thumb_version AS basis_after_thumb_version, a.updated_at AS basis_after_updated_at, a.captured_at_corrected_unix AS basis_after_captured_at_unix, a.capture_utc_offset_min AS basis_after_capture_utc_offset_min,
       EXISTS (SELECT 1 FROM node_locations nl WHERE nl.node_id = s.node_id) AS node_located
FROM node_location_suggestions s
JOIN media_nodes n ON n.id = s.node_id
JOIN media_nodes b ON b.id = s.basis_node_id
LEFT JOIN media_nodes a ON a.id = s.basis_after_node_id
CROSS JOIN f
WHERE s.expired_at IS NULL
  AND n.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND b.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND (a.id IS NULL OR a.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED'))
  AND (f.state = 'all'
       OR (f.state = 'pending' AND s.state = 'NEEDS_REVIEW')
       OR (f.state = 'decided' AND s.state IN ('CONFIRMED', 'REJECTED')))
ORDER BY (s.state = 'NEEDS_REVIEW') DESC,
         CASE WHEN f.sort = 'delta'
              THEN min(COALESCE(abs(n.captured_at_corrected_unix - b.captured_at_corrected_unix),
                            abs(n.captured_at_corrected_unix - a.captured_at_corrected_unix)),
                       COALESCE(abs(n.captured_at_corrected_unix - a.captured_at_corrected_unix),
                            abs(n.captured_at_corrected_unix - b.captured_at_corrected_unix))) IS NULL
              ELSE 0 END ASC,
         CASE WHEN f.sort = 'delta'
              THEN min(COALESCE(abs(n.captured_at_corrected_unix - b.captured_at_corrected_unix),
                            abs(n.captured_at_corrected_unix - a.captured_at_corrected_unix)),
                       COALESCE(abs(n.captured_at_corrected_unix - a.captured_at_corrected_unix),
                            abs(n.captured_at_corrected_unix - b.captured_at_corrected_unix)))
              END ASC,
         CASE WHEN f.sort = 'delta' THEN NULL
              WHEN f.state = 'decided' THEN s.reviewed_at
              ELSE s.created_at END DESC,
         s.id DESC
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountLocationSuggestions :one
WITH f(state) AS (SELECT CAST(sqlc.arg('state') AS TEXT) AS state)
SELECT COUNT(*)
FROM node_location_suggestions s
JOIN media_nodes n ON n.id = s.node_id
JOIN media_nodes b ON b.id = s.basis_node_id
LEFT JOIN media_nodes a ON a.id = s.basis_after_node_id
CROSS JOIN f
WHERE s.expired_at IS NULL
  AND n.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND b.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND (a.id IS NULL OR a.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED'))
  AND (f.state = 'all'
       OR (f.state = 'pending' AND s.state = 'NEEDS_REVIEW')
       OR (f.state = 'decided' AND s.state IN ('CONFIRMED', 'REJECTED')));

-- name: GetLocationSuggestion :one
SELECT id, node_id, lat, lon, basis_node_id, state, evidence_json,
       reviewed_by_user_id, reviewed_at, created_at, stamped_at, expired_at, basis_after_node_id
FROM node_location_suggestions
WHERE id = ?1;

-- name: ConfirmLocationSuggestion :execrows
UPDATE node_location_suggestions
SET state = 'CONFIRMED', reviewed_by_user_id = ?2, reviewed_at = unixepoch()
WHERE id = ?1 AND state = 'NEEDS_REVIEW' AND expired_at IS NULL;

-- name: MarkLocationSuggestionStamped :exec
UPDATE node_location_suggestions
SET stamped_at = unixepoch()
WHERE node_id = ?1
  AND state = 'CONFIRMED'
  AND stamped_at IS NULL;

-- name: RejectLocationSuggestion :execrows
-- The evidence keeps how many seconds after each clip the asset was shot when
-- it was rejected, so a later pass can tell whether a capture time was
-- corrected since. json_patch leaves out a NULL one.
UPDATE node_location_suggestions
SET state = 'REJECTED', reviewed_by_user_id = ?2, reviewed_at = unixepoch(),
    evidence_json = json_patch(
        CASE WHEN json_valid(evidence_json) THEN evidence_json ELSE '{}' END,
        json_object(
            'rejectedGapSeconds',
            (SELECT n.captured_at_corrected_unix - b.captured_at_corrected_unix
             FROM media_nodes n JOIN media_nodes b ON b.id = node_location_suggestions.basis_node_id
             WHERE n.id = node_location_suggestions.node_id),
            'rejectedAfterGapSeconds',
            (SELECT n.captured_at_corrected_unix - a.captured_at_corrected_unix
             FROM media_nodes n JOIN media_nodes a ON a.id = node_location_suggestions.basis_after_node_id
             WHERE n.id = node_location_suggestions.node_id)))
WHERE node_location_suggestions.id = ?1 AND node_location_suggestions.state = 'NEEDS_REVIEW'
  AND node_location_suggestions.expired_at IS NULL;

-- name: ExpireLocatedPendingSuggestions :execrows
-- Expire pending proposals whose asset now has a node_locations row, or
-- takes its location from a lineage parent: the parent is reviewed once for
-- all of them. A proposal can predate the edge (a proxy indexed before its
-- original). The parent rule is the one ListLocationSuggestionCandidates
-- excludes by; keep them the same, or a proposal is expired and written again
-- on every pass. CONFIRMED and REJECTED rows are untouched so human decisions
-- persist and a rejected point continues to block re-proposing.
UPDATE node_location_suggestions
SET expired_at = unixepoch()
WHERE state = 'NEEDS_REVIEW'
  AND expired_at IS NULL
  AND (EXISTS (SELECT 1 FROM node_locations l WHERE l.node_id = node_location_suggestions.node_id)
       OR EXISTS (SELECT 1 FROM media_edges e
                  JOIN media_nodes src ON src.id = e.source_node_id
                  WHERE e.target_node_id = node_location_suggestions.node_id
                    AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                    AND e.is_active = 1
                    AND e.tier IN (1, 2)
                    AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR', 'PROXY_OF', 'FRAME_OF')
                    AND lower(ltrim(src.file_ext, '.')) IN (
                        SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
                    AND ((src.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND src.superseded_by IS NULL)
                         OR EXISTS (SELECT 1 FROM node_locations sl WHERE sl.node_id = src.id))));

-- name: ExpireOutdatedPendingSuggestions :execrows
-- Expire pending proposals the capture times no longer support: a clip they
-- are based on is not within window seconds of the asset any more, an
-- interpolated one no longer lies between its two clips, a time is gone, a
-- clock offset differs from the one it was computed with, or a clip has no
-- first-hand position any more (cleared, itself only an estimate, or a
-- published copy).
-- Skipped while a camera clock change is only partly applied, when the asset
-- and its clips may briefly disagree.
UPDATE node_location_suggestions
SET expired_at = unixepoch()
WHERE state = 'NEEDS_REVIEW'
  AND expired_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM pending_camera_clock_offsets)
  AND NOT EXISTS (
      SELECT 1 FROM media_nodes n
      JOIN media_nodes b ON b.id = node_location_suggestions.basis_node_id
      JOIN node_locations bl ON bl.node_id = b.id AND bl.suggestion_id IS NULL
                            AND bl.source IN ('exif', 'dji_srt', 'user')
                            AND NOT EXISTS (SELECT 1 FROM published_copies pc WHERE pc.copy_node_id = b.id)
      LEFT JOIN media_nodes a ON a.id = node_location_suggestions.basis_after_node_id
      LEFT JOIN node_locations al ON al.node_id = a.id AND al.suggestion_id IS NULL
                                 AND al.source IN ('exif', 'dji_srt', 'user')
                                 AND NOT EXISTS (SELECT 1 FROM published_copies pc WHERE pc.copy_node_id = a.id)
      WHERE n.id = node_location_suggestions.node_id
        AND n.capture_clock_offset_seconds = COALESCE(json_extract(node_location_suggestions.evidence_json, '$.offsetSeconds'), 0)
        AND b.capture_clock_offset_seconds = COALESCE(json_extract(node_location_suggestions.evidence_json, '$.basisOffsetSeconds'), 0)
        AND abs(n.captured_at_corrected_unix - b.captured_at_corrected_unix) <= CAST(sqlc.arg(window_seconds) AS INTEGER)
        AND (node_location_suggestions.basis_after_node_id IS NULL
             OR (al.node_id IS NOT NULL
                 AND a.capture_clock_offset_seconds = COALESCE(json_extract(node_location_suggestions.evidence_json, '$.basisAfterOffsetSeconds'), 0)
                 AND b.captured_at_corrected_unix <= n.captured_at_corrected_unix
                 AND a.captured_at_corrected_unix >= n.captured_at_corrected_unix
                 AND a.captured_at_corrected_unix - n.captured_at_corrected_unix <= CAST(sqlc.arg(window_seconds) AS INTEGER))));

-- name: ExpirePendingSuggestion :execrows
-- Retire one pending proposal the pass is replacing. 0 rows means it was
-- decided or expired meanwhile, so the caller must not write another.
UPDATE node_location_suggestions
SET expired_at = unixepoch()
WHERE id = ?1 AND state = 'NEEDS_REVIEW' AND expired_at IS NULL;

-- name: ExpirePendingSuggestionsForClockOffset :exec
UPDATE node_location_suggestions
SET expired_at = unixepoch()
WHERE state = 'NEEDS_REVIEW' AND expired_at IS NULL
  AND ((node_id = sqlc.arg(affected_node_id)
        AND COALESCE(json_extract(evidence_json, '$.offsetSeconds'), 0) <> CAST(sqlc.arg(applied_offset) AS INTEGER))
    OR (basis_node_id = sqlc.arg(affected_node_id)
        AND COALESCE(json_extract(evidence_json, '$.basisOffsetSeconds'), 0) <> CAST(sqlc.arg(applied_offset) AS INTEGER))
    OR (basis_after_node_id = sqlc.arg(affected_node_id)
        AND COALESCE(json_extract(evidence_json, '$.basisAfterOffsetSeconds'), 0) <> CAST(sqlc.arg(applied_offset) AS INTEGER)));

-- name: LocationSuggestionOffsetsCurrent :one
-- Whether a proposal was computed with the clock offsets now stored on its
-- nodes. While a camera clock change is being applied the stored offsets may be
-- the old ones, so the wanted ones (v_node_clock_offsets) must match as well,
-- except on a node with a hand-set time, which keeps its offset.
SELECT EXISTS (
    SELECT 1 FROM node_location_suggestions s
    JOIN media_nodes c ON c.id = s.node_id
    JOIN media_nodes b ON b.id = s.basis_node_id
    LEFT JOIN media_nodes a ON a.id = s.basis_after_node_id
    WHERE s.id = ?
      AND c.capture_clock_offset_seconds = COALESCE(json_extract(s.evidence_json, '$.offsetSeconds'), 0)
      AND b.capture_clock_offset_seconds = COALESCE(json_extract(s.evidence_json, '$.basisOffsetSeconds'), 0)
      AND (s.basis_after_node_id IS NULL
           OR a.capture_clock_offset_seconds = COALESCE(json_extract(s.evidence_json, '$.basisAfterOffsetSeconds'), 0))
      AND (NOT EXISTS (SELECT 1 FROM pending_camera_clock_offsets)
           OR NOT EXISTS (
               SELECT 1 FROM v_node_clock_offsets v
               JOIN media_nodes m ON m.id = v.id
               WHERE v.id IN (s.node_id, s.basis_node_id, s.basis_after_node_id)
                 AND v.offset_seconds <> m.capture_clock_offset_seconds
                 AND NOT EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = m.id AND hs.source = 'internal'
                                 AND hs.key = 'internal:capture_time_source' AND hs.value = 'user')))
);

-- name: GetPendingLocationSuggestionForNode :one
-- The asset's own proposal awaiting review, with the same columns as
-- ListLocationSuggestions. The partial unique index on (node_id) WHERE
-- state = 'NEEDS_REVIEW' allows at most one; an expired one is not open.
SELECT s.id, s.node_id, s.lat, s.lon, s.basis_node_id, s.basis_after_node_id, s.state, s.evidence_json,
       s.reviewed_by_user_id, s.reviewed_at, s.created_at,
       n.file_name, n.file_path, n.thumb_state, n.thumb_version, n.updated_at AS node_updated_at, n.captured_at_corrected_unix AS captured_at_unix, n.capture_utc_offset_min, n.camera_model,
       b.file_name AS basis_file_name, b.file_path AS basis_file_path,
       b.thumb_state AS basis_thumb_state, b.thumb_version AS basis_thumb_version, b.updated_at AS basis_updated_at, b.captured_at_corrected_unix AS basis_captured_at_unix, b.capture_utc_offset_min AS basis_capture_utc_offset_min,
       a.file_name AS basis_after_file_name, a.file_path AS basis_after_file_path,
       a.thumb_state AS basis_after_thumb_state, a.thumb_version AS basis_after_thumb_version, a.updated_at AS basis_after_updated_at, a.captured_at_corrected_unix AS basis_after_captured_at_unix, a.capture_utc_offset_min AS basis_after_capture_utc_offset_min,
       EXISTS (SELECT 1 FROM node_locations nl WHERE nl.node_id = s.node_id) AS node_located
FROM node_location_suggestions s
JOIN media_nodes n ON n.id = s.node_id
JOIN media_nodes b ON b.id = s.basis_node_id
LEFT JOIN media_nodes a ON a.id = s.basis_after_node_id
WHERE s.node_id = ?1
  AND s.state = 'NEEDS_REVIEW'
  AND s.expired_at IS NULL
  AND n.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND b.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND (a.id IS NULL OR a.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED'));

-- name: MarkLocationSuggestionAdjusted :exec
-- Records in the evidence that a person confirmed the proposal at a moved
-- point. lat and lon keep the proposed point, so the row records the proposal
-- as made.
UPDATE node_location_suggestions
SET evidence_json = json_set(
    CASE WHEN json_valid(evidence_json) THEN evidence_json ELSE '{}' END,
    '$.adjusted', json('true'),
    '$.originalLat', lat,
    '$.originalLon', lon,
    '$.adjustedLat', CAST(sqlc.arg('adjusted_lat') AS REAL),
    '$.adjustedLon', CAST(sqlc.arg('adjusted_lon') AS REAL))
WHERE id = sqlc.arg('id');

-- name: ListAssetSuggestedPlaces :many
-- One page's pending proposals for unlocated assets, next to
-- ListAssetPlaceNames. The partial unique index allows one pending row per
-- node.
SELECT s.node_id, s.lat, s.lon
FROM node_location_suggestions s
JOIN media_nodes n ON n.id = s.node_id
JOIN media_nodes b ON b.id = s.basis_node_id
LEFT JOIN media_nodes a ON a.id = s.basis_after_node_id
WHERE s.state = 'NEEDS_REVIEW'
  AND s.expired_at IS NULL
  AND n.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND b.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND (a.id IS NULL OR a.lifecycle_state NOT IN ('TRASHED', 'ARCHIVED'))
  AND NOT EXISTS (SELECT 1 FROM node_locations nl WHERE nl.node_id = s.node_id)
  AND s.node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));

-- name: ExpirePendingSuggestionForNode :exec
-- A node's capture instant moved (e.g. its capture zone changed), so any open
-- proposal for it or using it as a basis was computed from the old instant and
-- should be re-proposed.
UPDATE node_location_suggestions
SET expired_at = unixepoch()
WHERE state = 'NEEDS_REVIEW'
  AND expired_at IS NULL
  AND (node_id = sqlc.arg(node_id)
    OR basis_node_id = sqlc.arg(node_id)
    OR basis_after_node_id = sqlc.arg(node_id));

-- name: ExpirePendingSuggestionsIfCaptureMoved :exec
-- ExpirePendingSuggestionForNode, but only when the node's corrected capture
-- time or clock offset differs from what it was before the caller's write.
UPDATE node_location_suggestions
SET expired_at = unixepoch()
WHERE state = 'NEEDS_REVIEW'
  AND expired_at IS NULL
  AND EXISTS (SELECT 1 FROM media_nodes n
              WHERE n.id = sqlc.arg(node_id)
                AND (n.captured_at_corrected_unix IS NOT sqlc.narg(previous_corrected_unix)
                     OR n.capture_clock_offset_seconds <> sqlc.arg(previous_offset_seconds)))
  AND (node_id = sqlc.arg(node_id)
    OR basis_node_id = sqlc.arg(node_id)
    OR basis_after_node_id = sqlc.arg(node_id));
