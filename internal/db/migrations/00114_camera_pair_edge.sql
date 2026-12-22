-- +goose NO TRANSACTION
-- Adds the CAMERA_PAIR relationship type: the in-camera RAW+JPEG (or HEIC)
-- pair a camera writes for one shutter release. Source is the RAW, target the
-- camera's own still. It is not an export and never authorises pruning, so no
-- prune or verified-ancestor query lists it. SQLite cannot ALTER a CHECK, so
-- media_edges is rebuilt as 00088 did. Every view that reads media_edges is
-- dropped first (a rename refuses to run while a view points at a dropped
-- table) and recreated.
--
-- version_edges_cover/rest list CAMERA_PAIR beside DERIVED_FROM and
-- FINAL_EXPORT, so a pair that was a version stack (JPEG cover, RAW folded
-- under it) is still one once the startup pass retypes its edge.

-- +goose Up
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

DROP VIEW version_edges;
DROP VIEW version_edges_rest;
DROP VIEW version_edges_cover;
DROP VIEW preview_clip_candidates;
DROP VIEW companion_nodes;
DROP VIEW companion_edges;
DROP VIEW v_media_edges_resolved;

DROP TABLE IF EXISTS media_edges_new;
CREATE TABLE media_edges_new (
    id                INTEGER PRIMARY KEY,
    source_node_id    INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT, -- parent / ancestor
    target_node_id    INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT, -- child / derivative
    relationship_type TEXT NOT NULL
        CHECK (relationship_type IN ('DERIVED_FROM','FINAL_EXPORT','PROXY_OF','PROJECT_SIDECAR','DUPLICATE_OF','FRAME_OF','CAMERA_PAIR')),
    confidence    REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    tier          INTEGER NOT NULL CHECK (tier IN (1,2,3)),
    resolver      TEXT NOT NULL,
    evidence_json TEXT NOT NULL DEFAULT '{}',
    review_state  TEXT NOT NULL DEFAULT 'NEEDS_REVIEW'
        CHECK (review_state IN ('AUTO_ACCEPTED','NEEDS_REVIEW','CONFIRMED','REJECTED')),
    reviewed_at   INTEGER,
    reviewed_by   TEXT,
    created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    is_active     INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0, 1)),
    review_source TEXT CHECK (review_source IN ('human','assistant')),
    CHECK (source_node_id <> target_node_id),
    CHECK (review_state NOT IN ('CONFIRMED','REJECTED') OR reviewed_at IS NOT NULL),
    UNIQUE (source_node_id, target_node_id, relationship_type)
);

INSERT INTO media_edges_new (
    id, source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state, reviewed_at, reviewed_by,
    created_at, updated_at, is_active, review_source
)
SELECT
    id, source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state, reviewed_at, reviewed_by,
    created_at, updated_at, is_active, review_source
FROM media_edges;
DROP TABLE media_edges;
ALTER TABLE media_edges_new RENAME TO media_edges;

CREATE INDEX ix_media_edges_target ON media_edges(target_node_id);
CREATE INDEX ix_media_edges_source ON media_edges(source_node_id);
CREATE INDEX ix_media_edges_audit ON media_edges(review_state, confidence DESC)
    WHERE review_state = 'NEEDS_REVIEW';

CREATE VIEW v_media_edges_resolved AS
SELECT
    e.id, e.source_node_id, e.target_node_id, e.relationship_type,
    e.confidence, e.tier, e.resolver, e.evidence_json,
    e.review_state, e.reviewed_at, e.reviewed_by, e.review_source,
    e.created_at, e.updated_at,
    p.lifecycle_state AS parent_lifecycle_state,
    c.lifecycle_state AS child_lifecycle_state,
    (p.lifecycle_state IN ('ACTIVE','HIDDEN')) AS parent_alive,
    (p.lifecycle_state = 'MISSING') AS parent_missing
FROM media_edges e
JOIN media_nodes p ON p.id = e.source_node_id
JOIN media_nodes c ON c.id = e.target_node_id
WHERE e.is_active = 1;

