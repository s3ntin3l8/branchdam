-- +goose Up
-- The frame sampling a video was embedded with ("<interval>:<cap>", see
-- smartsearch.Sampling). Existing rows get '' (no recorded sampling), which
-- differs from every current setting, so each video is re-embedded once in the
-- background after the upgrade; its old vectors keep serving search until the
-- new ones replace them. Still images ignore the column.
ALTER TABLE clip_scan_state ADD COLUMN sampling TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE clip_scan_state DROP COLUMN sampling;
