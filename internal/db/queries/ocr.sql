-- On-screen text recognition (internal/ocr, docs/ocr.md): the worker's
-- candidates and bookkeeping, the recognised lines, and the full-text index
-- over them. ASCII only.

-- name: ListOcrScanCandidates :many
-- Nodes the OCR worker still has to scan, in node-id order after after_id
-- (keyset): live video and still images on any tier (masters and exports
-- alike) that are not the target of an active, accepted PROXY_OF edge (a
-- proxy is scanned through its master). The extension set is a JSON array
-- from mediatype.OcrExtensions, so the registry stays the single source of
-- truth.
-- Rescanned when the file changed (stamp is mtime_unix:size_bytes) or a
-- clip skipped by a cap became eligible after the live frame cap grew or
-- the live confidence threshold dropped; a FAILED scan is retried until it
-- has failed max_attempts times for the same stamp.
-- Timelapse and panorama sets are left out whole (first frame and frames,
-- any active FRAME_OF edge that is not REJECTED): reading hundreds of
-- near-identical stills is hours of work for nothing.
SELECT n.id, n.file_path, n.file_ext,
       CAST(CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT) AS TEXT) AS stamp,
       CAST(CASE WHEN o.state = 'FAILED'
                      AND o.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
                 THEN o.attempts ELSE 0 END AS INTEGER) AS attempts
FROM media_nodes n
LEFT JOIN ocr_scans o ON o.node_id = n.id
WHERE n.id > sqlc.arg('after_id')
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (SELECT 1 FROM v_ocr_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type = 'PROXY_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND (o.node_id IS NULL
       OR o.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
       OR (o.state = 'FAILED' AND o.attempts < sqlc.arg('max_attempts'))
       OR (o.state = 'SKIPPED' AND (
              (o.max_frames > 0 AND o.max_frames < sqlc.arg('max_frames'))
              OR o.min_confidence > sqlc.arg('min_confidence'))))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: CountOcrScanBacklog :one
-- How many nodes ListOcrScanCandidates would still return (status).
SELECT COUNT(*)
FROM media_nodes n
LEFT JOIN ocr_scans o ON o.node_id = n.id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (SELECT 1 FROM v_ocr_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type = 'PROXY_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND (o.node_id IS NULL
       OR o.stamp <> CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
       OR (o.state = 'FAILED' AND o.attempts < sqlc.arg('max_attempts'))
       OR (o.state = 'SKIPPED' AND (
              (o.max_frames > 0 AND o.max_frames < sqlc.arg('max_frames'))
              OR o.min_confidence > sqlc.arg('min_confidence'))));

-- name: UpsertOcrScan :exec
INSERT INTO ocr_scans (node_id, stamp, state, error, attempts, max_frames, min_confidence, updated_at)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, unixepoch())
ON CONFLICT (node_id) DO UPDATE SET
    stamp = excluded.stamp, state = excluded.state, error = excluded.error,
    attempts = excluded.attempts, max_frames = excluded.max_frames,
    min_confidence = excluded.min_confidence, updated_at = unixepoch();

-- name: GetOcrScan :one
SELECT node_id, stamp, state, error, attempts, max_frames, min_confidence, updated_at
FROM ocr_scans WHERE node_id = ?1;

-- name: ListOcrStates :many
-- Scan outcomes (status: done and failed counts).
SELECT state, COUNT(*) AS count FROM ocr_scans GROUP BY state ORDER BY state;

-- name: ListOcrScansForTest :many
-- Every OCR scan row (tests and diagnostics).
SELECT node_id, stamp, state, error, attempts, max_frames, min_confidence, updated_at
FROM ocr_scans ORDER BY node_id;

-- name: DeleteOcrLines :exec
DELETE FROM ocr_lines WHERE node_id = ?1;

-- name: InsertOcrLine :exec
INSERT INTO ocr_lines (node_id, frame_ms, text, confidence)
VALUES (?1, ?2, ?3, ?4);

-- name: ListOcrLines :many
SELECT node_id, frame_ms, text, confidence FROM ocr_lines
WHERE node_id = ?1 ORDER BY frame_ms, id;

-- name: ListOcrLinesForNodes :many
-- Lines of the given nodes, for annotating one asset-list page.
SELECT node_id, frame_ms, text, confidence FROM ocr_lines
WHERE node_id IN (SELECT value FROM json_each(CAST(sqlc.arg('node_ids') AS TEXT)))
ORDER BY node_id, frame_ms, id;

-- name: ListOcrFTSHits :many
-- Nodes whose recognised text matches an FTS query (the asset list's q=),
-- with the FTS5 rank. One FTS row per node (rowid = media_nodes.id), so a
-- node appears at most once and terms may match in different lines of the
-- same asset; the ocr_scans triggers rebuild that row once per scan write.
-- A proxy is not listed: the handler maps a hit to its proxies, like CLIP
-- search and spoken-word search do.
SELECT CAST(ocr_fts.rowid AS INTEGER) AS node_id,
       CAST(rank AS REAL) AS score
FROM ocr_fts
WHERE ocr_fts MATCH CAST(sqlc.arg('fts_query') AS TEXT);

-- name: ListOcrFrameSetLeftovers :many
-- Set members (same test as ListOcrScanCandidates leaves out) that still
-- have a scan or lines from before they joined the set.
SELECT n.id FROM media_nodes n
WHERE n.id > sqlc.arg('after_id')
  AND (EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
       OR EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF'))
  AND (EXISTS (SELECT 1 FROM ocr_scans o WHERE o.node_id = n.id)
       OR EXISTS (SELECT 1 FROM ocr_lines ol WHERE ol.node_id = n.id))
ORDER BY n.id
LIMIT sqlc.arg('lim');

-- name: DeleteOcrScan :exec
DELETE FROM ocr_scans WHERE node_id = ?1;
