-- +goose Up
--
-- Edits filed next to their original (docs/curation.md 5.3). export_name is
-- the inbox file name, lowercased: it identifies an edit of one original, so
-- the same name again is a new version of it. sequence is the N of the filed
-- <original stem>_edit_N name, and the highest live one is the latest version.
CREATE TABLE edit_versions (
    node_id          INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    original_node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    export_name      TEXT    NOT NULL,
    sequence         INTEGER NOT NULL CHECK (sequence > 0),
    UNIQUE (original_node_id, export_name, sequence)
);

-- +goose Down
DROP TABLE edit_versions;
