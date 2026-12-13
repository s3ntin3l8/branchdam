-- Preview clips (internal/thumbs): a short low-resolution MP4 for videos
-- that have no proxy. preview_clip_version holds thumbs.PreviewClipVersion
-- on a READY row, and the capability fingerprint of the attempt on a FAILED
-- or UNSUPPORTED one.

-- +goose Up
ALTER TABLE media_nodes ADD COLUMN preview_clip_state TEXT NOT NULL DEFAULT 'NONE'
    CHECK (preview_clip_state IN ('NONE', 'PENDING', 'READY', 'UNSUPPORTED', 'FAILED'));
ALTER TABLE media_nodes ADD COLUMN preview_clip_version TEXT NOT NULL DEFAULT '';
ALTER TABLE media_nodes ADD COLUMN preview_clip_attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_nodes ADD COLUMN preview_clip_next_attempt_unix INTEGER NOT NULL DEFAULT 0;

CREATE INDEX idx_media_nodes_preview_clip_pending ON media_nodes (id)
WHERE preview_clip_state = 'PENDING';
CREATE INDEX idx_media_nodes_preview_clip_ready ON media_nodes (id, preview_clip_version)
WHERE preview_clip_state = 'READY';

-- The one definition of which nodes get a preview clip: a live video master
-- on server-readable storage that neither has an accepted video proxy (the
-- previewNodeId rule) nor is one. The extensions are
-- mediatype.VideoExtensions() without 'lrf', which is always a companion.
CREATE VIEW preview_clip_candidates AS
SELECT n.id AS node_id
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
    '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'm2ts', 'm4v', 'mkv', 'mov',
    'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv')
  AND s.tier <> 'TIER0_LOCAL_STAGING'
  AND s.is_virtual = 0
  AND NOT EXISTS (
    SELECT 1 FROM media_edges e
    JOIN media_nodes pc ON pc.id = e.target_node_id
    WHERE e.source_node_id = n.id
      AND e.relationship_type = 'PROXY_OF'
      AND e.is_active = 1
      AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND pc.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND lower(ltrim(pc.file_ext, '.')) IN (
        '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
        'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'))
  AND NOT EXISTS (
    SELECT 1 FROM media_edges e
    JOIN media_nodes m ON m.id = e.source_node_id
    WHERE e.target_node_id = n.id
      AND e.relationship_type = 'PROXY_OF'
      AND e.is_active = 1
      AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND m.lifecycle_state IN ('ACTIVE', 'HIDDEN'));

UPDATE media_nodes
SET preview_clip_state = 'PENDING'
WHERE id IN (SELECT node_id FROM preview_clip_candidates);

-- +goose Down
DROP VIEW preview_clip_candidates;
DROP INDEX idx_media_nodes_preview_clip_ready;
DROP INDEX idx_media_nodes_preview_clip_pending;
ALTER TABLE media_nodes DROP COLUMN preview_clip_next_attempt_unix;
ALTER TABLE media_nodes DROP COLUMN preview_clip_attempts;
ALTER TABLE media_nodes DROP COLUMN preview_clip_version;
ALTER TABLE media_nodes DROP COLUMN preview_clip_state;
