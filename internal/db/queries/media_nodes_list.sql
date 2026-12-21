-- name: ListMediaNodes :many
-- Backs GET /api/v1/assets. Excludes archived rows by default -- an
-- archived node is reachable via its successor's superseded history, not
-- the main asset list.
-- Materialize once: flattening this join makes MATCH/rank quadratic.
-- Casts expose FTS5 hidden columns to sqlc; NULL uses a valid empty phrase.
WITH
-- smart is the smart (CLIP) search result, a JSON array of [id, score]
-- pairs scored in Go (internal/smartsearch); NULL when smart is off.
smart AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS sid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS sscore
    FROM json_each(coalesce(sqlc.narg('smart'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
),
-- transcript is the spoken-word FTS hits of the same q= (a JSON array of
-- [id, score] pairs from the transcript index, with a proxy already
-- resolved to its master's hit); NULL when q is blank.
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
),
-- filtered is every node the list's filters let through, computed once.
filtered AS (
SELECT media_nodes.id AS fid, h.score AS hscore, th.tscore AS tscore, sm.sscore AS sscore
FROM media_nodes
-- p carries the search/sort params as a one-row derived table: sqlc's
-- SQLite engine neither rewrites a param inside ORDER BY nor survives a
-- LIKE ... ESCAPE clause, so both go through p's columns instead.
-- fts_query is escaped prefix syntax; name_query retains exact UUID lookup.
-- sort is whitelisted by the handler;
-- an unknown value falls through every CASE to the id DESC tiebreak.
CROSS JOIN (SELECT CAST(sqlc.narg('name_query') AS TEXT) AS name_query,
                   CAST(sqlc.narg('fts_query') AS TEXT) AS fts_query,
                   CAST(sqlc.narg('tag') AS TEXT) AS tag_query,
                   CAST(sqlc.narg('person') AS TEXT) AS person_query,
                   CAST(sqlc.narg('location') AS TEXT) AS location_query,
                   CAST(sqlc.narg('captured_from') AS INTEGER) AS captured_from,
                   CAST(sqlc.narg('captured_to') AS INTEGER) AS captured_to,
                   CAST(sqlc.narg('added_from') AS INTEGER) AS added_from,
                   CAST(sqlc.narg('added_to') AS INTEGER) AS added_to,
                   CAST(sqlc.narg('min_rating') AS INTEGER) AS min_rating,
                   CAST(sqlc.narg('min_quality') AS REAL) AS min_quality,
                   CAST(sqlc.narg('min_altitude') AS REAL) AS min_altitude,
                   CAST(sqlc.narg('max_altitude') AS REAL) AS max_altitude,
                   CAST(sqlc.narg('label') AS TEXT) AS label_query,
                   CAST(sqlc.narg('hdr') AS TEXT) AS hdr_query,
                   CAST(sqlc.narg('color_profiles') AS TEXT) AS color_profiles,
                   CAST(sqlc.narg('orientation') AS TEXT) AS orientation_query,
                   CAST(sqlc.narg('video_extensions') AS TEXT) AS video_extensions,
                   CAST(sqlc.narg('orientation_photo_extensions') AS TEXT) AS orientation_photo_extensions,
                   CAST(sqlc.narg('fps') AS TEXT) AS fps_query,
                   CAST(sqlc.arg('has_metadata_conflicts') AS BOOLEAN) AS has_metadata_conflicts,
                   CAST(sqlc.arg('edited_not_exported') AS BOOLEAN) AS edited_not_exported,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
                   CAST(sqlc.narg('smart') AS TEXT) AS smart_query,
                   CAST(sqlc.narg('transcript') AS TEXT) AS transcript_matches,
                   CAST(sqlc.narg('collection') AS INTEGER) AS collection_id,
                   CAST(sqlc.arg('hand_picked_only') AS BOOLEAN) AS hand_picked_only,
                   CAST(sqlc.narg('media_extensions') AS TEXT) AS media_extensions,
                   CAST(sqlc.narg('photo_extensions') AS TEXT) AS photo_extensions,
                   CAST(sqlc.narg('frame_kind') AS TEXT) AS frame_kind,
                   CAST(sqlc.narg('min_duration') AS INTEGER) AS min_duration,
                   CAST(sqlc.narg('max_duration') AS INTEGER) AS max_duration,
                   CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions) AS p
-- hits stays inline: sqlc cannot resolve MATCH in a CTE that a second
-- CTE reads. LIMIT -1 keeps it from being flattened.
LEFT JOIN (
    SELECT CAST(media_nodes_fts.rowid AS INTEGER) AS rid,
    CAST(media_nodes_fts.rank AS REAL) AS score
    FROM media_nodes_fts WHERE media_nodes_fts MATCH coalesce(sqlc.narg('fts_query'), '""')
    LIMIT -1 -- Prevent flattening (sqlc does not support AS MATERIALIZED).
) AS h ON h.rid = media_nodes.id
LEFT JOIN smart AS sm ON sm.sid = media_nodes.id
LEFT JOIN transcript AS th ON th.tid = media_nodes.id
WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND superseded_by IS NULL
  -- Collection membership (00085): (filter AND NOT excluded) OR included.
  -- With no collection param both item lookups match nothing. A collection
  -- with an empty stored query is hand-picked only: the filter part is off.
  AND (EXISTS (SELECT 1 FROM saved_search_items AS inc
                 WHERE inc.saved_search_id = p.collection_id
                   AND inc.node_id = media_nodes.id AND inc.mode = 'INCLUDE')
       OR (NOT p.hand_picked_only
  AND NOT EXISTS (SELECT 1 FROM saved_search_items AS exc
                 WHERE exc.saved_search_id = p.collection_id
                   AND exc.node_id = media_nodes.id AND exc.mode = 'EXCLUDE')
  -- media_types (frame_kind param) is a JSON array of photo, video, audio,
  -- timelapse, panorama; any-of semantics. A photo cannot be either end of a
  -- live FRAME_OF edge. A frame kind matches the set representative, plus its
  -- frames when requested.
  AND (p.frame_kind IS NULL OR json_array_length(p.frame_kind) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('video', 'audio'))
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.media_extensions, '[]'))))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value = 'photo')
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.photo_extensions, '[]')))
           AND NOT EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 -- Follow companion_edges and companion_nodes (00089): proposals do not fold frames.
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id OR e.target_node_id = media_nodes.id)))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND frame_file_kind(media_nodes.file_name) IN (SELECT value FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id
                      OR (e.target_node_id = media_nodes.id AND p.include_companions)))))
  AND ((p.min_duration IS NULL AND p.max_duration IS NULL)
       OR EXISTS (
           SELECT 1 FROM node_metadata d
           WHERE d.node_id = media_nodes.id AND d.source = 'ffprobe' AND d.key = 'duration_seconds'
             AND (p.min_duration IS NULL OR CAST(d.value AS REAL) >= p.min_duration)
             AND (p.max_duration IS NULL OR CAST(d.value AS REAL) <= p.max_duration)))
  -- Folds a live (ACTIVE/HIDDEN) companion (view companion_nodes) with at
  -- least one live parent; orphaned companions list normally.
  AND (p.include_companions
       OR NOT (media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                           JOIN media_nodes pn ON pn.id = comp.parent_id
                           WHERE comp.node_id = media_nodes.id
                             AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
  AND (p.smart_query IS NULL OR sm.sid IS NOT NULL)
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  -- person is a name; the sentinel char(0)||'none' (personId=none) selects
  -- nodes without a named, visible person, the "none" section of
  -- groupBy=person.
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name AND fc.hidden = 0
               WHERE np.node_id = media_nodes.id))
       OR EXISTS (
           SELECT 1 FROM node_people
           WHERE node_people.node_id = media_nodes.id
             AND node_people.person_name IN (SELECT value FROM json_each(p.person_query) WHERE value <> char(0) || 'none')))
  -- location matches a city, region, country (name or code) or named
  -- place, case-insensitively (ASCII NOCASE).
  AND (p.location_query IS NULL OR json_array_length(p.location_query) = 0
       OR EXISTS (
       SELECT 1 FROM node_locations nl
       WHERE nl.node_id = media_nodes.id
         AND EXISTS (
           SELECT 1 FROM json_each(p.location_query) AS lq
           WHERE nl.city = lq.value COLLATE NOCASE
              OR nl.admin1 = lq.value COLLATE NOCASE
              OR nl.country = lq.value COLLATE NOCASE
              OR nl.country_code = lq.value COLLATE NOCASE))
       OR EXISTS (
       SELECT 1 FROM node_places np JOIN places pl ON pl.id = np.place_id
       WHERE np.node_id = media_nodes.id
         AND pl.name IN (SELECT value FROM json_each(p.location_query))))
  -- captured range is half-open [from, to) in unix seconds; a node
  -- without a capture time never matches a range.
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
  -- rating and label are the effective values (asset_fields: a user
  -- value outranks the file's own XMP:Rating / XMP:Label).
  AND (p.min_rating IS NULL OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'rating'
         AND CAST(ef.value AS INTEGER) >= p.min_rating))
  AND (p.label_query IS NULL OR json_array_length(p.label_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'label'
         AND EXISTS (SELECT 1 FROM json_each(p.label_query) AS lb WHERE ef.value = lb.value COLLATE NOCASE)))
  AND (NOT p.has_metadata_conflicts OR EXISTS (
       SELECT 1 FROM node_metadata nm
       WHERE nm.node_id = media_nodes.id AND nm.source = 'internal'
         AND nm.key GLOB 'internal:conflict:*'))
  AND (NOT p.edited_not_exported OR (
       media_nodes.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
       AND media_nodes.superseded_by IS NULL
       AND EXISTS (
         SELECT 1 FROM catalog_annotations ca
         WHERE ca.node_id = media_nodes.id AND ca.edited_at IS NOT NULL)
       AND NOT EXISTS (
         SELECT 1 FROM media_edges xe
         JOIN media_nodes xn ON xn.id = xe.target_node_id
         WHERE xe.source_node_id = media_nodes.id
           AND xe.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM')
           AND xe.is_active = 1
           AND xe.review_state <> 'REJECTED'
           AND xn.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
           AND xn.superseded_by IS NULL)))
  -- hdr and fps match the video production fields ffprobe records
  -- (docs/schema.md "Video production fields"). fps compares at 2
  -- decimals, so 23.976 and 23.98 are the same rate.
  AND (p.hdr_query IS NULL OR json_array_length(p.hdr_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nh
       WHERE nh.node_id = media_nodes.id AND nh.source = 'ffprobe'
         AND nh.key = 'ffprobe:hdr'
         AND nh.value IN (SELECT value FROM json_each(p.hdr_query))))
  AND (p.color_profiles IS NULL OR json_array_length(p.color_profiles) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata ncp
       WHERE ncp.node_id = media_nodes.id AND ncp.source = 'internal'
         AND ncp.key = 'internal:color_profile'
         AND ncp.value IN (SELECT value FROM json_each(p.color_profiles))))
  AND (p.orientation_query IS NULL OR CASE
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.video_extensions)) THEN (
         SELECT vw > 0 AND vh > 0 AND ((p.orientation_query = 'square' AND vw = vh) OR (p.orientation_query = 'landscape' AND CASE WHEN abs(vrot % 180) = 90 THEN vh > vw ELSE vw > vh END) OR (p.orientation_query = 'portrait' AND CASE WHEN abs(vrot % 180) = 90 THEN vw > vh ELSE vh > vw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'width'), 0) AS vw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'height'), 0) AS vh, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'ffprobe:rotation'), 0) AS vrot))
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.orientation_photo_extensions)) THEN (
         SELECT iw > 0 AND ih > 0 AND iori BETWEEN 0 AND 8 AND ((p.orientation_query = 'square' AND iw = ih) OR (p.orientation_query = 'landscape' AND CASE WHEN iori >= 5 THEN ih > iw ELSE iw > ih END) OR (p.orientation_query = 'portrait' AND CASE WHEN iori >= 5 THEN iw > ih ELSE ih > iw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0) AS iori))
       ELSE 0 END)
  AND (p.fps_query IS NULL OR json_array_length(p.fps_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nf
       WHERE nf.node_id = media_nodes.id AND nf.source = 'ffprobe'
         AND nf.key = 'ffprobe:fps'
         AND EXISTS (
           SELECT 1 FROM json_each(p.fps_query) AS fq
           WHERE round(CAST(nf.value AS REAL), 2) = round(CAST(fq.value AS REAL), 2))))
  -- undescribed keeps assets with no description from any source.
  AND (p.undescribed IS NULL OR NOT EXISTS (
       SELECT 1 FROM asset_annotations aa
       WHERE aa.node_id = media_nodes.id AND aa.kind = 'description'))
  -- min_quality keeps nodes whose quality:score (0-100, written by the
  -- smart-search worker, internal/quality) is at least this; unscored
  -- nodes never match.
  AND (p.min_quality IS NULL OR EXISTS (
       SELECT 1 FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score' AND CAST(nq.value AS REAL) >= p.min_quality))
  -- min_altitude / max_altitude filter by the node's DJI track max altitude
  -- (DJISRT:MaxAltRel, falling back to DJISRT:MaxAltAbs).
  AND (p.min_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) >= p.min_altitude)
  AND (p.max_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) <= p.max_altitude)))
