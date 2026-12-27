-- Resolve render jobs and the USED_IN edges made from them
-- (docs/curation.md 5.4).

-- name: InsertResolveRender :exec
-- The first version of a job is kept.
INSERT INTO resolve_renders (
    agent_id, scope_id, job_id, timeline_id, timeline_node_id, fast_hash, size_bytes,
    rendered_at, duration_seconds, media_file_paths
) VALUES (
    sqlc.arg(agent_id), sqlc.arg(scope_id), sqlc.arg(job_id), sqlc.arg(timeline_id), sqlc.arg(timeline_node_id),
    sqlc.arg(fast_hash), sqlc.arg(size_bytes), sqlc.arg(rendered_at),
    sqlc.arg(duration_seconds), sqlc.arg(media_file_paths)
)
ON CONFLICT (agent_id, scope_id, job_id) DO NOTHING;

-- name: ListResolveRenders :many
SELECT * FROM resolve_renders
WHERE agent_id = sqlc.arg(agent_id) AND scope_id = sqlc.arg(scope_id)
ORDER BY id;

-- name: GetUsedInEdge :one
SELECT id, resolver, review_state, is_active
FROM media_edges
WHERE source_node_id = sqlc.arg(source_node_id)
  AND target_node_id = sqlc.arg(target_node_id)
  AND relationship_type = 'USED_IN';

-- name: ReactivateResolveRenderEdge :exec
UPDATE media_edges
SET is_active = 1, evidence_json = sqlc.arg(evidence_json), updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND resolver = 'resolve_render'
  AND review_state NOT IN ('CONFIRMED', 'REJECTED');

-- name: IsResolveRenderLinkRejected :one
-- Whether a person rejected the clip on the timeline of any stored job that
-- wrote the film's bytes. Any job counts, whichever agent sent it.
SELECT CAST(EXISTS (
    SELECT 1
    FROM media_nodes f
    JOIN resolve_renders r ON 1
    AND ((f.fast_hash = r.fast_hash AND f.size_bytes = r.size_bytes)
        OR (f.ingest_fast_hash = r.fast_hash AND f.ingest_size_bytes = r.size_bytes))
    JOIN media_edges t ON t.target_node_id = r.timeline_node_id
        AND t.source_node_id = sqlc.arg(clip_node_id)
        AND t.relationship_type = 'PROJECT_SIDECAR' AND t.review_state = 'REJECTED'
    WHERE f.id = sqlc.arg(film_node_id)
) AS BOOLEAN) AS rejected;

-- name: ListRejectedResolveRenderEdges :many
-- The unreviewed resolve_render edges a rejection on one of this scope's job
-- timelines now rules out (see IsResolveRenderLinkRejected).
SELECT DISTINCT u.id, u.source_node_id, u.target_node_id
FROM resolve_renders r
JOIN media_edges t ON t.target_node_id = r.timeline_node_id
    AND t.relationship_type = 'PROJECT_SIDECAR' AND t.review_state = 'REJECTED'
JOIN media_edges u ON u.source_node_id = t.source_node_id
    AND u.relationship_type = 'USED_IN' AND u.resolver = 'resolve_render'
    AND u.is_active = 1 AND u.review_state IN ('AUTO_ACCEPTED', 'NEEDS_REVIEW')
JOIN media_nodes f ON f.id = u.target_node_id
    AND ((f.fast_hash = r.fast_hash AND f.size_bytes = r.size_bytes)
        OR (f.ingest_fast_hash = r.fast_hash AND f.ingest_size_bytes = r.size_bytes))
WHERE r.agent_id = sqlc.arg(agent_id) AND r.scope_id = sqlc.arg(scope_id);

-- name: DeactivateResolveRenderEdge :exec
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND resolver = 'resolve_render'
  AND review_state NOT IN ('CONFIRMED', 'REJECTED');
