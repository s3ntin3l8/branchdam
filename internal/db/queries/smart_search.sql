-- Smart (CLIP) search: the id-only variants of the asset list filters
-- (GET /api/v1/assets with smart= and another filter scores only these
-- ids), the scan worker's candidates and bookkeeping, and the frame vectors.
-- See internal/smartsearch and docs/smart-search.md.

-- name: ListMediaNodeIDsSearch :many
-- Ids ListMediaNodes would list (same WHERE, no smart filter): smart
-- search scores only these when q, tag, person or location is set.
-- Materialize once: flattening this join makes MATCH/rank quadratic.
-- Casts expose FTS5 hidden columns to sqlc; NULL uses a valid empty phrase.
WITH
-- transcript is the spoken-word FTS hits of the same q=, as [id, score]
-- pairs (a proxy already resolved to its master); NULL when q is blank.
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1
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
                   CAST(sqlc.arg('final_only') AS BOOLEAN) AS final_only,
                   CAST(sqlc.narg('pick') AS TEXT) AS pick_query,
                   CAST(sqlc.narg('origin') AS TEXT) AS origin_query,
                   CAST(sqlc.narg('device') AS TEXT) AS device_query,
                   CAST(sqlc.narg('published') AS TEXT) AS published_query,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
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
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name COLLATE NOCASE
                AND fc.person_name = np.person_name AND fc.hidden = 0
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
  -- The capture-range, rating and label filters, as in the list queries
  -- (media_nodes.sql).
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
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
  -- final_only keeps finished films (the finals table).
  AND (NOT p.final_only OR EXISTS (SELECT 1 FROM finals f WHERE f.node_id = media_nodes.id))
  -- pick is the effective pick field (user > catalog > assistant > embedded).
  AND (p.pick_query IS NULL OR json_array_length(p.pick_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'pick'
         AND ef.value IN (SELECT value FROM json_each(p.pick_query))))
  -- origin and device: where the node's file came from (node_origins).
  AND (p.origin_query IS NULL OR json_array_length(p.origin_query) = 0 OR EXISTS (
       SELECT 1 FROM node_origins o
       WHERE o.node_id = media_nodes.id
         AND o.kind IN (SELECT value FROM json_each(p.origin_query))))
  AND (p.device_query IS NULL OR json_array_length(p.device_query) = 0 OR EXISTS (
       SELECT 1 FROM node_origins od
       WHERE od.node_id = media_nodes.id
         AND od.agent_id IN (SELECT value FROM json_each(p.device_query))))
  -- published: the file's publish state (v_publish_state); no row is 'no'.
  AND (p.published_query IS NULL OR json_array_length(p.published_query) = 0
       OR COALESCE((SELECT vps.state FROM v_publish_state vps WHERE vps.node_id = media_nodes.id), 'no')
          IN (SELECT value FROM json_each(p.published_query)))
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
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE(NULLIF((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0), (SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'internal' AND m.key = 'internal:container_orientation'), 0) AS iori))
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
SELECT f.fid FROM filtered AS f
-- Version stacks (docs/schema.md): with stack on, only the roots of the
-- filtered set are rows. A node with a version parent in that set is folded.
-- EXISTS, not IN: SQLite answers an IN over the CTE by running the filters a
-- second time, while EXISTS indexes the one materialized copy.
WHERE NOT CAST(sqlc.arg('stack') AS BOOLEAN)
   OR NOT EXISTS (SELECT 1 FROM version_edges AS ve
                  WHERE ve.node_id = f.fid
                    AND EXISTS (SELECT 1 FROM filtered AS pf WHERE pf.fid = ve.parent_id))
ORDER BY f.fid;

-- name: ListMediaNodeIDsSearchUnstacked :many
-- Unstacked variant of ListMediaNodeIDsSearch (stack=false): avoids
-- materializing the filtered CTE when version folding is off.
WITH
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1
)
SELECT media_nodes.id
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
                   CAST(sqlc.arg('final_only') AS BOOLEAN) AS final_only,
                   CAST(sqlc.narg('pick') AS TEXT) AS pick_query,
                   CAST(sqlc.narg('origin') AS TEXT) AS origin_query,
                   CAST(sqlc.narg('device') AS TEXT) AS device_query,
                   CAST(sqlc.narg('published') AS TEXT) AS published_query,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
                   CAST(sqlc.narg('transcript') AS TEXT) AS transcript_matches,
                   CAST(sqlc.narg('collection') AS INTEGER) AS collection_id,
                   CAST(sqlc.arg('hand_picked_only') AS BOOLEAN) AS hand_picked_only,
                   CAST(sqlc.narg('media_extensions') AS TEXT) AS media_extensions,
                   CAST(sqlc.narg('photo_extensions') AS TEXT) AS photo_extensions,
                   CAST(sqlc.narg('frame_kind') AS TEXT) AS frame_kind,
                   CAST(sqlc.narg('min_duration') AS INTEGER) AS min_duration,
                   CAST(sqlc.narg('max_duration') AS INTEGER) AS max_duration,
                   CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions) AS p
