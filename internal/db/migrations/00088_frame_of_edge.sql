-- +goose NO TRANSACTION
-- Adds the FRAME_OF relationship type: a timelapse or panorama set's first
-- frame (source) to each other frame (target). SQLite cannot ALTER a CHECK,
-- so media_edges is rebuilt. The companion views are recreated unchanged
-- here; 00089 adds FRAME_OF to them.

-- +goose Up
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

-- SQLite refuses to rename a table while a view points at a dropped one.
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
         'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'));

CREATE VIEW companion_nodes AS
SELECT node_id, parent_id
FROM companion_edges
WHERE is_active = 1 AND review_state <> 'REJECTED';

-- A violation becomes a CHECK failure; goose discards the rows of a bare
-- PRAGMA in NO TRANSACTION mode.
DROP TABLE IF EXISTS migration_00088_fk_guard;
CREATE TEMP TABLE migration_00088_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00088_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00088_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
-- Lineage rows are never deleted, so a downgrade with FRAME_OF edges is
-- refused. Restore a pre-migration backup to roll back after frame sets exist.
DROP TABLE IF EXISTS migration_00088_down_guard;
CREATE TEMP TABLE migration_00088_down_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00088_down_guard (ok)
SELECT 0 WHERE EXISTS (SELECT 1 FROM media_edges WHERE relationship_type = 'FRAME_OF');
DROP TABLE migration_00088_down_guard;

PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

-- SQLite refuses to rename a table while a view points at a dropped one.
DROP VIEW companion_nodes;
DROP VIEW companion_edges;
DROP VIEW v_media_edges_resolved;

DROP TABLE IF EXISTS media_edges_new;
CREATE TABLE media_edges_new (
    id                INTEGER PRIMARY KEY,
    source_node_id    INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT, -- parent / ancestor
    target_node_id    INTEGER NOT NULL REFERENCES media_nodes(id) ON DELETE RESTRICT, -- child / derivative
    relationship_type TEXT NOT NULL
        CHECK (relationship_type IN ('DERIVED_FROM','FINAL_EXPORT','PROXY_OF','PROJECT_SIDECAR','DUPLICATE_OF')),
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
         'mov', 'mp4', 'mpeg', 'mpg', 'mts', 'mxf', 'r3d', 'ts', 'webm', 'wmv'));

CREATE VIEW companion_nodes AS
SELECT node_id, parent_id
FROM companion_edges
WHERE is_active = 1 AND review_state <> 'REJECTED';

-- A violation becomes a CHECK failure; goose discards the rows of a bare
-- PRAGMA in NO TRANSACTION mode.
DROP TABLE IF EXISTS migration_00088_fk_guard;
CREATE TEMP TABLE migration_00088_fk_guard (
    ok INTEGER NOT NULL CHECK (ok = 1)
);
INSERT INTO migration_00088_fk_guard (ok)
SELECT 0 FROM pragma_foreign_key_check LIMIT 1;
DROP TABLE migration_00088_fk_guard;

COMMIT;
PRAGMA foreign_keys = ON;
