-- +goose Up
ALTER TABLE media_nodes ADD COLUMN probe_fingerprint TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE media_nodes DROP COLUMN probe_fingerprint;