LEFT JOIN (
    SELECT CAST(media_nodes_fts.rowid AS INTEGER) AS rid,
    CAST(media_nodes_fts.rank AS REAL) AS score
    FROM media_nodes_fts WHERE media_nodes_fts MATCH coalesce(sqlc.narg('fts_query'), '""')
    LIMIT -1
) AS h ON h.rid = media_nodes.id
LEFT JOIN transcript AS th ON th.tid = media_nodes.id
WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND superseded_by IS NULL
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
  AND (p.include_companions
       OR NOT (media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                           JOIN media_nodes pn ON pn.id = comp.parent_id
                           WHERE comp.node_id = media_nodes.id
                             AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name COLLATE NOCASE
                AND fc.person_name = np.person_name AND fc.hidden = 0
               WHERE np.node_id = media_nodes.id))
       OR EXISTS (
           SELECT 1 FROM node_people
           WHERE node_people.node_id = media_nodes.id
             AND node_people.person_name IN (SELECT value FROM json_each(p.person_query) WHERE value <> char(0) || 'none')))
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
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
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
  -- final_only keeps finished films (the finals table).
  AND (NOT p.final_only OR EXISTS (SELECT 1 FROM finals f WHERE f.node_id = media_nodes.id))
  -- pick is the effective pick field (user > catalog > assistant > embedded).
  AND (p.pick_query IS NULL OR json_array_length(p.pick_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'pick'
         AND ef.value IN (SELECT value FROM json_each(p.pick_query))))
  -- origin and device: where the node's file came from (node_origins).
  AND (p.origin_query IS NULL OR json_array_length(p.origin_query) = 0 OR EXISTS (
       SELECT 1 FROM node_origins o
       WHERE o.node_id = media_nodes.id
         AND o.kind IN (SELECT value FROM json_each(p.origin_query))))
  AND (p.device_query IS NULL OR json_array_length(p.device_query) = 0 OR EXISTS (
       SELECT 1 FROM node_origins od
       WHERE od.node_id = media_nodes.id
         AND od.agent_id IN (SELECT value FROM json_each(p.device_query))))
  -- published: the file's publish state (v_publish_state); no row is 'no'.
  AND (p.published_query IS NULL OR json_array_length(p.published_query) = 0
       OR COALESCE((SELECT vps.state FROM v_publish_state vps WHERE vps.node_id = media_nodes.id), 'no')
          IN (SELECT value FROM json_each(p.published_query)))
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
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE(NULLIF((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0), (SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'internal' AND m.key = 'internal:container_orientation'), 0) AS iori))
       ELSE 0 END)
  AND (p.fps_query IS NULL OR json_array_length(p.fps_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nf
       WHERE nf.node_id = media_nodes.id AND nf.source = 'ffprobe'
         AND nf.key = 'ffprobe:fps'
         AND EXISTS (
           SELECT 1 FROM json_each(p.fps_query) AS fq
           WHERE round(CAST(nf.value AS REAL), 2) = round(CAST(fq.value AS REAL), 2))))
  AND (p.undescribed IS NULL OR NOT EXISTS (
       SELECT 1 FROM asset_annotations aa
       WHERE aa.node_id = media_nodes.id AND aa.kind = 'description'))
  AND (p.min_quality IS NULL OR EXISTS (
       SELECT 1 FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score' AND CAST(nq.value AS REAL) >= p.min_quality))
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
ORDER BY media_nodes.id;

-- name: ListMediaNodeIDsFiltered :many
-- Ids ListMediaNodesFiltered would list (same WHERE, no smart filter).
-- Materialize once: flattening this join makes MATCH/rank quadratic.
-- Casts expose FTS5 hidden columns to sqlc; NULL uses a valid empty phrase.
WITH
-- transcript is the spoken-word FTS hits of the same q=, as [id, score]
-- pairs (a proxy already resolved to its master); NULL when q is blank.
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1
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
                   CAST(sqlc.arg('final_only') AS BOOLEAN) AS final_only,
                   CAST(sqlc.narg('pick') AS TEXT) AS pick_query,
                   CAST(sqlc.narg('origin') AS TEXT) AS origin_query,
                   CAST(sqlc.narg('device') AS TEXT) AS device_query,
                   CAST(sqlc.narg('published') AS TEXT) AS published_query,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
                   CAST(sqlc.narg('transcript') AS TEXT) AS transcript_matches,
                   CAST(sqlc.narg('collection') AS INTEGER) AS collection_id,
                   CAST(sqlc.arg('hand_picked_only') AS BOOLEAN) AS hand_picked_only,
                   CAST(sqlc.narg('lifecycle_state') AS TEXT) AS lifecycle_state_filter,
                   CAST(sqlc.narg('camera_make') AS TEXT) AS camera_make_filter,
                   CAST(sqlc.narg('camera_model') AS TEXT) AS camera_model_filter,
                   CAST(sqlc.narg('graph_status') AS TEXT) AS graph_status_filter,
                   CAST(sqlc.narg('storage_location_id') AS TEXT) AS storage_location_id_filter,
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
LEFT JOIN transcript AS th ON th.tid = media_nodes.id
-- Comparison before IS NULL in each clause (not the reverse) is load-bearing:
-- sqlc's SQLite type inference only picks up the column's own (nullable)
-- type off the `col = sqlc.narg(...)` comparison; leading with `IS NULL`
-- makes it fall back to interface{} for every param.
-- No lifecycle_state means every state but ARCHIVED and TRASHED, like the
-- unfiltered path; those two are listed only when asked for by name.
-- Purged trash (migration 00068) is gone for good and never listed.
WHERE NOT EXISTS (SELECT 1 FROM node_purges AS np WHERE np.node_id = media_nodes.id)
  AND media_nodes.superseded_by IS NULL
  -- Collection membership (00085): (filter AND NOT excluded) OR included.
  -- With no collection param both item lookups match nothing. A collection
  -- with an empty stored query is hand-picked only: the filter part is off.
  -- An included node bypasses the filters, but not the lifecycle rule:
  -- ARCHIVED and TRASHED are listed only when lifecycle_state names them.
  AND ((EXISTS (SELECT 1 FROM saved_search_items AS inc
                 WHERE inc.saved_search_id = p.collection_id
                   AND inc.node_id = media_nodes.id AND inc.mode = 'INCLUDE')
        AND (media_nodes.lifecycle_state IN (SELECT value FROM json_each(coalesce(p.lifecycle_state_filter, '[]')))
             OR media_nodes.lifecycle_state NOT IN ('ARCHIVED','TRASHED')))
       OR (NOT p.hand_picked_only
  AND NOT EXISTS (SELECT 1 FROM saved_search_items AS exc
                 WHERE exc.saved_search_id = p.collection_id
                   AND exc.node_id = media_nodes.id AND exc.mode = 'EXCLUDE')
  AND (CASE WHEN p.lifecycle_state_filter IS NULL OR json_array_length(p.lifecycle_state_filter) = 0
            THEN media_nodes.lifecycle_state NOT IN ('ARCHIVED','TRASHED')
            ELSE media_nodes.lifecycle_state IN (SELECT value FROM json_each(p.lifecycle_state_filter))
       END)
  AND (p.camera_make_filter IS NULL OR json_array_length(p.camera_make_filter) = 0
       OR media_nodes.camera_make IN (SELECT value FROM json_each(p.camera_make_filter)))
  AND (p.camera_model_filter IS NULL OR json_array_length(p.camera_model_filter) = 0
       OR media_nodes.camera_model IN (SELECT value FROM json_each(p.camera_model_filter)))
  AND (p.graph_status_filter IS NULL OR json_array_length(p.graph_status_filter) = 0
       OR media_nodes.graph_status IN (SELECT value FROM json_each(p.graph_status_filter)))
  AND (p.storage_location_id_filter IS NULL OR json_array_length(p.storage_location_id_filter) = 0
       OR media_nodes.storage_location_id IN (SELECT value FROM json_each(p.storage_location_id_filter)))
  AND (media_nodes.uploaded_by_user_id = sqlc.narg('uploaded_by_user_id') OR sqlc.narg('uploaded_by_user_id') IS NULL)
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
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name COLLATE NOCASE
                AND fc.person_name = np.person_name AND fc.hidden = 0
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
  -- The capture-range, rating and label filters, as in the list queries
  -- (media_nodes.sql).
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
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
  -- final_only keeps finished films (the finals table).
  AND (NOT p.final_only OR EXISTS (SELECT 1 FROM finals f WHERE f.node_id = media_nodes.id))
  -- pick is the effective pick field (user > catalog > assistant > embedded).
  AND (p.pick_query IS NULL OR json_array_length(p.pick_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'pick'
         AND ef.value IN (SELECT value FROM json_each(p.pick_query))))
  -- origin and device: where the node's file came from (node_origins).
  AND (p.origin_query IS NULL OR json_array_length(p.origin_query) = 0 OR EXISTS (
       SELECT 1 FROM node_origins o
       WHERE o.node_id = media_nodes.id
         AND o.kind IN (SELECT value FROM json_each(p.origin_query))))
  AND (p.device_query IS NULL OR json_array_length(p.device_query) = 0 OR EXISTS (
       SELECT 1 FROM node_origins od
       WHERE od.node_id = media_nodes.id
         AND od.agent_id IN (SELECT value FROM json_each(p.device_query))))
  -- published: the file's publish state (v_publish_state); no row is 'no'.
  AND (p.published_query IS NULL OR json_array_length(p.published_query) = 0
       OR COALESCE((SELECT vps.state FROM v_publish_state vps WHERE vps.node_id = media_nodes.id), 'no')
          IN (SELECT value FROM json_each(p.published_query)))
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
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE(NULLIF((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0), (SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'internal' AND m.key = 'internal:container_orientation'), 0) AS iori))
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
SELECT f.fid FROM filtered AS f
-- Version stacks (docs/schema.md): with stack on, only the roots of the
-- filtered set are rows. A node with a version parent in that set is folded.
-- EXISTS, not IN: SQLite answers an IN over the CTE by running the filters a
-- second time, while EXISTS indexes the one materialized copy.
WHERE NOT CAST(sqlc.arg('stack') AS BOOLEAN)
   OR NOT EXISTS (SELECT 1 FROM version_edges AS ve
                  WHERE ve.node_id = f.fid
                    AND EXISTS (SELECT 1 FROM filtered AS pf WHERE pf.fid = ve.parent_id))
ORDER BY f.fid;

-- name: ListMediaNodeIDsFilteredUnstacked :many
-- Unstacked variant of ListMediaNodeIDsFiltered (stack=false): avoids
-- materializing the filtered CTE when version folding is off.
WITH
transcript AS (
    SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER) AS tid,
           CAST(json_extract(j.value, '$[1]') AS REAL) AS tscore
    FROM json_each(coalesce(sqlc.narg('transcript'), '[]')) AS j
    LIMIT -1
)
SELECT media_nodes.id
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
                   CAST(sqlc.arg('final_only') AS BOOLEAN) AS final_only,
                   CAST(sqlc.narg('pick') AS TEXT) AS pick_query,
                   CAST(sqlc.narg('origin') AS TEXT) AS origin_query,
                   CAST(sqlc.narg('device') AS TEXT) AS device_query,
                   CAST(sqlc.narg('published') AS TEXT) AS published_query,
                   CAST(sqlc.narg('undescribed') AS INTEGER) AS undescribed,
                   CAST(sqlc.narg('transcript') AS TEXT) AS transcript_matches,
                   CAST(sqlc.narg('collection') AS INTEGER) AS collection_id,
                   CAST(sqlc.arg('hand_picked_only') AS BOOLEAN) AS hand_picked_only,
                   CAST(sqlc.narg('lifecycle_state') AS TEXT) AS lifecycle_state_filter,
                   CAST(sqlc.narg('camera_make') AS TEXT) AS camera_make_filter,
                   CAST(sqlc.narg('camera_model') AS TEXT) AS camera_model_filter,
                   CAST(sqlc.narg('graph_status') AS TEXT) AS graph_status_filter,
                   CAST(sqlc.narg('storage_location_id') AS TEXT) AS storage_location_id_filter,
                   CAST(sqlc.narg('media_extensions') AS TEXT) AS media_extensions,
                   CAST(sqlc.narg('photo_extensions') AS TEXT) AS photo_extensions,
                   CAST(sqlc.narg('frame_kind') AS TEXT) AS frame_kind,
                   CAST(sqlc.narg('min_duration') AS INTEGER) AS min_duration,
                   CAST(sqlc.narg('max_duration') AS INTEGER) AS max_duration,
                   CAST(sqlc.arg('include_companions') AS BOOLEAN) AS include_companions) AS p
LEFT JOIN (
    SELECT CAST(media_nodes_fts.rowid AS INTEGER) AS rid,
    CAST(media_nodes_fts.rank AS REAL) AS score
    FROM media_nodes_fts WHERE media_nodes_fts MATCH coalesce(sqlc.narg('fts_query'), '""')
    LIMIT -1
) AS h ON h.rid = media_nodes.id
LEFT JOIN transcript AS th ON th.tid = media_nodes.id
WHERE NOT EXISTS (SELECT 1 FROM node_purges AS np WHERE np.node_id = media_nodes.id)
  AND media_nodes.superseded_by IS NULL
  AND ((EXISTS (SELECT 1 FROM saved_search_items AS inc
                 WHERE inc.saved_search_id = p.collection_id
                   AND inc.node_id = media_nodes.id AND inc.mode = 'INCLUDE')
        AND (media_nodes.lifecycle_state IN (SELECT value FROM json_each(coalesce(p.lifecycle_state_filter, '[]')))
             OR media_nodes.lifecycle_state NOT IN ('ARCHIVED','TRASHED')))
       OR (NOT p.hand_picked_only
  AND NOT EXISTS (SELECT 1 FROM saved_search_items AS exc
                 WHERE exc.saved_search_id = p.collection_id
                   AND exc.node_id = media_nodes.id AND exc.mode = 'EXCLUDE')
  AND (CASE WHEN p.lifecycle_state_filter IS NULL OR json_array_length(p.lifecycle_state_filter) = 0
            THEN media_nodes.lifecycle_state NOT IN ('ARCHIVED','TRASHED')
            ELSE media_nodes.lifecycle_state IN (SELECT value FROM json_each(p.lifecycle_state_filter))
       END)
  AND (p.camera_make_filter IS NULL OR json_array_length(p.camera_make_filter) = 0
       OR media_nodes.camera_make IN (SELECT value FROM json_each(p.camera_make_filter)))
  AND (p.camera_model_filter IS NULL OR json_array_length(p.camera_model_filter) = 0
       OR media_nodes.camera_model IN (SELECT value FROM json_each(p.camera_model_filter)))
  AND (p.graph_status_filter IS NULL OR json_array_length(p.graph_status_filter) = 0
       OR media_nodes.graph_status IN (SELECT value FROM json_each(p.graph_status_filter)))
  AND (p.storage_location_id_filter IS NULL OR json_array_length(p.storage_location_id_filter) = 0
       OR media_nodes.storage_location_id IN (SELECT value FROM json_each(p.storage_location_id_filter)))
  AND (media_nodes.uploaded_by_user_id = sqlc.narg('uploaded_by_user_id') OR sqlc.narg('uploaded_by_user_id') IS NULL)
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
  AND (p.include_companions
       OR NOT (media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
               AND EXISTS (SELECT 1 FROM companion_nodes AS comp
                           JOIN media_nodes pn ON pn.id = comp.parent_id
                           WHERE comp.node_id = media_nodes.id
                             AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))))
  AND (p.name_query IS NULL OR node_uuid = p.name_query OR node_uuid = lower(p.name_query)
       OR h.rid IS NOT NULL OR th.tid IS NOT NULL)
  AND (p.tag_query IS NULL OR EXISTS (
       SELECT 1 FROM asset_tags
       WHERE asset_tags.node_id = media_nodes.id AND asset_tags.tag = p.tag_query))
  AND (p.person_query IS NULL OR json_array_length(p.person_query) = 0
       OR (EXISTS (SELECT 1 FROM json_each(p.person_query) WHERE value = char(0) || 'none')
           AND NOT EXISTS (
               SELECT 1 FROM node_people np JOIN face_clusters fc
                 ON fc.person_name = np.person_name COLLATE NOCASE
                AND fc.person_name = np.person_name AND fc.hidden = 0
               WHERE np.node_id = media_nodes.id))
       OR EXISTS (
           SELECT 1 FROM node_people
           WHERE node_people.node_id = media_nodes.id
             AND node_people.person_name IN (SELECT value FROM json_each(p.person_query) WHERE value <> char(0) || 'none')))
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
  AND (p.captured_from IS NULL OR media_nodes.captured_at_corrected_unix >= p.captured_from)
  AND (p.captured_to IS NULL OR media_nodes.captured_at_corrected_unix < p.captured_to)
  AND (p.added_from IS NULL OR media_nodes.created_at >= p.added_from)
  AND (p.added_to IS NULL OR media_nodes.created_at < p.added_to)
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
  -- final_only keeps finished films (the finals table).
  AND (NOT p.final_only OR EXISTS (SELECT 1 FROM finals f WHERE f.node_id = media_nodes.id))
  -- pick is the effective pick field (user > catalog > assistant > embedded).
  AND (p.pick_query IS NULL OR json_array_length(p.pick_query) = 0 OR EXISTS (
       SELECT 1 FROM v_asset_fields_effective ef
       WHERE ef.node_id = media_nodes.id AND ef.field = 'pick'
         AND ef.value IN (SELECT value FROM json_each(p.pick_query))))
  -- origin and device: where the node's file came from (node_origins).
  AND (p.origin_query IS NULL OR json_array_length(p.origin_query) = 0 OR EXISTS (
       SELECT 1 FROM node_origins o
       WHERE o.node_id = media_nodes.id
         AND o.kind IN (SELECT value FROM json_each(p.origin_query))))
  AND (p.device_query IS NULL OR json_array_length(p.device_query) = 0 OR EXISTS (
       SELECT 1 FROM node_origins od
       WHERE od.node_id = media_nodes.id
         AND od.agent_id IN (SELECT value FROM json_each(p.device_query))))
  -- published: the file's publish state (v_publish_state); no row is 'no'.
  AND (p.published_query IS NULL OR json_array_length(p.published_query) = 0
       OR COALESCE((SELECT vps.state FROM v_publish_state vps WHERE vps.node_id = media_nodes.id), 'no')
          IN (SELECT value FROM json_each(p.published_query)))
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
         FROM (SELECT COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'width'), 0) AS iw, COALESCE((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'height'), 0) AS ih, COALESCE(NULLIF((SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'exiftool' AND m.key = 'EXIF:Orientation'), 0), (SELECT CAST(m.value AS INTEGER) FROM node_metadata m WHERE m.node_id = media_nodes.id AND m.source = 'internal' AND m.key = 'internal:container_orientation'), 0) AS iori))
       ELSE 0 END)
  AND (p.fps_query IS NULL OR json_array_length(p.fps_query) = 0 OR EXISTS (
       SELECT 1 FROM node_metadata nf
       WHERE nf.node_id = media_nodes.id AND nf.source = 'ffprobe'
         AND nf.key = 'ffprobe:fps'
         AND EXISTS (
           SELECT 1 FROM json_each(p.fps_query) AS fq
           WHERE round(CAST(nf.value AS REAL), 2) = round(CAST(fq.value AS REAL), 2))))
  AND (p.undescribed IS NULL OR NOT EXISTS (
       SELECT 1 FROM asset_annotations aa
       WHERE aa.node_id = media_nodes.id AND aa.kind = 'description'))
  AND (p.min_quality IS NULL OR EXISTS (
       SELECT 1 FROM node_metadata nq
       WHERE nq.node_id = media_nodes.id AND nq.source = 'internal'
         AND nq.key = 'quality:score' AND CAST(nq.value AS REAL) >= p.min_quality))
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
ORDER BY media_nodes.id;

