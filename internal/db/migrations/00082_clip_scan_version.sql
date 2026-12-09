-- +goose Up
ALTER TABLE clip_scan_state ADD COLUMN version TEXT NOT NULL DEFAULT '';

-- Existing clip_scan_state rows predate EmbedVersion; stamp them with '1' so
-- deploying this migration does not re-embed the library. Only a later bump
-- to smartsearch.EmbedVersion will trigger background re-embedding.
UPDATE clip_scan_state SET version = '1';

-- +goose Down
ALTER TABLE clip_scan_state DROP COLUMN version;
