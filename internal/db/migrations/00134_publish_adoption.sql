-- +goose Up
-- An adopted copy is an automatic export that existed when publishing was
-- turned on (docs/curation.md 9). It stays published although no rule or
-- manual choice publishes it, and its file is not refreshed, until an admin
-- applies the rules to existing exports.
ALTER TABLE published_copies ADD COLUMN adopted INTEGER NOT NULL DEFAULT 0
    CHECK (adopted IN (0, 1));

-- +goose Down
ALTER TABLE published_copies DROP COLUMN adopted;
