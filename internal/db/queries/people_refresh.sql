-- name: PeopleRefreshPending :one
-- Whether the people refresh (internal/sync, refreshPeopleLineageTx) would
-- write anything, so it can ask on the reader and leave the writer alone when
-- it would not. Each branch mirrors one statement of the refresh:
-- DeleteRejectionsOfEmptyFaceClusters/DeleteEmptyFaceClusters,
-- DeleteStalePeopleLineage, InsertPeopleLineage (node_people.sql) and the four
-- Delete/InsertMissing face statements (faces.sql). Change them together;
-- TestPeopleRefreshPendingMatchesRefresh checks each branch.
SELECT CAST(
  EXISTS (
    SELECT 1 FROM face_clusters c
    WHERE c.n = 0 AND c.person_name IS NULL
      AND NOT EXISTS (SELECT 1 FROM face_appearances a WHERE a.cluster_id = c.id))
  OR EXISTS (
    SELECT 1 FROM node_people np
    WHERE np.source = 'lineage' AND NOT EXISTS (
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
      ) d WHERE d.node_id = np.node_id
        AND d.person_name = np.person_name AND d.source_node_id = np.source_node_id))
  OR EXISTS (
    SELECT 1 FROM media_edges e JOIN node_people p ON p.node_id = e.target_node_id AND p.source IN ('immich', 'user')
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
      AND NOT EXISTS (SELECT 1 FROM node_people x WHERE x.node_id = e.source_node_id AND x.person_name = p.person_name))
  OR EXISTS (
    SELECT 1 FROM node_people np
    WHERE np.source = 'faces' AND NOT EXISTS (
      SELECT 1 FROM face_appearances a JOIN face_clusters c ON c.id = a.cluster_id
      WHERE a.node_id = np.node_id AND a.state = 'ASSIGNED'
        AND c.hidden = 0 AND c.person_name = np.person_name))
  OR EXISTS (
    SELECT 1 FROM face_appearances a JOIN face_clusters c ON c.id = a.cluster_id
    WHERE a.state = 'ASSIGNED' AND c.hidden = 0 AND c.person_name IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM node_people_hidden h
                      WHERE h.node_id = a.node_id AND h.person_name = c.person_name)
      AND NOT EXISTS (SELECT 1 FROM node_people x
                      WHERE x.node_id = a.node_id AND x.person_name = c.person_name))
  OR EXISTS (
    SELECT 1 FROM node_people np
    WHERE np.source = 'faces_proxy' AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      JOIN node_people m ON m.node_id = e.source_node_id AND m.source = 'faces'
                        AND m.person_name = np.person_name
      WHERE e.source_node_id = np.source_node_id
        AND e.target_node_id = np.node_id
        AND e.relationship_type = 'PROXY_OF' AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')))
  OR EXISTS (
    SELECT 1 FROM media_edges e
    JOIN node_people m ON m.node_id = e.source_node_id AND m.source = 'faces'
    WHERE e.relationship_type = 'PROXY_OF' AND e.is_active = 1
      AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND NOT EXISTS (SELECT 1 FROM node_people_hidden h
                      WHERE h.node_id = e.target_node_id AND h.person_name = m.person_name)
      AND NOT EXISTS (SELECT 1 FROM node_people x
                      WHERE x.node_id = e.target_node_id AND x.person_name = m.person_name))
AS INTEGER) AS pending;
