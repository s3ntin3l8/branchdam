-- Turning publishing on and adopting the automatic exports
-- (docs/curation.md 9).

-- name: ListAdoptableExports :many
-- Every live automatic export with the live version of its source, oldest
-- first. A source that was rewritten is followed to its successor. One that
-- was trashed or went missing is left out: its export may be the only copy,
-- so it stays unmanaged. The server writes its export nodes without a
-- node_origins row, so a file that came from anywhere else is never taken for
-- an export, whatever resolver its edge names.
WITH RECURSIVE chain(copy_id, edge_source_id, node_id) AS (
    SELECT e.target_node_id AS copy_id, e.source_node_id AS edge_source_id, e.source_node_id AS node_id
    FROM media_edges e
    WHERE e.resolver = 'immich_export' AND e.relationship_type = 'FINAL_EXPORT'
      AND e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
    UNION
    SELECT c.copy_id, c.edge_source_id, n.superseded_by
    FROM chain c
    JOIN media_nodes n ON n.id = c.node_id
    WHERE n.superseded_by IS NOT NULL
)
SELECT src.id AS source_node_id, src.file_path AS source_path,
       CAST(COALESCE(src.full_hash, '') AS TEXT) AS source_full_hash,
       CAST(COALESCE(src.ingest_full_hash, '') AS TEXT) AS source_ingest_hash,
       CAST(COALESCE(was.full_hash, '') AS TEXT) AS exported_full_hash,
       CAST(COALESCE(was.ingest_full_hash, '') AS TEXT) AS exported_ingest_hash,
       src.size_bytes AS source_size, src.mtime_unix AS source_mtime,
       cp.id AS copy_node_id, cp.file_path AS copy_path
FROM chain c
JOIN media_nodes src ON src.id = c.node_id
JOIN media_nodes was ON was.id = c.edge_source_id
JOIN media_nodes cp ON cp.id = c.copy_id
WHERE src.superseded_by IS NULL AND src.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND cp.lifecycle_state IN ('ACTIVE', 'HIDDEN') AND cp.superseded_by IS NULL
  AND NOT EXISTS (SELECT 1 FROM node_origins o WHERE o.node_id = cp.id)
ORDER BY cp.id;

-- name: InsertAdoptedCopy :execrows
-- A source that already has a copy, or a path already taken, is left alone.
INSERT INTO published_copies (
    source_node_id, copy_node_id, path, method, source_hash, size_bytes,
    mtime_unix, state, error, adopted
) VALUES (
    sqlc.arg(source_node_id), sqlc.arg(copy_node_id), sqlc.arg(path), sqlc.arg(method),
    sqlc.arg(source_hash), sqlc.arg(size_bytes), sqlc.arg(mtime_unix), sqlc.arg(state),
    sqlc.arg(error), 1
)
ON CONFLICT DO NOTHING;

-- name: ListAdoptedSourceIDs :many
SELECT source_node_id FROM published_copies WHERE adopted = 1 ORDER BY source_node_id;

-- name: ClearAdopted :execrows
UPDATE published_copies SET adopted = 0, updated_at = unixepoch() WHERE adopted = 1;
