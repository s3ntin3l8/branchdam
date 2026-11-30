-- +goose Up
--
-- Smart collections (issue #699): a saved asset-list search that fills
-- itself. query_json holds the filter params of GET /api/v1/assets
-- (validated by httpapi.validateListParams; limit, offset and sort are
-- never stored), and opening a collection runs the live list query, so
-- new matching footage appears without anyone adding it.
--
-- Same user-owned row shape as user_pats (00033): RESTRICT on the owner,
-- no CASCADE. A collection is private to its owner unless shared = 1,
-- which makes it readable (never writable) by every user. Deleting a
-- collection deletes its row: it is a saved query, not lineage.
--
-- Names are unique per owner, case-insensitively, so two users may each
-- have a "Lisbon" collection.

CREATE TABLE saved_searches (
    id          INTEGER PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    name        TEXT    NOT NULL COLLATE NOCASE CHECK (length(trim(name)) BETWEEN 1 AND 80),
    query_json  TEXT    NOT NULL CHECK (json_valid(query_json)),
    shared      INTEGER NOT NULL DEFAULT 0 CHECK (shared IN (0, 1)),
    created_at  INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at  INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (user_id, name)
);

-- The list query reads "mine OR shared"; the UNIQUE index covers the
-- user_id side, this one the shared side.
CREATE INDEX saved_searches_shared ON saved_searches(shared) WHERE shared = 1;

-- +goose Down
DROP INDEX IF EXISTS saved_searches_shared;
DROP TABLE IF EXISTS saved_searches;