LIMIT -1
)
SELECT sqlc.embed(media_nodes),
       -- The stored size, orientation and duration behind displayWidth,
       -- displayHeight and durationSec, as one JSON object keyed
       -- "source/key": one primary-key lookup per node, no second query.
       CAST((SELECT json_group_object(dm.source || '/' || dm.key, dm.value)
             FROM node_metadata AS dm
             WHERE dm.node_id = media_nodes.id
               AND ((dm.source = 'exiftool' AND dm.key IN ('width', 'height', 'EXIF:Orientation'))
                 OR (dm.source = 'ffprobe' AND dm.key IN ('width', 'height', 'ffprobe:rotation', 'duration_seconds'))))
            AS TEXT) AS display_metadata,
       -- previewNodeId: the live video proxy of an accepted PROXY_OF edge
       -- (0 for none). A .srt flight log is a PROXY_OF child too, so the
       -- child's extension must be a video one.
       CAST(coalesce((SELECT pc.id
             FROM media_edges AS pe
             JOIN media_nodes AS pc ON pc.id = pe.target_node_id
             WHERE pe.source_node_id = media_nodes.id
               AND pe.relationship_type = 'PROXY_OF'
               AND pe.is_active = 1
               AND pe.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
               AND pc.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND lower(ltrim(pc.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(sqlc.narg('preview_extensions'), '[]')))
             ORDER BY pc.id LIMIT 1), 0) AS INTEGER) AS preview_node_id
-- The inner query picks and orders the page, so the metadata subquery
-- runs only for returned rows, not for every row the sort sees. CROSS
-- JOIN keeps page as the outer loop, which keeps its order.

