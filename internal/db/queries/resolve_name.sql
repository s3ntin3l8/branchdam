-- Films suggested by a Resolve timeline's name (docs/curation.md 5.4).

-- name: ListResolveRendersOfTimeline :many
SELECT * FROM resolve_renders
WHERE timeline_node_id = sqlc.arg(timeline_node_id)
ORDER BY id;

-- name: TimelineHasUsedInEdge :one
-- Whether the timeline has a link to a film, in any review state. An
-- unreviewed one to a file that was replaced since does not count: the new
-- version may be suggested.
SELECT CAST(EXISTS (
    SELECT 1 FROM media_edges e
    JOIN media_nodes f ON f.id = e.target_node_id
    WHERE e.source_node_id = sqlc.arg(timeline_node_id) AND e.relationship_type = 'USED_IN'
      AND NOT (e.review_state = 'NEEDS_REVIEW' AND f.superseded_by IS NOT NULL)
) AS BOOLEAN) AS linked;

-- name: ListTimelineFilmIDs :many
SELECT target_node_id FROM media_edges
WHERE source_node_id = sqlc.arg(timeline_node_id) AND relationship_type = 'USED_IN' AND is_active = 1
ORDER BY target_node_id;

-- name: FilmHasLinkedClips :one
-- Whether a manifest, a render job or an earlier confirmation linked clips to
-- the film. Links a person added by hand do not count, nor do timelines.
SELECT CAST(EXISTS (
    SELECT 1 FROM media_edges e
    WHERE e.target_node_id = sqlc.arg(film_node_id) AND e.relationship_type = 'USED_IN'
      AND e.is_active = 1 AND e.review_state <> 'REJECTED' AND e.resolver <> 'manual'
      AND e.source_node_id NOT IN (SELECT timeline_node_id FROM resolve_timeline_scopes)
) AS BOOLEAN) AS linked;

-- name: ListResolveTimelineNames :many
-- The timelines a name can mean: those of this request, and the other live
-- ones that still have a clip. One removed from Resolve has none.
SELECT n.id, n.file_name
FROM media_nodes n
WHERE n.id IN (SELECT timeline_node_id FROM resolve_timeline_scopes)
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND (n.id IN (SELECT value FROM json_each(CAST(sqlc.arg(request_node_ids) AS TEXT)))
       OR EXISTS (SELECT 1 FROM media_edges e
                  WHERE e.target_node_id = n.id AND e.relationship_type = 'PROJECT_SIDECAR'
                    AND e.is_active = 1))
ORDER BY n.id;

-- name: ListResolveNameFilmCandidates :many
-- Every video a timeline name may suggest, read once per snapshot: live, not a
-- published copy, without a camera model, not a clip of any timeline, and
-- without linked clips (see FilmHasLinkedClips).
SELECT m.id, m.file_name
FROM media_nodes m
WHERE m.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND m.superseded_by IS NULL
  AND lower(ltrim(m.file_ext, '.')) IN (SELECT value FROM json_each(CAST(sqlc.arg(video_exts) AS TEXT)))
  AND COALESCE(m.camera_model, '') = ''
  AND NOT EXISTS (SELECT 1 FROM published_copies p WHERE p.copy_node_id = m.id)
  AND NOT EXISTS (SELECT 1 FROM media_edges c
                  WHERE c.target_node_id = m.id AND c.resolver = 'immich_export'
                    AND c.is_active = 1 AND c.review_state <> 'REJECTED')
  AND NOT EXISTS (SELECT 1 FROM media_edges s
                  JOIN resolve_timeline_scopes t ON t.timeline_node_id = s.target_node_id
                  WHERE s.source_node_id = m.id AND s.relationship_type = 'PROJECT_SIDECAR')
  AND NOT EXISTS (SELECT 1 FROM media_edges u
                  WHERE u.target_node_id = m.id AND u.relationship_type = 'USED_IN'
                    AND u.is_active = 1 AND u.review_state <> 'REJECTED' AND u.resolver <> 'manual'
                    AND u.source_node_id NOT IN (SELECT timeline_node_id FROM resolve_timeline_scopes))
ORDER BY m.id;

-- name: ListConfirmedResolveNameEdges :many
-- The confirmed suggestions of the given timelines whose film is still current.
SELECT e.id, e.source_node_id, e.target_node_id, e.evidence_json, t.mtime_unix
FROM media_edges e
JOIN media_nodes t ON t.id = e.target_node_id
WHERE e.source_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(timeline_node_ids) AS TEXT)))
  AND e.relationship_type = 'USED_IN' AND e.resolver = 'resolve_timeline_name'
  AND e.review_state = 'CONFIRMED' AND e.is_active = 1
  AND t.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND t.superseded_by IS NULL
ORDER BY e.id;

-- name: SetResolveNameEvidence :exec
UPDATE media_edges
SET evidence_json = sqlc.arg(evidence_json), updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND resolver = 'resolve_timeline_name';
