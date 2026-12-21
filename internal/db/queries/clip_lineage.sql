-- CLIP-assisted lineage proposals (internal/graph/clip.go): the child
-- facts the ClipSimilarityResolver filters on, its candidate masters, and
-- the writer-side re-check of a scored pair. All proposals land in review.

-- name: GetClipLineageChild :one
-- A live node's graph_status and the reference time and duration the
-- candidate filters compare against. ref_unix is the corrected capture
-- time, or the file mtime when the node has none (an export with stripped
-- metadata: its mtime is when it was rendered, never before its master was
-- shot). duration_seconds is ffprobe's, 0 when unknown (a still).
SELECT n.id, n.graph_status,
       CAST(COALESCE(n.captured_at_corrected_unix, n.mtime_unix) AS INTEGER) AS ref_unix,
       CAST(COALESCE((SELECT CAST(m.value AS REAL) FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'ffprobe'
                        AND m.key = 'duration_seconds'), 0) AS REAL) AS duration_seconds,
       CAST(s.tier AS TEXT) AS tier
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.id = sqlc.arg('id')
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL;

-- name: ListClipLineageMasters :many
-- Live masters (a still or camera RAW, or anything on a Tier-3 master
-- archive) that could be child_id's source: captured no later than
-- child_unix (a master with no capture time passes), at least 90 percent
-- of the child's duration (either duration unknown passes), and with no
-- media_edges row at all between the pair, in either direction, of any
-- relationship type or review state -- so a REJECTED pair is never
-- proposed again, not even under another relationship type. Only nodes
-- with stored CLIP frames qualify (the in-memory index trims the rest by
-- model in Go), and the result is capped at sqlc.arg('limit') rows, the
-- masters captured closest before the child first (ClipMasterCandidateCap).
SELECT n.id, n.file_ext, n.camera_model, n.phash,
       CAST(COALESCE((SELECT CAST(m.value AS REAL) FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'ffprobe'
                        AND m.key = 'duration_seconds'), 0) AS REAL) AS duration_seconds
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.id <> sqlc.arg('child_id')
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (s.tier = 'TIER3_MASTER_ARCHIVE'
       OR lower(ltrim(n.file_ext, '.')) IN (
          'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
          'braw', 'r3d', 'crm', 'ari', 'mxf'))
  AND lower(ltrim(n.file_ext, '.')) NOT IN ('lrf', 'xmp')
  AND lower(n.file_name) NOT LIKE '%.xmp'
  AND EXISTS (SELECT 1 FROM node_clip_frames f WHERE f.node_id = n.id)
  AND (n.captured_at_corrected_unix IS NULL
       OR n.captured_at_corrected_unix <= sqlc.arg('child_unix'))
  AND (CAST(sqlc.arg('child_duration') AS REAL) <= 0
       OR NOT EXISTS (
          SELECT 1 FROM node_metadata d
          WHERE d.node_id = n.id AND d.source = 'ffprobe' AND d.key = 'duration_seconds'
            AND CAST(d.value AS REAL) > 0)
       OR EXISTS (
          SELECT 1 FROM node_metadata d
          WHERE d.node_id = n.id AND d.source = 'ffprobe' AND d.key = 'duration_seconds'
            AND CAST(d.value AS REAL) >= CAST(sqlc.arg('child_duration') AS REAL) * 0.9))
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE (e.source_node_id = n.id AND e.target_node_id = sqlc.arg('child_id'))
         OR (e.source_node_id = sqlc.arg('child_id') AND e.target_node_id = n.id))
ORDER BY n.captured_at_corrected_unix IS NULL, n.captured_at_corrected_unix DESC, n.id
LIMIT sqlc.arg('limit');

-- name: ClipLineagePairRelated :one
-- Whether any media_edges row joins the pair, in either direction: the
-- writer-side re-check before a scored CLIP proposal is upserted.
SELECT CAST(EXISTS (
    SELECT 1 FROM media_edges e
    WHERE (e.source_node_id = sqlc.arg('a') AND e.target_node_id = sqlc.arg('b'))
       OR (e.source_node_id = sqlc.arg('b') AND e.target_node_id = sqlc.arg('a'))
) AS BOOLEAN) AS related;

-- name: GetMediaNodeGraphStatus :one
-- A node's graph_status, read on the writer before CLIP proposals commit.
SELECT graph_status FROM media_nodes WHERE id = sqlc.arg('id');

-- name: NodeOnlyHasClipProposals :one
-- Whether every live non-REJECTED edge into the node is a CLIP proposal
-- still in review: such a NEEDS_REVIEW node is as good as UNLINKED to the
-- reverse-lineage pass (graph.Engine.ResolveDependents), so a master that
-- arrives later still gets its deterministic match.
SELECT CAST(NOT EXISTS (
    SELECT 1 FROM media_edges e
    WHERE e.target_node_id = sqlc.arg('id') AND e.is_active = 1
      AND e.review_state <> 'REJECTED' AND e.resolver <> 'clip_similarity'
) AS BOOLEAN) AS only_clip;
