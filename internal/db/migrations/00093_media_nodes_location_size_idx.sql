-- +goose Up
CREATE INDEX ix_media_nodes_location_size
    ON media_nodes(storage_location_id, lifecycle_state, size_bytes)
    WHERE lifecycle_state <> 'ARCHIVED';

-- +goose Down
DROP INDEX IF EXISTS ix_media_nodes_location_size;