FROM (
SELECT media_nodes.id AS page_id
FROM filtered AS f
CROSS JOIN media_nodes ON media_nodes.id = f.fid
CROSS JOIN (SELECT CAST(sqlc.arg('sort') AS TEXT) AS sort_key,
                   CAST(sqlc.arg('group_by') AS TEXT) AS group_by,
                   CAST(sqlc.arg('tz_seconds') AS INTEGER) AS tz_seconds,
                   CAST(sqlc.narg('fts_query') AS TEXT) AS fts_query) AS p
-- Version stacks (docs/schema.md): with stack on, only the roots of the
-- filtered set are rows. A node with a version parent in that set is folded.
-- EXISTS, not IN: SQLite answers an IN over the CTE by running the filters a
-- second time, while EXISTS indexes the one materialized copy.
WHERE NOT CAST(sqlc.arg('stack') AS BOOLEAN)
   OR NOT EXISTS (SELECT 1 FROM version_edges AS ve
                  WHERE ve.node_id = f.fid
                    AND EXISTS (SELECT 1 FROM filtered AS pf WHERE pf.fid = ve.parent_id))
ORDER BY
  -- groupBy orders by group first, the node without a value last; the sort
  -- keys below then order within a group (the handler sets sort to
  -- captured_desc or captured_asc). The date groups move the nodes without a
  -- groupable date last, then order by the bucket key: a node's own capture
  -- offset (capture_utc_offset_min) or else the caller's tz_seconds decides its
  -- day, so the instant order alone is not contiguous per day. The same
  -- expression buckets CountAssetGroups. See the v_node_*_groups views
  -- (migrations 00087, 00098).
  CASE WHEN p.group_by IN ('day', 'month', 'year') THEN NOT EXISTS (
       SELECT 1 FROM v_node_date_groups gd WHERE gd.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by IN ('day', 'month', 'year') AND p.sort_key = 'captured_desc' THEN (
       SELECT CASE p.group_by
                  WHEN 'day' THEN date(gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
                  WHEN 'month' THEN strftime('%Y-%m', gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
                  ELSE strftime('%Y', gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
              END
       FROM v_node_date_groups gd WHERE gd.node_id = media_nodes.id) END DESC,
  CASE WHEN p.group_by IN ('day', 'month', 'year') AND p.sort_key = 'captured_asc' THEN (
       SELECT CASE p.group_by
                  WHEN 'day' THEN date(gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
                  WHEN 'month' THEN strftime('%Y-%m', gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
                  ELSE strftime('%Y', gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
              END
       FROM v_node_date_groups gd WHERE gd.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by = 'place' THEN NOT EXISTS (
       SELECT 1 FROM v_node_place_groups gp WHERE gp.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by = 'place' THEN (
       SELECT gp.place_order FROM v_node_place_groups gp WHERE gp.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by = 'camera' THEN NOT EXISTS (
       SELECT 1 FROM v_node_camera_groups gc WHERE gc.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by = 'camera' THEN (
       SELECT gc.camera_order FROM v_node_camera_groups gc WHERE gc.node_id = media_nodes.id) END ASC,
  CASE WHEN p.sort_key = 'relevance' THEN f.sscore END DESC,
  CASE WHEN p.sort_key = '' AND p.fts_query IS NOT NULL THEN
    coalesce(f.hscore, f.tscore, 0.0) END ASC,
  -- Each CASE yields NULL for every other sort, so only one key is live.
  -- Capture time NULLs sort last in both directions.
  CASE WHEN p.sort_key IN ('captured_asc', 'captured_desc') THEN captured_at_corrected_unix IS NULL END ASC,
  CASE WHEN p.sort_key = 'name_asc' THEN file_name COLLATE NOCASE END ASC,
  CASE WHEN p.sort_key = 'name_desc' THEN file_name COLLATE NOCASE END DESC,
  CASE WHEN p.sort_key = 'created_asc' THEN created_at END ASC,
  CASE WHEN p.sort_key = 'created_desc' THEN created_at END DESC,
  CASE WHEN p.sort_key = 'captured_asc' THEN captured_at_corrected_unix END ASC,
  CASE WHEN p.sort_key = 'captured_desc' THEN captured_at_corrected_unix END DESC,
  CASE WHEN p.sort_key = 'size_asc' THEN size_bytes END ASC,
  CASE WHEN p.sort_key = 'size_desc' THEN size_bytes END DESC,
  -- Treat NULL and empty camera models alike, after all named models.
  CASE WHEN p.sort_key IN ('camera_asc', 'camera_desc') THEN NULLIF(camera_model, '') IS NULL END ASC,
  CASE WHEN p.sort_key = 'camera_asc' THEN NULLIF(camera_model, '') COLLATE NOCASE END ASC,
  CASE WHEN p.sort_key = 'camera_desc' THEN NULLIF(camera_model, '') COLLATE NOCASE END DESC,
  -- quality: best quality:score first; unscored nodes (NULL) sort last.
  CASE WHEN p.sort_key = 'quality' THEN (
       SELECT CAST(nq.value AS REAL) FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score') END DESC,
  CASE WHEN p.sort_key IN ('name_asc', 'created_asc', 'captured_asc') THEN id END ASC,
  id DESC
LIMIT ?1 OFFSET ?2
) AS page
CROSS JOIN media_nodes ON media_nodes.id = page.page_id;

-- name: ListMediaNodesUnstacked :many
-- Unstacked variant of ListMediaNodes (stack=false): avoids materializing
-- and re-joining the filtered CTE when version folding is off.
-- Backs GET /api/v1/assets. Excludes archived rows by default -- an
-- archived node is reachable via its successor's superseded history, not
-- the main asset list.
-- Materialize once: flattening this join makes MATCH/rank quadratic.
-- Casts expose FTS5 hidden columns to sqlc; NULL uses a valid empty phrase.
WITH
-- smart is the smart (CLIP) search result, a JSON array of [id, score]
-- pairs scored in Go (internal/smartsearch); NULL when smart is off.
smart AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS sid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS sscore
    FROM json_each(coalesce(sqlc.narg('smart'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
),
-- transcript is the spoken-word FTS hits of the same q= (a JSON array of
-- [id, score] pairs from the transcript index, with a proxy already
-- resolved to its master's hit); NULL when q is blank.
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
)
SELECT sqlc.embed(media_nodes),
       -- The stored size, orientation and duration behind displayWidth,
       -- displayHeight and durationSec, as one JSON object keyed
       -- "source/key": one primary-key lookup per node, no second query.
       CAST((SELECT json_group_object(dm.source || '/' || dm.key, dm.value)
             FROM node_metadata AS dm
             WHERE dm.node_id = media_nodes.id
               AND ((dm.source = 'exiftool' AND dm.key IN ('width', 'height', 'EXIF:Orientation'))
                 OR (dm.source = 'ffprobe' AND dm.key IN ('width', 'height', 'ffprobe:rotation', 'duration_seconds'))))
            AS TEXT) AS display_metadata,
       -- previewNodeId: the live video proxy of an accepted PROXY_OF edge
       -- (0 for none). A .srt flight log is a PROXY_OF child too, so the
       -- child's extension must be a video one.
       CAST(coalesce((SELECT pc.id
             FROM media_edges AS pe
             JOIN media_nodes AS pc ON pc.id = pe.target_node_id
             WHERE pe.source_node_id = media_nodes.id
               AND pe.relationship_type = 'PROXY_OF'
               AND pe.is_active = 1
               AND pe.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
               AND pc.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND lower(ltrim(pc.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(sqlc.narg('preview_extensions'), '[]')))
             ORDER BY pc.id LIMIT 1), 0) AS INTEGER) AS preview_node_id
-- The inner query picks and orders the page, so the metadata subquery
-- runs only for returned rows, not for every row the sort sees. CROSS
-- JOIN keeps page as the outer loop, which keeps its order.

FROM (
SELECT media_nodes.id AS page_id
FROM media_nodes
CROSS JOIN (SELECT CAST(sqlc.narg('name_query') AS TEXT) AS name_query,
                   CAST(sqlc.narg('fts_query') AS TEXT) AS fts_query,
                   CAST(sqlc.narg('tag') AS TEXT) AS tag_query,
                   CAST(sqlc.narg('person') AS TEXT) AS person_query,
                   CAST(sqlc.narg('location') AS TEXT) AS location_query,
                   CAST(sqlc.narg('captured_from') AS INTEGER) AS captured_from,
                   CAST(sqlc.narg('captured_to') AS INTEGER) AS captured_to,
                   CAST(sqlc.narg('added_from') AS INTEGER) AS added_from,
                   CAST(sqlc.narg('added_to') AS INTEGER) AS added_to,
                   CAST(sqlc.narg('min_rating') AS INTEGER) AS min_rating,
                   CAST(sqlc.narg('min_quality') AS REAL) AS min_quality,
                   CAST(sqlc.narg('min_altitude') AS REAL) AS min_altitude,
                   CAST(sqlc.narg('max_altitude') AS REAL) AS max_altitude,
                   CAST(sqlc.narg('label') AS TEXT) AS label_query,
                   CAST(sqlc.narg('hdr') AS TEXT) AS hdr_query,
                   CAST(sqlc.narg('color_profiles') AS TEXT) AS color_profiles,
                   CAST(sqlc.narg('orientation') AS TEXT) AS orientation_query,
                   CAST(sqlc.narg('video_extensions') AS TEXT) AS video_extensions,
                   CAST(sqlc.narg('orientation_photo_extensions') AS TEXT) AS orientation_photo_extensions,
                   CAST(sqlc.narg('fps') AS TEXT) AS fps_query,
                   CAST(sqlc.arg('has_metadata_conflicts') AS BOOLEAN) AS has_metadata_conflicts,
                   CAST(sqlc.arg('edited_not_exported') AS BOOLEAN) AS edited_not_exported,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
                   CAST(sqlc.narg('smart') AS TEXT) AS smart_query,
                   CAST(sqlc.narg('transcript') AS TEXT) AS transcript_matches,
                   CAST(sqlc.narg('collection') AS INTEGER) AS collection_id,
                   CAST(sqlc.arg('hand_picked_only') AS BOOLEAN) AS hand_picked_only,
                   CAST(sqlc.narg('media_extensions') AS TEXT) AS media_extensions,
                   CAST(sqlc.narg('photo_extensions') AS TEXT) AS photo_extensions,
                   CAST(sqlc.narg('frame_kind') AS TEXT) AS frame_kind,
                   CAST(sqlc.narg('min_duration') AS INTEGER) AS min_duration,
                   CAST(sqlc.narg('max_duration') AS INTEGER) AS max_duration,
                   CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions,
                   CAST(sqlc.arg('sort') AS TEXT) AS sort_key,
                   CAST(sqlc.arg('group_by') AS TEXT) AS group_by,
                   CAST(sqlc.arg('tz_seconds') AS INTEGER) AS tz_seconds) AS p
-- hits stays inline: sqlc cannot resolve MATCH in a CTE that a second
-- CTE reads. LIMIT -1 keeps it from being flattened.
LEFT JOIN (
    SELECT CAST(media_nodes_fts.rowid AS INTEGER) AS rid,
    CAST(media_nodes_fts.rank AS REAL) AS score
    FROM media_nodes_fts WHERE media_nodes_fts MATCH coalesce(sqlc.narg('fts_query'), '""')
    LIMIT -1 -- Prevent flattening (sqlc does not support AS MATERIALIZED).
) AS h ON h.rid = media_nodes.id
LEFT JOIN smart AS sm ON sm.sid = media_nodes.id
LEFT JOIN transcript AS th ON th.tid = media_nodes.id
WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND superseded_by IS NULL
  -- Collection membership (00085): (filter AND NOT excluded) OR included.
  -- With no collection param both item lookups match nothing. A collection
  -- with an empty stored query is hand-picked only: the filter part is off.
  AND (EXISTS (SELECT 1 FROM saved_search_items AS inc
                 WHERE inc.saved_search_id = p.collection_id
                   AND inc.node_id = media_nodes.id AND inc.mode = 'INCLUDE')
       OR (NOT p.hand_picked_only
  AND NOT EXISTS (SELECT 1 FROM saved_search_items AS exc
                 WHERE exc.saved_search_id = p.collection_id
                   AND exc.node_id = media_nodes.id AND exc.mode = 'EXCLUDE')
  -- media_types (frame_kind param) is a JSON array of photo, video, audio,
  -- timelapse, panorama; any-of semantics. A photo cannot be either end of a
  -- live FRAME_OF edge. A frame kind matches the set representative, plus its
  -- frames when requested.
  AND (p.frame_kind IS NULL OR json_array_length(p.frame_kind) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('video', 'audio'))
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.media_extensions, '[]'))))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value = 'photo')
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.photo_extensions, '[]')))
           AND NOT EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 -- Follow companion_edges and companion_nodes (00089): proposals do not fold frames.
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id OR e.target_node_id = media_nodes.id)))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND frame_file_kind(media_nodes.file_name) IN (SELECT value FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id
                      OR (e.target_node_id = media_nodes.id AND p.include_companions)))))
  AND ((p.min_duration IS NULL AND p.max_duration IS NULL)
       OR EXISTS (
           SELECT 1 FROM node_metadata d
           WHERE d.node_id = media_nodes.id AND d.source = 'ffprobe' AND d.key = 'duration_seconds'
             AND (p.min_duration IS NULL OR CAST(d.value AS REAL) >= p.min_duration)
             AND (p.max_duration IS NULL OR CAST(d.value AS REAL) <= p.max_duration)))
  -- Folds a live (ACTIVE/HIDDEN) companion (view companion_nodes) with at
  -- least one live parent; orphaned companions list normally.
  AND (p.include_companions
       OR NOT (media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                           JOIN media_nodes pn ON pn.id = comp.parent_id
                           WHERE comp.node_id = media_nodes.id
                             AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
  AND (p.smart_query IS NULL OR sm.sid IS NOT NULL)
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  -- person is a name; the sentinel char(0)||'none' (personId=none) selects
  -- nodes without a named, visible person, the "none" section of
  -- groupBy=person.
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name AND fc.hidden = 0
               WHERE np.node_id = media_nodes.id))
       OR EXISTS (
           SELECT 1 FROM node_people
           WHERE node_people.node_id = media_nodes.id
             AND node_people.person_name IN (SELECT value FROM json_each(p.person_query) WHERE value <> char(0) || 'none')))
  -- location matches a city, region, country (name or code) or named
  -- place, case-insensitively (ASCII NOCASE).
  AND (p.location_query IS NULL OR json_array_length(p.location_query) = 0
       OR EXISTS (
       SELECT 1 FROM node_locations nl
       WHERE nl.node_id = media_nodes.id
         AND EXISTS (
           SELECT 1 FROM json_each(p.location_query) AS lq
           WHERE nl.city = lq.value COLLATE NOCASE
              OR nl.admin1 = lq.value COLLATE NOCASE
              OR nl.country = lq.value COLLATE NOCASE
              OR nl.country_code = lq.value COLLATE NOCASE))
       OR EXISTS (
       SELECT 1 FROM node_places np JOIN places pl ON pl.id = np.place_id
       WHERE np.node_id = media_nodes.id
         AND pl.name IN (SELECT value FROM json_each(p.location_query))))
  -- captured range is half-open [from, to) in unix seconds; a node
  -- without a capture time never matches a range.
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
  -- rating and label are the effective values (asset_fields: a user
  -- value outranks the file's own XMP:Rating / XMP:Label).
  AND (p.min_rating IS NULL OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'rating'
         AND CAST(ef.value AS INTEGER) >= p.min_rating))
  AND (p.label_query IS NULL OR json_array_length(p.label_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'label'
         AND EXISTS (SELECT 1 FROM json_each(p.label_query) AS lb WHERE ef.value = lb.value COLLATE NOCASE)))
  AND (NOT p.has_metadata_conflicts OR EXISTS (
       SELECT 1 FROM node_metadata nm
       WHERE nm.node_id = media_nodes.id AND nm.source = 'internal'
         AND nm.key GLOB 'internal:conflict:*'))
  AND (NOT p.edited_not_exported OR (
       media_nodes.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
       AND media_nodes.superseded_by IS NULL
       AND EXISTS (
         SELECT 1 FROM catalog_annotations ca
         WHERE ca.node_id = media_nodes.id AND ca.edited_at IS NOT NULL)
       AND NOT EXISTS (
         SELECT 1 FROM media_edges xe
         JOIN media_nodes xn ON xn.id = xe.target_node_id
         WHERE xe.source_node_id = media_nodes.id
           AND xe.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM')
           AND xe.is_active = 1
           AND xe.review_state <> 'REJECTED'
           AND xn.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
           AND xn.superseded_by IS NULL)))
  -- hdr and fps match the video production fields ffprobe records
  -- (docs/schema.md "Video production fields"). fps compares at 2
  -- decimals, so 23.976 and 23.98 are the same rate.
  AND (p.hdr_query IS NULL OR json_array_length(p.hdr_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nh
       WHERE nh.node_id = media_nodes.id AND nh.source = 'ffprobe'
         AND nh.key = 'ffprobe:hdr'
         AND nh.value IN (SELECT value FROM json_each(p.hdr_query))))
  AND (p.color_profiles IS NULL OR json_array_length(p.color_profiles) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata ncp
       WHERE ncp.node_id = media_nodes.id AND ncp.source = 'internal'
         AND ncp.key = 'internal:color_profile'
         AND ncp.value IN (SELECT value FROM json_each(p.color_profiles))))
  AND (p.orientation_query IS NULL OR CASE
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.video_extensions)) THEN (
         SELECT vw > 0 AND vh > 0 AND ((p.orientation_query = 'square' AND vw = vh) OR (p.orientation_query = 'landscape' AND CASE WHEN abs(vrot % 180) = 90 THEN vh > vw ELSE vw > vh END) OR (p.orientation_query = 'portrait' AND CASE WHEN abs(vrot % 180) = 90 THEN vw > vh ELSE vh > vw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'width'), 0) AS vw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'height'), 0) AS vh, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'ffprobe:rotation'), 0) AS vrot))
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.orientation_photo_extensions)) THEN (
         SELECT iw > 0 AND ih > 0 AND iori BETWEEN 0 AND 8 AND ((p.orientation_query = 'square' AND iw = ih) OR (p.orientation_query = 'landscape' AND CASE WHEN iori >= 5 THEN ih > iw ELSE iw > ih END) OR (p.orientation_query = 'portrait' AND CASE WHEN iori >= 5 THEN iw > ih ELSE ih > iw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0) AS iori))
       ELSE 0 END)
  AND (p.fps_query IS NULL OR json_array_length(p.fps_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nf
       WHERE nf.node_id = media_nodes.id AND nf.source = 'ffprobe'
         AND nf.key = 'ffprobe:fps'
         AND EXISTS (
           SELECT 1 FROM json_each(p.fps_query) AS fq
           WHERE round(CAST(nf.value AS REAL), 2) = round(CAST(fq.value AS REAL), 2))))
  -- undescribed keeps assets with no description from any source.
  AND (p.undescribed IS NULL OR NOT EXISTS (
       SELECT 1 FROM asset_annotations aa
       WHERE aa.node_id = media_nodes.id AND aa.kind = 'description'))
  -- min_quality keeps nodes whose quality:score (0-100, written by the
  -- smart-search worker, internal/quality) is at least this; unscored
  -- nodes never match.
  AND (p.min_quality IS NULL OR EXISTS (
       SELECT 1 FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score' AND CAST(nq.value AS REAL) >= p.min_quality))
  -- min_altitude / max_altitude filter by the node's DJI track max altitude
  -- (DJISRT:MaxAltRel, falling back to DJISRT:MaxAltAbs).
  AND (p.min_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) >= p.min_altitude)
  AND (p.max_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) <= p.max_altitude)))