CREATE VIEW companion_edges AS
SELECT e.id AS edge_id,
       e.target_node_id AS node_id,
       e.source_node_id AS parent_id,
       e.is_active,
       e.review_state
FROM media_edges e
JOIN media_nodes n ON n.id = e.target_node_id
JOIN media_nodes pn ON pn.id = e.source_node_id
WHERE (e.relationship_type = 'PROXY_OF' AND lower(ltrim(n.file_ext, '.')) IN ('srt', 'lrf'))
   OR (e.relationship_type = 'PROJECT_SIDECAR' AND lower(ltrim(n.file_ext, '.')) = 'xmp')
   OR (e.relationship_type = 'DERIVED_FROM' AND lower(ltrim(n.file_ext, '.')) = 'aac'
       AND lower(ltrim(pn.file_ext, '.')) IN (
         '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
         'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'))
   -- A frame folds only on an accepted or human-decided edge: a NEEDS_REVIEW
   -- proposal must not hide a photo. REJECTED stays for version carry-over;
   -- companion_nodes drops it.
   OR (e.relationship_type = 'FRAME_OF' AND e.review_state <> 'NEEDS_REVIEW');

CREATE VIEW companion_nodes AS
SELECT node_id, parent_id
FROM companion_edges
WHERE is_active = 1 AND review_state <> 'REJECTED';


CREATE VIEW preview_clip_candidates AS
SELECT n.id AS node_id
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
    '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'm2ts', 'm4v', 'mkv', 'mov',
    'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv')
  AND s.tier <> 'TIER0_LOCAL_STAGING'
  AND s.is_virtual = 0
  AND NOT EXISTS (
    SELECT 1 FROM media_edges e
    JOIN media_nodes pc ON pc.id = e.target_node_id
    WHERE e.source_node_id = n.id
      AND e.relationship_type = 'PROXY_OF'
      AND e.is_active = 1
      AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND pc.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND lower(ltrim(pc.file_ext, '.')) IN (
        '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
        'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'))
  AND NOT EXISTS (
    SELECT 1 FROM media_edges e
    JOIN media_nodes m ON m.id = e.source_node_id
    WHERE e.target_node_id = n.id
      AND e.relationship_type = 'PROXY_OF'
      AND e.is_active = 1
      AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND m.lifecycle_state IN ('ACTIVE', 'HIDDEN'));

-- The cover edge, reversed: the JPEG is the parent, the RAW the child.
CREATE VIEW version_edges_cover AS
SELECT e.target_node_id AS parent_id,
       e.source_node_id AS node_id
