-- +goose Up
ALTER TABLE media_nodes ADD COLUMN thumb_version TEXT NOT NULL DEFAULT '';

-- Existing READY thumbnails predate thumb_version; stamp them with '1' so
-- deploying this migration does not regenerate the entire library. Only a
-- later bump to thumbs.GenerationVersion will trigger background regeneration.
UPDATE media_nodes
SET thumb_version = '1'
WHERE thumb_state = 'READY';

CREATE INDEX idx_media_nodes_thumb_ready ON media_nodes (id, thumb_version)
WHERE thumb_state = 'READY';

-- +goose Down
DROP INDEX idx_media_nodes_thumb_ready;
ALTER TABLE media_nodes DROP COLUMN thumb_version;
