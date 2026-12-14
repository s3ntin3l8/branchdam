-- The asset list folds versions into one row per original
-- (docs/schema.md "Version stacks"). This view is the one definition of a
-- version edge. A migration that rebuilds media_edges or media_nodes must
-- drop it with the companion views and recreate it.

-- +goose Up
CREATE VIEW version_edges AS
SELECT e.source_node_id AS parent_id,
       e.target_node_id AS node_id
FROM media_edges e
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'PROXY_OF', 'DUPLICATE_OF')
  -- Companion edges are folded by companion_nodes, not stacked.
  AND NOT EXISTS (SELECT 1 FROM companion_edges ce WHERE ce.edge_id = e.id);

-- +goose Down
DROP VIEW version_edges;
