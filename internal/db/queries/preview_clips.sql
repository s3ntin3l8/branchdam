-- Preview clips (internal/thumbs.ClipWorker, migration 00090). None of these
-- touch updated_at: nothing about the asset itself changes, and updated_at
-- is the thumbnail's cache key.

-- name: HasUnqueuedPreviewClips :one
-- Read-side check so an idle pass never takes the writer connection.
SELECT count(*) FROM (
    SELECT n.id FROM media_nodes n
    JOIN preview_clip_candidates c ON c.node_id = n.id
    WHERE n.preview_clip_state = 'NONE'
    LIMIT 1
);

-- name: QueuePreviewClips :execrows
UPDATE media_nodes
SET preview_clip_state = 'PENDING', preview_clip_version = '',
    preview_clip_attempts = 0, preview_clip_next_attempt_unix = 0
WHERE id IN (
    SELECT n.id FROM media_nodes n
    JOIN preview_clip_candidates c ON c.node_id = n.id
    WHERE n.preview_clip_state = 'NONE'
    LIMIT sqlc.arg(batch_size)
);

-- name: CountUnqualifiedPendingPreviewClips :one
SELECT count(*) FROM media_nodes
WHERE preview_clip_state = 'PENDING'
  AND NOT EXISTS (SELECT 1 FROM preview_clip_candidates c WHERE c.node_id = media_nodes.id);

-- name: UnqueuePreviewClips :execrows
-- A PENDING node that gained a proxy, was trashed or went missing.
UPDATE media_nodes
SET preview_clip_state = 'NONE', preview_clip_attempts = 0,
    preview_clip_next_attempt_unix = 0
WHERE preview_clip_state = 'PENDING'
  AND NOT EXISTS (SELECT 1 FROM preview_clip_candidates c WHERE c.node_id = media_nodes.id);

-- name: ListPendingPreviewClips :many
SELECT n.id, n.node_uuid, n.file_path, n.preview_clip_attempts,
       CAST(COALESCE((SELECT nm.value FROM node_metadata nm WHERE nm.node_id = n.id AND nm.source = 'internal' AND nm.key = 'internal:color_profile' LIMIT 1), '') AS TEXT) AS color_profile,
       CAST(COALESCE((SELECT nm.value FROM node_metadata nm WHERE nm.node_id = n.id AND nm.source = 'ffprobe' AND nm.key = 'ffprobe:hdr' LIMIT 1), '') AS TEXT) AS hdr,
       CAST(COALESCE(n.camera_model, '') AS TEXT) AS camera_model
FROM media_nodes n
JOIN preview_clip_candidates c ON c.node_id = n.id
WHERE n.preview_clip_state = 'PENDING'
  AND n.preview_clip_attempts < sqlc.arg(max_attempts)
  AND n.preview_clip_next_attempt_unix <= sqlc.arg(now_unix)
ORDER BY n.id
LIMIT sqlc.arg(batch_size);

-- name: ListStalePreviewClips :many
-- READY clips made by another thumbs.PreviewClipVersion. The old clip is
-- served until its replacement is written.
SELECT n.id, n.node_uuid, n.file_path, n.preview_clip_attempts, n.preview_clip_version,
       CAST(COALESCE((SELECT nm.value FROM node_metadata nm WHERE nm.node_id = n.id AND nm.source = 'internal' AND nm.key = 'internal:color_profile' LIMIT 1), '') AS TEXT) AS color_profile,
       CAST(COALESCE((SELECT nm.value FROM node_metadata nm WHERE nm.node_id = n.id AND nm.source = 'ffprobe' AND nm.key = 'ffprobe:hdr' LIMIT 1), '') AS TEXT) AS hdr,
       CAST(COALESCE(n.camera_model, '') AS TEXT) AS camera_model
FROM media_nodes n
JOIN preview_clip_candidates c ON c.node_id = n.id
WHERE n.preview_clip_state = 'READY'
  AND n.preview_clip_version <> sqlc.arg(version)
  AND n.preview_clip_next_attempt_unix <= sqlc.arg(now_unix)
