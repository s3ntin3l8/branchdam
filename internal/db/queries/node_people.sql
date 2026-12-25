-- name: ListNodePeople :many
SELECT * FROM node_people WHERE node_id = ? ORDER BY person_name;

-- name: ListPeople :many
SELECT p.person_name, count(*) AS count FROM node_people p
JOIN media_nodes n ON n.id = p.node_id
WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL
GROUP BY p.person_name ORDER BY p.person_name;

-- name: ListImmichPeopleNodes :many
SELECT DISTINCT node_id FROM node_people WHERE source = 'immich' ORDER BY node_id;

-- name: DeleteImmichNodePeople :exec
DELETE FROM node_people WHERE source = 'immich' AND node_id = ?;

-- name: InsertNodePerson :exec
INSERT INTO node_people (node_id, person_name, source, immich_person_id)
SELECT sqlc.arg(node_id), sqlc.arg(person_name), sqlc.arg(source), sqlc.narg(immich_person_id)
WHERE NOT EXISTS (SELECT 1 FROM node_people_hidden
                  WHERE node_id = sqlc.arg(node_id) AND person_name = sqlc.arg(person_name))
ON CONFLICT (node_id, person_name) DO UPDATE SET
 source = 'immich', immich_person_id = excluded.immich_person_id, source_node_id = NULL
WHERE node_people.source = 'lineage' AND excluded.source = 'immich';

-- name: HideNodePerson :exec
INSERT INTO node_people_hidden (node_id, person_name) VALUES (?, ?)
ON CONFLICT DO NOTHING;

-- name: DeleteNodePerson :exec
DELETE FROM node_people WHERE node_id = ? AND person_name = ?;

-- name: DeleteStalePeopleLineage :execrows
DELETE FROM node_people WHERE source = 'lineage' AND NOT EXISTS (
    SELECT 1 FROM (
    SELECT e.source_node_id AS node_id, p.person_name, min(e.target_node_id) AS source_node_id
    FROM media_edges e JOIN node_people p ON p.node_id = e.target_node_id AND p.source IN ('immich', 'user')
    JOIN media_nodes n ON n.id = e.target_node_id
    JOIN media_nodes parent ON parent.id = e.source_node_id
    WHERE e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND e.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM', 'PROXY_OF', 'CAMERA_PAIR')
      AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL
      AND parent.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND parent.superseded_by IS NULL
      AND (SELECT count(DISTINCT source_node_id) FROM media_edges siblings
           WHERE siblings.target_node_id = e.target_node_id AND siblings.is_active = 1
             AND siblings.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
             AND siblings.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM', 'PROXY_OF', 'CAMERA_PAIR')) = 1
      AND NOT EXISTS (SELECT 1 FROM node_people_hidden h WHERE h.node_id = e.source_node_id AND h.person_name = p.person_name)
    GROUP BY e.source_node_id, p.person_name
    ) d WHERE d.node_id = node_people.node_id
      AND d.person_name = node_people.person_name AND d.source_node_id = node_people.source_node_id);

-- name: InsertPeopleLineage :execrows
INSERT INTO node_people (node_id, person_name, source, source_node_id)
SELECT e.source_node_id, p.person_name, 'lineage', min(e.target_node_id)
FROM media_edges e JOIN node_people p ON p.node_id = e.target_node_id AND p.source IN ('immich', 'user')
JOIN media_nodes n ON n.id = e.target_node_id
JOIN media_nodes parent ON parent.id = e.source_node_id
WHERE e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM', 'PROXY_OF', 'CAMERA_PAIR')
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL
  AND parent.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND parent.superseded_by IS NULL
  AND (SELECT count(DISTINCT source_node_id) FROM media_edges siblings
       WHERE siblings.target_node_id = e.target_node_id AND siblings.is_active = 1
         AND siblings.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
         AND siblings.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM', 'PROXY_OF', 'CAMERA_PAIR')) = 1
  AND NOT EXISTS (SELECT 1 FROM node_people_hidden h WHERE h.node_id = e.source_node_id AND h.person_name = p.person_name)
GROUP BY e.source_node_id, p.person_name
ON CONFLICT (node_id, person_name) DO NOTHING;

-- name: IsNodePersonHidden :one
SELECT EXISTS (SELECT 1 FROM node_people_hidden
               WHERE node_id = sqlc.arg('node_id') AND person_name = sqlc.arg('person_name'));
