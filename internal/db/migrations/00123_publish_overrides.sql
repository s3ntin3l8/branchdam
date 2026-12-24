-- +goose Up
-- A person's choice about publishing one file (docs/curation.md 3.2 and 3.3):
-- action is the manual publish or unpublish, NULL when only pinned is set.
-- pinned keeps an original visible beside its edits. A cleared row stays,
-- with action NULL.
CREATE TABLE publish_overrides (
    node_id    INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    action     TEXT CHECK (action IN ('PUBLISH', 'UNPUBLISH')),
    pinned     INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

-- +goose Down
DROP TABLE publish_overrides;
