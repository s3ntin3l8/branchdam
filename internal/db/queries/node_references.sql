-- name: DeleteNodeReferencesByNode :exec
DELETE FROM node_references WHERE node_id = ?1;

-- name: InsertNodeReference :exec
INSERT INTO node_references (node_id, ref_base_name, raw_reference, role)
VALUES (?1, ?2, ?3, ?4)
ON CONFLICT (node_id, ref_base_name, raw_reference) DO UPDATE SET role = excluded.role;

-- name: ListNodeReferences :many
SELECT node_id, ref_base_name, raw_reference, role
FROM node_references
WHERE node_id = ?1
ORDER BY ref_base_name, raw_reference;

-- name: ListUnlinkedNodesByReferenceBaseName :many
-- Reverse lookup when a new node arrives: find live UNLINKED nodes whose
-- stored references name its base name. Capped at ?2 rows so a common
-- filename (e.g. "IMG_0001.JPG") cannot fan out unboundedly.
SELECT DISTINCT m.id, m.node_uuid, m.storage_location_id, m.file_path, m.file_name, m.file_ext,
       m.size_bytes, m.mtime_unix, m.fast_hash, m.full_hash, m.phash,
       m.indexing_status, m.graph_status, m.lifecycle_state, m.superseded_by,
       m.original_document_id, m.document_id, m.derived_from_id,
       m.captured_at_unix, m.camera_model, m.filename_stem,
       m.first_seen_at, m.last_seen_at, m.created_at, m.updated_at,
       m.camera_serial, m.lens_model, m.thumb_state, m.thumb_attempts, m.source_path_hash,
       m.uploaded_by_user_id, m.thumb_next_attempt_unix, m.thumb_capability, m.capture_clock_offset_seconds, m.captured_at_corrected_unix, m.camera_make, m.upload_camera_model, m.upload_captured_at_unix, m.probe_fingerprint, m.thumb_version, m.ingest_full_hash, m.ingest_fast_hash, m.ingest_size_bytes, m.preview_clip_state, m.preview_clip_version, m.preview_clip_attempts, m.preview_clip_next_attempt_unix, m.capture_utc_offset_min
FROM node_references r
JOIN media_nodes m ON m.id = r.node_id
WHERE r.ref_base_name = ?1
  AND m.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND (m.graph_status = 'UNLINKED'
       OR (m.graph_status = 'NEEDS_REVIEW' AND NOT EXISTS (
           -- only CLIP proposals (internal/graph/clip.go) in review: they
           -- must not hide the node from the reverse-lineage pass.
           SELECT 1 FROM media_edges e
           WHERE e.target_node_id = m.id AND e.is_active = 1
             AND e.review_state <> 'REJECTED' AND e.resolver <> 'clip_similarity')))
ORDER BY m.id
LIMIT ?2;
