-- +goose Up
-- A device can also be set to "hide and review" its deletes
-- (docs/curation.md 6.3). SQLite cannot change a CHECK, so the column is
-- replaced.
ALTER TABLE device_pairings
    ADD COLUMN delete_default_new TEXT
    CHECK (delete_default_new IN ('ignore', 'trash', 'ask', 'hide_and_review'));
UPDATE device_pairings SET delete_default_new = delete_default;
ALTER TABLE device_pairings DROP COLUMN delete_default;
ALTER TABLE device_pairings RENAME COLUMN delete_default_new TO delete_default;

-- +goose Down
ALTER TABLE device_pairings
    ADD COLUMN delete_default_old TEXT
    CHECK (delete_default_old IN ('ignore', 'trash', 'ask'));
UPDATE device_pairings
SET delete_default_old = CASE delete_default WHEN 'hide_and_review' THEN 'ask' ELSE delete_default END;
ALTER TABLE device_pairings DROP COLUMN delete_default;
ALTER TABLE device_pairings RENAME COLUMN delete_default_old TO delete_default;