-- name: ListClipScanCandidates :many
-- Nodes the smart-search worker still has to embed, in node-id order after
-- after_id (keyset): live images and videos on any tier (masters and
-- exports alike) that are not the target of an active, accepted PROXY_OF
-- edge (a proxy is searched through its master's vectors). Rescanned when
-- the file changed (stamp is mtime_unix:size_bytes), the model changed, or
-- the embed version changed; a FAILED scan is retried until it has failed 3
-- times for the same stamp, model, version, and sampling. A video is also rescanned
-- when the sampling it was embedded with (s.sampling, "<interval>:<cap>")
-- differs from the current one (sampling); a still image never is. Until the
-- rescan replaces them, its old vectors keep answering searches. .lrf is a DJI low-res proxy
-- and is left out.
-- A node is also listed when its quality:version row (internal/quality)
-- is not quality_version. clip_current says its CLIP scan is already
-- settled for this stamp, model, and version, so the worker recomputes only
-- the quality scores: 1 = DONE, 2 = SKIPPED or FAILED with no retries left.
-- The frames of a timelapse or panorama set (targets of an active FRAME_OF
-- edge that is not REJECTED) are left out: near-identical stills. The first
-- frame stays, so a search still finds the set and it has one quality score.
SELECT n.id, n.file_path, n.file_ext,
       CAST(CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT) AS TEXT) AS stamp,
       CAST(CASE WHEN s.state = 'FAILED' AND s.model = sqlc.arg('model')
                      AND s.version = sqlc.arg('version')
                      AND s.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
                      AND NOT COALESCE((lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
       AND s.sampling <> sqlc.arg('sampling')), 0)
                 THEN s.attempts ELSE 0 END AS INTEGER) AS attempts,
       CAST(CASE WHEN s.model <> sqlc.arg('model')
                      OR s.version <> sqlc.arg('version')
                      OR s.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
                      OR COALESCE((lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
       AND s.sampling <> sqlc.arg('sampling')), 0) THEN 0
                 WHEN s.state = 'DONE' THEN 1
                 WHEN s.state = 'SKIPPED' OR (s.state = 'FAILED' AND s.attempts >= 3) THEN 2
                 ELSE 0 END AS INTEGER) AS clip_current
