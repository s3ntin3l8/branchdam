-- name: CreateMediaEdge :one
-- Minimal edge insert, landed here because PR 6's own version-collision test
-- (T5, spec 9.5) needs to prove an existing edge survives archiving its
-- source node (docs/schema.md fix #6: RESTRICT, never CASCADE). Full edge
-- resolution -- confidence scoring, cycle detection, upsert-without-
-- downgrading-review_state -- is internal/graph's job (PR 7), built on top
-- of this.
INSERT INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state
) VALUES (
    ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8
)
RETURNING id, source_node_id, target_node_id, relationship_type, confidence,
          tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
          created_at, updated_at, is_active, review_source;

-- name: CreateManualMediaEdge :one
INSERT INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state, reviewed_by, reviewed_at, review_source
) VALUES (
    ?1, ?2, ?3, 1.00, 1, 'manual', '{}', 'CONFIRMED', ?4, unixepoch(), ?5
)
ON CONFLICT (source_node_id, target_node_id, relationship_type) DO UPDATE SET
    confidence = 1.00,
    tier = 1,
    resolver = 'manual',
    review_state = 'CONFIRMED',
    reviewed_by = ?4,
    reviewed_at = unixepoch(),
    review_source = ?5,
    is_active = 1,
    updated_at = unixepoch()
WHERE NOT (
    COALESCE(?5, '') = 'assistant'
    AND (
      media_edges.review_source IS 'human'
      OR (media_edges.review_source IS NULL AND media_edges.review_state IN ('CONFIRMED', 'REJECTED'))
    )
)
RETURNING id, source_node_id, target_node_id, relationship_type, confidence,
          tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
          created_at, updated_at, is_active, review_source;

-- name: GetMediaEdge :one
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE id = ?1;

-- name: ListEdgesBySource :many
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE source_node_id = ?1 AND is_active = 1;

-- name: ListEdgesByTarget :many
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE target_node_id = ?1 AND is_active = 1;

-- name: ListCompanionEdgesToCopy :many
-- Lists companion edges from source_node_id ?1 (active non-REJECTED edges to
-- companions, plus any REJECTED companion edges) so commitVersionCollision can
-- carry them over to the successor without downgrading CONFIRMED or
-- reactivating REJECTED.
SELECT e.id, e.source_node_id, e.target_node_id, e.relationship_type,
       e.confidence, e.tier, e.resolver, e.evidence_json, e.review_state,
       e.reviewed_at, e.reviewed_by, e.created_at, e.updated_at, e.is_active,
       e.review_source
FROM media_edges e
-- companion_edges, not companion_nodes: REJECTED edges are carried over too.
JOIN companion_edges AS comp ON comp.edge_id = e.id
WHERE e.source_node_id = ?1
  AND (
    (e.is_active = 1 AND e.review_state <> 'REJECTED')
    OR e.review_state = 'REJECTED'
  )
ORDER BY e.id;

-- name: CopyMediaEdgeToSource :exec
-- Inserts a copied edge from source_node_id to target_node_id preserving
-- confidence, tier, resolver, evidence_json, review_state, reviewed_at,
-- reviewed_by, is_active, and review_source.
INSERT INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state, reviewed_at, reviewed_by,
    is_active, review_source
) VALUES (
    ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12
)
ON CONFLICT (source_node_id, target_node_id, relationship_type) DO NOTHING;

-- name: ListFrameDirNodes :many
-- The nodes whose file_path starts with a directory prefix: path_from is
-- "<dir>/" and path_to is "<dir>0", the next byte after "/". A range, not
-- LIKE, because "_" in a set folder name is a LIKE wildcard. Nodes in
-- subdirectories are not returned.
SELECT id, file_path, file_name, file_ext, lifecycle_state, superseded_by,
       camera_serial, camera_model, captured_at_corrected_unix
FROM media_nodes
-- The unary "+" keeps the planner on the file_path index: the location index
-- would walk the whole location.
WHERE +storage_location_id = sqlc.arg(storage_location_id)
  AND file_path >= sqlc.arg(path_from)
  AND file_path < sqlc.arg(path_to)
  AND instr(substr(file_path, length(sqlc.arg(path_from)) + 1), '/') = 0
