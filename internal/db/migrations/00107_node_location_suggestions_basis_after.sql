-- +goose Up
-- The located clip shot after the asset, for a proposal interpolated
-- between two clips. basis_node_id stays the clip shot before it; NULL
-- means a nearest-clip proposal.
ALTER TABLE node_location_suggestions ADD COLUMN basis_after_node_id INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT;

-- +goose Down
ALTER TABLE node_location_suggestions DROP COLUMN basis_after_node_id;
