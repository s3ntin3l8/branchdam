-- +goose NO TRANSACTION
-- +goose Up
--
-- Catalog snapshots (POST /api/v1/agent/catalog-snapshot): the ratings,
-- picks, colour labels and edit state a desktop photo catalog (Luminar Neo
-- first) holds for the nodes branchDAM knows.
--
-- catalog_annotations is the source of truth, one row per
-- (app, catalog_key, node_id). Two projections are derived from it in the
-- same transaction as the write:
--   asset_fields source 'catalog' (rating, label); precedence
--     user > catalog > assistant > embedded.
--   asset_tags source 'catalog' (the tags pick and reject); precedence
--     user > assistant > catalog > embedded > auto > lineage.
-- Edit state stays only in catalog_annotations.
--
-- SQLite cannot ALTER a CHECK constraint, so asset_fields and asset_tags are
-- rebuilt (00057 recipe). Their FTS triggers go with the dropped tables and
-- are recreated verbatim (00057 for asset_tags, 00067 for asset_fields).
-- legacy_alter_table keeps the RENAME from re-validating the search view and
-- the triggers on other tables that read asset_tags and the effective view,
-- which keep their names. On failure before COMMIT the caller must discard
-- the connection.
PRAGMA foreign_keys = OFF;
PRAGMA legacy_alter_table = ON;
BEGIN TRANSACTION;

CREATE TABLE catalog_annotations (
    id INTEGER PRIMARY KEY,
    app TEXT NOT NULL CHECK (length(app) BETWEEN 1 AND 64),
    catalog_key TEXT NOT NULL CHECK (length(catalog_key) BETWEEN 1 AND 128),
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    -- NULL means none (the wire's 0 or absent).
    rating INTEGER CHECK (rating IS NULL OR rating BETWEEN 1 AND 5),
    pick TEXT CHECK (pick IS NULL OR pick IN ('pick', 'reject')),
    color_label TEXT,
    edited_at INTEGER,
    -- A JSON array of tool names.
    edit_tools_json TEXT CHECK (edit_tools_json IS NULL OR json_valid(edit_tools_json)),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
    -- Strictly increasing across the table, bumped on every content change:
    -- the recency order between catalogs (updated_at has one-second
    -- granularity and does not advance under a fixed clock).
    revision INTEGER NOT NULL DEFAULT 0,
    UNIQUE (app, catalog_key, node_id)
);
CREATE INDEX ix_catalog_annotations_node ON catalog_annotations (node_id);
-- The next revision is MAX(revision) + 1 on every upsert: an index keeps that
-- a lookup, not a table scan, at the 50,000-item snapshot cap.
CREATE INDEX ix_catalog_annotations_revision ON catalog_annotations (revision);

-- asset_tags: widen source to include catalog.
DROP VIEW v_asset_fields_effective;
DROP TABLE IF EXISTS asset_tags_new;
CREATE TABLE asset_tags_new (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    tag TEXT NOT NULL CHECK (length(tag) BETWEEN 1 AND 64 AND tag = lower(trim(tag))),
    source TEXT NOT NULL CHECK (source IN ('user', 'assistant', 'catalog', 'embedded', 'lineage', 'auto')),
    created_by_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    pat_id INTEGER REFERENCES user_pats(id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    confidence REAL,
    model TEXT,
    source_node_id INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    UNIQUE (node_id, tag)
);
INSERT INTO asset_tags_new (id, node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id)
SELECT id, node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id FROM asset_tags;
DROP TABLE asset_tags;
ALTER TABLE asset_tags_new RENAME TO asset_tags;
CREATE INDEX idx_asset_tags_tag ON asset_tags (tag);
CREATE INDEX idx_asset_tags_revert ON asset_tags (source, pat_id, created_at);
CREATE INDEX idx_asset_tags_source_node ON asset_tags (source_node_id) WHERE source_node_id IS NOT NULL;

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

-- asset_fields: widen source to include catalog (user_id stays NULL for
-- embedded and catalog rows: the file or a catalog, not a person, set them).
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

-- The one definition of "effective" (internal/fields.Rank): user > catalog >
-- assistant > embedded. Nodes with no catalog rows keep their old result.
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

DROP TABLE IF EXISTS migration_00108_up_fk_guard;
CREATE TEMP TABLE migration_00108_up_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
-- Table-valued PRAGMA form so a violation becomes a CHECK failure; Goose
-- discards rows returned by a bare PRAGMA in NO TRANSACTION mode.
INSERT INTO migration_00108_up_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00108_up_fk_guard;

COMMIT;
PRAGMA legacy_alter_table = OFF;
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
PRAGMA legacy_alter_table = ON;
BEGIN TRANSACTION;

-- Catalog rows are derived from catalog_annotations, which goes with them.
-- Delete them first: their FTS triggers read the effective view.
DELETE FROM asset_tags WHERE source = 'catalog';
DELETE FROM asset_fields WHERE source = 'catalog';
DROP TABLE catalog_annotations;
DROP VIEW v_asset_fields_effective;

DROP TABLE IF EXISTS asset_tags_new;
CREATE TABLE asset_tags_new (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    tag TEXT NOT NULL CHECK (length(tag) BETWEEN 1 AND 64 AND tag = lower(trim(tag))),
    source TEXT NOT NULL CHECK (source IN ('user', 'assistant', 'embedded', 'lineage', 'auto')),
    created_by_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    pat_id INTEGER REFERENCES user_pats(id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    confidence REAL,
    model TEXT,
    source_node_id INTEGER REFERENCES media_nodes(id) ON DELETE RESTRICT,
    UNIQUE (node_id, tag)
);
INSERT INTO asset_tags_new (id, node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id)
SELECT id, node_id, tag, source, created_by_user_id, pat_id, created_at, confidence, model, source_node_id FROM asset_tags;
DROP TABLE asset_tags;
ALTER TABLE asset_tags_new RENAME TO asset_tags;
CREATE INDEX idx_asset_tags_tag ON asset_tags (tag);
CREATE INDEX idx_asset_tags_revert ON asset_tags (source, pat_id, created_at);
CREATE INDEX idx_asset_tags_source_node ON asset_tags (source_node_id) WHERE source_node_id IS NOT NULL;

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

DROP TABLE IF EXISTS asset_fields_new;
CREATE TABLE asset_fields_new (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    field TEXT NOT NULL CHECK (field IN ('rating', 'label', 'title', 'caption', 'creator', 'copyright')),
    value TEXT NOT NULL CHECK (length(value) BETWEEN 1 AND 2000),
    source TEXT NOT NULL CHECK (source IN ('user', 'assistant', 'embedded')),
    user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK (source = 'embedded' OR user_id IS NOT NULL),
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
      AND (CASE g.source WHEN 'user' THEN 0 WHEN 'assistant' THEN 1 ELSE 2 END)
        < (CASE f.source WHEN 'user' THEN 0 WHEN 'assistant' THEN 1 ELSE 2 END));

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

DROP TABLE IF EXISTS migration_00108_down_fk_guard;
CREATE TEMP TABLE migration_00108_down_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00108_down_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00108_down_fk_guard;

COMMIT;
PRAGMA legacy_alter_table = OFF;
PRAGMA foreign_keys = ON;
