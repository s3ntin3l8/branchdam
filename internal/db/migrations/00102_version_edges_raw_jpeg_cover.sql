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

-- +goose Up
DROP VIEW version_edges;

CREATE VIEW version_edges AS
WITH base AS (
    SELECT e.source_node_id AS parent_id,
           e.target_node_id AS node_id,
           e.relationship_type AS relationship_type
    FROM media_edges e
    WHERE e.is_active = 1
      AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
      AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'PROXY_OF', 'DUPLICATE_OF')
      -- Companion edges are folded by companion_nodes, not stacked.
      AND NOT EXISTS (SELECT 1 FROM companion_edges ce WHERE ce.edge_id = e.id)
),
pair AS (
    SELECT b.parent_id AS raw_id, b.node_id AS jpeg_id
    FROM base b
    JOIN media_nodes r ON r.id = b.parent_id
    JOIN media_nodes j ON j.id = b.node_id
    WHERE b.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT')
      AND lower(ltrim(r.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
      AND lower(ltrim(j.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif')
      AND r.captured_at_corrected_unix IS NOT NULL
      AND j.captured_at_corrected_unix IS NOT NULL
      AND abs(r.captured_at_corrected_unix - j.captured_at_corrected_unix) <= 2
),
cover AS (
    SELECT p.raw_id, p.jpeg_id
    FROM pair p
    WHERE NOT EXISTS (SELECT 1 FROM pair q WHERE q.raw_id = p.raw_id AND q.jpeg_id < p.jpeg_id)
)
SELECT c.jpeg_id AS parent_id,
       c.raw_id AS node_id
FROM cover c
UNION
SELECT b.parent_id, b.node_id
FROM base b
WHERE NOT EXISTS (SELECT 1 FROM cover c
                  WHERE c.raw_id = b.parent_id AND c.jpeg_id = b.node_id);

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
