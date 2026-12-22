-- +goose Up
--
-- Saved filters on the Assets page (issue #1421): a named URL filter query
-- string belonging to one signed-in user. View settings (sort, sections,
-- view, row height, stack) are omitted on the client; the query is stored as given
-- (at most 2 KB) and parsed by the page on load.
--
-- Same user-owned row shape as saved_searches (00060): RESTRICT on the
-- owner, no CASCADE, no triggers. Deleting a saved filter deletes its row
-- because it is a user UI preference, not media lineage.

CREATE TABLE saved_asset_filters (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    name       TEXT    NOT NULL CHECK (length(trim(name)) BETWEEN 1 AND 80),
    query      TEXT    NOT NULL CHECK (length(CAST(query AS BLOB)) <= 2048),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE INDEX saved_asset_filters_user_idx ON saved_asset_filters(user_id);

-- +goose Down
DROP INDEX IF EXISTS saved_asset_filters_user_idx;
DROP TABLE IF EXISTS saved_asset_filters;
