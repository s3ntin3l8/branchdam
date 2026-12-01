-- +goose Up
-- Editable descriptive fields, one row per (node, field, source). The
-- effective value is the highest-precedence source present:
-- user > assistant > embedded. embedded rows are projected from the file's
-- own node_metadata (internal/fields) on every commit; user rows are written
-- by PUT /api/v1/assets/{id}/fields/{field} and never touched by a scan.
-- Values are not range-checked here: a file can carry a rating of -1 or a
-- label outside the fixed set, and a CHECK an embedded value can violate
-- would fail the ingest. The route validates what a user writes.
CREATE TABLE asset_fields (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT,
    field TEXT NOT NULL CHECK (field IN ('rating', 'label', 'title', 'caption', 'creator', 'copyright')),
    value TEXT NOT NULL CHECK (length(value) BETWEEN 1 AND 2000),
    source TEXT NOT NULL CHECK (source IN ('user', 'assistant', 'embedded')),
    -- NULL only for embedded rows: the file, not a person, set them.
    user_id INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK (source = 'embedded' OR user_id IS NOT NULL),
    UNIQUE (node_id, field, source)
);
CREATE INDEX idx_asset_fields_field ON asset_fields (field, node_id);

-- The one definition of "effective": the row no higher-precedence row for
-- the same (node, field) outranks. GET, the rating/label filters and FTS
-- all read this view.
CREATE VIEW v_asset_fields_effective AS
SELECT f.node_id, f.field, f.value, f.source
FROM asset_fields f
WHERE NOT EXISTS (
    SELECT 1 FROM asset_fields g
    WHERE g.node_id = f.node_id AND g.field = f.field
      AND (CASE g.source WHEN 'user' THEN 0 WHEN 'assistant' THEN 1 ELSE 2 END)
        < (CASE f.source WHEN 'user' THEN 0 WHEN 'assistant' THEN 1 ELSE 2 END));

-- Backfill the embedded rows from what scans already stored. The key
-- order per field matches internal/fields.embeddedKeys (first present
-- key wins); values are trimmed of spaces, tabs and newlines (as
-- strings.TrimSpace does for the ASCII ones), and truncated to 2000
-- characters.
INSERT INTO asset_fields (node_id, field, value, source)
WITH k(key, field, priority) AS (VALUES
    ('XMP:Rating', 'rating', 0),
    ('XMP:Label', 'label', 0),
    ('XMP:Title', 'title', 0),
    ('XMP:Description', 'caption', 0),
    ('EXIF:ImageDescription', 'caption', 1),
    ('XMP:Creator', 'creator', 0),
    ('EXIF:Artist', 'creator', 1),
    ('XMP:Credit', 'creator', 2),
    ('XMP:Rights', 'copyright', 0),
    ('EXIF:Copyright', 'copyright', 1)),
ranked AS (
    SELECT m.node_id, k.field, trim(substr(trim(m.value, ' ' || char(9, 10, 13)), 1, 2000), ' ' || char(9, 10, 13)) AS value,
           row_number() OVER (PARTITION BY m.node_id, k.field ORDER BY k.priority) AS rn
    FROM node_metadata m JOIN k ON k.key = m.key
    WHERE m.source = 'exiftool' AND trim(m.value, ' ' || char(9, 10, 13)) <> '')
SELECT node_id, field, value, 'embedded' FROM ranked WHERE rn = 1
ORDER BY node_id, field;

-- Search reads the effective text fields instead of the raw EXIF keys, so
-- an overridden file value no longer matches.
DELETE FROM searchable_metadata_keys
WHERE key IN ('EXIF:ImageDescription', 'EXIF:Artist', 'EXIF:Copyright');

DROP VIEW v_media_nodes_search;
CREATE VIEW v_media_nodes_search AS
SELECT n.id AS rowid, n.file_name,
       CASE WHEN substr(n.file_path, 1, length(rtrim(s.root_path, '/')) + 1) = rtrim(s.root_path, '/') || '/'
            THEN substr(n.file_path, length(rtrim(s.root_path, '/')) + 2)
            ELSE n.file_path END AS relative_path,
       coalesce(n.camera_model, '') || ' ' || coalesce(n.lens_model, '') || ' ' ||
       coalesce((SELECT group_concat(m.value, ' ') FROM node_metadata m
                 JOIN searchable_metadata_keys k ON k.key = m.key
                 WHERE m.node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(tag, ' ') FROM asset_tags WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(text, ' ') FROM asset_annotations WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(ef.value, ' ') FROM v_asset_fields_effective ef
                 WHERE ef.node_id = n.id AND ef.field IN ('title', 'caption', 'creator', 'copyright')), '') || ' ' ||
       coalesce((SELECT city || ' ' || admin1 || ' ' || country FROM node_locations WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(p.name, ' ') FROM node_places np JOIN places p ON p.id = np.place_id
                 WHERE np.node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(person_name, ' ') FROM node_people WHERE node_id = n.id), '') AS meta
FROM media_nodes n JOIN storage_locations s ON s.id = n.storage_location_id;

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

INSERT INTO media_nodes_fts(media_nodes_fts) VALUES ('delete-all');
INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search;

-- +goose Down
DROP TRIGGER asset_fields_fts_delete;
DROP TRIGGER asset_fields_fts_update;
DROP TRIGGER asset_fields_fts_insert;
DROP VIEW v_media_nodes_search;

-- The 00066 view.
CREATE VIEW v_media_nodes_search AS
SELECT n.id AS rowid, n.file_name,
       CASE WHEN substr(n.file_path, 1, length(rtrim(s.root_path, '/')) + 1) = rtrim(s.root_path, '/') || '/'
            THEN substr(n.file_path, length(rtrim(s.root_path, '/')) + 2)
            ELSE n.file_path END AS relative_path,
       coalesce(n.camera_model, '') || ' ' || coalesce(n.lens_model, '') || ' ' ||
       coalesce((SELECT group_concat(m.value, ' ') FROM node_metadata m
                 JOIN searchable_metadata_keys k ON k.key = m.key
                 WHERE m.node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(tag, ' ') FROM asset_tags WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(text, ' ') FROM asset_annotations WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT city || ' ' || admin1 || ' ' || country FROM node_locations WHERE node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(p.name, ' ') FROM node_places np JOIN places p ON p.id = np.place_id
                 WHERE np.node_id = n.id), '') || ' ' ||
       coalesce((SELECT group_concat(person_name, ' ') FROM node_people WHERE node_id = n.id), '') AS meta
FROM media_nodes n JOIN storage_locations s ON s.id = n.storage_location_id;

INSERT OR IGNORE INTO searchable_metadata_keys(key) VALUES
    ('EXIF:ImageDescription'),
    ('EXIF:Artist'),
    ('EXIF:Copyright');

DROP VIEW v_asset_fields_effective;
DROP TABLE asset_fields;

INSERT INTO media_nodes_fts(media_nodes_fts) VALUES ('delete-all');
INSERT INTO media_nodes_fts(rowid, file_name, relative_path, meta)
SELECT rowid, file_name, relative_path, meta FROM v_media_nodes_search;
