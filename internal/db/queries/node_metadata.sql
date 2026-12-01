-- name: InsertNodeMetadata :exec
-- Phase 1 (#33): EXIF/ffprobe overflow. Upsert on the table's natural key so
-- a re-scan that re-derives metadata replaces rather than duplicates rows.
INSERT INTO node_metadata (node_id, source, key, value)
VALUES (?1, ?2, ?3, ?4)
ON CONFLICT (node_id, source, key) DO UPDATE SET value = excluded.value;

-- name: DeleteNodeMetadataKey :exec
-- A keyword list (probe.KeywordKeys) a fresh probe of the file no longer
-- reports: the keywords were removed from the file, so its tags must go.
DELETE FROM node_metadata WHERE node_id = ?1 AND source = ?2 AND key = ?3;

-- name: ListNodeMetadata :many
-- Backs tests and any future metadata inspector UI.
SELECT node_id, source, key, value
FROM node_metadata
WHERE node_id = ?1
ORDER BY source, key;

-- name: GetNodeMetadataValue :one
-- Reads a single internal metadata value (e.g. internal:phash_source) for
-- scan settlement checks and graph Tier-3 video pHash handling.
SELECT value
FROM node_metadata
WHERE node_id = ?1 AND source = ?2 AND key = ?3;

-- name: PruneArchivedNodeMetadata :execrows
-- Phase 1 (#89): remove node_metadata rows whose owning media_nodes row is
-- a SUPERSEDED version (ARCHIVED with superseded_by set). Superseded versions
-- no longer participate in the live graph; their metadata is write-once
-- historical data that grows monotonically with editing activity. Pruning
-- these rows bounds table size without deleting media_nodes rows themselves
-- (the "rows are never deleted" invariant for media_nodes stands).
-- An ARCHIVED node WITHOUT a successor is a user soft-delete that can be
-- restored, and agent-supplied *_evidence rows cannot be re-derived from
-- disk, so those keep their metadata.
DELETE FROM node_metadata
WHERE node_id IN (
    SELECT id FROM media_nodes
    WHERE lifecycle_state = 'ARCHIVED' AND superseded_by IS NOT NULL
);
