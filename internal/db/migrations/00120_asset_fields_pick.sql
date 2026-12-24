-- +goose NO TRANSACTION
-- +goose Up
--
-- Pick/reject becomes an asset field (docs/curation.md 2.1): asset_fields
-- field 'pick', values pick, reject and none, with the usual precedence
-- user > catalog > assistant > embedded. SQLite cannot ALTER a CHECK
-- constraint, so the table is rebuilt (the 00108 recipe): its FTS triggers
-- go with the dropped table and are recreated verbatim.
PRAGMA foreign_keys = OFF;
PRAGMA legacy_alter_table = ON;
BEGIN TRANSACTION;

DROP VIEW v_asset_fields_effective;
DROP TABLE IF EXISTS asset_fields_new;
CREATE TABLE asset_fields_new (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    field TEXT NOT NULL CHECK (field IN ('rating', 'pick', 'label', 'title', 'caption', 'creator', 'copyright')),
    value TEXT NOT NULL CHECK (length(value) BETWEEN 1 AND 2000),
    source TEXT NOT NULL CHECK (source IN ('user', 'catalog', 'assistant', 'embedded')),
    user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK (source IN ('embedded', 'catalog') OR user_id IS NOT NULL),
    UNIQUE (node_id, field, source)
);
INSERT INTO asset_fields_new (id, node_id, field, value, source, user_id, updated_at)
SELECT id, node_id, field, value, source, user_id, updated_at FROM asset_fields;
DROP TABLE asset_fields;
ALTER TABLE asset_fields_new RENAME TO asset_fields;
CREATE INDEX idx_asset_fields_field ON asset_fields (field, node_id);

CREATE VIEW v_asset_fields_effective AS
SELECT f.node_id, f.field, f.value, f.source
FROM asset_fields f
WHERE NOT EXISTS (
    SELECT 1 FROM asset_fields g
    WHERE g.node_id = f.node_id AND g.field = f.field
      AND (CASE g.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END)
        < (CASE f.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END));

-- +goose StatementBegin
CREATE TRIGGER asset_fields_fts_insert AFTER INSERT ON asset_fields
WHEN new.field IN ('title', 'caption', 'creator', 'copyright')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = new.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_fields_fts_update AFTER UPDATE ON asset_fields
WHEN old.field IN ('title', 'caption', 'creator', 'copyright') OR new.field IN ('title', 'caption', 'creator', 'copyright')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_fields_fts_delete AFTER DELETE ON asset_fields
WHEN old.field IN ('title', 'caption', 'creator', 'copyright')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = old.node_id;
END;
-- +goose StatementEnd

-- Backfill what is already stored. XMP:Flag was not persisted before this
-- migration (the bumped probe version re-reads the files for it), so the
-- only embedded signal here is a rating of -1. The catalog value is the most
-- recently revised annotation with a pick, as internal/catalog projects it.
INSERT INTO asset_fields (node_id, field, value, source)
SELECT node_id, 'pick', 'reject', 'embedded' FROM node_metadata
WHERE source = 'exiftool' AND key = 'XMP:Rating'
  AND trim(value, ' ' || char(9, 10, 13)) = '-1'
ORDER BY node_id;

INSERT INTO asset_fields (node_id, field, value, source)
SELECT ca.node_id, 'pick', ca.pick, 'catalog' FROM catalog_annotations ca
WHERE ca.pick IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM catalog_annotations ca2
    WHERE ca2.node_id = ca.node_id AND ca2.pick IS NOT NULL
      AND (ca2.revision > ca.revision OR (ca2.revision = ca.revision AND ca2.id > ca.id)))
ORDER BY ca.node_id;

DROP TABLE IF EXISTS migration_00120_up_fk_guard;
CREATE TEMP TABLE migration_00120_up_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00120_up_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00120_up_fk_guard;

COMMIT;
PRAGMA legacy_alter_table = OFF;
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
PRAGMA legacy_alter_table = ON;
BEGIN TRANSACTION;

DELETE FROM asset_fields WHERE field = 'pick';
DROP VIEW v_asset_fields_effective;
DROP TABLE IF EXISTS asset_fields_new;
CREATE TABLE asset_fields_new (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    field TEXT NOT NULL CHECK (field IN ('rating', 'label', 'title', 'caption', 'creator', 'copyright')),
    value TEXT NOT NULL CHECK (length(value) BETWEEN 1 AND 2000),
    source TEXT NOT NULL CHECK (source IN ('user', 'catalog', 'assistant', 'embedded')),
    user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK (source IN ('embedded', 'catalog') OR user_id IS NOT NULL),
    UNIQUE (node_id, field, source)
);
INSERT INTO asset_fields_new (id, node_id, field, value, source, user_id, updated_at)
SELECT id, node_id, field, value, source, user_id, updated_at FROM asset_fields;
DROP TABLE asset_fields;
ALTER TABLE asset_fields_new RENAME TO asset_fields;
CREATE INDEX idx_asset_fields_field ON asset_fields (field, node_id);

CREATE VIEW v_asset_fields_effective AS
SELECT f.node_id, f.field, f.value, f.source
FROM asset_fields f
WHERE NOT EXISTS (
    SELECT 1 FROM asset_fields g
    WHERE g.node_id = f.node_id AND g.field = f.field
      AND (CASE g.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END)
        < (CASE f.source WHEN 'user' THEN 0 WHEN 'catalog' THEN 1 WHEN 'assistant' THEN 2 ELSE 3 END));

-- +goose StatementBegin
CREATE TRIGGER asset_fields_fts_insert AFTER INSERT ON asset_fields
WHEN new.field IN ('title', 'caption', 'creator', 'copyright')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = new.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = new.node_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_fields_fts_update AFTER UPDATE ON asset_fields
WHEN old.field IN ('title', 'caption', 'creator', 'copyright') OR new.field IN ('title', 'caption', 'creator', 'copyright')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid IN (old.node_id, new.node_id);
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid IN (old.node_id, new.node_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER asset_fields_fts_delete AFTER DELETE ON asset_fields
WHEN old.field IN ('title', 'caption', 'creator', 'copyright')
BEGIN
    DELETE FROM media_nodes_fts WHERE rowid = old.node_id;
    INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
    SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search WHERE rowid = old.node_id;
END;
-- +goose StatementEnd

DROP TABLE IF EXISTS migration_00120_down_fk_guard;
CREATE TEMP TABLE migration_00120_down_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00120_down_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00120_down_fk_guard;

COMMIT;
PRAGMA legacy_alter_table = OFF;
PRAGMA foreign_keys = ON;
