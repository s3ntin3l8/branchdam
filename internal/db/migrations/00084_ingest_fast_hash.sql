-- +goose Up
-- ingest_fast_hash and ingest_size_bytes keep the xxHash64 fast_hash and
-- size_bytes of the bytes as they arrived once the server has rewritten a file
-- in place, so the fast-hash check-content pre-screen still recognises a
-- re-import of the untouched original. Like ingest_full_hash, they are dedup
-- hints only: they describe bytes no longer on disk and authorise nothing.
-- Existing rows stay NULL.
ALTER TABLE media_nodes ADD COLUMN ingest_fast_hash TEXT
    CHECK (ingest_fast_hash IS NULL OR length(ingest_fast_hash) = 16);
ALTER TABLE media_nodes ADD COLUMN ingest_size_bytes INTEGER;
CREATE INDEX ix_media_nodes_ingest_fast_hash ON media_nodes(ingest_fast_hash)
    WHERE ingest_fast_hash IS NOT NULL;

-- +goose Down
DROP INDEX ix_media_nodes_ingest_fast_hash;
ALTER TABLE media_nodes DROP COLUMN ingest_size_bytes;
ALTER TABLE media_nodes DROP COLUMN ingest_fast_hash;