ORDER BY id;

-- name: ListFrameEdges :many
-- Every FRAME_OF edge, in any state, touching one of node_ids (a JSON array).
SELECT *
FROM media_edges
WHERE relationship_type = 'FRAME_OF'
  AND (source_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
       OR target_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT))))
ORDER BY id;

-- name: DeactivateFrameEdge :exec
-- Retires a resolver-written frame edge when its set moves to a new first
-- frame or the frame leaves the set. A human decision is never touched.
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE id = ?1
  AND relationship_type = 'FRAME_OF'
  AND review_state IN ('AUTO_ACCEPTED', 'NEEDS_REVIEW');

-- name: ReproposeRetiredFrameEdge :one
-- Hands a retired folder-rule frame edge to the loose-frame fallback, when its
-- frames left their set folder. This LOWERS confidence, on purpose: the one
-- exception to "confidence only ever goes up" (docs/schema.md). UpsertMediaEdge
-- cannot do it: its MAX would keep the row's frame_set resolver and
-- AUTO_ACCEPTED state and make it active again. A human decision, an active row
-- and another resolver's row are never touched.
UPDATE media_edges
SET confidence = sqlc.arg(confidence), tier = sqlc.arg(tier),
    resolver = sqlc.arg(resolver), evidence_json = sqlc.arg(evidence_json),
    review_state = 'NEEDS_REVIEW', is_active = 1, updated_at = unixepoch()
WHERE id = sqlc.arg(id)
  AND relationship_type = 'FRAME_OF'
  AND resolver = 'frame_set'
  AND is_active = 0
  AND review_state IN ('AUTO_ACCEPTED', 'NEEDS_REVIEW')
RETURNING *;

-- name: ListEdgesTouchingNodes :many
-- Every edge, in any state, from or to one of node_ids (a JSON array).
SELECT *
FROM media_edges
WHERE source_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
   OR target_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
ORDER BY id;

-- name: ListFrameSetSourcesInWindow :many
-- The sources of the frame sets with a frame captured between from_unix and
-- to_unix. Each argument appears once: repeated across a UNION, sqlc binds it
-- again and shifts the ones after it.
WITH shot AS (
  SELECT id
  FROM media_nodes
  WHERE captured_at_corrected_unix BETWEEN sqlc.arg(from_unix) AND sqlc.arg(to_unix)
)
SELECT e.source_node_id
FROM shot
JOIN media_edges e ON e.target_node_id = shot.id
WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1 AND e.review_state <> 'REJECTED'
UNION
SELECT e.source_node_id
FROM shot
JOIN media_edges e ON e.source_node_id = shot.id
WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1 AND e.review_state <> 'REJECTED'
ORDER BY 1;

-- name: LastCaptureUnix :one
-- The latest corrected capture time among node_ids (a JSON array), 0 if none
-- has one.
SELECT CAST(COALESCE(MAX(captured_at_corrected_unix), 0) AS INTEGER) AS last_unix
FROM media_nodes
WHERE id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));

-- name: ListCaptureWallInputs :many
-- Each of node_ids (a JSON array) that has a stored capture time
-- (captured_at_unix, before any camera clock offset), with the capture zone
-- recorded for that node itself ('' when none), so a caller can show each
-- frame's instant on its own wall clock.
SELECT CAST(n.captured_at_unix AS INTEGER) AS captured_at_unix,
       CAST(COALESCE((SELECT m.value FROM node_metadata m
                      WHERE m.node_id = n.id AND m.source = 'internal'
                        AND m.key = 'internal:capture_tz'), '') AS TEXT) AS capture_tz
FROM media_nodes n
WHERE n.id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND n.captured_at_unix IS NOT NULL;

