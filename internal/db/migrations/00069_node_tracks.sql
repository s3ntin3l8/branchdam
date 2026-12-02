-- +goose Up
-- Downsampled DJI flight track points (at most 1 point per second) linked to
-- the video node the .srt telemetry sidecar belongs to.
CREATE TABLE node_tracks (
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    t_ms    INTEGER NOT NULL,
    lat     REAL    NOT NULL CHECK (lat BETWEEN -90 AND 90),
    lon     REAL    NOT NULL CHECK (lon BETWEEN -180 AND 180),
    alt_rel REAL,
    alt_abs REAL,
    PRIMARY KEY (node_id, t_ms)
);

-- +goose Down
DROP TABLE IF EXISTS node_tracks;