FROM media_edges e
JOIN media_nodes r ON r.id = e.source_node_id
JOIN media_nodes j ON j.id = e.target_node_id
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR', 'PROXY_OF', 'DUPLICATE_OF')
  AND NOT EXISTS (SELECT 1 FROM companion_edges ce WHERE ce.edge_id = e.id)
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
  AND lower(ltrim(r.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
  AND lower(ltrim(j.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
  AND r.captured_at_corrected_unix IS NOT NULL
  AND j.captured_at_corrected_unix IS NOT NULL
  AND abs(r.captured_at_corrected_unix - j.captured_at_corrected_unix) <= 2
  AND NOT EXISTS (
  SELECT 1
  FROM media_edges e2
  JOIN media_nodes r2 ON r2.id = e2.source_node_id
  JOIN media_nodes j2 ON j2.id = e2.target_node_id
  WHERE e2.source_node_id = e.source_node_id
    AND e2.target_node_id < e.target_node_id
    AND e2.is_active = 1
    AND e2.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
    AND NOT EXISTS (SELECT 1 FROM companion_edges ce2 WHERE ce2.edge_id = e2.id)
    AND e2.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
    AND lower(ltrim(r2.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
    AND lower(ltrim(j2.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
    AND r2.captured_at_corrected_unix IS NOT NULL
    AND j2.captured_at_corrected_unix IS NOT NULL
    AND abs(r2.captured_at_corrected_unix - j2.captured_at_corrected_unix) <= 2
);

-- Every other version edge, as before.
CREATE VIEW version_edges_rest AS
SELECT e.source_node_id AS parent_id,
       e.target_node_id AS node_id
FROM media_edges e
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR', 'PROXY_OF', 'DUPLICATE_OF')
  AND NOT EXISTS (SELECT 1 FROM companion_edges ce WHERE ce.edge_id = e.id)
  AND NOT (
    EXISTS (
      SELECT 1
      FROM media_nodes r
      JOIN media_nodes j ON j.id = e.target_node_id
      WHERE r.id = e.source_node_id
        AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
      AND lower(ltrim(r.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
      AND lower(ltrim(j.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
      AND r.captured_at_corrected_unix IS NOT NULL
      AND j.captured_at_corrected_unix IS NOT NULL
      AND abs(r.captured_at_corrected_unix - j.captured_at_corrected_unix) <= 2
    )
    AND NOT EXISTS (
    SELECT 1
    FROM media_edges e2
    JOIN media_nodes r2 ON r2.id = e2.source_node_id
    JOIN media_nodes j2 ON j2.id = e2.target_node_id
    WHERE e2.source_node_id = e.source_node_id
      AND e2.target_node_id < e.target_node_id
      AND e2.is_active = 1
      AND e2.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND NOT EXISTS (SELECT 1 FROM companion_edges ce2 WHERE ce2.edge_id = e2.id)
      AND e2.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR')
      AND lower(ltrim(r2.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
      AND lower(ltrim(j2.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
      AND r2.captured_at_corrected_unix IS NOT NULL
      AND j2.captured_at_corrected_unix IS NOT NULL
      AND abs(r2.captured_at_corrected_unix - j2.captured_at_corrected_unix) <= 2
  )
  );

CREATE VIEW version_edges AS
SELECT parent_id, node_id FROM version_edges_cover
UNION ALL
SELECT parent_id, node_id FROM version_edges_rest;


-- A violation becomes a CHECK failure; goose discards the rows of a bare
-- PRAGMA in NO TRANSACTION mode.
DROP TABLE IF EXISTS migration_00114_fk_guard;
CREATE TEMP TABLE migration_00114_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00114_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00114_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
-- CAMERA_PAIR rows become DERIVED_FROM, the type the Pixel pairs had before
-- this migration. A pair that already has a DERIVED_FROM row would collide on
-- UNIQUE (source, target, type), so its CAMERA_PAIR row is dropped and the
-- DERIVED_FROM row keeps the lineage.
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

DROP VIEW version_edges;
DROP VIEW version_edges_rest;
DROP VIEW version_edges_cover;
DROP VIEW preview_clip_candidates;
DROP VIEW companion_nodes;
DROP VIEW companion_edges;
DROP VIEW v_media_edges_resolved;

DROP TABLE IF EXISTS media_edges_new;
CREATE TABLE media_edges_new (
    id                INTEGER PRIMARY KEY,
    source_node_id    INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT, -- parent / ancestor
    target_node_id    INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT, -- child / derivative
    relationship_type TEXT NOT NULL
        CHECK (relationship_type IN ('DERIVED_FROM','FINAL_EXPORT','PROXY_OF','PROJECT_SIDECAR','DUPLICATE_OF','FRAME_OF')),
    confidence    REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    tier          INTEGER NOT NULL CHECK (tier IN (1,2,3)),
    resolver      TEXT NOT NULL,
    evidence_json TEXT NOT NULL DEFAULT '{}',
    review_state  TEXT NOT NULL DEFAULT 'NEEDS_REVIEW'
        CHECK (review_state IN ('AUTO_ACCEPTED','NEEDS_REVIEW','CONFIRMED','REJECTED')),
    reviewed_at   INTEGER,
    reviewed_by   TEXT,
    created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    is_active     INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0, 1)),
    review_source TEXT CHECK (review_source IN ('human','assistant')),
    CHECK (source_node_id <> target_node_id),
    CHECK (review_state NOT IN ('CONFIRMED','REJECTED') OR reviewed_at IS NOT NULL),
    UNIQUE (source_node_id, target_node_id, relationship_type)
);

INSERT INTO media_edges_new (
    id, source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state, reviewed_at, reviewed_by,
    created_at, updated_at, is_active, review_source
)
SELECT
    id, source_node_id, target_node_id,
    CASE relationship_type WHEN 'CAMERA_PAIR' THEN 'DERIVED_FROM' ELSE relationship_type END,
    confidence, tier,
    resolver, evidence_json, review_state, reviewed_at, reviewed_by,
    created_at, updated_at, is_active, review_source
FROM media_edges e
WHERE e.relationship_type <> 'CAMERA_PAIR'
   OR NOT EXISTS (
       SELECT 1 FROM media_edges d
       WHERE d.source_node_id = e.source_node_id
         AND d.target_node_id = e.target_node_id
         AND d.relationship_type = 'DERIVED_FROM');
DROP TABLE media_edges;
ALTER TABLE media_edges_new RENAME TO media_edges;

CREATE INDEX ix_media_edges_target ON media_edges(target_node_id);
CREATE INDEX ix_media_edges_source ON media_edges(source_node_id);
CREATE INDEX ix_media_edges_audit ON media_edges(review_state, confidence DESC)
    WHERE review_state = 'NEEDS_REVIEW';

CREATE VIEW v_media_edges_resolved AS
SELECT
    e.id, e.source_node_id, e.target_node_id, e.relationship_type,
    e.confidence, e.tier, e.resolver, e.evidence_json,
    e.review_state, e.reviewed_at, e.reviewed_by, e.review_source,
    e.created_at, e.updated_at,
    p.lifecycle_state AS parent_lifecycle_state,
    c.lifecycle_state AS child_lifecycle_state,
    (p.lifecycle_state IN ('ACTIVE','HIDDEN')) AS parent_alive,
    (p.lifecycle_state = 'MISSING') AS parent_missing
FROM media_edges e
JOIN media_nodes p ON p.id = e.source_node_id
JOIN media_nodes c ON c.id = e.target_node_id
WHERE e.is_active = 1;

CREATE VIEW companion_edges AS
SELECT e.id AS edge_id,
       e.target_node_id AS node_id,
       e.source_node_id AS parent_id,
       e.is_active,
       e.review_state
FROM media_edges e
JOIN media_nodes n ON n.id = e.target_node_id
JOIN media_nodes pn ON pn.id = e.source_node_id
WHERE (e.relationship_type = 'PROXY_OF' AND lower(ltrim(n.file_ext, '.')) IN ('srt', 'lrf'))
   OR (e.relationship_type = 'PROJECT_SIDECAR' AND lower(ltrim(n.file_ext, '.')) = 'xmp')
   OR (e.relationship_type = 'DERIVED_FROM' AND lower(ltrim(n.file_ext, '.')) = 'aac'
       AND lower(ltrim(pn.file_ext, '.')) IN (
         '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
         'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'))
   -- A frame folds only on an accepted or human-decided edge: a NEEDS_REVIEW
   -- proposal must not hide a photo. REJECTED stays for version carry-over;
   -- companion_nodes drops it.
   OR (e.relationship_type = 'FRAME_OF' AND e.review_state <> 'NEEDS_REVIEW');

CREATE VIEW companion_nodes AS
SELECT node_id, parent_id
FROM companion_edges
WHERE is_active = 1 AND review_state <> 'REJECTED';


CREATE VIEW preview_clip_candidates AS
SELECT n.id AS node_id
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
    '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'm2ts', 'm4v', 'mkv', 'mov',
    'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv')
  AND s.tier <> 'TIER0_LOCAL_STAGING'
  AND s.is_virtual = 0
  AND NOT EXISTS (
    SELECT 1 FROM media_edges e
    JOIN media_nodes pc ON pc.id = e.target_node_id
    WHERE e.source_node_id = n.id
      AND e.relationship_type = 'PROXY_OF'
      AND e.is_active = 1
      AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND pc.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND lower(ltrim(pc.file_ext, '.')) IN (
        '3gp', 'ari', 'avi', 'braw', 'crm', 'flv', 'lrf', 'm2ts', 'm4v', 'mkv',
        'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'))
  AND NOT EXISTS (
    SELECT 1 FROM media_edges e
    JOIN media_nodes m ON m.id = e.source_node_id
    WHERE e.target_node_id = n.id
      AND e.relationship_type = 'PROXY_OF'
      AND e.is_active = 1
      AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND m.lifecycle_state IN ('ACTIVE', 'HIDDEN'));

-- The cover edge, reversed: the JPEG is the parent, the RAW the child.
CREATE VIEW version_edges_cover AS
SELECT e.target_node_id AS parent_id,
       e.source_node_id AS node_id
FROM media_edges e
JOIN media_nodes r ON r.id = e.source_node_id
JOIN media_nodes j ON j.id = e.target_node_id
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'PROXY_OF', 'DUPLICATE_OF')
  AND NOT EXISTS (SELECT 1 FROM companion_edges ce WHERE ce.edge_id = e.id)
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT')
  AND lower(ltrim(r.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
  AND lower(ltrim(j.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
  AND r.captured_at_corrected_unix IS NOT NULL
  AND j.captured_at_corrected_unix IS NOT NULL
  AND abs(r.captured_at_corrected_unix - j.captured_at_corrected_unix) <= 2
  AND NOT EXISTS (
  SELECT 1
  FROM media_edges e2
  JOIN media_nodes r2 ON r2.id = e2.source_node_id
  JOIN media_nodes j2 ON j2.id = e2.target_node_id
  WHERE e2.source_node_id = e.source_node_id
    AND e2.target_node_id < e.target_node_id
    AND e2.is_active = 1
    AND e2.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
    AND NOT EXISTS (SELECT 1 FROM companion_edges ce2 WHERE ce2.edge_id = e2.id)
    AND e2.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT')
    AND lower(ltrim(r2.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
    AND lower(ltrim(j2.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
    AND r2.captured_at_corrected_unix IS NOT NULL
    AND j2.captured_at_corrected_unix IS NOT NULL
    AND abs(r2.captured_at_corrected_unix - j2.captured_at_corrected_unix) <= 2
);

-- Every other version edge, as before.
CREATE VIEW version_edges_rest AS
SELECT e.source_node_id AS parent_id,
       e.target_node_id AS node_id
FROM media_edges e
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'PROXY_OF', 'DUPLICATE_OF')
  AND NOT EXISTS (SELECT 1 FROM companion_edges ce WHERE ce.edge_id = e.id)
  AND NOT (
    EXISTS (
      SELECT 1
      FROM media_nodes r
      JOIN media_nodes j ON j.id = e.target_node_id
      WHERE r.id = e.source_node_id
        AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT')
      AND lower(ltrim(r.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
      AND lower(ltrim(j.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
      AND r.captured_at_corrected_unix IS NOT NULL
      AND j.captured_at_corrected_unix IS NOT NULL
      AND abs(r.captured_at_corrected_unix - j.captured_at_corrected_unix) <= 2
    )
    AND NOT EXISTS (
    SELECT 1
    FROM media_edges e2
    JOIN media_nodes r2 ON r2.id = e2.source_node_id
    JOIN media_nodes j2 ON j2.id = e2.target_node_id
    WHERE e2.source_node_id = e.source_node_id
      AND e2.target_node_id < e.target_node_id
      AND e2.is_active = 1
      AND e2.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND NOT EXISTS (SELECT 1 FROM companion_edges ce2 WHERE ce2.edge_id = e2.id)
      AND e2.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT')
      AND lower(ltrim(r2.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
      AND lower(ltrim(j2.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
      AND r2.captured_at_corrected_unix IS NOT NULL
      AND j2.captured_at_corrected_unix IS NOT NULL
      AND abs(r2.captured_at_corrected_unix - j2.captured_at_corrected_unix) <= 2
  )
  );

CREATE VIEW version_edges AS
SELECT parent_id, node_id FROM version_edges_cover
UNION ALL
SELECT parent_id, node_id FROM version_edges_rest;


-- A violation becomes a CHECK failure; goose discards the rows of a bare
-- PRAGMA in NO TRANSACTION mode.
DROP TABLE IF EXISTS migration_00114_fk_guard;
CREATE TEMP TABLE migration_00114_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00114_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00114_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;
