-- name: InsertNodeMetadata :exec
-- Phase 1 (#33): EXIF/ffprobe overflow. Upsert on the table's natural key so
-- a re-scan that re-derives metadata replaces rather than duplicates rows.
INSERT INTO node_metadata (node_id, source, key, value)
VALUES (?1, ?2, ?3, ?4)
ON CONFLICT (node_id, source, key) DO UPDATE SET value = excluded.value;

-- name: DeleteNodeMetadataKey :exec
-- A keyword list or sidecar conflict a fresh probe no longer reports.
DELETE FROM node_metadata WHERE node_id = ?1 AND source = ?2 AND key = ?3;

-- name: ListNodeMetadata :many
-- Backs tests and any future metadata inspector UI.
SELECT node_id, source, key, value
FROM node_metadata
WHERE node_id = ?1
ORDER BY source, key;

-- name: ListNodeMetadataConflicts :many
SELECT embedded.key, embedded.value AS embedded_value, sidecar.value AS sidecar_value
FROM node_metadata AS embedded
JOIN node_metadata AS sidecar ON sidecar.node_id = embedded.node_id
    AND sidecar.source = 'internal'
    AND sidecar.key = replace(embedded.key, 'internal:conflict:', 'internal:conflict-sidecar:')
WHERE embedded.node_id = ?1 AND embedded.source = 'internal'
    AND embedded.key GLOB 'internal:conflict:*'
ORDER BY embedded.key;

-- name: GetNodeMetadataValue :one
-- Reads a single internal metadata value (e.g. internal:phash_source) for
-- scan settlement checks and graph Tier-3 video pHash handling.
SELECT value
FROM node_metadata
WHERE node_id = ?1 AND source = ?2 AND key = ?3;

-- name: ListEditorTagsByNodes :many
-- The exiftool EXIF:Software and XMP:CreatorTool values of the given nodes in
-- one read; node_ids is a JSON array. Backs the editor-export still path of the
-- Tier-3 spatial-temporal resolver (#1332), which names the editor in these tags.
SELECT node_id, key, value
FROM node_metadata
WHERE source = 'exiftool'
  AND key IN ('EXIF:Software', 'XMP:CreatorTool')
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));

-- name: PruneArchivedNodeMetadata :execrows
-- Phase 1 (#89): remove node_metadata rows whose owning media_nodes row is
-- a SUPERSEDED version (ARCHIVED with superseded_by set). Superseded versions
-- no longer participate in the live graph; their metadata is write-once
-- historical data that grows monotonically with editing activity. Pruning
-- these rows bounds table size without deleting media_nodes rows themselves
-- (the "rows are never deleted" invariant for media_nodes stands).
-- An ARCHIVED node WITHOUT a successor (its bytes were replaced by content
-- held elsewhere) can still be restored, and agent-supplied *_evidence rows
-- cannot be re-derived from disk, so those keep their metadata.
DELETE FROM node_metadata
WHERE node_id IN (
    SELECT id FROM media_nodes
    WHERE lifecycle_state = 'ARCHIVED' AND superseded_by IS NOT NULL
);

-- name: ListNodeMetadataValuesByKey :many
-- One internal metadata value per node, for the given nodes; node_ids is a
-- JSON array. Backs the captureTimeSource field of the asset list.
SELECT node_id, value
FROM node_metadata
WHERE source = 'internal' AND key = sqlc.arg(key)
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));

-- name: ListNodeMetadataValuesByKeys :many
-- Multiple internal metadata values per node, for the given nodes and keys;
-- node_ids and keys are JSON arrays.
SELECT node_id, key, value
FROM node_metadata
WHERE source = 'internal'
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND key IN (SELECT value FROM json_each(CAST(sqlc.arg(keys) AS TEXT)));

-- name: ListQualityScores :many
-- The combined quality score (internal quality:score, 0-100, written by the
-- smart-search worker) of the given nodes; node_ids is a JSON array. Backs
-- the qualityScore field of the asset list and detail DTOs.
SELECT node_id, value
FROM node_metadata
WHERE source = 'internal' AND key = 'quality:score'
  AND node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)));
