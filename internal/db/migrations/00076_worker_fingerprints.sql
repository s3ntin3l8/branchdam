-- +goose Up
-- Last-seen usable engine/tool fingerprint per background worker, used to
-- re-queue FAILED items when an operator fixes a misconfigured engine or
-- installs ffmpeg/ffprobe.
CREATE TABLE worker_fingerprints (
    worker      TEXT PRIMARY KEY,
    fingerprint TEXT NOT NULL,
    updated_at  INTEGER NOT NULL DEFAULT (unixepoch())
);

-- +goose Down
DROP TABLE IF EXISTS worker_fingerprints;
