-- name: ListSimilarAssetFields :many
-- The capture, size, duration and place fields of one page of similar
-- assets, in one statement whatever the page size. display_metadata is the
-- same JSON object the asset list reads. estimated follows GetLocationEstimate:
-- the location, or one it was copied from down the lineage, is a confirmed
-- suggestion's point.
WITH RECURSIVE chain(root_id, node_id, depth) AS (
    SELECT CAST(j.value AS INTEGER) AS root_id, CAST(j.value AS INTEGER) AS node_id, 0 AS depth
    FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)) AS j
    UNION ALL
    SELECT c.root_id AS root_id, coalesce(l.source_node_id, p.source_node_id) AS node_id, c.depth + 1 AS depth
    FROM chain c
    JOIN node_locations l ON l.node_id = c.node_id
    LEFT JOIN published_copies p ON p.copy_node_id = c.node_id
    WHERE (l.source = 'lineage' OR (l.source = 'exif' AND p.id IS NOT NULL)) AND c.depth < 32
)
SELECT m.id, m.file_ext, m.captured_at_corrected_unix, m.capture_utc_offset_min,
       CAST((SELECT json_group_object(dm.source || '/' || dm.key, dm.value)
             FROM node_metadata AS dm
             WHERE dm.node_id = m.id
               AND ((dm.source = 'exiftool' AND dm.key IN ('width', 'height', 'EXIF:Orientation'))
                 OR (dm.source = 'ffprobe' AND dm.key IN ('width', 'height', 'ffprobe:rotation', 'duration_seconds'))
                 OR (dm.source = 'internal' AND dm.key = 'internal:container_orientation')))
            AS TEXT) AS display_metadata,
       nl.lat, nl.lon, nl.source, nl.country_code, nl.country, nl.admin1, nl.city,
       CAST((SELECT json_group_array(json_object('id', pl.id, 'name', pl.name))
             FROM node_places AS np
             JOIN places AS pl ON pl.id = np.place_id
             WHERE np.node_id = m.id) AS TEXT) AS places,
       CAST(EXISTS (SELECT 1 FROM chain c
                    JOIN node_locations el ON el.node_id = c.node_id
                    JOIN node_location_suggestions s ON s.id = el.suggestion_id
                    WHERE c.root_id = m.id) AS BOOLEAN) AS estimated
FROM media_nodes AS m
LEFT JOIN node_locations AS nl ON nl.node_id = m.id
WHERE m.id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));
