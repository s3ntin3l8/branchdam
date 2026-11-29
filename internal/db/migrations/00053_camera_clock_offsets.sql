-- +goose Up
-- Per-camera clock offsets (in seconds) synced from the effective
-- configuration (config.yaml + app_settings override) before each
-- location-suggestion pass. Keeping the offsets in a table lets
-- ListLocationSuggestionCandidates and ListLocationSuggestionNeighbours
-- apply the offset on both sides of the +/-30-minute window in SQL
-- without losing keyset paging or widening the neighbour scan.
CREATE TABLE camera_clock_offsets (
    camera TEXT PRIMARY KEY CHECK (camera <> ''),
    offset_seconds INTEGER NOT NULL
);

-- +goose Down
DROP TABLE camera_clock_offsets;