FROM media_nodes n
LEFT JOIN clip_scan_state s ON s.node_id = n.id
WHERE n.id > sqlc.arg('after_id')
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
      'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
      'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
      'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type = 'PROXY_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND (s.node_id IS NULL
       OR s.model <> sqlc.arg('model')
       OR s.version <> sqlc.arg('version')
       OR s.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
       OR (lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
       AND s.sampling <> sqlc.arg('sampling'))
       OR (s.state = 'FAILED' AND s.attempts < 3)
       OR NOT EXISTS (
           SELECT 1 FROM node_metadata qv
           WHERE qv.node_id = n.id AND qv.source = 'internal'
             AND qv.key = 'quality:version' AND qv.value = sqlc.arg('quality_version')))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: CountClipScanBacklog :one
-- How many nodes ListClipScanCandidates would still return (status).
SELECT COUNT(*)
FROM media_nodes n
LEFT JOIN clip_scan_state s ON s.node_id = n.id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
      'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
      'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
      'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type = 'PROXY_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND (s.node_id IS NULL
       OR s.model <> sqlc.arg('model')
       OR s.version <> sqlc.arg('version')
       OR s.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
       OR (lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
       AND s.sampling <> sqlc.arg('sampling'))
       OR (s.state = 'FAILED' AND s.attempts < 3)
       OR NOT EXISTS (
           SELECT 1 FROM node_metadata qv
           WHERE qv.node_id = n.id AND qv.source = 'internal'
             AND qv.key = 'quality:version' AND qv.value = sqlc.arg('quality_version')));