ORDER BY
  -- groupBy orders by group first, the node without a value last; the sort
  -- keys below then order within a group (the handler sets sort to
  -- captured_desc or captured_asc). The date groups move the nodes without a
  -- groupable date last, then order by the bucket key: a node's own capture
  -- offset (capture_utc_offset_min) or else the caller's tz_seconds decides its
  -- day, so the instant order alone is not contiguous per day. The same
  -- expression buckets CountAssetGroups. See the v_node_*_groups views
  -- (migrations 00087, 00098).
  CASE WHEN p.group_by IN ('day', 'month', 'year') THEN NOT EXISTS (
       SELECT 1 FROM v_node_date_groups gd WHERE gd.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by IN ('day', 'month', 'year') AND p.sort_key = 'captured_desc' THEN (
       SELECT CASE p.group_by
                  WHEN 'day' THEN date(gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
                  WHEN 'month' THEN strftime('%Y-%m', gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
                  ELSE strftime('%Y', gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
              END
       FROM v_node_date_groups gd WHERE gd.node_id = media_nodes.id) END DESC,
  CASE WHEN p.group_by IN ('day', 'month', 'year') AND p.sort_key = 'captured_asc' THEN (
       SELECT CASE p.group_by
                  WHEN 'day' THEN date(gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
                  WHEN 'month' THEN strftime('%Y-%m', gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
                  ELSE strftime('%Y', gd.group_unix + coalesce(gd.offset_seconds, p.tz_seconds), 'unixepoch')
              END
       FROM v_node_date_groups gd WHERE gd.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by = 'place' THEN NOT EXISTS (
       SELECT 1 FROM v_node_place_groups gp WHERE gp.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by = 'place' THEN (
       SELECT gp.place_order FROM v_node_place_groups gp WHERE gp.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by = 'camera' THEN NOT EXISTS (
       SELECT 1 FROM v_node_camera_groups gc WHERE gc.node_id = media_nodes.id) END ASC,
  CASE WHEN p.group_by = 'camera' THEN (
       SELECT gc.camera_order FROM v_node_camera_groups gc WHERE gc.node_id = media_nodes.id) END ASC,
  CASE WHEN p.sort_key = 'relevance' THEN sm.sscore END DESC,
  CASE WHEN p.sort_key = '' AND p.fts_query IS NOT NULL THEN
    coalesce(h.score, th.tscore, 0.0) END ASC,
  -- Each CASE yields NULL for every other sort, so only one key is live.
  -- Capture time NULLs sort last in both directions.
  CASE WHEN p.sort_key IN ('captured_asc', 'captured_desc') THEN captured_at_corrected_unix IS NULL END ASC,
  CASE WHEN p.sort_key = 'name_asc' THEN file_name COLLATE NOCASE END ASC,
  CASE WHEN p.sort_key = 'name_desc' THEN file_name COLLATE NOCASE END DESC,
  CASE WHEN p.sort_key = 'created_asc' THEN created_at END ASC,
  CASE WHEN p.sort_key = 'created_desc' THEN created_at END DESC,
  CASE WHEN p.sort_key = 'captured_asc' THEN captured_at_corrected_unix END ASC,
  CASE WHEN p.sort_key = 'captured_desc' THEN captured_at_corrected_unix END DESC,
  CASE WHEN p.sort_key = 'size_asc' THEN size_bytes END ASC,
  CASE WHEN p.sort_key = 'size_desc' THEN size_bytes END DESC,
  -- Treat NULL and empty camera models alike, after all named models.
  CASE WHEN p.sort_key IN ('camera_asc', 'camera_desc') THEN NULLIF(camera_model, '') IS NULL END ASC,
  CASE WHEN p.sort_key = 'camera_asc' THEN NULLIF(camera_model, '') COLLATE NOCASE END ASC,
  CASE WHEN p.sort_key = 'camera_desc' THEN NULLIF(camera_model, '') COLLATE NOCASE END DESC,
  -- quality: best quality:score first; unscored nodes (NULL) sort last.
  CASE WHEN p.sort_key = 'quality' THEN (
       SELECT CAST(nq.value AS REAL) FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score') END DESC,
  CASE WHEN p.sort_key IN ('name_asc', 'created_asc', 'captured_asc') THEN id END ASC,
  id DESC
LIMIT ?1 OFFSET ?2
) AS page
CROSS JOIN media_nodes ON media_nodes.id = page.page_id;

-- name: ListMediaNodesUnstackedDefault :many
-- Default-sort (newest / id DESC) unstacked variant of ListMediaNodes:
-- preserves early LIMIT termination in SQLite when group_by and fts_query are unset.
-- Backs GET /api/v1/assets. Excludes archived rows by default -- an
-- archived node is reachable via its successor's superseded history, not
-- the main asset list.
-- Materialize once: flattening this join makes MATCH/rank quadratic.
-- Casts expose FTS5 hidden columns to sqlc; NULL uses a valid empty phrase.
WITH
-- smart is the smart (CLIP) search result, a JSON array of [id, score]
-- pairs scored in Go (internal/smartsearch); NULL when smart is off.
smart AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS sid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS sscore
    FROM json_each(coalesce(sqlc.narg('smart'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
),
-- transcript is the spoken-word FTS hits of the same q= (a JSON array of
-- [id, score] pairs from the transcript index, with a proxy already
-- resolved to its master's hit); NULL when q is blank.
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
)
SELECT sqlc.embed(media_nodes),
       -- The stored size, orientation and duration behind displayWidth,
       -- displayHeight and durationSec, as one JSON object keyed
       -- "source/key": one primary-key lookup per node, no second query.
       CAST((SELECT json_group_object(dm.source || '/' || dm.key, dm.value)
             FROM node_metadata AS dm
             WHERE dm.node_id = media_nodes.id
               AND ((dm.source = 'exiftool' AND dm.key IN ('width', 'height', 'EXIF:Orientation'))
                 OR (dm.source = 'ffprobe' AND dm.key IN ('width', 'height', 'ffprobe:rotation', 'duration_seconds'))))
            AS TEXT) AS display_metadata,
       -- previewNodeId: the live video proxy of an accepted PROXY_OF edge
       -- (0 for none). A .srt flight log is a PROXY_OF child too, so the
       -- child's extension must be a video one.
       CAST(coalesce((SELECT pc.id
             FROM media_edges AS pe
             JOIN media_nodes AS pc ON pc.id = pe.target_node_id
             WHERE pe.source_node_id = media_nodes.id
               AND pe.relationship_type = 'PROXY_OF'
               AND pe.is_active = 1
               AND pe.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
               AND pc.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND lower(ltrim(pc.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(sqlc.narg('preview_extensions'), '[]')))
             ORDER BY pc.id LIMIT 1), 0) AS INTEGER) AS preview_node_id
-- The inner query picks and orders the page, so the metadata subquery
-- runs only for returned rows, not for every row the sort sees. CROSS
-- JOIN keeps page as the outer loop, which keeps its order.

FROM (
SELECT media_nodes.id AS page_id
FROM media_nodes
CROSS JOIN (SELECT CAST(sqlc.narg('name_query') AS TEXT) AS name_query,
                   CAST(sqlc.narg('fts_query') AS TEXT) AS fts_query,
                   CAST(sqlc.narg('tag') AS TEXT) AS tag_query,
                   CAST(sqlc.narg('person') AS TEXT) AS person_query,
                   CAST(sqlc.narg('location') AS TEXT) AS location_query,
                   CAST(sqlc.narg('captured_from') AS INTEGER) AS captured_from,
                   CAST(sqlc.narg('captured_to') AS INTEGER) AS captured_to,
                   CAST(sqlc.narg('added_from') AS INTEGER) AS added_from,
                   CAST(sqlc.narg('added_to') AS INTEGER) AS added_to,
                   CAST(sqlc.narg('min_rating') AS INTEGER) AS min_rating,
                   CAST(sqlc.narg('min_quality') AS REAL) AS min_quality,
                   CAST(sqlc.narg('min_altitude') AS REAL) AS min_altitude,
                   CAST(sqlc.narg('max_altitude') AS REAL) AS max_altitude,
                   CAST(sqlc.narg('label') AS TEXT) AS label_query,
                   CAST(sqlc.narg('hdr') AS TEXT) AS hdr_query,
                   CAST(sqlc.narg('color_profiles') AS TEXT) AS color_profiles,
                   CAST(sqlc.narg('orientation') AS TEXT) AS orientation_query,
                   CAST(sqlc.narg('video_extensions') AS TEXT) AS video_extensions,
                   CAST(sqlc.narg('orientation_photo_extensions') AS TEXT) AS orientation_photo_extensions,
                   CAST(sqlc.narg('fps') AS TEXT) AS fps_query,
                   CAST(sqlc.arg('has_metadata_conflicts') AS BOOLEAN) AS has_metadata_conflicts,
                   CAST(sqlc.arg('edited_not_exported') AS BOOLEAN) AS edited_not_exported,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
                   CAST(sqlc.narg('smart') AS TEXT) AS smart_query,
                   CAST(sqlc.narg('transcript') AS TEXT) AS transcript_matches,
                   CAST(sqlc.narg('collection') AS INTEGER) AS collection_id,
                   CAST(sqlc.arg('hand_picked_only') AS BOOLEAN) AS hand_picked_only,
                   CAST(sqlc.narg('media_extensions') AS TEXT) AS media_extensions,
                   CAST(sqlc.narg('photo_extensions') AS TEXT) AS photo_extensions,
                   CAST(sqlc.narg('frame_kind') AS TEXT) AS frame_kind,
                   CAST(sqlc.narg('min_duration') AS INTEGER) AS min_duration,
                   CAST(sqlc.narg('max_duration') AS INTEGER) AS max_duration,
                   CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions) AS p
-- hits stays inline: sqlc cannot resolve MATCH in a CTE that a second
-- CTE reads. LIMIT -1 keeps it from being flattened.
LEFT JOIN (
    SELECT CAST(media_nodes_fts.rowid AS INTEGER) AS rid,
    CAST(media_nodes_fts.rank AS REAL) AS score
    FROM media_nodes_fts WHERE media_nodes_fts MATCH coalesce(sqlc.narg('fts_query'), '""')
    LIMIT -1 -- Prevent flattening (sqlc does not support AS MATERIALIZED).
) AS h ON h.rid = media_nodes.id
LEFT JOIN smart AS sm ON sm.sid = media_nodes.id
LEFT JOIN transcript AS th ON th.tid = media_nodes.id
WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND superseded_by IS NULL
  -- Collection membership (00085): (filter AND NOT excluded) OR included.
  -- With no collection param both item lookups match nothing. A collection
  -- with an empty stored query is hand-picked only: the filter part is off.
  AND (EXISTS (SELECT 1 FROM saved_search_items AS inc
                 WHERE inc.saved_search_id = p.collection_id
                   AND inc.node_id = media_nodes.id AND inc.mode = 'INCLUDE')
       OR (NOT p.hand_picked_only
  AND NOT EXISTS (SELECT 1 FROM saved_search_items AS exc
                 WHERE exc.saved_search_id = p.collection_id
                   AND exc.node_id = media_nodes.id AND exc.mode = 'EXCLUDE')
  -- media_types (frame_kind param) is a JSON array of photo, video, audio,
  -- timelapse, panorama; any-of semantics. A photo cannot be either end of a
  -- live FRAME_OF edge. A frame kind matches the set representative, plus its
  -- frames when requested.
  AND (p.frame_kind IS NULL OR json_array_length(p.frame_kind) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('video', 'audio'))
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.media_extensions, '[]'))))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value = 'photo')
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.photo_extensions, '[]')))
           AND NOT EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 -- Follow companion_edges and companion_nodes (00089): proposals do not fold frames.
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id OR e.target_node_id = media_nodes.id)))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND frame_file_kind(media_nodes.file_name) IN (SELECT value FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id
                      OR (e.target_node_id = media_nodes.id AND p.include_companions)))))
  AND ((p.min_duration IS NULL AND p.max_duration IS NULL)
       OR EXISTS (
           SELECT 1 FROM node_metadata d
           WHERE d.node_id = media_nodes.id AND d.source = 'ffprobe' AND d.key = 'duration_seconds'
             AND (p.min_duration IS NULL OR CAST(d.value AS REAL) >= p.min_duration)
             AND (p.max_duration IS NULL OR CAST(d.value AS REAL) <= p.max_duration)))
  -- Folds a live (ACTIVE/HIDDEN) companion (view companion_nodes) with at
  -- least one live parent; orphaned companions list normally.
  AND (p.include_companions
       OR NOT (media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                           JOIN media_nodes pn ON pn.id = comp.parent_id
                           WHERE comp.node_id = media_nodes.id
                             AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
  AND (p.smart_query IS NULL OR sm.sid IS NOT NULL)
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  -- person is a name; the sentinel char(0)||'none' (personId=none) selects
  -- nodes without a named, visible person, the "none" section of
  -- groupBy=person.
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name AND fc.hidden = 0
               WHERE np.node_id = media_nodes.id))
       OR EXISTS (
           SELECT 1 FROM node_people
           WHERE node_people.node_id = media_nodes.id
             AND node_people.person_name IN (SELECT value FROM json_each(p.person_query) WHERE value <> char(0) || 'none')))
  -- location matches a city, region, country (name or code) or named
  -- place, case-insensitively (ASCII NOCASE).
  AND (p.location_query IS NULL OR json_array_length(p.location_query) = 0
       OR EXISTS (
       SELECT 1 FROM node_locations nl
       WHERE nl.node_id = media_nodes.id
         AND EXISTS (
           SELECT 1 FROM json_each(p.location_query) AS lq
           WHERE nl.city = lq.value COLLATE NOCASE
              OR nl.admin1 = lq.value COLLATE NOCASE
              OR nl.country = lq.value COLLATE NOCASE
              OR nl.country_code = lq.value COLLATE NOCASE))
       OR EXISTS (
       SELECT 1 FROM node_places np JOIN places pl ON pl.id = np.place_id
       WHERE np.node_id = media_nodes.id
         AND pl.name IN (SELECT value FROM json_each(p.location_query))))
  -- captured range is half-open [from, to) in unix seconds; a node
  -- without a capture time never matches a range.
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
  -- rating and label are the effective values (asset_fields: a user
  -- value outranks the file's own XMP:Rating / XMP:Label).
  AND (p.min_rating IS NULL OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'rating'
         AND CAST(ef.value AS INTEGER) >= p.min_rating))
  AND (p.label_query IS NULL OR json_array_length(p.label_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'label'
         AND EXISTS (SELECT 1 FROM json_each(p.label_query) AS lb WHERE ef.value = lb.value COLLATE NOCASE)))
  AND (NOT p.has_metadata_conflicts OR EXISTS (
       SELECT 1 FROM node_metadata nm
       WHERE nm.node_id = media_nodes.id AND nm.source = 'internal'
         AND nm.key GLOB 'internal:conflict:*'))
  AND (NOT p.edited_not_exported OR (
       media_nodes.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
       AND media_nodes.superseded_by IS NULL
       AND EXISTS (
         SELECT 1 FROM catalog_annotations ca
         WHERE ca.node_id = media_nodes.id AND ca.edited_at IS NOT NULL)
       AND NOT EXISTS (
         SELECT 1 FROM media_edges xe
         JOIN media_nodes xn ON xn.id = xe.target_node_id
         WHERE xe.source_node_id = media_nodes.id
           AND xe.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM')
           AND xe.is_active = 1
           AND xe.review_state <> 'REJECTED'
           AND xn.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
           AND xn.superseded_by IS NULL)))
  -- hdr and fps match the video production fields ffprobe records
  -- (docs/schema.md "Video production fields"). fps compares at 2
  -- decimals, so 23.976 and 23.98 are the same rate.
  AND (p.hdr_query IS NULL OR json_array_length(p.hdr_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nh
       WHERE nh.node_id = media_nodes.id AND nh.source = 'ffprobe'
         AND nh.key = 'ffprobe:hdr'
         AND nh.value IN (SELECT value FROM json_each(p.hdr_query))))
  AND (p.color_profiles IS NULL OR json_array_length(p.color_profiles) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata ncp
       WHERE ncp.node_id = media_nodes.id AND ncp.source = 'internal'
         AND ncp.key = 'internal:color_profile'
         AND ncp.value IN (SELECT value FROM json_each(p.color_profiles))))
  AND (p.orientation_query IS NULL OR CASE
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.video_extensions)) THEN (
         SELECT vw > 0 AND vh > 0 AND ((p.orientation_query = 'square' AND vw = vh) OR (p.orientation_query = 'landscape' AND CASE WHEN abs(vrot % 180) = 90 THEN vh > vw ELSE vw > vh END) OR (p.orientation_query = 'portrait' AND CASE WHEN abs(vrot % 180) = 90 THEN vw > vh ELSE vh > vw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'width'), 0) AS vw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'height'), 0) AS vh, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'ffprobe:rotation'), 0) AS vrot))
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.orientation_photo_extensions)) THEN (
         SELECT iw > 0 AND ih > 0 AND iori BETWEEN 0 AND 8 AND ((p.orientation_query = 'square' AND iw = ih) OR (p.orientation_query = 'landscape' AND CASE WHEN iori >= 5 THEN ih > iw ELSE iw > ih END) OR (p.orientation_query = 'portrait' AND CASE WHEN iori >= 5 THEN iw > ih ELSE ih > iw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0) AS iori))
       ELSE 0 END)
  AND (p.fps_query IS NULL OR json_array_length(p.fps_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nf
       WHERE nf.node_id = media_nodes.id AND nf.source = 'ffprobe'
         AND nf.key = 'ffprobe:fps'
         AND EXISTS (
           SELECT 1 FROM json_each(p.fps_query) AS fq
           WHERE round(CAST(nf.value AS REAL), 2) = round(CAST(fq.value AS REAL), 2))))
  -- undescribed keeps assets with no description from any source.
  AND (p.undescribed IS NULL OR NOT EXISTS (
       SELECT 1 FROM asset_annotations aa
       WHERE aa.node_id = media_nodes.id AND aa.kind = 'description'))
  -- min_quality keeps nodes whose quality:score (0-100, written by the
  -- smart-search worker, internal/quality) is at least this; unscored
  -- nodes never match.
  AND (p.min_quality IS NULL OR EXISTS (
       SELECT 1 FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score' AND CAST(nq.value AS REAL) >= p.min_quality))
  -- min_altitude / max_altitude filter by the node's DJI track max altitude
  -- (DJISRT:MaxAltRel, falling back to DJISRT:MaxAltAbs).
  AND (p.min_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) >= p.min_altitude)
  AND (p.max_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) <= p.max_altitude)))
