-- +goose NO TRANSACTION
-- +goose Up
--
-- Widen node_people.source for face recognition (internal/faces):
--   faces       -- a named face cluster matched in this node's own frames
--   faces_proxy -- copied from the node's PROXY_OF master
-- Kept apart from 'lineage' on purpose: DeleteStalePeopleLineage deletes any
-- 'lineage' row its upward export-to-master rule does not explain.
--
-- SQLite cannot ALTER a CHECK constraint, so the table is rebuilt
-- (00032 recipe). Goose runs NO TRANSACTION statements one at a time through
-- the single-connection writer pool, so the PRAGMA and the explicit
-- transaction share one session. On failure before COMMIT the caller must
-- discard the connection.
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

-- The search view and every FTS trigger read node_people (or the view), and
-- a rename fails while they reference a dropped table: drop them first and
-- recreate them verbatim from 00050 afterwards.
DROP TRIGGER node_people_fts_delete;
DROP TRIGGER node_people_fts_update;
DROP TRIGGER node_people_fts_insert;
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

DROP TABLE IF EXISTS node_people_new;
CREATE TABLE node_people_new (
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    person_name TEXT NOT NULL CHECK (length(person_name) BETWEEN 1 AND 128),
    source TEXT NOT NULL CHECK (source IN ('immich', 'lineage', 'user', 'faces', 'faces_proxy')),
    immich_person_id TEXT,
    source_node_id INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (node_id, person_name)
);
INSERT INTO node_people_new (node_id, person_name, source, immich_person_id, source_node_id, created_at)
SELECT node_id, person_name, source, immich_person_id, source_node_id, created_at FROM node_people;
DROP TABLE node_people;
ALTER TABLE node_people_new RENAME TO node_people;
CREATE INDEX idx_node_people_name ON node_people(person_name, node_id);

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

-- Rows changed while the triggers were gone (Down deletes face names).
DELETE FROM media_nodes_fts;
INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search;

DROP TABLE IF EXISTS migration_00055_up_fk_guard;
CREATE TEMP TABLE migration_00055_up_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
-- Table-valued PRAGMA form so a violation becomes a CHECK failure; Goose
-- discards rows returned by a bare PRAGMA in NO TRANSACTION mode.
INSERT INTO migration_00055_up_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00055_up_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

-- The search view and every FTS trigger read node_people (or the view), and
-- a rename fails while they reference a dropped table: drop them first and
-- recreate them verbatim from 00050 afterwards.
DROP TRIGGER node_people_fts_delete;
DROP TRIGGER node_people_fts_update;
DROP TRIGGER node_people_fts_insert;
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

DROP TABLE IF EXISTS node_people_new;
DELETE FROM node_people WHERE source IN ('faces', 'faces_proxy');
CREATE TABLE node_people_new (
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    person_name TEXT NOT NULL CHECK (length(person_name) BETWEEN 1 AND 128),
    source TEXT NOT NULL CHECK (source IN ('immich', 'lineage', 'user')),
    immich_person_id TEXT,
    source_node_id INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (node_id, person_name)
);
INSERT INTO node_people_new (node_id, person_name, source, immich_person_id, source_node_id, created_at)
SELECT node_id, person_name, source, immich_person_id, source_node_id, created_at FROM node_people;
DROP TABLE node_people;
ALTER TABLE node_people_new RENAME TO node_people;
CREATE INDEX idx_node_people_name ON node_people(person_name, node_id);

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

-- Rows changed while the triggers were gone (Down deletes face names).
DELETE FROM media_nodes_fts;
INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search;

DROP TABLE IF EXISTS migration_00055_down_fk_guard;
CREATE TEMP TABLE migration_00055_down_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
-- Table-valued PRAGMA form so a violation becomes a CHECK failure; Goose
-- discards rows returned by a bare PRAGMA in NO TRANSACTION mode.
INSERT INTO migration_00055_down_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00055_down_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;
