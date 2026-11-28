-- +goose Up
-- Where an asset was shot, resolved offline from its GPS point (internal/geo)
-- by the geotag worker. Derived and recomputable, so it stays off asset_tags:
-- a geocoder data bump (geocoder_version) rewrites every row. A 'user' row is
-- a manual override the worker never touches, as human edge review outranks
-- the resolvers.
CREATE TABLE node_locations (
    node_id INTEGER PRIMARY KEY REFERENCES media_nodes(id) ON DELETE RESTRICT,
    lat REAL NOT NULL CHECK (lat BETWEEN -90 AND 90),
    lon REAL NOT NULL CHECK (lon BETWEEN -180 AND 180),
    -- exif: the node's own GPS metadata (scan or agent ingest).
    -- dji_srt: the first fix of a DJI .srt telemetry proxy.
    -- lineage: copied from source_node_id, the winning parent.
    -- user: set by a person (set_by_user_id).
    source TEXT NOT NULL CHECK (source IN ('exif', 'dji_srt', 'lineage', 'user')),
    source_node_id INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    country_code TEXT NOT NULL DEFAULT '',
    country TEXT NOT NULL DEFAULT '',
    admin1 TEXT NOT NULL DEFAULT '',
    city TEXT NOT NULL DEFAULT '',
    geocoder_version INTEGER NOT NULL,
    set_by_user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK ((source = 'user') = (set_by_user_id IS NOT NULL)),
    CHECK ((source IN ('lineage', 'dji_srt')) = (source_node_id IS NOT NULL))
);
CREATE INDEX idx_node_locations_latlon ON node_locations (lat, lon);
CREATE INDEX idx_node_locations_source_node ON node_locations (source_node_id) WHERE source_node_id IS NOT NULL;
CREATE INDEX idx_node_locations_city ON node_locations (city COLLATE NOCASE);
CREATE INDEX idx_node_locations_country ON node_locations (country COLLATE NOCASE);

-- User-defined named places: a centre and a radius. Auxiliary, so rows
-- may be deleted (after their node_places rows).
CREATE TABLE places (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL COLLATE NOCASE UNIQUE CHECK (length(name) BETWEEN 1 AND 64 AND name = trim(name)),
    lat REAL NOT NULL CHECK (lat BETWEEN -90 AND 90),
    lon REAL NOT NULL CHECK (lon BETWEEN -180 AND 180),
    radius_m REAL NOT NULL CHECK (radius_m BETWEEN 10 AND 50000),
    created_by_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

-- Which located nodes fall inside which place. Materialized in Go
-- (haversine), refreshed when a location or a place changes.
CREATE TABLE node_places (
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    place_id INTEGER NOT NULL REFERENCES places(id) ON DELETE RESTRICT,
    PRIMARY KEY (node_id, place_id)
) WITHOUT ROWID;
CREATE INDEX idx_node_places_place ON node_places (place_id, node_id);

-- The search view gains city, region, country and place names.
DROP TRIGGER asset_annotations_fts_delete;
DROP TRIGGER asset_annotations_fts_update;
DROP TRIGGER asset_annotations_fts_insert;
DROP TRIGGER asset_tags_fts_delete;
DROP TRIGGER asset_tags_fts_update;
DROP TRIGGER asset_tags_fts_insert;
DROP TRIGGER storage_locations_fts_update;
DROP TRIGGER node_metadata_fts_delete;
DROP TRIGGER node_metadata_fts_update;
DROP TRIGGER node_metadata_fts_insert;
DROP TRIGGER media_nodes_fts_delete;
DROP TRIGGER media_nodes_fts_update;
DROP TRIGGER media_nodes_fts_insert;
DROP VIEW v_media_nodes_search;

CREATE VIEW v_media_nodes_search AS
SELECT n.id AS rowid, n.file_name,
       CASE WHEN substr(n.file_path, 1, length(rtrim(s.root_path, '/')) + 1) = rtrim(s.root_path, '/') || '/'
            THEN substr(n.file_path, length(rtrim(s.root_path, '/')) + 2)
            ELSE n.file_path END AS relative_path,
       coalesce(n.camera_model, '') || ' ' || coalesce(n.lens_model, '') || ' ' ||
       coalesce((SELECT group_concat(value, ' ') FROM node_metadata
                 WHERE node_id = n.id AND key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal',
                      'project_name', 'timeline_name')), '') || ' ' ||
       coalesce((SELECT group_concat(tag, ' ') FROM asset_tags WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(text, ' ') FROM asset_annotations WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT city || ' ' || admin1 || ' ' || country FROM node_locations WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(p.name, ' ') FROM node_places np JOIN places p ON p.id = np.place_id
                 WHERE np.node_id = n.id), '') AS meta
FROM media_nodes n JOIN storage_locations s ON s.id = n.storage_location_id;

