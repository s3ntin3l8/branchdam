-- +goose Up
-- A publishing collection is a publish rule (docs/curation.md 3.4). It is
-- always shared, so everyone can see why a file is public.
ALTER TABLE saved_searches ADD COLUMN publish_enabled INTEGER NOT NULL DEFAULT 0
    CHECK (publish_enabled IN (0, 1) AND (publish_enabled = 0 OR shared = 1));

-- +goose Down
ALTER TABLE saved_searches DROP COLUMN publish_enabled;
