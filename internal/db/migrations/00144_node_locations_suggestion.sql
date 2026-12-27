-- +goose Up
-- The confirmed suggestion a person's location was taken from, unmoved: the
-- point is an estimate from clips shot nearby in time, not a position anyone
-- measured or placed. NULL for GPS, telemetry and hand-placed points.
ALTER TABLE node_locations ADD COLUMN suggestion_id INTEGER REFERENCES node_location_suggestions(id) ON DELETE RESTRICT;

-- Locations confirmed before this column: still exactly at the proposed point.
UPDATE node_locations
SET suggestion_id = (SELECT max(s.id) FROM node_location_suggestions s
                     WHERE s.node_id = node_locations.node_id AND s.state = 'CONFIRMED'
                       AND s.lat = node_locations.lat AND s.lon = node_locations.lon)
WHERE source = 'user'
  AND EXISTS (SELECT 1 FROM node_location_suggestions s
              WHERE s.node_id = node_locations.node_id AND s.state = 'CONFIRMED'
                AND s.lat = node_locations.lat AND s.lon = node_locations.lon);

-- +goose Down
ALTER TABLE node_locations DROP COLUMN suggestion_id;