ORDER BY n.id
LIMIT sqlc.arg(batch_size);

-- name: SetPreviewClipState :execrows
-- from_state guards against a concurrent reset of the row.
UPDATE media_nodes
SET preview_clip_state = sqlc.arg(state), preview_clip_version = sqlc.arg(version),
    preview_clip_attempts = sqlc.arg(attempts),
    preview_clip_next_attempt_unix = sqlc.arg(next_attempt_unix)
WHERE id = sqlc.arg(id)
  AND preview_clip_state = sqlc.arg(from_state);

-- name: RequeueStaleTerminalPreviewClips :execrows
-- Retry earlier terminal results once the tools or the clip version differ.
UPDATE media_nodes
SET preview_clip_state = 'PENDING', preview_clip_version = '',
    preview_clip_attempts = 0, preview_clip_next_attempt_unix = 0
WHERE preview_clip_state IN ('FAILED', 'UNSUPPORTED')
  AND preview_clip_version <> sqlc.arg(capability);

-- name: RequeueTerminalPreviewClips :exec
-- The admin's "retry failed thumbnails" action covers clips too.
UPDATE media_nodes
SET preview_clip_state = 'PENDING', preview_clip_version = '',
    preview_clip_attempts = 0, preview_clip_next_attempt_unix = 0
WHERE preview_clip_state IN ('FAILED', 'UNSUPPORTED');

-- name: RequeueColorProfilePreviewClips :execrows
-- Requeue preview clips only for nodes carrying the given internal:color_profile
-- (excluding NONE so non-candidates are not queued), leaving out nodes whose
-- camera has a display LUT of its own. excluded_cameras is a JSON array of
-- camera names; '[]' leaves nothing out.
UPDATE media_nodes
SET preview_clip_state = 'PENDING', preview_clip_version = '',
    preview_clip_attempts = 0, preview_clip_next_attempt_unix = 0
WHERE id IN (
    SELECT nm.node_id FROM node_metadata nm
    WHERE nm.source = 'internal'
      AND nm.key = 'internal:color_profile'
      AND nm.value = sqlc.arg(color_profile)
)
  AND COALESCE(camera_model, '') NOT IN (SELECT je.value FROM json_each(sqlc.arg(excluded_cameras)) je)
  AND preview_clip_state <> 'NONE';

-- name: RequeueColorProfileCameraPreviewClips :execrows
-- Requeue preview clips only for nodes with the given internal:color_profile
-- and camera_model (a camera's own display LUT was uploaded or removed).
UPDATE media_nodes
SET preview_clip_state = 'PENDING', preview_clip_version = '',
    preview_clip_attempts = 0, preview_clip_next_attempt_unix = 0
WHERE id IN (
    SELECT nm.node_id FROM node_metadata nm
    WHERE nm.source = 'internal'
      AND nm.key = 'internal:color_profile'
      AND nm.value = sqlc.arg(color_profile)
)
  AND camera_model = sqlc.arg(camera_model)
  AND preview_clip_state <> 'NONE';

-- name: InvalidatePreviewClip :exec
-- A READY row whose file is gone from the cache is generated again.
UPDATE media_nodes
SET preview_clip_state = 'PENDING', preview_clip_version = '',
    preview_clip_attempts = 0, preview_clip_next_attempt_unix = 0
WHERE id = ?1
  AND preview_clip_state = 'READY';

-- name: CountPreviewClipStates :many
SELECT preview_clip_state AS state, count(*) AS total
FROM media_nodes
WHERE preview_clip_state <> 'NONE'
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN')
GROUP BY preview_clip_state;

-- name: CountThumbStates :many
SELECT thumb_state AS state, count(*) AS total
FROM media_nodes
WHERE lifecycle_state IN ('ACTIVE', 'HIDDEN')
GROUP BY thumb_state;
