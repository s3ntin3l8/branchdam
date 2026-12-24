-- name: RecordNodePathHistory :exec
INSERT INTO node_path_history (node_id, file_path, replaced_at, origin, verified)
VALUES (sqlc.arg(node_id), sqlc.arg(file_path), sqlc.arg(replaced_at), sqlc.arg(origin), sqlc.arg(verified))
ON CONFLICT(file_path, node_id) DO UPDATE SET
    replaced_at = excluded.replaced_at,
    origin = excluded.origin,
    verified = excluded.verified;

-- name: ListLiveNodesByPreviousPath :many
-- Look up live media nodes that previously lived at file_path, for
-- project-file and render-manifest reference matching after a move or repath.
-- Capped at ?2 rows: the caller only accepts a match when there is exactly
-- one candidate (other than childID), so truncating a larger group still
-- leaves "more than one" and is treated as ambiguous.
SELECT m.id, m.node_uuid, m.storage_location_id, m.file_path, m.file_name, m.file_ext,
       m.size_bytes, m.mtime_unix, m.fast_hash, m.full_hash, m.phash,
       m.indexing_status, m.graph_status, m.lifecycle_state, m.superseded_by,
       m.original_document_id, m.document_id, m.derived_from_id,
       m.captured_at_unix, m.camera_model, m.filename_stem,
       m.first_seen_at, m.last_seen_at, m.created_at, m.updated_at,
       m.camera_serial, m.lens_model, m.thumb_state, m.thumb_attempts, m.source_path_hash,
       m.uploaded_by_user_id, m.thumb_next_attempt_unix, m.thumb_capability, m.capture_clock_offset_seconds, m.captured_at_corrected_unix, m.camera_make, m.upload_camera_model, m.upload_captured_at_unix, m.probe_fingerprint, m.thumb_version, m.ingest_full_hash, m.ingest_fast_hash, m.ingest_size_bytes, m.preview_clip_state, m.preview_clip_version, m.preview_clip_attempts, m.preview_clip_next_attempt_unix, m.capture_utc_offset_min
FROM node_path_history h
JOIN media_nodes m ON m.id = h.node_id
WHERE h.file_path = ?1
  AND m.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
LIMIT ?2;
