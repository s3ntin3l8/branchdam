-- +goose Up
--
-- Files with develop settings or catalog edits (docs/curation.md 3.3), one
-- row per such live file. settings_at is the newest change: a desktop catalog's
-- catalog_annotations.edited_at or the date of the XMP sidecar that holds
-- lc:settings (node_metadata internal:lc_settings_at). exported_at is the
-- newest mtime of a live export of the file or of its camera pair partner, or
-- NULL when there is none. An export re-saved in place counts through its
-- superseded_by chain. The copies branchDAM itself publishes are no export.
-- Every join starts from the edited files (CROSS JOIN keeps that order), and
-- no compound SELECT sorts, so the list queries keep their early LIMIT.
CREATE INDEX idx_node_metadata_lc_settings ON node_metadata (node_id)
WHERE source = 'internal' AND key = 'internal:lc_settings_at';

CREATE VIEW v_edit_state AS
WITH RECURSIVE settings(node_id, settings_at) AS (
    SELECT s.node_id AS node_id, MAX(s.at) AS settings_at
    FROM (
        SELECT ca.node_id AS node_id, ca.edited_at AS at
        FROM catalog_annotations ca
        WHERE ca.edited_at IS NOT NULL
        UNION ALL
        SELECT m.node_id AS node_id, CAST(m.value AS INTEGER) AS at
        FROM node_metadata m
        WHERE m.source = 'internal' AND m.key = 'internal:lc_settings_at'
    ) s
    CROSS JOIN media_nodes n ON n.id = s.node_id
    WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED') AND n.superseded_by IS NULL
    GROUP BY s.node_id
),
sources(node_id, source_id) AS (
    SELECT settings.node_id AS node_id, settings.node_id AS source_id FROM settings
    UNION ALL
    SELECT s.node_id, p.target_node_id
    FROM settings s
    CROSS JOIN media_edges p ON p.source_node_id = s.node_id
    WHERE p.relationship_type = 'CAMERA_PAIR' AND p.is_active = 1
      AND p.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
    UNION ALL
    SELECT s.node_id, p.source_node_id
    FROM settings s
    CROSS JOIN media_edges p ON p.target_node_id = s.node_id
    WHERE p.relationship_type = 'CAMERA_PAIR' AND p.is_active = 1
      AND p.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
),
outputs(node_id, output_id) AS (
    SELECT s.node_id AS node_id, e.target_node_id AS output_id
    FROM sources s
    CROSS JOIN media_edges e ON e.source_node_id = s.source_id
    WHERE e.relationship_type IN ('FINAL_EXPORT', 'DERIVED_FROM')
      AND e.is_active = 1
      AND e.review_state <> 'REJECTED'
      AND e.resolver <> 'immich_export'
    UNION
    SELECT o.node_id, n.superseded_by
    FROM outputs o
    CROSS JOIN media_nodes n ON n.id = o.output_id
    WHERE n.superseded_by IS NOT NULL
),
exports(node_id, exported_at) AS (
    SELECT o.node_id AS node_id, MAX(n.mtime_unix) AS exported_at
    FROM outputs o
    CROSS JOIN media_nodes n ON n.id = o.output_id
    WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
      AND n.superseded_by IS NULL
      AND NOT EXISTS (SELECT 1 FROM published_copies c WHERE c.copy_node_id = n.id)
    GROUP BY o.node_id
)
SELECT settings.node_id AS node_id, settings.settings_at AS settings_at, exports.exported_at AS exported_at
FROM settings
LEFT JOIN exports ON exports.node_id = settings.node_id;

-- +goose Down
DROP VIEW v_edit_state;
DROP INDEX idx_node_metadata_lc_settings;
