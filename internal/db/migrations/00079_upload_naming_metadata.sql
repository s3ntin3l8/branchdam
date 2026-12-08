-- +goose Up
ALTER TABLE media_nodes ADD COLUMN upload_camera_model TEXT;
ALTER TABLE media_nodes ADD COLUMN upload_captured_at_unix INTEGER;

-- +goose Down
ALTER TABLE media_nodes DROP COLUMN upload_captured_at_unix;
ALTER TABLE media_nodes DROP COLUMN upload_camera_model;
