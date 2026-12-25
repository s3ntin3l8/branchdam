-- +goose Up
-- The publish state of a file for the asset list's published filter and badge
-- (docs/curation.md 7.1). A file with no row here is "no". "pending" is a copy
-- still being written or removed, or a manual choice the reconciler has not
-- evaluated yet (its file is still marked in publish_dirty).
CREATE VIEW v_publish_state AS
SELECT p.source_node_id AS node_id,
       CASE
           WHEN p.state = 'CONFLICT' THEN 'conflict'
           WHEN p.state IN ('PENDING', 'REMOVING', 'FAILED') THEN 'pending'
           WHEN EXISTS (SELECT 1 FROM publish_overrides o
                        JOIN publish_dirty d ON d.node_id = o.node_id
                        WHERE o.node_id = p.source_node_id
                          AND ((o.action = 'UNPUBLISH' AND p.state = 'PUBLISHED')
                               OR (o.action = 'PUBLISH' AND p.state = 'REMOVED'))) THEN 'pending'
           WHEN p.state = 'PUBLISHED' THEN 'yes'
           ELSE 'no'
       END AS state
FROM published_copies p
UNION ALL
SELECT o.node_id AS node_id, 'pending' AS state
FROM publish_overrides o
JOIN publish_dirty d ON d.node_id = o.node_id
WHERE o.action = 'PUBLISH'
  AND NOT EXISTS (SELECT 1 FROM published_copies p WHERE p.source_node_id = o.node_id);

-- +goose Down
DROP VIEW v_publish_state;