-- name: ListFrameSetSourcesByStoredCapture :many
-- Like ListFrameSetSourcesInWindow, over the stored capture time
-- (captured_at_unix) instead of the corrected one. Backs the camera-clock match
-- of a DJI video, whose zone-free frame times are known only to a zone's
-- reach, so the window is wide.
WITH shot AS (
  SELECT id
  FROM media_nodes
  WHERE captured_at_unix BETWEEN sqlc.arg(from_unix) AND sqlc.arg(to_unix)
)
SELECT e.source_node_id
FROM shot
JOIN media_edges e ON e.target_node_id = shot.id
WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1 AND e.review_state <> 'REJECTED'
UNION
SELECT e.source_node_id
FROM shot
JOIN media_edges e ON e.source_node_id = shot.id
WHERE e.relationship_type = 'FRAME_OF' AND e.is_active = 1 AND e.review_state <> 'REJECTED'
ORDER BY 1;

-- name: DeactivateFrameSetResultEdge :exec
-- Retires a resolver-written frame-set result edge when the set has a better
-- result or a new first frame. A human decision is never touched.
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE id = ?1
  AND resolver = 'frame_set_result'
  AND review_state IN ('AUTO_ACCEPTED', 'NEEDS_REVIEW');

-- name: ListActiveFilenameStemEdgesForSetRetire :many
-- Active resolver-written filename_stem edges in NEEDS_REVIEW or AUTO_ACCEPTED
-- where both endpoints have a frame-set filename prefix, keyset-batched by id.
-- Human CONFIRMED/REJECTED edges are excluded.
SELECT e.id, e.source_node_id, e.target_node_id,
       s.file_path AS source_file_path, s.file_name AS source_file_name,
       sl.root_path AS source_root_path,
       t.file_path AS target_file_path, t.file_name AS target_file_name,
       tl.root_path AS target_root_path
FROM media_edges e
JOIN media_nodes s ON s.id = e.source_node_id
JOIN storage_locations sl ON sl.id = s.storage_location_id
JOIN media_nodes t ON t.id = e.target_node_id
JOIN storage_locations tl ON tl.id = t.storage_location_id
WHERE e.id > sqlc.arg(after_id)
  AND e.is_active = 1
  AND e.resolver = 'filename_stem'
  AND e.review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED')
  AND (s.file_name LIKE 'TIMELAPSE_%' OR s.file_name LIKE 'PANO_%')
  AND (t.file_name LIKE 'TIMELAPSE_%' OR t.file_name LIKE 'PANO_%')
ORDER BY e.id
LIMIT sqlc.arg(batch_size);

-- name: DeactivateCrossSetStemEdge :exec
-- Retires an active resolver-written filename_stem edge between frames of
-- different sets. A human decision is never touched.
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE id = ?1
  AND is_active = 1
  AND resolver = 'filename_stem'
  AND review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED');

-- name: DeactivateXMPStemEdgeBatch :many
-- Retire only active server resolver filename_stem edges with an XMP endpoint.
-- The graph engine wraps its evidence under the resolver name; the agent
-- contract also uses this resolver label, with a flat filename_stem value.
-- Return the affected endpoints for graph_status recomputation in the same tx.
UPDATE media_edges
SET is_active = 0, updated_at = unixepoch()
WHERE id IN (
    SELECT e.id
    FROM media_edges e
    JOIN media_nodes s ON s.id = e.source_node_id
    JOIN media_nodes t ON t.id = e.target_node_id
    WHERE e.id > sqlc.arg(after_id)
      AND e.is_active = 1
      AND e.resolver = 'filename_stem'
      AND e.review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED')
      AND CASE WHEN json_valid(e.evidence_json)
               THEN json_type(e.evidence_json, '$.filename_stem.filename_stem') = 'text'
               ELSE 0 END
      AND (lower(ltrim(s.file_ext, '.')) = 'xmp' OR lower(s.file_name) LIKE '%.xmp'
        OR lower(ltrim(t.file_ext, '.')) = 'xmp' OR lower(t.file_name) LIKE '%.xmp')
    ORDER BY e.id
    LIMIT sqlc.arg(batch_size)
)
RETURNING id, source_node_id, target_node_id;

-- name: ListFrameSetParentIDs :many
-- Active, accepted FRAME_OF parents of node_id (the set's first frame).
SELECT DISTINCT source_node_id
FROM media_edges
WHERE target_node_id = sqlc.arg('node_id')
  AND relationship_type = 'FRAME_OF'
  AND is_active = 1
  AND review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
ORDER BY source_node_id;
