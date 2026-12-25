-- Filing an inbox file as an edit of an archive original
-- (docs/curation.md 5.3). Id lists are JSON arrays.

-- name: ListEditOriginalsByDocumentIDs :many
-- Live archive files that an XMP document id in the export names, by node
-- uuid or by their own document id.
SELECT n.id, n.node_uuid, n.file_path, n.file_name, n.file_ext
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE (n.node_uuid IN (SELECT value FROM json_each(CAST(sqlc.arg(ids) AS TEXT)))
    OR n.document_id IN (SELECT value FROM json_each(CAST(sqlc.arg(ids) AS TEXT))))
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN') AND n.superseded_by IS NULL
  AND s.tier = 'TIER3_MASTER_ARCHIVE' AND s.is_virtual = 0 AND s.is_active = 1
ORDER BY n.id
LIMIT sqlc.arg(max_rows);

-- name: ListEditOriginalsByCapture :many
-- Live archive files taken at the same second by the same camera model.
SELECT n.id, n.node_uuid, n.file_path, n.file_name, n.file_ext
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.captured_at_unix = sqlc.arg(captured_at_unix)
  AND n.camera_model = CAST(sqlc.arg(camera_model) AS TEXT) COLLATE NOCASE
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN') AND n.superseded_by IS NULL
  AND s.tier = 'TIER3_MASTER_ARCHIVE' AND s.is_virtual = 0 AND s.is_active = 1
ORDER BY n.id
LIMIT sqlc.arg(max_rows);

-- name: GetEditOriginal :one
SELECT n.id, n.node_uuid, n.file_path, n.file_name, n.file_ext, n.mtime_unix
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.id = sqlc.arg(id)
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN') AND n.superseded_by IS NULL
  AND s.tier = 'TIER3_MASTER_ARCHIVE' AND s.is_virtual = 0 AND s.is_active = 1;

-- name: GetCameraPairSource :one
-- The RAW a camera JPEG is paired with: the two are one original.
SELECT e.source_node_id
FROM media_edges e
JOIN media_nodes n ON n.id = e.source_node_id
WHERE e.target_node_id = sqlc.arg(node_id) AND e.relationship_type = 'CAMERA_PAIR'
  AND e.is_active = 1 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN') AND n.superseded_by IS NULL
ORDER BY e.source_node_id
LIMIT 1;

-- name: GetEditVersion :one
SELECT node_id, original_node_id, export_name, sequence
FROM edit_versions
WHERE node_id = sqlc.arg(node_id);

-- name: MaxEditSequence :one
SELECT CAST(COALESCE(MAX(sequence), 0) AS INTEGER)
FROM edit_versions
WHERE original_node_id = sqlc.arg(original_node_id);

-- name: ListNodePathsBetween :many
-- Every recorded path in [low, high), in any lifecycle state, so a name with
-- history is never used again.
SELECT file_path FROM media_nodes
WHERE file_path >= sqlc.arg(low) AND file_path < sqlc.arg(high);

-- name: InsertEditVersion :exec
INSERT INTO edit_versions (node_id, original_node_id, export_name, sequence)
VALUES (?1, ?2, ?3, ?4);

-- name: MoveEditVersionNode :exec
-- A superseded edit hands its version row to its successor. The row moves
-- rather than being copied: (original, name, sequence) is unique.
UPDATE OR IGNORE edit_versions SET node_id = sqlc.arg(successor_id)
WHERE node_id = sqlc.arg(superseded_id);

-- name: MoveEditVersionOriginal :exec
-- The edits of a superseded original now belong to its successor.
UPDATE OR IGNORE edit_versions SET original_node_id = sqlc.arg(successor_id)
WHERE original_node_id = sqlc.arg(superseded_id);

-- name: SetNodeIngestHashes :exec
-- What the file was when it arrived, before the server wrote tags into it.
UPDATE media_nodes
SET ingest_full_hash = sqlc.arg(ingest_full_hash), ingest_fast_hash = sqlc.arg(ingest_fast_hash),
    ingest_size_bytes = sqlc.arg(ingest_size_bytes)
WHERE id = sqlc.arg(id);

-- name: SetInboxNodeOrigin :exec
-- Overrides a scan that saw the placed file before the inbox recorded it.
INSERT INTO node_origins (node_id, kind, agent_id)
VALUES (sqlc.arg(node_id), 'inbox', sqlc.arg(agent_id))
ON CONFLICT (node_id) DO UPDATE SET kind = 'inbox', agent_id = excluded.agent_id;

-- name: SetEditInboxEdge :exec
-- The original -> edit edge of resolver edit_inbox. An edge a person
-- already reviewed is left as it is.
INSERT INTO media_edges (
    source_node_id, target_node_id, relationship_type, confidence, tier,
    resolver, evidence_json, review_state, reviewed_by, reviewed_at, review_source
) VALUES (
    sqlc.arg(source_node_id), sqlc.arg(target_node_id), 'DERIVED_FROM', sqlc.arg(confidence), 2,
    'edit_inbox', sqlc.arg(evidence_json), sqlc.arg(review_state), sqlc.arg(reviewed_by),
    CASE WHEN CAST(sqlc.arg(review_state) AS TEXT) = 'CONFIRMED' THEN unixepoch() END,
    sqlc.arg(review_source)
)
ON CONFLICT (source_node_id, target_node_id, relationship_type) DO UPDATE SET
    confidence = MAX(excluded.confidence, media_edges.confidence), tier = excluded.tier, resolver = excluded.resolver,
    evidence_json = excluded.evidence_json, review_state = excluded.review_state,
    reviewed_by = excluded.reviewed_by, reviewed_at = excluded.reviewed_at,
    review_source = excluded.review_source, is_active = 1, updated_at = unixepoch()
WHERE media_edges.review_state NOT IN ('CONFIRMED', 'REJECTED');
