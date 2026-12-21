-- +goose Up
-- The facets route probes node_metadata for an internal DJI track altitude
-- (HasAssetAltitudeFacet) on every load. node_metadata's primary key leads
-- with node_id, so without this partial index that probe scans the table
-- (or every live node) whenever no altitude row exists. Only the two keys
-- the altitude filter reads are indexed, and only on internal rows, so
-- index maintenance stays negligible.
CREATE INDEX ix_node_metadata_dji_altitude
    ON node_metadata(key)
    WHERE source = 'internal' AND key IN ('DJISRT:MaxAltRel', 'DJISRT:MaxAltAbs');

-- +goose Down
DROP INDEX IF EXISTS ix_node_metadata_dji_altitude;
