-- name: ListStackPairsUnfiltered :many
-- ListStackPairsSearch for a list with no filter set: the same pairs, testing
-- each node the walk reaches instead of building the whole filtered set.
-- The conditions are the ones CountMediaNodesSearch applies with every filter
-- NULL; change them together.
WITH RECURSIVE
params AS (
    SELECT CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions
),
walk(root_id, node_id) AS (
    SELECT CAST(r.value AS INTEGER) AS root_id, CAST(r.value AS INTEGER) AS node_id
    FROM json_each(sqlc.arg('roots')) AS r
    UNION
    SELECT w.root_id, ve.node_id
    FROM walk AS w
    CROSS JOIN version_edges_cover AS ve ON ve.parent_id = w.node_id
    CROSS JOIN media_nodes AS m ON m.id = ve.node_id
    CROSS JOIN params AS p
    WHERE m.lifecycle_state NOT IN ('ARCHIVED','TRASHED')
      AND m.superseded_by IS NULL
      AND (p.include_companions
           OR NOT (m.lifecycle_state IN ('ACTIVE', 'HIDDEN')
                   AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                               JOIN media_nodes pn ON pn.id = comp.parent_id
                               WHERE comp.node_id = m.id
                                 AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
    UNION
    -- Two steps over the plain views, not version_edges: SQLite would
    -- materialize and scan that compound view once per walk.
    SELECT w.root_id, ve.node_id
    FROM walk AS w
    CROSS JOIN version_edges_rest AS ve ON ve.parent_id = w.node_id
    CROSS JOIN media_nodes AS m ON m.id = ve.node_id
    CROSS JOIN params AS p
    WHERE m.lifecycle_state NOT IN ('ARCHIVED','TRASHED')
      AND m.superseded_by IS NULL
      AND (p.include_companions
           OR NOT (m.lifecycle_state IN ('ACTIVE', 'HIDDEN')
                   AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                               JOIN media_nodes pn ON pn.id = comp.parent_id
                               WHERE comp.node_id = m.id
                                 AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
)
SELECT walk.root_id, walk.node_id
FROM walk
CROSS JOIN media_nodes AS n ON n.id = walk.node_id
WHERE walk.node_id <> walk.root_id
ORDER BY walk.root_id, n.captured_at_corrected_unix IS NULL,
         n.captured_at_corrected_unix, n.id;