-- name: UpsertClipScanState :exec
INSERT INTO clip_scan_state (node_id, state, reason, attempts, model, stamp, version, sampling, frames, scanned_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    state = excluded.state, reason = excluded.reason, attempts = excluded.attempts,
    model = excluded.model, stamp = excluded.stamp, version = excluded.version,
    sampling = excluded.sampling, frames = excluded.frames, scanned_at = unixepoch();

-- name: CountClipScanStates :many
-- Scan outcomes for one model (status: indexed and failed counts).
SELECT state, COUNT(*) AS count FROM clip_scan_state
WHERE model = sqlc.arg('model') GROUP BY state ORDER BY state;

-- name: DeleteClipFramesForNode :exec
DELETE FROM node_clip_frames WHERE node_id = ?1;

-- name: InsertClipFrame :exec
INSERT INTO node_clip_frames (node_id, frame_ms, embedding, model) VALUES (?1, ?2, ?3, ?4);

-- name: ListClipFramesPage :many
-- One keyset page of the frame vectors of one model, for loading the
-- in-memory index: every frame of the first lim live nodes after
-- after_node_id. Rows of nodes that are not live stay stored, so a restored
-- node needs no re-embedding.
SELECT f.node_id, f.frame_ms, f.embedding FROM node_clip_frames f
WHERE f.model = sqlc.arg('model') AND f.node_id IN (
    SELECT DISTINCT p.node_id FROM node_clip_frames p
    JOIN media_nodes n ON n.id = p.node_id
    WHERE p.model = sqlc.arg('model') AND p.node_id > sqlc.arg('after_node_id')
      AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
    ORDER BY p.node_id LIMIT sqlc.arg('lim'))
ORDER BY f.node_id, f.frame_ms;

-- name: ListLiveClipNodeIDs :many
-- Every live node: the only ones the index may hold and a tag rule preview
-- may count.
SELECT id FROM media_nodes
WHERE lifecycle_state IN ('ACTIVE', 'HIDDEN') AND superseded_by IS NULL
ORDER BY id;

-- name: ListNonLiveClipNodeIDs :many
-- Those of the given node ids (a JSON array) that are no longer live, to
-- drop them from the index.
SELECT n.id FROM json_each(sqlc.arg('ids')) AS j
JOIN media_nodes n ON n.id = CAST(j.value AS INTEGER)
WHERE n.lifecycle_state NOT IN ('ACTIVE', 'HIDDEN')
   OR n.superseded_by IS NOT NULL
ORDER BY n.id;

-- name: ListMissingClipFramesPage :many
-- ListClipFramesPage without the given node ids (a JSON array): the live
-- nodes with stored vectors that the index lacks (restored ones).
SELECT f.node_id, f.frame_ms, f.embedding FROM node_clip_frames f
WHERE f.model = sqlc.arg('model') AND f.node_id IN (
    SELECT DISTINCT p.node_id FROM node_clip_frames p
    JOIN media_nodes n ON n.id = p.node_id
    WHERE p.model = sqlc.arg('model') AND p.node_id > sqlc.arg('after_node_id')
      AND p.node_id NOT IN (
          SELECT CAST(j.value AS INTEGER) FROM json_each(sqlc.arg('indexed')) AS j)
      AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
    ORDER BY p.node_id LIMIT sqlc.arg('lim'))
ORDER BY f.node_id, f.frame_ms;

-- name: ListProxyMasters :many
-- (proxy, master) pairs of every active, accepted PROXY_OF edge: a proxy
-- is scored with its master's vectors.
SELECT e.target_node_id AS proxy_id, e.source_node_id AS master_id
FROM media_edges e
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type = 'PROXY_OF'
ORDER BY e.target_node_id, e.source_node_id;

-- name: ListClipScanStatesForTest :many
-- Every scan state row (tests and diagnostics).
SELECT node_id, state, reason, attempts, model, stamp, frames, scanned_at, version, sampling
FROM clip_scan_state ORDER BY node_id;

-- name: ListQualityFaceRefresh :many
-- Nodes with stored quality metrics whose quality:face_score does not
-- match their face appearances (the face worker ran after the quality
-- scan, or rescanned): face_score is MAX(best_score * box area) over the
-- node's appearances. Driven by face_appearances (indexed on node_id), not
-- a node_metadata scan; a node whose faces all went away keeps its score
-- until its next quality scan. A tolerance absorbs the text round-trip of
-- the stored value.
SELECT CAST(r.node_id AS INTEGER) AS node_id, CAST(r.face AS REAL) AS face_score
FROM (SELECT a.node_id AS node_id,
             MAX(a.best_score * max(a.x2 - a.x1, 0) * max(a.y2 - a.y1, 0)) AS face,
             (SELECT CAST(fs.value AS REAL) FROM node_metadata fs
              WHERE fs.node_id = a.node_id AND fs.source = 'internal'
                AND fs.key = 'quality:face_score') AS stored_face
      FROM face_appearances a
      WHERE a.node_id > sqlc.arg('after_id')
        AND EXISTS (SELECT 1 FROM node_metadata q
                    WHERE q.node_id = a.node_id AND q.source = 'internal'
                      AND q.key = 'quality:sharpness')
      GROUP BY a.node_id) AS r
WHERE r.stored_face IS NULL OR abs(r.face - r.stored_face) > 0.000001
ORDER BY r.node_id
LIMIT sqlc.arg('lim');

-- name: ListQualityFaceBoxes :many
-- A node's face appearances (detection score and box in 0..1 of the
-- frame) for its quality:face_score (internal/quality FaceScore).
SELECT best_score, x1, y1, x2, y2 FROM face_appearances
WHERE node_id = sqlc.arg('node_id') ORDER BY id;

-- name: ListClipFrameSetLeftovers :many
-- Set frames (same test as ListClipScanCandidates leaves out) that still
-- have vectors, a scan state or quality scores from before they joined.
SELECT n.id FROM media_nodes n
WHERE n.id > sqlc.arg('after_id')
  AND (EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF'))
  AND (EXISTS (SELECT 1 FROM clip_scan_state s WHERE s.node_id = n.id)
       OR EXISTS (SELECT 1 FROM node_clip_frames c WHERE c.node_id = n.id)
       OR EXISTS (SELECT 1 FROM node_metadata qv
                  WHERE qv.node_id = n.id AND qv.source = 'internal'
                    AND qv.key = 'quality:version'))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: DeleteClipScanState :exec
DELETE FROM clip_scan_state WHERE node_id = ?1;
