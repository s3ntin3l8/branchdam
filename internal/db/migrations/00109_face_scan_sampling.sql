-- +goose Up
-- The scan version and frame sampling a node was face-scanned with
-- ("<scan version>:<interval>:<cap>", see faces.Sampling). Existing rows get
-- '' (no recorded sampling), which differs from every current setting, so each
-- video is rescanned once in the background after the upgrade; its existing
-- faces stay until the rescan replaces them. Still images ignore the column.
ALTER TABLE face_scan_state ADD COLUMN sampling TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE face_scan_state DROP COLUMN sampling;