-- +goose StatementBegin
CREATE TRIGGER media_nodes_fts_insert AFTER INSERT ON media_nodes BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = new.id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER media_nodes_fts_update AFTER UPDATE OF file_name, file_path, storage_location_id, camera_model, lens_model ON media_nodes BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER media_nodes_fts_delete AFTER DELETE ON media_nodes BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_metadata_fts_insert AFTER INSERT ON node_metadata
WHEN new.key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal', 'project_name', 'timeline_name')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_metadata_fts_update AFTER UPDATE ON node_metadata
WHEN old.key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal', 'project_name', 'timeline_name') OR new.key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal', 'project_name', 'timeline_name')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_metadata_fts_delete AFTER DELETE ON node_metadata
WHEN old.key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal', 'project_name', 'timeline_name')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER storage_locations_fts_update AFTER UPDATE OF root_path ON storage_locations
WHEN old.root_path IS NOT new.root_path
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (SELECT id FROM media_nodes WHERE storage_location_id = new.id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT v.rowid, v.file_name, v.relative_path, v.meta FROM v_media_nodes_search v
    JOIN media_nodes n ON n.id = v.rowid WHERE n.storage_location_id = new.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_tags_fts_insert AFTER INSERT ON asset_tags BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = new.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_tags_fts_update AFTER UPDATE ON asset_tags BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_tags_fts_delete AFTER DELETE ON asset_tags BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = old.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_annotations_fts_insert AFTER INSERT ON asset_annotations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = new.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_annotations_fts_update AFTER UPDATE ON asset_annotations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_annotations_fts_delete AFTER DELETE ON asset_annotations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = old.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_locations_fts_insert AFTER INSERT ON node_locations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_locations_fts_update AFTER UPDATE ON node_locations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_locations_fts_delete AFTER DELETE ON node_locations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_places_fts_insert AFTER INSERT ON node_places BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_places_fts_delete AFTER DELETE ON node_places BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id);
END;
-- +goose StatementEnd

-- A rename changes the indexed text of every node in the place.
-- +goose StatementBegin
CREATE TRIGGER places_fts_update AFTER UPDATE OF name ON places
WHEN old.name IS NOT new.name
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (SELECT node_id FROM node_places WHERE place_id = new.id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT v.rowid, v.file_name, v.relative_path, v.meta FROM v_media_nodes_search v
    WHERE v.rowid IN (SELECT node_id FROM node_places WHERE place_id = new.id);
END;
-- +goose StatementEnd

DELETE FROM media_nodes_fts;
INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search;

-- +goose Down
DROP TRIGGER places_fts_update;
DROP TRIGGER node_places_fts_delete;
DROP TRIGGER node_places_fts_insert;
DROP TRIGGER node_locations_fts_delete;
DROP TRIGGER node_locations_fts_update;
DROP TRIGGER node_locations_fts_insert;
DROP TRIGGER asset_annotations_fts_delete;
DROP TRIGGER asset_annotations_fts_update;
DROP TRIGGER asset_annotations_fts_insert;
DROP TRIGGER asset_tags_fts_delete;
DROP TRIGGER asset_tags_fts_update;
DROP TRIGGER asset_tags_fts_insert;
DROP TRIGGER storage_locations_fts_update;
DROP TRIGGER node_metadata_fts_delete;
DROP TRIGGER node_metadata_fts_update;
DROP TRIGGER node_metadata_fts_insert;
DROP TRIGGER media_nodes_fts_delete;
DROP TRIGGER media_nodes_fts_update;
DROP TRIGGER media_nodes_fts_insert;
DROP VIEW v_media_nodes_search;
DROP TABLE node_places;
DROP TABLE places;
DROP TABLE node_locations;

CREATE VIEW v_media_nodes_search AS
SELECT n.id AS rowid, n.file_name,
       CASE WHEN substr(n.file_path, 1, length(rtrim(s.root_path, '/')) + 1) = rtrim(s.root_path, '/') || '/'
            THEN substr(n.file_path, length(rtrim(s.root_path, '/')) + 2)
            ELSE n.file_path END AS relative_path,
       coalesce(n.camera_model, '') || ' ' || coalesce(n.lens_model, '') || ' ' ||
       coalesce((SELECT group_concat(value, ' ') FROM node_metadata
                 WHERE node_id = n.id AND key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal',
                      'project_name', 'timeline_name')), '') || ' ' ||
       coalesce((SELECT group_concat(tag, ' ') FROM asset_tags WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(text, ' ') FROM asset_annotations WHERE node_id = n.id), '') AS meta
FROM media_nodes n JOIN storage_locations s ON s.id = n.storage_location_id;

-- +goose StatementBegin
CREATE TRIGGER media_nodes_fts_insert AFTER INSERT ON media_nodes BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = new.id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER media_nodes_fts_update AFTER UPDATE OF file_name, file_path, storage_location_id, camera_model, lens_model ON media_nodes BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER media_nodes_fts_delete AFTER DELETE ON media_nodes BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_metadata_fts_insert AFTER INSERT ON node_metadata
WHEN new.key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal', 'project_name', 'timeline_name')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_metadata_fts_update AFTER UPDATE ON node_metadata
WHEN old.key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal', 'project_name', 'timeline_name') OR new.key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal', 'project_name', 'timeline_name')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_metadata_fts_delete AFTER DELETE ON node_metadata
WHEN old.key IN ('EXIF:Make', 'EXIF:Model', 'EXIF:LensModel', 'EXIF:DateTimeOriginal', 'project_name', 'timeline_name')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER storage_locations_fts_update AFTER UPDATE OF root_path ON storage_locations
WHEN old.root_path IS NOT new.root_path
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (SELECT id FROM media_nodes WHERE storage_location_id = new.id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT v.rowid, v.file_name, v.relative_path, v.meta FROM v_media_nodes_search v
    JOIN media_nodes n ON n.id = v.rowid WHERE n.storage_location_id = new.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_tags_fts_insert AFTER INSERT ON asset_tags BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = new.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_tags_fts_update AFTER UPDATE ON asset_tags BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_tags_fts_delete AFTER DELETE ON asset_tags BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = old.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_annotations_fts_insert AFTER INSERT ON asset_annotations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = new.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_annotations_fts_update AFTER UPDATE ON asset_annotations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_annotations_fts_delete AFTER DELETE ON asset_annotations BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = old.node_id;
END;
-- +goose StatementEnd

DELETE FROM media_nodes_fts;
INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search;
