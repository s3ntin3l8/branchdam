-- In-camera RAW+JPEG (or HEIC) pairs fold under the RAW as a companion
-- (docs/schema.md "Companion files"). A NEEDS_REVIEW proposal must not hide
-- a photo, so only accepted or human-decided CAMERA_PAIR edges enter
-- companion_edges; REJECTED stays for version carry-over and companion_nodes
-- drops it.
--
-- version_edges_cover and version_edges_rest already exclude rows present in
-- companion_edges, so a folded CAMERA_PAIR stops forming a JPEG-cover version
-- stack automatically.

-- +goose Up
DROP VIEW companion_nodes;
DROP VIEW companion_edges;

CREATE VIEW companion_edges AS
SELECT e.id AS edge_id,
       e.target_node_id AS node_id,
       e.source_node_id AS parent_id,
       e.is_active,
       e.review_state
FROM media_edges e
JOIN media_nodes n ON n.id = e.target_node_id
JOIN media_nodes pn ON pn.id = e.source_node_id
WHERE (e.relationship_type = 'PROXY_OF' AND lower(ltrim(n.file_ext, '.')) IN ('srt', 'lrf'))
   OR (e.relationship_type = 'PROJECT_SIDECAR' AND lower(ltrim(n.file_ext, '.')) = 'xmp')
   OR (e.relationship_type = 'DERIVED_FROM' AND lower(ltrim(n.file_ext, '.')) = 'aac'
       AND lower(ltrim(pn.file_ext, '.')) IN (
         '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
         'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'))
   -- A frame folds only on an accepted or human-decided edge: a NEEDS_REVIEW
   -- proposal must not hide a photo. REJECTED stays for version carry-over;
   -- companion_nodes drops it.
   OR (e.relationship_type = 'FRAME_OF' AND e.review_state <> 'NEEDS_REVIEW')
   -- Same guard for CAMERA_PAIR: only an accepted or human-decided pair from
   -- a still RAW to a camera JPEG/HEIC folds the target under its RAW.
   -- The RAW list mirrors rawExts in internal/mediatype/mediatype.go.
   OR (e.relationship_type = 'CAMERA_PAIR' AND e.review_state <> 'NEEDS_REVIEW'
       AND lower(ltrim(pn.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
       AND lower(ltrim(n.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif'));

CREATE VIEW companion_nodes AS
SELECT node_id, parent_id
FROM companion_edges
WHERE is_active = 1 AND review_state <> 'REJECTED';

-- +goose Down
DROP VIEW companion_nodes;
DROP VIEW companion_edges;

CREATE VIEW companion_edges AS
SELECT e.id AS edge_id,
       e.target_node_id AS node_id,
       e.source_node_id AS parent_id,
       e.is_active,
       e.review_state
FROM media_edges e
JOIN media_nodes n ON n.id = e.target_node_id
JOIN media_nodes pn ON pn.id = e.source_node_id
WHERE (e.relationship_type = 'PROXY_OF' AND lower(ltrim(n.file_ext, '.')) IN ('srt', 'lrf'))
   OR (e.relationship_type = 'PROJECT_SIDECAR' AND lower(ltrim(n.file_ext, '.')) = 'xmp')
   OR (e.relationship_type = 'DERIVED_FROM' AND lower(ltrim(n.file_ext, '.')) = 'aac'
       AND lower(ltrim(pn.file_ext, '.')) IN (
         '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
         'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'))
   -- A frame folds only on an accepted or human-decided edge: a NEEDS_REVIEW
   -- proposal must not hide a photo. REJECTED stays for version carry-over;
   -- companion_nodes drops it.
   OR (e.relationship_type = 'FRAME_OF' AND e.review_state <> 'NEEDS_REVIEW');

CREATE VIEW companion_nodes AS
SELECT node_id, parent_id
FROM companion_edges
WHERE is_active = 1 AND review_state <> 'REJECTED';
