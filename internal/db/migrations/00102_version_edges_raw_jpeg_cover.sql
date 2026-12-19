-- In an in-camera RAW+JPEG pair the JPEG is the cover of the version stack and
-- the RAW folds under it (docs/schema.md "Version stacks"). The lineage edge
-- (RAW -> JPEG) is unchanged; only this view emits it reversed.
--
-- A pair edge is a version edge of type DERIVED_FROM or FINAL_EXPORT whose
-- source is a still RAW, whose target is a jpg/jpeg/heic/heif and whose two
-- corrected capture times differ by at most 2 seconds. Only the RAW's pair
-- edge with the lowest target id is flipped; later exports stay its children.
--
-- The RAW extension list must be kept in sync with rawExts in
-- internal/mediatype/mediatype.go.
--
-- Written as one flat UNION ALL of two disjoint branches over media_edges,
-- without CTEs, so a predicate on parent_id or node_id is pushed into each
-- branch and seeks ix_media_edges_target / the unique source index.

-- +goose Up
DROP VIEW version_edges;

CREATE VIEW version_edges AS
-- The cover edge, reversed: the JPEG is the parent, the RAW the child.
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
)
UNION ALL
-- Every other version edge, as before.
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

-- +goose Down
DROP VIEW version_edges;

CREATE VIEW version_edges AS
SELECT e.source_node_id AS parent_id,
       e.target_node_id AS node_id
FROM media_edges e
WHERE e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'PROXY_OF', 'DUPLICATE_OF')
  -- Companion edges are folded by companion_nodes, not stacked.
  AND NOT EXISTS (SELECT 1 FROM companion_edges ce WHERE ce.edge_id = e.id);
