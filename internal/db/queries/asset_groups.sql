-- name: CountAssetGroups :many
-- Backs GET /api/v1/assets/groups. ids is the JSON array of the filtered
-- list's node ids (the ListMediaNodeIDs* queries), so the list's WHERE
-- clauses are not repeated here. One row per group, except that a day is
-- split by place so the caller can pick its most common one. Rows come in
-- the list's order: group_order as the list sorts it, no value last.
-- day, month and year bucket on the groupable capture time shifted by
-- tz_seconds.
SELECT CAST(coalesce(
           CASE p.group_by
               WHEN 'day' THEN date(gd.group_unix + p.tz_seconds, 'unixepoch')
               WHEN 'month' THEN strftime('%Y-%m', gd.group_unix + p.tz_seconds, 'unixepoch')
               WHEN 'year' THEN strftime('%Y', gd.group_unix + p.tz_seconds, 'unixepoch')
               WHEN 'place' THEN gp.place_order
               WHEN 'camera' THEN gc.camera_order
           END, '') AS TEXT) AS group_order,
       CAST(coalesce(CASE WHEN p.group_by IN ('day', 'place') THEN gp.place_order END, '') AS TEXT) AS place_order,
       CAST(coalesce(max(gp.country_code), '') AS TEXT) AS country_code,
       CAST(coalesce(max(gp.country), '') AS TEXT) AS country,
       CAST(coalesce(max(gp.city), '') AS TEXT) AS city,
       CAST(coalesce(max(gc.camera), '') AS TEXT) AS camera,
       COUNT(*) AS node_count
FROM json_each(sqlc.arg('ids')) AS j
CROSS JOIN (SELECT CAST(sqlc.arg('group_by') AS TEXT) AS group_by,
                   CAST(sqlc.arg('tz_seconds') AS INTEGER) AS tz_seconds,
                   CAST(sqlc.arg('newest_first') AS BOOLEAN) AS newest_first) AS p
JOIN media_nodes ON media_nodes.id = j.value
LEFT JOIN v_node_date_groups AS gd ON gd.node_id = media_nodes.id
LEFT JOIN v_node_place_groups AS gp ON gp.node_id = media_nodes.id
LEFT JOIN v_node_camera_groups AS gc ON gc.node_id = media_nodes.id
GROUP BY 1, 2
ORDER BY group_order = '',
         CASE WHEN p.newest_first THEN group_order END DESC,
         group_order ASC,
         place_order ASC;
