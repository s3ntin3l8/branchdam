-- A camera's RAW+JPEG shot is analysed once (the views of migration 00147):
-- the clean-up of results a paired RAW got before, and what takes from what.
-- ASCII only.

-- name: ListFacePairLeftovers :many
-- Paired RAWs that still have face data of their own, once the still's scan
-- is done for this model and file version (until then the RAW keeps what it
-- has). A RAW left with only faces a person decided on is not listed.
SELECT p.raw_id, p.still_id
FROM v_face_raw_stills p
JOIN media_nodes s ON s.id = p.still_id
JOIN face_scan_state ss ON ss.node_id = p.still_id
WHERE p.raw_id > sqlc.arg('after_id')
  AND ss.state = 'DONE' AND ss.model = sqlc.arg('model')
  AND ss.stamp = CAST(s.mtime_unix AS TEXT) || ':' || CAST(s.size_bytes AS TEXT)
  AND (EXISTS (SELECT 1 FROM face_scan_state r WHERE r.node_id = p.raw_id)
       OR EXISTS (SELECT 1 FROM face_appearances a
                  WHERE a.node_id = p.raw_id AND a.assigned_by IS NOT 'user'
                    AND a.moved_by_hand = 0
                    AND NOT EXISTS (SELECT 1 FROM face_rejections j
                                    WHERE j.appearance_id = a.id)))
ORDER BY p.raw_id
LIMIT sqlc.arg('lim');

-- name: ListFaceAppearancesWithReviewedSuggestion :many
-- Faces of a node where a person accepted or rejected a suggested name.
SELECT DISTINCT g.appearance_id
FROM face_name_suggestions g
JOIN face_appearances a ON a.id = g.appearance_id
WHERE a.node_id = sqlc.arg('node_id') AND g.state <> 'NEEDS_REVIEW';

-- name: IsFaceClusterHeldOnlyByNode :one
-- Whether a person did something with this group (named or hid it, or said
-- it is not the same person as another) and every counted face it has on a
-- live asset is on this node: removing that face would orphan the decision.
SELECT CAST(EXISTS (
    SELECT 1 FROM face_clusters c
    WHERE c.id = sqlc.arg('cluster_id')
      AND (c.person_name IS NOT NULL OR c.hidden = 1
           OR EXISTS (SELECT 1 FROM face_same_person_dismissals d
                      WHERE d.cluster_a = c.id OR d.cluster_b = c.id))
      AND NOT EXISTS (
          SELECT 1 FROM face_appearances a
          JOIN media_nodes n ON n.id = a.node_id
          WHERE a.cluster_id = c.id AND a.node_id <> sqlc.arg('node_id')
            AND a.state IN ('ASSIGNED', 'UNNAMED')
            AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
            AND n.superseded_by IS NULL)
) AS INTEGER) AS held;

-- name: ListOcrPairLeftovers :many
-- Paired RAWs with on-screen text of their own, once the still has been read (with or without
-- text; an unreadable still is not a pair here)
-- for its current file version.
SELECT p.raw_id
FROM v_ocr_raw_stills p
JOIN media_nodes s ON s.id = p.still_id
JOIN ocr_scans so ON so.node_id = p.still_id
WHERE p.raw_id > sqlc.arg('after_id')
  AND so.state IN ('DONE', 'SKIPPED')
  AND so.stamp = CAST(s.mtime_unix AS TEXT) || ':' || CAST(s.size_bytes AS TEXT)
  AND (EXISTS (SELECT 1 FROM ocr_scans o WHERE o.node_id = p.raw_id)
       OR EXISTS (SELECT 1 FROM ocr_lines l WHERE l.node_id = p.raw_id))
ORDER BY p.raw_id
LIMIT sqlc.arg('lim');

-- name: ListClipPairLeftovers :many
-- Paired RAWs with vectors or a scan state of their own, once the still is
-- embedded with this model, version and file version.
SELECT p.raw_id
FROM v_clip_raw_stills p
JOIN media_nodes s ON s.id = p.still_id
JOIN clip_scan_state ss ON ss.node_id = p.still_id
WHERE p.raw_id > sqlc.arg('after_id')
  AND ss.state = 'DONE' AND ss.model = sqlc.arg('model')
  AND ss.version = sqlc.arg('version')
  AND ss.stamp = CAST(s.mtime_unix AS TEXT) || ':' || CAST(s.size_bytes AS TEXT)
  -- The RAW keeps its own score until the still has one to hand over.
  AND EXISTS (SELECT 1 FROM node_metadata q
              WHERE q.node_id = p.still_id AND q.source = 'internal'
                AND q.key = 'quality:score')
  AND (EXISTS (SELECT 1 FROM clip_scan_state r WHERE r.node_id = p.raw_id)
       OR EXISTS (SELECT 1 FROM node_clip_frames f WHERE f.node_id = p.raw_id))
