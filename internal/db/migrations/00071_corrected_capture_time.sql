-- +goose Up
ALTER TABLE media_nodes ADD COLUMN capture_clock_offset_seconds INTEGER NOT NULL DEFAULT 0;
-- An out-of-range agent epoch remains recorded. An overflowing sum would be
-- a REAL in SQLite, so treat it as unavailable for corrected-time matching.
ALTER TABLE media_nodes ADD COLUMN captured_at_corrected_unix INTEGER
  GENERATED ALWAYS AS (
    CASE WHEN typeof(captured_at_unix + capture_clock_offset_seconds) = 'integer'
         THEN captured_at_unix + capture_clock_offset_seconds END
  ) VIRTUAL;

CREATE INDEX ix_media_nodes_corrected_time ON media_nodes(captured_at_corrected_unix);
CREATE INDEX ix_media_nodes_camera_corrected_time ON media_nodes(camera_serial, captured_at_corrected_unix)
  WHERE camera_serial IS NOT NULL;
CREATE INDEX ix_media_nodes_model_corrected_time ON media_nodes(camera_model, captured_at_corrected_unix)
  WHERE camera_model IS NOT NULL;
CREATE INDEX ix_media_nodes_clock_model ON media_nodes(camera_model, id) WHERE camera_model IS NOT NULL;
CREATE INDEX ix_media_nodes_clock_serial ON media_nodes(camera_serial, id) WHERE camera_serial IS NOT NULL;

-- This view describes the desired offset, independently of projection progress.
CREATE VIEW v_node_clock_offsets AS
SELECT n.id, CAST(COALESCE(s.offset_seconds, 0) AS INTEGER) AS offset_seconds
FROM media_nodes n
LEFT JOIN camera_clock_offsets s ON s.camera = COALESCE(NULLIF(n.camera_serial, ''), n.camera_model);

-- Resume interrupted batches after restart. A new change resets that camera's cursor.
CREATE TABLE pending_camera_clock_offsets (
    camera TEXT PRIMARY KEY,
    after_id INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE pending_capture_time_resolution (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT
);

-- Settings sync will compare these rows with config.yaml and app_settings at startup.
INSERT INTO pending_camera_clock_offsets (camera) SELECT camera FROM camera_clock_offsets;

-- Keep expired proposal ids reserved, so an open review queue can never
-- mistake a new proposal for the old one.
ALTER TABLE node_location_suggestions ADD COLUMN expired_at INTEGER;
DROP INDEX idx_node_location_suggestions_pending;
CREATE UNIQUE INDEX idx_node_location_suggestions_pending ON node_location_suggestions(node_id)
    WHERE state = 'NEEDS_REVIEW' AND expired_at IS NULL;
CREATE INDEX ix_pending_location_suggestions_basis ON node_location_suggestions(basis_node_id)
    WHERE state = 'NEEDS_REVIEW' AND expired_at IS NULL;

-- +goose Down
DROP INDEX ix_pending_location_suggestions_basis;
DROP INDEX idx_node_location_suggestions_pending;
DELETE FROM node_location_suggestions WHERE expired_at IS NOT NULL;
ALTER TABLE node_location_suggestions DROP COLUMN expired_at;
CREATE UNIQUE INDEX idx_node_location_suggestions_pending ON node_location_suggestions(node_id)
    WHERE state = 'NEEDS_REVIEW';
DROP TABLE pending_capture_time_resolution;
DROP TABLE pending_camera_clock_offsets;
DROP VIEW v_node_clock_offsets;
DROP INDEX ix_media_nodes_clock_serial;
DROP INDEX ix_media_nodes_clock_model;
DROP INDEX ix_media_nodes_model_corrected_time;
DROP INDEX ix_media_nodes_camera_corrected_time;
DROP INDEX ix_media_nodes_corrected_time;
ALTER TABLE media_nodes DROP COLUMN captured_at_corrected_unix;
ALTER TABLE media_nodes DROP COLUMN capture_clock_offset_seconds;
