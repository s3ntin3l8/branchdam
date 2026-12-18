-- +goose Up
-- One canonical camera model name per camera (internal/cameramodel). DJI stills
-- carry an internal code and its videos a product name; both become the one
-- name. The pairs below must match cameramodel.Table, and only DJI nodes are
-- touched. The file's own value is kept as node_metadata
-- internal:camera_model_raw for every node whose camera_model changes.
INSERT INTO node_metadata (node_id, source, key, value)
SELECT n.id, 'internal', 'internal:camera_model_raw', n.camera_model
FROM media_nodes n
WHERE upper(trim(n.camera_make)) = 'DJI'
  AND n.camera_model IN ('PP-101', 'OsmoPocket3', 'AC003', 'OsmoAction4', 'Mini4 Pro', 'NEO2')
ON CONFLICT (node_id, source, key) DO NOTHING;

UPDATE media_nodes
SET camera_model = CASE camera_model
        WHEN 'PP-101' THEN 'Osmo Pocket 3'
        WHEN 'OsmoPocket3' THEN 'Osmo Pocket 3'
        WHEN 'AC003' THEN 'Osmo Action 4'
        WHEN 'OsmoAction4' THEN 'Osmo Action 4'
        WHEN 'Mini4 Pro' THEN 'Mini 4 Pro'
        WHEN 'NEO2' THEN 'Neo 2'
    END,
    updated_at = unixepoch()
WHERE upper(trim(camera_make)) = 'DJI'
  AND camera_model IN ('PP-101', 'OsmoPocket3', 'AC003', 'OsmoAction4', 'Mini4 Pro', 'NEO2');

UPDATE media_nodes
SET upload_camera_model = CASE upload_camera_model
        WHEN 'PP-101' THEN 'Osmo Pocket 3'
        WHEN 'OsmoPocket3' THEN 'Osmo Pocket 3'
        WHEN 'AC003' THEN 'Osmo Action 4'
        WHEN 'OsmoAction4' THEN 'Osmo Action 4'
        WHEN 'Mini4 Pro' THEN 'Mini 4 Pro'
        WHEN 'NEO2' THEN 'Neo 2'
    END,
    updated_at = unixepoch()
WHERE upper(trim(camera_make)) = 'DJI'
  AND upload_camera_model IN ('PP-101', 'OsmoPocket3', 'AC003', 'OsmoAction4', 'Mini4 Pro', 'NEO2');

-- A per-camera clock offset keyed by a raw model now belongs to the canonical
-- name. Where two raw names collide on one canonical key, the first one wins
-- and the next boot's settings sync reconciles with the configuration.
UPDATE OR IGNORE camera_clock_offsets
SET camera = CASE camera
        WHEN 'PP-101' THEN 'Osmo Pocket 3'
        WHEN 'OsmoPocket3' THEN 'Osmo Pocket 3'
        WHEN 'AC003' THEN 'Osmo Action 4'
        WHEN 'OsmoAction4' THEN 'Osmo Action 4'
        WHEN 'Mini4 Pro' THEN 'Mini 4 Pro'
        WHEN 'NEO2' THEN 'Neo 2'
    END
WHERE camera IN ('PP-101', 'OsmoPocket3', 'AC003', 'OsmoAction4', 'Mini4 Pro', 'NEO2');
DELETE FROM camera_clock_offsets
WHERE camera IN ('PP-101', 'OsmoPocket3', 'AC003', 'OsmoAction4', 'Mini4 Pro', 'NEO2');
DELETE FROM pending_camera_clock_offsets
WHERE camera IN ('PP-101', 'OsmoPocket3', 'AC003', 'OsmoAction4', 'Mini4 Pro', 'NEO2');
-- Re-project the offsets onto the renamed nodes.
INSERT INTO pending_camera_clock_offsets (camera)
SELECT camera FROM camera_clock_offsets
WHERE camera IN ('Osmo Pocket 3', 'Osmo Action 4', 'Mini 4 Pro', 'Neo 2')
ON CONFLICT (camera) DO UPDATE SET after_id = 0;

-- +goose Down
-- Put the file's own model back where it was recorded, then drop the rows.
UPDATE media_nodes
SET camera_model = (SELECT m.value FROM node_metadata m
                    WHERE m.node_id = media_nodes.id AND m.source = 'internal'
                      AND m.key = 'internal:camera_model_raw'),
    updated_at = unixepoch()
WHERE id IN (SELECT node_id FROM node_metadata
             WHERE source = 'internal' AND key = 'internal:camera_model_raw');
DELETE FROM node_metadata WHERE source = 'internal' AND key = 'internal:camera_model_raw';
