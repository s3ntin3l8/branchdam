-- The UTC offset, in minutes, of the local time at the place and moment of
-- capture (docs/schema.md "Capture time"). NULL when nothing says where the
-- shot was taken. captured_at_unix stays an instant; this only says what the
-- wall clock read, so a day group can follow the place, not the viewer.
--
-- A plain ADD COLUMN: no rebuild, so no partial index is touched. Nothing
-- references the column with a trigger or CASCADE.
-- +goose Up
ALTER TABLE media_nodes ADD COLUMN capture_utc_offset_min INTEGER;

-- The node's own first-hand position, the sources pipeline.ChooseCaptureZone
-- accepts: its own EXIF GPS tags and the first fix of its own DJI .srt
-- sidecar. Inherited, suggested and user-set locations are not here: they are
-- derived from capture times and edges. A (0, 0) fix is a camera's "no fix"
-- and is left out. A node can have a row from each source.
CREATE VIEW v_node_first_hand_position AS
SELECT la.node_id AS node_id, CAST(la.value AS REAL) AS lat, CAST(lo.value AS REAL) AS lon,
       0 AS priority, 'exiftool' AS source
FROM node_metadata la
JOIN node_metadata lo ON lo.node_id = la.node_id AND lo.source = 'exiftool' AND lo.key = 'Composite:GPSLongitude'
WHERE la.source = 'exiftool' AND la.key = 'Composite:GPSLatitude'
  AND NOT (CAST(la.value AS REAL) = 0 AND CAST(lo.value AS REAL) = 0)
UNION ALL
SELECT node_id, lat, lon, 1 AS priority, source FROM node_locations
WHERE source = 'dji_srt' AND NOT (lat = 0 AND lon = 0);

-- The date group view now carries the node's own offset, in seconds, so a day
-- bucket can follow it. NULL: the caller's tzOffsetMin applies.
DROP VIEW v_node_date_groups;
CREATE VIEW v_node_date_groups AS
SELECT id AS node_id, captured_at_corrected_unix AS group_unix,
       capture_utc_offset_min * 60 AS offset_seconds
FROM media_nodes
WHERE captured_at_corrected_unix BETWEEN -62135596800 AND 253402214399;

-- Nodes whose offset must be (re)resolved. A row is deleted when the node has
-- been resolved, whether it got a value or stayed NULL, so a node whose offset
-- stays NULL is visited once per enqueue and cannot loop. Seeded with every
-- dated node, so the first pass fills existing libraries.
CREATE TABLE pending_capture_offset (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT
);
INSERT INTO pending_capture_offset (node_id)
SELECT id FROM media_nodes WHERE captured_at_unix IS NOT NULL;

-- +goose Down
DROP TABLE pending_capture_offset;
DROP VIEW v_node_date_groups;
CREATE VIEW v_node_date_groups AS
SELECT id AS node_id, captured_at_corrected_unix AS group_unix
FROM media_nodes
WHERE captured_at_corrected_unix BETWEEN -62135596800 AND 253402214399;
DROP VIEW v_node_first_hand_position;
ALTER TABLE media_nodes DROP COLUMN capture_utc_offset_min;
