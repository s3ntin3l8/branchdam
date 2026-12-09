-- +goose Up
-- ingest_full_hash keeps the BLAKE3 of the bytes as they arrived once the
-- server has rewritten a file in place, so a re-import of the untouched
-- original is still recognised. It is a dedup hint only: it describes bytes
-- no longer on disk and authorises nothing. Existing rows stay NULL.
ALTER TABLE media_nodes ADD COLUMN ingest_full_hash TEXT
    CHECK (ingest_full_hash IS NULL OR length(ingest_full_hash) = 64);
CREATE INDEX ix_media_nodes_ingest_full_hash ON media_nodes(ingest_full_hash)
    WHERE ingest_full_hash IS NOT NULL;

-- +goose Down
DROP INDEX ix_media_nodes_ingest_full_hash;
ALTER TABLE media_nodes DROP COLUMN ingest_full_hash;
