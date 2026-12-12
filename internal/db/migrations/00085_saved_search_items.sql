-- +goose Up
--
-- Hand-picked include and exclude lists on collections (issue #998). A
-- collection stays a saved filter; these rows adjust it:
-- membership = (matches the filter AND not excluded) OR included.
--
-- Auxiliary table like saved_searches (00060): RESTRICT everywhere, no
-- CASCADE and no trigger. Deleting a collection deletes its items in the
-- same transaction (handleDeleteCollection). The primary key makes a node
-- either included or excluded, never both.

CREATE TABLE saved_search_items (
    saved_search_id  INTEGER NOT NULL REFERENCES saved_searches(id) ON DELETE RESTRICT,
    node_id          INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    mode             TEXT    NOT NULL CHECK (mode IN ('INCLUDE', 'EXCLUDE')),
    added_by_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at       INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (saved_search_id, node_id)
);

-- Supersede carry-over and the media_nodes FK check look items up by node.
CREATE INDEX saved_search_items_node ON saved_search_items(node_id);

-- +goose Down
DROP INDEX IF EXISTS saved_search_items_node;
DROP TABLE IF EXISTS saved_search_items;
