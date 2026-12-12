-- One definition of a companion file: a file folded under its parent and
-- hidden from the asset list, the map and the facets (docs/schema.md
-- "Companion files"). A new kind of companion is added to companion_edges
-- and nowhere else.
--
-- A migration that rebuilds media_edges or media_nodes must drop both views
-- first and recreate them afterwards: SQLite refuses to rename a table while
-- a view points at a dropped one.

-- +goose Up
-- Every edge of a companion type, whatever its state. Only for callers that
-- apply their own edge-state rule (REJECTED edges too, or accepted edges
-- only); everything else reads companion_nodes.
CREATE VIEW companion_edges AS
SELECT e.id AS edge_id,
       e.target_node_id AS node_id,
       e.source_node_id AS parent_id,
       e.is_active,
       e.review_state
FROM media_edges e
JOIN media_nodes n ON n.id = e.target_node_id
JOIN media_nodes pn ON pn.id = e.source_node_id
WHERE (e.relationship_type = 'PROXY_OF' AND lower(ltrim(n.file_ext, '.')) IN ('srt', 'lrf'))
   OR (e.relationship_type = 'PROJECT_SIDECAR' AND lower(ltrim(n.file_ext, '.')) = 'xmp')
   OR (e.relationship_type = 'DERIVED_FROM' AND lower(ltrim(n.file_ext, '.')) = 'aac'
       AND lower(ltrim(pn.file_ext, '.')) IN (
         '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
         'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'));

-- One row per (companion, parent) pair on an active, non-REJECTED edge, so
-- node_id repeats for a companion with several parents. Lifecycle state of
-- either node is deliberately not filtered here: callers differ on it.
CREATE VIEW companion_nodes AS
SELECT node_id, parent_id
FROM companion_edges
WHERE is_active = 1 AND review_state <> 'REJECTED';

-- +goose Down
DROP VIEW companion_nodes;
DROP VIEW companion_edges;