ORDER BY media_nodes.id DESC
LIMIT ?1 OFFSET ?2
) AS page
CROSS JOIN media_nodes ON media_nodes.id = page.page_id;

-- name: CountMediaNodes :one
-- Count of live nodes, matching ListMediaNodes' ARCHIVED/TRASHED and
-- superseded exclusions with no search applied.
SELECT COUNT(*)
FROM media_nodes
WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND superseded_by IS NULL;

-- name: CountMediaNodesSearch :one
-- Backs GET /api/v1/assets' search-aware total (q, no structural filter;
-- the plain unfiltered count is CountMediaNodes). Matches ListMediaNodes
-- by excluding ARCHIVED and superseded rows and applying the same optional
-- name_query (NULL = no search).
-- Materialize once: flattening this join makes MATCH/rank quadratic.
-- Casts expose FTS5 hidden columns to sqlc; NULL uses a valid empty phrase.
WITH
-- smart is the smart (CLIP) search result, a JSON array of [id, score]
-- pairs scored in Go (internal/smartsearch); NULL when smart is off.
smart AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS sid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS sscore
    FROM json_each(coalesce(sqlc.narg('smart'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
),
-- transcript is the spoken-word FTS hits of the same q= (a JSON array of
-- [id, score] pairs from the transcript index, with a proxy already
-- resolved to its master's hit); NULL when q is blank.
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
),
-- filtered is every node the list's filters let through, computed once.
filtered AS (
SELECT media_nodes.id AS fid
FROM media_nodes
CROSS JOIN (SELECT CAST(sqlc.narg('name_query') AS TEXT) AS name_query,
                   CAST(sqlc.narg('fts_query') AS TEXT) AS fts_query,
                   CAST(sqlc.narg('tag') AS TEXT) AS tag_query,
                   CAST(sqlc.narg('person') AS TEXT) AS person_query,
                   CAST(sqlc.narg('location') AS TEXT) AS location_query,
                   CAST(sqlc.narg('captured_from') AS INTEGER) AS captured_from,
                   CAST(sqlc.narg('captured_to') AS INTEGER) AS captured_to,
                   CAST(sqlc.narg('added_from') AS INTEGER) AS added_from,
                   CAST(sqlc.narg('added_to') AS INTEGER) AS added_to,
                   CAST(sqlc.narg('min_rating') AS INTEGER) AS min_rating,
                   CAST(sqlc.narg('min_quality') AS REAL) AS min_quality,
                   CAST(sqlc.narg('min_altitude') AS REAL) AS min_altitude,
                   CAST(sqlc.narg('max_altitude') AS REAL) AS max_altitude,
                   CAST(sqlc.narg('label') AS TEXT) AS label_query,
                   CAST(sqlc.narg('hdr') AS TEXT) AS hdr_query,
                   CAST(sqlc.narg('color_profiles') AS TEXT) AS color_profiles,
                   CAST(sqlc.narg('orientation') AS TEXT) AS orientation_query,
                   CAST(sqlc.narg('video_extensions') AS TEXT) AS video_extensions,
                   CAST(sqlc.narg('orientation_photo_extensions') AS TEXT) AS orientation_photo_extensions,
                   CAST(sqlc.narg('fps') AS TEXT) AS fps_query,
                   CAST(sqlc.arg('has_metadata_conflicts') AS BOOLEAN) AS has_metadata_conflicts,
                   CAST(sqlc.arg('edited_not_exported') AS BOOLEAN) AS edited_not_exported,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
                   CAST(sqlc.narg('smart') AS TEXT) AS smart_query,
                   CAST(sqlc.narg('transcript') AS TEXT) AS transcript_matches,
                   CAST(sqlc.narg('collection') AS INTEGER) AS collection_id,
                   CAST(sqlc.arg('hand_picked_only') AS BOOLEAN) AS hand_picked_only,
                   CAST(sqlc.narg('media_extensions') AS TEXT) AS media_extensions,
                   CAST(sqlc.narg('photo_extensions') AS TEXT) AS photo_extensions,
                   CAST(sqlc.narg('frame_kind') AS TEXT) AS frame_kind,
                   CAST(sqlc.narg('min_duration') AS INTEGER) AS min_duration,
                   CAST(sqlc.narg('max_duration') AS INTEGER) AS max_duration,
                   CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions) AS p
-- hits stays inline: sqlc cannot resolve MATCH in a CTE that a second
-- CTE reads. LIMIT -1 keeps it from being flattened.
LEFT JOIN (
    SELECT CAST(media_nodes_fts.rowid AS INTEGER) AS rid,
    CAST(media_nodes_fts.rank AS REAL) AS score
    FROM media_nodes_fts WHERE media_nodes_fts MATCH coalesce(sqlc.narg('fts_query'), '""')
    LIMIT -1 -- Prevent flattening (sqlc does not support AS MATERIALIZED).
) AS h ON h.rid = media_nodes.id
LEFT JOIN smart AS sm ON sm.sid = media_nodes.id
LEFT JOIN transcript AS th ON th.tid = media_nodes.id
WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND superseded_by IS NULL
  -- Collection membership (00085): (filter AND NOT excluded) OR included.
  -- With no collection param both item lookups match nothing. A collection
  -- with an empty stored query is hand-picked only: the filter part is off.
  AND (EXISTS (SELECT 1 FROM saved_search_items AS inc
                 WHERE inc.saved_search_id = p.collection_id
                   AND inc.node_id = media_nodes.id AND inc.mode = 'INCLUDE')
       OR (NOT p.hand_picked_only
  AND NOT EXISTS (SELECT 1 FROM saved_search_items AS exc
                 WHERE exc.saved_search_id = p.collection_id
                   AND exc.node_id = media_nodes.id AND exc.mode = 'EXCLUDE')
  -- media_types (frame_kind param) is a JSON array of photo, video, audio,
  -- timelapse, panorama; any-of semantics. A photo cannot be either end of a
  -- live FRAME_OF edge. A frame kind matches the set representative, plus its
  -- frames when requested.
  AND (p.frame_kind IS NULL OR json_array_length(p.frame_kind) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('video', 'audio'))
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.media_extensions, '[]'))))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value = 'photo')
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.photo_extensions, '[]')))
           AND NOT EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 -- Follow companion_edges and companion_nodes (00089): proposals do not fold frames.
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id OR e.target_node_id = media_nodes.id)))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND frame_file_kind(media_nodes.file_name) IN (SELECT value FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id
                      OR (e.target_node_id = media_nodes.id AND p.include_companions)))))
  AND ((p.min_duration IS NULL AND p.max_duration IS NULL)
       OR EXISTS (
           SELECT 1 FROM node_metadata d
           WHERE d.node_id = media_nodes.id AND d.source = 'ffprobe' AND d.key = 'duration_seconds'
             AND (p.min_duration IS NULL OR CAST(d.value AS REAL) >= p.min_duration)
             AND (p.max_duration IS NULL OR CAST(d.value AS REAL) <= p.max_duration)))
  -- Folds a live (ACTIVE/HIDDEN) companion (view companion_nodes) with at
  -- least one live parent; orphaned companions list normally.
  AND (p.include_companions
       OR NOT (media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                           JOIN media_nodes pn ON pn.id = comp.parent_id
                           WHERE comp.node_id = media_nodes.id
                             AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
  AND (p.smart_query IS NULL OR sm.sid IS NOT NULL)
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  -- person is a name; the sentinel char(0)||'none' (personId=none) selects
  -- nodes without a named, visible person, the "none" section of
  -- groupBy=person.
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name AND fc.hidden = 0
               WHERE np.node_id = media_nodes.id))
       OR EXISTS (
           SELECT 1 FROM node_people
           WHERE node_people.node_id = media_nodes.id
             AND node_people.person_name IN (SELECT value FROM json_each(p.person_query) WHERE value <> char(0) || 'none')))
  -- location matches a city, region, country (name or code) or named
  -- place, case-insensitively (ASCII NOCASE).
  AND (p.location_query IS NULL OR json_array_length(p.location_query) = 0
       OR EXISTS (
       SELECT 1 FROM node_locations nl
       WHERE nl.node_id = media_nodes.id
         AND EXISTS (
           SELECT 1 FROM json_each(p.location_query) AS lq
           WHERE nl.city = lq.value COLLATE NOCASE
              OR nl.admin1 = lq.value COLLATE NOCASE
              OR nl.country = lq.value COLLATE NOCASE
              OR nl.country_code = lq.value COLLATE NOCASE))
       OR EXISTS (
       SELECT 1 FROM node_places np JOIN places pl ON pl.id = np.place_id
       WHERE np.node_id = media_nodes.id
         AND pl.name IN (SELECT value FROM json_each(p.location_query))))
  -- captured range is half-open [from, to) in unix seconds; a node
  -- without a capture time never matches a range.
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
  -- rating and label are the effective values (asset_fields: a user
  -- value outranks the file's own XMP:Rating / XMP:Label).
  AND (p.min_rating IS NULL OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'rating'
         AND CAST(ef.value AS INTEGER) >= p.min_rating))
  AND (p.label_query IS NULL OR json_array_length(p.label_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'label'
         AND EXISTS (SELECT 1 FROM json_each(p.label_query) AS lb WHERE ef.value = lb.value COLLATE NOCASE)))
  AND (NOT p.has_metadata_conflicts OR EXISTS (
       SELECT 1 FROM node_metadata nm
       WHERE nm.node_id = media_nodes.id AND nm.source = 'internal'
         AND nm.key GLOB 'internal:conflict:*'))
  AND (NOT p.edited_not_exported OR (
       media_nodes.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
       AND media_nodes.superseded_by IS NULL
       AND EXISTS (
         SELECT 1 FROM catalog_annotations ca
         WHERE ca.node_id = media_nodes.id AND ca.edited_at IS NOT NULL)
       AND NOT EXISTS (
         SELECT 1 FROM media_edges xe
         JOIN media_nodes xn ON xn.id = xe.target_node_id
         WHERE xe.source_node_id = media_nodes.id
           AND xe.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM')
           AND xe.is_active = 1
           AND xe.review_state <> 'REJECTED'
           AND xn.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
           AND xn.superseded_by IS NULL)))
  -- hdr and fps match the video production fields ffprobe records
  -- (docs/schema.md "Video production fields"). fps compares at 2
  -- decimals, so 23.976 and 23.98 are the same rate.
  AND (p.hdr_query IS NULL OR json_array_length(p.hdr_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nh
       WHERE nh.node_id = media_nodes.id AND nh.source = 'ffprobe'
         AND nh.key = 'ffprobe:hdr'
         AND nh.value IN (SELECT value FROM json_each(p.hdr_query))))
  AND (p.color_profiles IS NULL OR json_array_length(p.color_profiles) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata ncp
       WHERE ncp.node_id = media_nodes.id AND ncp.source = 'internal'
         AND ncp.key = 'internal:color_profile'
         AND ncp.value IN (SELECT value FROM json_each(p.color_profiles))))
  AND (p.orientation_query IS NULL OR CASE
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.video_extensions)) THEN (
         SELECT vw > 0 AND vh > 0 AND ((p.orientation_query = 'square' AND vw = vh) OR (p.orientation_query = 'landscape' AND CASE WHEN abs(vrot % 180) = 90 THEN vh > vw ELSE vw > vh END) OR (p.orientation_query = 'portrait' AND CASE WHEN abs(vrot % 180) = 90 THEN vw > vh ELSE vh > vw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'width'), 0) AS vw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'height'), 0) AS vh, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'ffprobe:rotation'), 0) AS vrot))
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.orientation_photo_extensions)) THEN (
         SELECT iw > 0 AND ih > 0 AND iori BETWEEN 0 AND 8 AND ((p.orientation_query = 'square' AND iw = ih) OR (p.orientation_query = 'landscape' AND CASE WHEN iori >= 5 THEN ih > iw ELSE iw > ih END) OR (p.orientation_query = 'portrait' AND CASE WHEN iori >= 5 THEN iw > ih ELSE ih > iw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0) AS iori))
       ELSE 0 END)
  AND (p.fps_query IS NULL OR json_array_length(p.fps_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nf
       WHERE nf.node_id = media_nodes.id AND nf.source = 'ffprobe'
         AND nf.key = 'ffprobe:fps'
         AND EXISTS (
           SELECT 1 FROM json_each(p.fps_query) AS fq
           WHERE round(CAST(nf.value AS REAL), 2) = round(CAST(fq.value AS REAL), 2))))
  -- undescribed keeps assets with no description from any source.
  AND (p.undescribed IS NULL OR NOT EXISTS (
       SELECT 1 FROM asset_annotations aa
       WHERE aa.node_id = media_nodes.id AND aa.kind = 'description'))
  -- min_quality keeps nodes whose quality:score (0-100, written by the
  -- smart-search worker, internal/quality) is at least this; unscored
  -- nodes never match.
  AND (p.min_quality IS NULL OR EXISTS (
       SELECT 1 FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score' AND CAST(nq.value AS REAL) >= p.min_quality))
  -- min_altitude / max_altitude filter by the node's DJI track max altitude
  -- (DJISRT:MaxAltRel, falling back to DJISRT:MaxAltAbs).
  AND (p.min_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) >= p.min_altitude)
  AND (p.max_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) <= p.max_altitude)))
