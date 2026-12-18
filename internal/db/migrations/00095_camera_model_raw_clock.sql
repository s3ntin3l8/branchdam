-- +goose Up
-- A camera's stored model can now be a user-chosen name (internal/cameramodel,
-- config cameraNames) while the file's own value is kept in node_metadata
-- internal:camera_model_raw. A per-camera clock offset keyed by that raw value
-- must keep matching, so a rename never moves a capture time: a node with no
-- serial takes the offset keyed by its raw model, else by its stored model (the
-- file's own key wins, so a rename never switches which offset applies).
DROP VIEW v_node_clock_offsets;
CREATE VIEW v_node_clock_offsets AS
SELECT n.id, CAST(COALESCE(
    CASE WHEN NULLIF(n.camera_serial, '') IS NOT NULL
        THEN (SELECT s.offset_seconds FROM camera_clock_offsets s WHERE s.camera = n.camera_serial)
        ELSE COALESCE(
            (SELECT s.offset_seconds FROM camera_clock_offsets s
             JOIN node_metadata m ON m.value = s.camera
             WHERE m.node_id = n.id AND m.source = 'internal' AND m.key = 'internal:camera_model_raw'),
            (SELECT s.offset_seconds FROM camera_clock_offsets s WHERE s.camera = n.camera_model))
    END, 0) AS INTEGER) AS offset_seconds
FROM media_nodes n;

-- Finds the nodes a raw-keyed clock offset applies to.
CREATE INDEX ix_node_metadata_camera_model_raw ON node_metadata(value)
    WHERE source = 'internal' AND key = 'internal:camera_model_raw';

-- The camera-name worker's resumable queue (internal/cameranames): at most one
-- row, whose cursor is the last node id of the batch that finished. A save of
-- cameraNames (and every boot) resets it to 0 in the same transaction.
CREATE TABLE pending_camera_name_reapply (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    after_id INTEGER NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE pending_camera_name_reapply;
DROP INDEX ix_node_metadata_camera_model_raw;
DROP VIEW v_node_clock_offsets;
CREATE VIEW v_node_clock_offsets AS
SELECT n.id, CAST(COALESCE(s.offset_seconds, 0) AS INTEGER) AS offset_seconds
FROM media_nodes n
LEFT JOIN camera_clock_offsets s ON s.camera = COALESCE(NULLIF(n.camera_serial, ''), n.camera_model);
