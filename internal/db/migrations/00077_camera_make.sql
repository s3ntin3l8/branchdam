-- +goose Up
ALTER TABLE media_nodes ADD COLUMN camera_make TEXT;

UPDATE media_nodes
SET camera_make = (
    SELECT trim(m.value, ' ' || char(9, 10, 13))
    FROM node_metadata m
    WHERE m.node_id = media_nodes.id
      AND m.key = 'EXIF:Make'
      AND trim(m.value, ' ' || char(9, 10, 13)) <> ''
    ORDER BY CASE m.source
        WHEN 'exiftool' THEN 0
        WHEN 'ffprobe' THEN 1
        WHEN 'internal' THEN 2
        ELSE 3
    END, m.source
    LIMIT 1
)
WHERE id IN (
    SELECT DISTINCT node_id
    FROM node_metadata
    WHERE key = 'EXIF:Make'
      AND trim(value, ' ' || char(9, 10, 13)) <> ''
);

CREATE INDEX ix_media_nodes_camera_make ON media_nodes(camera_make) WHERE camera_make IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS ix_media_nodes_camera_make;
ALTER TABLE media_nodes DROP COLUMN camera_make;
