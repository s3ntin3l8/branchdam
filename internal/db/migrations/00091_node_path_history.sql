-- Path history for media_nodes: records a node's previous file_path whenever
-- its path changes (repath, move detection, agent node-moved/rebase) so
-- project-file and render-manifest references to the old path can still
-- resolve to the moved node.

-- +goose Up
CREATE TABLE node_path_history (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    file_path TEXT NOT NULL,
    replaced_at INTEGER NOT NULL,
    UNIQUE(file_path, node_id)
);

CREATE INDEX idx_node_path_history_file_path ON node_path_history (file_path);

-- +goose Down
DROP INDEX idx_node_path_history_file_path;
DROP TABLE node_path_history;
