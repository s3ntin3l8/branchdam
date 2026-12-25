-- Reverse lookups for the spatial-temporal resolver: the possible children of
-- a newly ingested parent. Two queries, not one with OR, so each is a range
-- scan of its own (camera, captured_at_corrected_unix) index.

-- name: ListTier3ReverseCandidatesBySerial :many
SELECT * FROM media_nodes
WHERE camera_serial = sqlc.arg(serial)
  AND captured_at_corrected_unix >= sqlc.arg(from_unix)
  AND captured_at_corrected_unix <= sqlc.arg(to_unix)
  AND id <> sqlc.arg(exclude_id)
  AND graph_status IN ('UNLINKED','NEEDS_REVIEW')
  AND superseded_by IS NULL
  AND lifecycle_state NOT IN ('ARCHIVED','TRASHED')
ORDER BY captured_at_corrected_unix, id
LIMIT sqlc.arg(limit);

-- name: ListTier3ReverseCandidatesByModel :many
-- The model fallback: with a parent serial, only children without one.
SELECT * FROM media_nodes
WHERE camera_model = sqlc.arg(model)
  AND captured_at_corrected_unix >= sqlc.arg(from_unix)
  AND captured_at_corrected_unix <= sqlc.arg(to_unix)
  AND (NULLIF(camera_serial, '') IS NULL OR CAST(sqlc.arg(parent_has_serial) AS INTEGER) = 0)
  AND id <> sqlc.arg(exclude_id)
  AND graph_status IN ('UNLINKED','NEEDS_REVIEW')
  AND superseded_by IS NULL
  AND lifecycle_state NOT IN ('ARCHIVED','TRASHED')
ORDER BY captured_at_corrected_unix, id
LIMIT sqlc.arg(limit);