LIMIT -1
)
SELECT COUNT(*) FROM filtered AS f
-- Version stacks (docs/schema.md): with stack on, only the roots of the
-- filtered set are rows. A node with a version parent in that set is folded.
-- EXISTS, not IN: SQLite answers an IN over the CTE by running the filters a
-- second time, while EXISTS indexes the one materialized copy.
WHERE NOT CAST(sqlc.arg('stack') AS BOOLEAN)
   OR NOT EXISTS (SELECT 1 FROM version_edges AS ve
                  WHERE ve.node_id = f.fid
                    AND EXISTS (SELECT 1 FROM filtered AS pf WHERE pf.fid = ve.parent_id));

-- name: CountMediaNodesSearchUnstacked :one
-- Unstacked variant of CountMediaNodesSearch (stack=false): avoids materializing
-- the filtered CTE when version folding is off.
-- Backs GET /api/v1/assets' search-aware total (q, no structural filter;
-- the plain unfiltered count is CountMediaNodes). Matches ListMediaNodes
-- by excluding ARCHIVED and superseded rows and applying the same optional
-- name_query (NULL = no search).
-- Materialize once: flattening this join makes MATCH/rank quadratic.
-- Casts expose FTS5 hidden columns to sqlc; NULL uses a valid empty phrase.
WITH
-- smart is the smart (CLIP) search result, a JSON array of [id, score]
-- pairs scored in Go (internal/smartsearch); NULL when smart is off.
smart AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS sid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS sscore
    FROM json_each(coalesce(sqlc.narg('smart'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
),
-- transcript is the spoken-word FTS hits of the same q= (a JSON array of
-- [id, score] pairs from the transcript index, with a proxy already
-- resolved to its master's hit); NULL when q is blank.
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1 -- Materialize once, like hits.
)
SELECT COUNT(*)
FROM media_nodes
CROSS JOIN (SELECT CAST(sqlc.narg('name_query') AS TEXT) AS name_query,
                   CAST(sqlc.narg('fts_query') AS TEXT) AS fts_query,
                   CAST(sqlc.narg('tag') AS TEXT) AS tag_query,
                   CAST(sqlc.narg('person') AS TEXT) AS person_query,
                   CAST(sqlc.narg('location') AS TEXT) AS location_query,
                   CAST(sqlc.narg('captured_from') AS INTEGER) AS captured_from,
                   CAST(sqlc.narg('captured_to') AS INTEGER) AS captured_to,
                   CAST(sqlc.narg('added_from') AS INTEGER) AS added_from,
                   CAST(sqlc.narg('added_to') AS INTEGER) AS added_to,
                   CAST(sqlc.narg('min_rating') AS INTEGER) AS min_rating,
                   CAST(sqlc.narg('min_quality') AS REAL) AS min_quality,
                   CAST(sqlc.narg('min_altitude') AS REAL) AS min_altitude,
                   CAST(sqlc.narg('max_altitude') AS REAL) AS max_altitude,
                   CAST(sqlc.narg('label') AS TEXT) AS label_query,
                   CAST(sqlc.narg('hdr') AS TEXT) AS hdr_query,
                   CAST(sqlc.narg('color_profiles') AS TEXT) AS color_profiles,
                   CAST(sqlc.narg('orientation') AS TEXT) AS orientation_query,
                   CAST(sqlc.narg('video_extensions') AS TEXT) AS video_extensions,
                   CAST(sqlc.narg('orientation_photo_extensions') AS TEXT) AS orientation_photo_extensions,
                   CAST(sqlc.narg('fps') AS TEXT) AS fps_query,
                   CAST(sqlc.arg('has_metadata_conflicts') AS BOOLEAN) AS has_metadata_conflicts,
                   CAST(sqlc.arg('edited_not_exported') AS BOOLEAN) AS edited_not_exported,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
                   CAST(sqlc.narg('smart') AS TEXT) AS smart_query,
                   CAST(sqlc.narg('transcript') AS TEXT) AS transcript_matches,
                   CAST(sqlc.narg('collection') AS INTEGER) AS collection_id,
                   CAST(sqlc.arg('hand_picked_only') AS BOOLEAN) AS hand_picked_only,
                   CAST(sqlc.narg('media_extensions') AS TEXT) AS media_extensions,
                   CAST(sqlc.narg('photo_extensions') AS TEXT) AS photo_extensions,
                   CAST(sqlc.narg('frame_kind') AS TEXT) AS frame_kind,
                   CAST(sqlc.narg('min_duration') AS INTEGER) AS min_duration,
                   CAST(sqlc.narg('max_duration') AS INTEGER) AS max_duration,
                   CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions) AS p
-- hits stays inline: sqlc cannot resolve MATCH in a CTE that a second
-- CTE reads. LIMIT -1 keeps it from being flattened.
LEFT JOIN (
    SELECT CAST(media_nodes_fts.rowid AS INTEGER) AS rid,
    CAST(media_nodes_fts.rank AS REAL) AS score
    FROM media_nodes_fts WHERE media_nodes_fts MATCH coalesce(sqlc.narg('fts_query'), '""')
    LIMIT -1 -- Prevent flattening (sqlc does not support AS MATERIALIZED).
) AS h ON h.rid = media_nodes.id
LEFT JOIN smart AS sm ON sm.sid = media_nodes.id
LEFT JOIN transcript AS th ON th.tid = media_nodes.id
WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND superseded_by IS NULL
  -- Collection membership (00085): (filter AND NOT excluded) OR included.
  -- With no collection param both item lookups match nothing. A collection
  -- with an empty stored query is hand-picked only: the filter part is off.
  AND (EXISTS (SELECT 1 FROM saved_search_items AS inc
                 WHERE inc.saved_search_id = p.collection_id
                   AND inc.node_id = media_nodes.id AND inc.mode = 'INCLUDE')
       OR (NOT p.hand_picked_only
  AND NOT EXISTS (SELECT 1 FROM saved_search_items AS exc
                 WHERE exc.saved_search_id = p.collection_id
                   AND exc.node_id = media_nodes.id AND exc.mode = 'EXCLUDE')
  -- media_types (frame_kind param) is a JSON array of photo, video, audio,
  -- timelapse, panorama; any-of semantics. A photo cannot be either end of a
  -- live FRAME_OF edge. A frame kind matches the set representative, plus its
  -- frames when requested.
  AND (p.frame_kind IS NULL OR json_array_length(p.frame_kind) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('video', 'audio'))
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.media_extensions, '[]'))))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value = 'photo')
           AND lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(coalesce(p.photo_extensions, '[]')))
           AND NOT EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 -- Follow companion_edges and companion_nodes (00089): proposals do not fold frames.
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id OR e.target_node_id = media_nodes.id)))
       OR (EXISTS (SELECT 1 FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND frame_file_kind(media_nodes.file_name) IN (SELECT value FROM json_each(p.frame_kind) WHERE value IN ('timelapse', 'panorama'))
           AND EXISTS (
               SELECT 1 FROM media_edges e
               WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                 AND (e.source_node_id = media_nodes.id
                      OR (e.target_node_id = media_nodes.id AND p.include_companions)))))
  AND ((p.min_duration IS NULL AND p.max_duration IS NULL)
       OR EXISTS (
           SELECT 1 FROM node_metadata d
           WHERE d.node_id = media_nodes.id AND d.source = 'ffprobe' AND d.key = 'duration_seconds'
             AND (p.min_duration IS NULL OR CAST(d.value AS REAL) >= p.min_duration)
             AND (p.max_duration IS NULL OR CAST(d.value AS REAL) <= p.max_duration)))
  -- Folds a live (ACTIVE/HIDDEN) companion (view companion_nodes) with at
  -- least one live parent; orphaned companions list normally.
  AND (p.include_companions
       OR NOT (media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                           JOIN media_nodes pn ON pn.id = comp.parent_id
                           WHERE comp.node_id = media_nodes.id
                             AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
  AND (p.smart_query IS NULL OR sm.sid IS NOT NULL)
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  -- person is a name; the sentinel char(0)||'none' (personId=none) selects
  -- nodes without a named, visible person, the "none" section of
  -- groupBy=person.
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name AND fc.hidden = 0
               WHERE np.node_id = media_nodes.id))
       OR EXISTS (
           SELECT 1 FROM node_people
           WHERE node_people.node_id = media_nodes.id
             AND node_people.person_name IN (SELECT value FROM json_each(p.person_query) WHERE value <> char(0) || 'none')))
  -- location matches a city, region, country (name or code) or named
  -- place, case-insensitively (ASCII NOCASE).
  AND (p.location_query IS NULL OR json_array_length(p.location_query) = 0
       OR EXISTS (
       SELECT 1 FROM node_locations nl
       WHERE nl.node_id = media_nodes.id
         AND EXISTS (
           SELECT 1 FROM json_each(p.location_query) AS lq
           WHERE nl.city = lq.value COLLATE NOCASE
              OR nl.admin1 = lq.value COLLATE NOCASE
              OR nl.country = lq.value COLLATE NOCASE
              OR nl.country_code = lq.value COLLATE NOCASE))
       OR EXISTS (
       SELECT 1 FROM node_places np JOIN places pl ON pl.id = np.place_id
       WHERE np.node_id = media_nodes.id
         AND pl.name IN (SELECT value FROM json_each(p.location_query))))
  -- captured range is half-open [from, to) in unix seconds; a node
  -- without a capture time never matches a range.
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
  -- rating and label are the effective values (asset_fields: a user
  -- value outranks the file's own XMP:Rating / XMP:Label).
  AND (p.min_rating IS NULL OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'rating'
         AND CAST(ef.value AS INTEGER) >= p.min_rating))
  AND (p.label_query IS NULL OR json_array_length(p.label_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'label'
         AND EXISTS (SELECT 1 FROM json_each(p.label_query) AS lb WHERE ef.value = lb.value COLLATE NOCASE)))
  AND (NOT p.has_metadata_conflicts OR EXISTS (
       SELECT 1 FROM node_metadata nm
       WHERE nm.node_id = media_nodes.id AND nm.source = 'internal'
         AND nm.key GLOB 'internal:conflict:*'))
  AND (NOT p.edited_not_exported OR (
       media_nodes.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
       AND media_nodes.superseded_by IS NULL
       AND EXISTS (
         SELECT 1 FROM catalog_annotations ca
         WHERE ca.node_id = media_nodes.id AND ca.edited_at IS NOT NULL)
       AND NOT EXISTS (
         SELECT 1 FROM media_edges xe
         JOIN media_nodes xn ON xn.id = xe.target_node_id
         WHERE xe.source_node_id = media_nodes.id
           AND xe.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM')
           AND xe.is_active = 1
           AND xe.review_state <> 'REJECTED'
           AND xn.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
           AND xn.superseded_by IS NULL)))
  -- hdr and fps match the video production fields ffprobe records
  -- (docs/schema.md "Video production fields"). fps compares at 2
  -- decimals, so 23.976 and 23.98 are the same rate.
  AND (p.hdr_query IS NULL OR json_array_length(p.hdr_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nh
       WHERE nh.node_id = media_nodes.id AND nh.source = 'ffprobe'
         AND nh.key = 'ffprobe:hdr'
         AND nh.value IN (SELECT value FROM json_each(p.hdr_query))))
  AND (p.color_profiles IS NULL OR json_array_length(p.color_profiles) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata ncp
       WHERE ncp.node_id = media_nodes.id AND ncp.source = 'internal'
         AND ncp.key = 'internal:color_profile'
         AND ncp.value IN (SELECT value FROM json_each(p.color_profiles))))
  AND (p.orientation_query IS NULL OR CASE
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.video_extensions)) THEN (
         SELECT vw > 0 AND vh > 0 AND ((p.orientation_query = 'square' AND vw = vh) OR (p.orientation_query = 'landscape' AND CASE WHEN abs(vrot % 180) = 90 THEN vh > vw ELSE vw > vh END) OR (p.orientation_query = 'portrait' AND CASE WHEN abs(vrot % 180) = 90 THEN vw > vh ELSE vh > vw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'width'), 0) AS vw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'height'), 0) AS vh, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'ffprobe' AND m.key = 'ffprobe:rotation'), 0) AS vrot))
       WHEN lower(ltrim(media_nodes.file_ext, '.')) IN (SELECT value FROM json_each(p.orientation_photo_extensions)) THEN (
         SELECT iw > 0 AND ih > 0 AND iori BETWEEN 0 AND 8 AND ((p.orientation_query = 'square' AND iw = ih) OR (p.orientation_query = 'landscape' AND CASE WHEN iori >= 5 THEN ih > iw ELSE iw > ih END) OR (p.orientation_query = 'portrait' AND CASE WHEN iori >= 5 THEN iw > ih ELSE ih > iw END))
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0) AS iori))
       ELSE 0 END)
  AND (p.fps_query IS NULL OR json_array_length(p.fps_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nf
       WHERE nf.node_id = media_nodes.id AND nf.source = 'ffprobe'
         AND nf.key = 'ffprobe:fps'
         AND EXISTS (
           SELECT 1 FROM json_each(p.fps_query) AS fq
           WHERE round(CAST(nf.value AS REAL), 2) = round(CAST(fq.value AS REAL), 2))))
  -- undescribed keeps assets with no description from any source.
  AND (p.undescribed IS NULL OR NOT EXISTS (
       SELECT 1 FROM asset_annotations aa
       WHERE aa.node_id = media_nodes.id AND aa.kind = 'description'))
  -- min_quality keeps nodes whose quality:score (0-100, written by the
  -- smart-search worker, internal/quality) is at least this; unscored
  -- nodes never match.
  AND (p.min_quality IS NULL OR EXISTS (
       SELECT 1 FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score' AND CAST(nq.value AS REAL) >= p.min_quality))
  -- min_altitude / max_altitude filter by the node's DJI track max altitude
  -- (DJISRT:MaxAltRel, falling back to DJISRT:MaxAltAbs).
  AND (p.min_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) >= p.min_altitude)
  AND (p.max_altitude IS NULL OR COALESCE(
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltRel'),
       (SELECT CAST(na.value AS REAL) FROM node_metadata na
        WHERE na.node_id = media_nodes.id AND na.source = 'internal' AND na.key = 'DJISRT:MaxAltAbs')) <= p.max_altitude)));
