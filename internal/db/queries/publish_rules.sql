-- Publish rules (docs/curation.md 3.4): collections with publish_enabled.

-- name: ListPublishRuleNodeIDs :many
-- The ids among node_ids that a rule's stored filters match. It is
-- ListMediaNodeIDsFilteredUnstacked plus the first predicate, which makes
-- the query look up those rows instead of scanning the library.
-- TestPublishRuleQueryMatchesList keeps the rest identical.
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
WHERE media_nodes.id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND NOT EXISTS (SELECT 1 FROM node_purges AS np WHERE np.node_id = media_nodes.id)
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

-- name: ListPublishRules :many
SELECT id, name, query_json FROM saved_searches WHERE publish_enabled = 1 ORDER BY id;

-- name: ListSavedSearchItems :many
SELECT node_id, mode FROM saved_search_items
WHERE saved_search_id = sqlc.arg(saved_search_id)
ORDER BY node_id;

-- name: SetSavedSearchPublish :exec
-- Turning a rule on also shares the collection; turning it off leaves it
-- shared.
UPDATE saved_searches
SET publish_enabled = sqlc.arg(publish_enabled),
    shared = CASE WHEN sqlc.arg(publish_enabled) = 1 THEN 1 ELSE shared END,
    updated_at = unixepoch()
WHERE id = sqlc.arg(id);

-- name: ListPublishLibraryNodeIDs :many
-- Every file a rule can reach, and every one publishing already knows.
SELECT id AS node_id FROM media_nodes
WHERE lifecycle_state = 'ACTIVE' AND superseded_by IS NULL
UNION
SELECT source_node_id FROM published_copies
UNION
SELECT node_id FROM publish_overrides
ORDER BY 1;

-- name: MarkPublishDirtyLibrary :exec
-- A changed rule is evaluated over the whole library once.
INSERT INTO publish_dirty (node_id)
SELECT ids.node_id FROM (
    SELECT id AS node_id FROM media_nodes
    WHERE lifecycle_state = 'ACTIVE' AND superseded_by IS NULL
    UNION
    SELECT source_node_id FROM published_copies
) AS ids
WHERE true
ON CONFLICT (node_id) DO UPDATE SET generation = generation + 1;

-- name: ListPublishedSourceIDs :many
-- The files that have a copy now, or are getting one.
SELECT source_node_id FROM published_copies
WHERE state IN ('PUBLISHED', 'PENDING')
ORDER BY source_node_id;
