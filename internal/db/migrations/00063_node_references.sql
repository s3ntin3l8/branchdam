-- +goose Up
-- Indexed base-name references extracted from project files/sidecars and
-- agent evidence rows, so late-arriving masters can find UNLINKED
-- dependents in O(log N) without scanning the whole catalog.
CREATE TABLE node_references (
    node_id       INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    ref_base_name TEXT    NOT NULL,
    raw_reference TEXT    NOT NULL,
    role          TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (node_id, ref_base_name, raw_reference)
);

CREATE INDEX ix_node_references_base_name ON node_references(ref_base_name, node_id);

-- +goose Down
DROP INDEX IF EXISTS ix_node_references_base_name;
DROP TABLE IF EXISTS node_references;
