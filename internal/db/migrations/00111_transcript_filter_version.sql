-- +goose Up
-- Existing finished transcripts are eligible for one pass with the new filter.
ALTER TABLE transcripts ADD COLUMN filter_version INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE transcripts DROP COLUMN filter_version;
