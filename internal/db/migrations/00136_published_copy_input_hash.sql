-- What a preview copy was made from (docs/curation.md 3.3): the RAW file and
-- the metadata written into it. A different value means the preview is
-- rewritten. Empty for links and copies, which compare source_hash.
--
-- A plain ADD COLUMN: no rebuild.
-- +goose Up
ALTER TABLE published_copies ADD COLUMN input_hash TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE published_copies DROP COLUMN input_hash;
