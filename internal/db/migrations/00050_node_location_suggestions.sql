-- +goose Up
-- A location a person has not looked at yet: camera footage with no GPS
-- of its own, matched by capture time against clips shot alongside that do
-- have a location (internal/geotag, the suggestion pass).
--
-- The row is a proposal, never a location: node_locations stays the single
-- source of truth for where an asset was shot, and only a person's confirm
-- writes there (geotag.SetUserLocationTx). The suggestion never writes
-- node_locations itself.
--
-- node_id is the asset without a location; basis_node_id is the clip the
-- point was taken from. state tracks the review: NEEDS_REVIEW until a
-- person decides, then CONFIRMED or REJECTED. A REJECTED row is the
-- memory that keeps the same (node, point) from being proposed again.
CREATE TABLE node_location_suggestions (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    lat REAL NOT NULL CHECK (lat BETWEEN -90 AND 90),
    lon REAL NOT NULL CHECK (lon BETWEEN -180 AND 180),
    basis_node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    state TEXT NOT NULL CHECK (state IN ('NEEDS_REVIEW', 'CONFIRMED', 'REJECTED')),
    -- What the pass saw: the time window, how many clips it matched and
    -- how far apart they were (the spread it checked against 2 km).
    evidence_json TEXT NOT NULL DEFAULT '{}',
    reviewed_by_user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    reviewed_at INTEGER,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK ((state = 'NEEDS_REVIEW') = (reviewed_at IS NULL)),
    CHECK ((state = 'NEEDS_REVIEW') = (reviewed_by_user_id IS NULL))
);

-- One pending suggestion per asset: a second proposal for the same node
-- while the first is still awaiting review is not a new proposal.
CREATE UNIQUE INDEX idx_node_location_suggestions_pending
    ON node_location_suggestions (node_id) WHERE state = 'NEEDS_REVIEW';

-- The review queue reads the node's suggestions by state.
CREATE INDEX idx_node_location_suggestions_node_state
    ON node_location_suggestions (node_id, state);

-- The suggestion pass pairs an asset with the clips shot around the same
-- time, which is a range scan on captured_at_unix.
CREATE INDEX idx_media_nodes_captured_at
    ON media_nodes (captured_at_unix) WHERE captured_at_unix IS NOT NULL;

-- +goose Down
DROP INDEX idx_media_nodes_captured_at;
DROP INDEX idx_node_location_suggestions_node_state;
DROP INDEX idx_node_location_suggestions_pending;
DROP TABLE node_location_suggestions;
