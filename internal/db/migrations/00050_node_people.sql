-- +goose Up
CREATE TABLE node_people (
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    person_name TEXT NOT NULL CHECK (length(person_name) BETWEEN 1 AND 128),
    source TEXT NOT NULL CHECK (source IN ('immich', 'lineage', 'user')),
    immich_person_id TEXT,
    source_node_id INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (node_id, person_name)
);
CREATE INDEX idx_node_people_name ON node_people(person_name, node_id);
CREATE TABLE node_people_hidden (
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    person_name TEXT NOT NULL CHECK (length(person_name) BETWEEN 1 AND 128),
    PRIMARY KEY (node_id, person_name)
) WITHOUT ROWID;

DROP TRIGGER node_locations_fts_insert;
DROP TRIGGER node_locations_fts_update;
DROP TRIGGER node_locations_fts_delete;
DROP TRIGGER node_places_fts_insert;
DROP TRIGGER node_places_fts_delete;
DROP TRIGGER places_fts_update;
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
                 WHERE np.node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(person_name, ' ') FROM node_people WHERE node_id = n.id), '') AS meta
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

-- +goose StatementBegin
CREATE TRIGGER node_people_fts_insert AFTER INSERT ON node_people BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_people_fts_update AFTER UPDATE ON node_people BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_people_fts_delete AFTER DELETE ON node_people BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id);
END;
-- +goose StatementEnd

DELETE FROM media_nodes_fts;
INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search;

-- +goose Down
DROP TRIGGER node_people_fts_insert;
DROP TRIGGER node_people_fts_update;
DROP TRIGGER node_people_fts_delete;
DROP TRIGGER node_locations_fts_insert;
DROP TRIGGER node_locations_fts_update;
DROP TRIGGER node_locations_fts_delete;
DROP TRIGGER node_places_fts_insert;
DROP TRIGGER node_places_fts_delete;
DROP TRIGGER places_fts_update;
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

DROP TABLE node_people_hidden;
DROP TABLE node_people;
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