ORDER BY p.raw_id
LIMIT sqlc.arg('lim');

-- name: ListClipPairQualityStale :many
-- Paired RAWs without a scan of their own whose quality rows are not the
-- still's. Face refresh leaves these RAWs alone (ListQualityFaceRefresh).
SELECT p.raw_id, p.still_id
FROM v_clip_raw_stills p
WHERE p.raw_id > sqlc.arg('after_id')
  AND NOT EXISTS (SELECT 1 FROM clip_scan_state r WHERE r.node_id = p.raw_id)
  AND EXISTS (SELECT 1 FROM node_metadata q
              WHERE q.node_id = p.still_id AND q.source = 'internal'
                AND q.key = 'quality:score')
  AND (EXISTS (
          SELECT 1 FROM node_metadata sq
          WHERE sq.node_id = p.still_id AND sq.source = 'internal'
            AND sq.key IN ('quality:sharpness', 'quality:exposure_mean', 'quality:clipped_pct',
                  'quality:face_score', 'quality:score', 'quality:version')
            AND NOT EXISTS (SELECT 1 FROM node_metadata rq
                            WHERE rq.node_id = p.raw_id AND rq.source = 'internal'
                              AND rq.key = sq.key AND rq.value = sq.value))
       OR EXISTS (
          SELECT 1 FROM node_metadata rq
          WHERE rq.node_id = p.raw_id AND rq.source = 'internal'
            AND rq.key IN ('quality:sharpness', 'quality:exposure_mean', 'quality:clipped_pct',
                  'quality:face_score', 'quality:score', 'quality:version')
            AND NOT EXISTS (SELECT 1 FROM node_metadata sq
                            WHERE sq.node_id = p.still_id AND sq.source = 'internal'
                              AND sq.key = rq.key)))
ORDER BY p.raw_id
LIMIT sqlc.arg('lim');

-- name: DeleteClipPairQuality :exec
DELETE FROM node_metadata
WHERE node_id = sqlc.arg('node_id') AND source = 'internal'
  AND key IN ('quality:sharpness', 'quality:exposure_mean', 'quality:clipped_pct',
                  'quality:face_score', 'quality:score', 'quality:version');

-- name: CopyClipPairQuality :exec
INSERT INTO node_metadata (node_id, source, key, value)
SELECT CAST(sqlc.arg('raw_id') AS INTEGER), sq.source, sq.key, sq.value
FROM node_metadata sq
WHERE sq.node_id = sqlc.arg('still_id') AND sq.source = 'internal'
  AND sq.key IN ('quality:sharpness', 'quality:exposure_mean', 'quality:clipped_pct',
                  'quality:face_score', 'quality:score', 'quality:version');

-- name: ListClipRawStills :many
SELECT raw_id, still_id FROM v_clip_raw_stills ORDER BY raw_id;

-- name: ListClipRawsOfStill :many
SELECT raw_id FROM v_clip_raw_stills WHERE still_id = sqlc.arg('still_id') ORDER BY raw_id;

-- name: ListClipInheritance :many
SELECT node_id, master_id FROM v_clip_inheritance ORDER BY node_id, master_id;

-- name: ListOcrInheritance :many
SELECT node_id, master_id FROM v_ocr_inheritance ORDER BY node_id, master_id;

-- name: GetOcrSource :one
-- Whose on-screen text a node without a scan of its own shows: a source that
-- has been scanned first, a proxy's own master before a still.
SELECT i.master_id, i.via
FROM v_ocr_inheritance i
WHERE i.node_id = sqlc.arg('node_id')
ORDER BY EXISTS (SELECT 1 FROM ocr_scans o WHERE o.node_id = i.master_id) DESC,
         i.via, i.master_id
LIMIT 1;

-- name: MarkFaceMovedByHand :exec
UPDATE face_appearances SET moved_by_hand = 1 WHERE id = sqlc.arg('id');
