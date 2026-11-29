-- +goose Up
-- Exact record of whether a confirmed location suggestion's asset file
-- has been stamped with the place (pipeline.InheritMetadata). NULL means
-- the file still has to be stamped (or was skipped -- not an inheritance
-- child, read-only tier, or write failed -- and was left unstamped).
-- Replaces the 24-hour lookback at worker startup.
ALTER TABLE node_location_suggestions ADD COLUMN stamped_at INTEGER;

-- The worker startup query reads only the unstamped confirmed rows; a
-- partial index keeps it tiny because stamped rows leave it.
CREATE INDEX idx_node_location_suggestions_unstamped
    ON node_location_suggestions (id) WHERE state = 'CONFIRMED' AND stamped_at IS NULL;

-- +goose Down
DROP INDEX idx_node_location_suggestions_unstamped;
ALTER TABLE node_location_suggestions DROP COLUMN stamped_at;
