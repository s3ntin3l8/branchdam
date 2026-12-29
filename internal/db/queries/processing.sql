-- Failed background-worker items (GET /api/v1/processing/failures and
-- POST /api/v1/processing/retry, internal/db/processing.go). For each
-- worker a count and a page of the failed rows its claim query would take
-- up again if the attempt cap or backoff allowed it (live node, current
-- model and file version, same eligibility), and one set-based reset of
-- those rows (all, or one node's): it runs on the single writer connection,
-- so it must not be a statement per row. Keep the count, list and reset
-- predicates in step with each other and with the claim queries. ASCII only.

-- name: CountFailedTranscript :one
SELECT COUNT(*)
FROM transcripts t
JOIN media_nodes n ON n.id = t.node_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND t.state = 'FAILED'
  AND t.model = sqlc.arg('model')
  AND t.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF'));

-- name: ListFailedTranscript :many
SELECT n.id AS node_id, n.file_path,
       CAST(t.error AS TEXT) AS error,
       CAST(t.attempts AS INTEGER) AS attempts,
       CAST(t.updated_at AS INTEGER) AS last_attempt_at
FROM transcripts t
JOIN media_nodes n ON n.id = t.node_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND t.state = 'FAILED'
  AND t.model = sqlc.arg('model')
  AND t.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF'))
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryTranscript :execrows
UPDATE transcripts SET attempts = 0
WHERE state = 'FAILED' AND node_id IN (
    SELECT n.id
    FROM transcripts t
    JOIN media_nodes n ON n.id = t.node_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND t.state = 'FAILED'
      AND t.model = sqlc.arg('model')
      AND t.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
      AND lower(ltrim(n.file_ext, '.')) IN (
          SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
      AND NOT EXISTS (
          SELECT 1 FROM media_edges e
          WHERE e.target_node_id = n.id AND e.is_active = 1
            AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
            AND e.relationship_type IN ('PROXY_OF')));

-- name: CountFailedOcr :one
-- Failed scans of a skipped frame set are not retried and do not count as
-- failures (CountFailedOcr, ListFailedOcr, RetryOcr match
-- ListOcrScanCandidates).
SELECT COUNT(*)
FROM ocr_scans o
JOIN media_nodes n ON n.id = o.node_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND o.state = 'FAILED'
  AND o.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (SELECT 1 FROM v_ocr_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF'))
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF');

-- name: ListFailedOcr :many
SELECT n.id AS node_id, n.file_path,
       CAST(o.error AS TEXT) AS error,
       CAST(o.attempts AS INTEGER) AS attempts,
       CAST(o.updated_at AS INTEGER) AS last_attempt_at
FROM ocr_scans o
JOIN media_nodes n ON n.id = o.node_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND o.state = 'FAILED'
  AND o.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
  AND lower(ltrim(n.file_ext, '.')) IN (
      SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
  AND NOT EXISTS (SELECT 1 FROM v_ocr_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF'))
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
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryOcr :execrows
UPDATE ocr_scans SET attempts = 0
WHERE state = 'FAILED' AND node_id IN (
    SELECT n.id
    FROM ocr_scans o
    JOIN media_nodes n ON n.id = o.node_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND o.state = 'FAILED'
      AND o.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
      AND lower(ltrim(n.file_ext, '.')) IN (
          SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))
      AND NOT EXISTS (SELECT 1 FROM v_ocr_raw_stills cp WHERE cp.raw_id = n.id)
      AND NOT EXISTS (
          SELECT 1 FROM media_edges e
          WHERE e.target_node_id = n.id AND e.is_active = 1
            AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
            AND e.relationship_type IN ('PROXY_OF'))
      AND NOT EXISTS (
          SELECT 1 FROM media_edges f
          WHERE f.target_node_id = n.id AND f.is_active = 1
            AND f.review_state <> 'REJECTED'
            AND f.relationship_type = 'FRAME_OF')
      AND NOT EXISTS (
          SELECT 1 FROM media_edges f
          WHERE f.source_node_id = n.id AND f.is_active = 1
            AND f.review_state <> 'REJECTED'
            AND f.relationship_type = 'FRAME_OF'));

-- name: CountFailedClip :one
-- Failed scans of a skipped frame (FRAME_OF target) are not retried and do
-- not count as failures (CountFailedClip, ListFailedClip, RetryClip match
-- ListClipScanCandidates).
SELECT COUNT(*)
FROM clip_scan_state s
JOIN media_nodes n ON n.id = s.node_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND s.state = 'FAILED'
  AND s.model = sqlc.arg('model')
  AND s.version = sqlc.arg('version')
  AND s.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
  AND lower(ltrim(n.file_ext, '.')) IN (
      'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
      'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
      'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
  AND NOT EXISTS (SELECT 1 FROM v_clip_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF'))
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF');

-- name: ListFailedClip :many
SELECT n.id AS node_id, n.file_path,
       CAST(s.reason AS TEXT) AS error,
       CAST(s.attempts AS INTEGER) AS attempts,
       CAST(s.scanned_at AS INTEGER) AS last_attempt_at
FROM clip_scan_state s
JOIN media_nodes n ON n.id = s.node_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND s.state = 'FAILED'
  AND s.model = sqlc.arg('model')
  AND s.version = sqlc.arg('version')
  AND s.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
  AND lower(ltrim(n.file_ext, '.')) IN (
      'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
      'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
      'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
  AND NOT EXISTS (SELECT 1 FROM v_clip_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF'))
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryClip :execrows
UPDATE clip_scan_state SET attempts = 0
WHERE state = 'FAILED' AND node_id IN (
    SELECT n.id
    FROM clip_scan_state s
    JOIN media_nodes n ON n.id = s.node_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND s.state = 'FAILED'
      AND s.model = sqlc.arg('model')
      AND s.version = sqlc.arg('version')
      AND s.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
      AND lower(ltrim(n.file_ext, '.')) IN (
          'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
          'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
          'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
          '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
      AND NOT EXISTS (SELECT 1 FROM v_clip_raw_stills cp WHERE cp.raw_id = n.id)
      AND NOT EXISTS (
          SELECT 1 FROM media_edges e
          WHERE e.target_node_id = n.id AND e.is_active = 1
            AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
            AND e.relationship_type IN ('PROXY_OF'))
      AND NOT EXISTS (
          SELECT 1 FROM media_edges f
          WHERE f.target_node_id = n.id AND f.is_active = 1
            AND f.review_state <> 'REJECTED'
            AND f.relationship_type = 'FRAME_OF'));

-- name: CountFailedFace :one
-- Failed scans of a skipped frame set are not retried and do not count as
-- failures (CountFailedFace, ListFailedFace, RetryFace match
-- ListFaceScanCandidates).
SELECT COUNT(*)
FROM face_scan_state s
JOIN media_nodes n ON n.id = s.node_id
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND s.state = 'FAILED'
  AND s.model = sqlc.arg('model')
  AND s.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
  AND l.tier <> 'TIER2_EXPORTS'
  AND lower(ltrim(n.file_ext, '.')) IN (
      'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
      'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
      'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
  AND NOT EXISTS (SELECT 1 FROM v_face_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF', 'FINAL_EXPORT')
        AND e.resolver <> 'frame_set_result')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = n.id AND f.is_active = 1
        AND f.review_state <> 'REJECTED'
        AND f.relationship_type = 'FRAME_OF');

-- name: ListFailedFace :many
SELECT n.id AS node_id, n.file_path,
       CAST(s.reason AS TEXT) AS error,
       CAST(s.attempts AS INTEGER) AS attempts,
       CAST(s.scanned_at AS INTEGER) AS last_attempt_at
FROM face_scan_state s
JOIN media_nodes n ON n.id = s.node_id
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND s.state = 'FAILED'
  AND s.model = sqlc.arg('model')
  AND s.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
  AND l.tier <> 'TIER2_EXPORTS'
  AND lower(ltrim(n.file_ext, '.')) IN (
      'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
      'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
      'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
      '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
  AND NOT EXISTS (SELECT 1 FROM v_face_raw_stills cp WHERE cp.raw_id = n.id)
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = n.id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF', 'FINAL_EXPORT')
        AND e.resolver <> 'frame_set_result')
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
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryFace :execrows
UPDATE face_scan_state SET attempts = 0
WHERE state = 'FAILED' AND node_id IN (
    SELECT n.id
    FROM face_scan_state s
    JOIN media_nodes n ON n.id = s.node_id
    JOIN storage_locations l ON l.id = n.storage_location_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND s.state = 'FAILED'
      AND s.model = sqlc.arg('model')
      AND s.stamp = CAST(n.mtime_unix AS TEXT) || ':' || CAST(n.size_bytes AS TEXT)
      AND l.tier <> 'TIER2_EXPORTS'
      AND lower(ltrim(n.file_ext, '.')) IN (
          'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
          'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
          'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
          '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
      AND NOT EXISTS (SELECT 1 FROM v_face_raw_stills cp WHERE cp.raw_id = n.id)
      AND NOT EXISTS (
          SELECT 1 FROM media_edges e
          WHERE e.target_node_id = n.id AND e.is_active = 1
            AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
            AND e.relationship_type IN ('PROXY_OF', 'FINAL_EXPORT')
            AND e.resolver <> 'frame_set_result')
      AND NOT EXISTS (
          SELECT 1 FROM media_edges f
          WHERE f.target_node_id = n.id AND f.is_active = 1
            AND f.review_state <> 'REJECTED'
            AND f.relationship_type = 'FRAME_OF')
      AND NOT EXISTS (
          SELECT 1 FROM media_edges f
          WHERE f.source_node_id = n.id AND f.is_active = 1
            AND f.review_state <> 'REJECTED'
            AND f.relationship_type = 'FRAME_OF'));

-- name: CountFailedSummary :one
SELECT COUNT(*)
FROM transcript_summaries s
JOIN media_nodes n ON n.id = s.node_id
JOIN transcripts t ON t.node_id = s.node_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND s.state = 'FAILED'
  AND s.model = sqlc.arg('model')
  AND t.state = 'DONE'
  AND s.stamp = t.stamp || '|' || t.model || '|' || CAST(t.updated_at AS TEXT)
  AND EXISTS (SELECT 1 FROM transcript_segments g WHERE g.node_id = s.node_id);

-- name: ListFailedSummary :many
SELECT n.id AS node_id, n.file_path,
       CAST(s.error AS TEXT) AS error,
       CAST(s.attempts AS INTEGER) AS attempts,
       CAST(s.created_at AS INTEGER) AS last_attempt_at
FROM transcript_summaries s
JOIN media_nodes n ON n.id = s.node_id
JOIN transcripts t ON t.node_id = s.node_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND s.state = 'FAILED'
  AND s.model = sqlc.arg('model')
  AND t.state = 'DONE'
  AND s.stamp = t.stamp || '|' || t.model || '|' || CAST(t.updated_at AS TEXT)
  AND EXISTS (SELECT 1 FROM transcript_segments g WHERE g.node_id = s.node_id)
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetrySummary :execrows
UPDATE transcript_summaries SET attempts = 0
WHERE state = 'FAILED' AND node_id IN (
    SELECT n.id
    FROM transcript_summaries s
    JOIN media_nodes n ON n.id = s.node_id
    JOIN transcripts t ON t.node_id = s.node_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND s.state = 'FAILED'
      AND s.model = sqlc.arg('model')
      AND t.state = 'DONE'
      AND s.stamp = t.stamp || '|' || t.model || '|' || CAST(t.updated_at AS TEXT)
      AND EXISTS (SELECT 1 FROM transcript_segments g WHERE g.node_id = s.node_id));

-- name: CountFailedThumbnail :one
SELECT COUNT(*)
FROM media_nodes n
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND n.thumb_state = 'FAILED'
  AND l.tier <> 'TIER0_LOCAL_STAGING';

-- name: ListFailedThumbnail :many
SELECT n.id AS node_id, n.file_path,
       CAST(n.thumb_state AS TEXT) AS error,
       CAST(n.thumb_attempts AS INTEGER) AS attempts,
       CAST(0 AS INTEGER) AS last_attempt_at
FROM media_nodes n
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND n.thumb_state = 'FAILED'
  AND l.tier <> 'TIER0_LOCAL_STAGING'
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryThumbnail :execrows
UPDATE media_nodes
SET thumb_state = 'PENDING', thumb_attempts = 0, thumb_next_attempt_unix = 0,
    thumb_capability = '', thumb_version = '', updated_at = unixepoch()
WHERE thumb_state = 'FAILED' AND id IN (
    SELECT n.id
    FROM media_nodes n
    JOIN storage_locations l ON l.id = n.storage_location_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND n.thumb_state = 'FAILED'
      AND l.tier <> 'TIER0_LOCAL_STAGING');

-- Preview clips: a row is eligible while preview_clip_candidates holds the
-- node (live, server-readable video master without a proxy). UNSUPPORTED is
-- not a failure, as for thumbnails. No reason is stored.

-- name: CountFailedPreviewClip :one
SELECT COUNT(*)
FROM media_nodes n
JOIN preview_clip_candidates c ON c.node_id = n.id
WHERE (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND n.preview_clip_state = 'FAILED';

-- name: ListFailedPreviewClip :many
-- FAILED means all 5 attempts (thumbs.DefaultMaxAttempts) were used; older
-- rows recorded 0 attempts with it.
SELECT n.id AS node_id, n.file_path,
       CAST('failed after ' || COALESCE(NULLIF(n.preview_clip_attempts, 0), 5) || ' attempts' AS TEXT) AS error,
       CAST(COALESCE(NULLIF(n.preview_clip_attempts, 0), 5) AS INTEGER) AS attempts,
       CAST(0 AS INTEGER) AS last_attempt_at
FROM media_nodes n
JOIN preview_clip_candidates c ON c.node_id = n.id
WHERE (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND n.preview_clip_state = 'FAILED'
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryPreviewClip :execrows
-- No updated_at: it is the thumbnail's cache key (preview_clips.sql).
UPDATE media_nodes
SET preview_clip_state = 'PENDING', preview_clip_version = '',
    preview_clip_attempts = 0, preview_clip_next_attempt_unix = 0
WHERE preview_clip_state = 'FAILED' AND id IN (
    SELECT c.node_id FROM preview_clip_candidates c
    WHERE c.node_id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL);

-- name: CountFailedHashBackfill :one
SELECT COUNT(*)
FROM hash_backfill_attempts a
JOIN media_nodes n ON n.id = a.node_id
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND a.state IN ('ERROR', 'CHANGED')
  AND a.size_bytes = n.size_bytes
  AND a.mtime_unix = n.mtime_unix
  AND n.full_hash IS NULL
  AND l.is_virtual = 0
  AND l.is_active = 1
  AND (l.tier = 'TIER3_MASTER_ARCHIVE' OR CAST(sqlc.arg('all_tiers') AS INTEGER) = 1);

-- name: ListFailedHashBackfill :many
SELECT n.id AS node_id, n.file_path,
       CAST(a.state AS TEXT) AS error,
       CAST(a.attempts AS INTEGER) AS attempts,
       CAST(a.checked_at AS INTEGER) AS last_attempt_at
FROM hash_backfill_attempts a
JOIN media_nodes n ON n.id = a.node_id
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND a.state IN ('ERROR', 'CHANGED')
  AND a.size_bytes = n.size_bytes
  AND a.mtime_unix = n.mtime_unix
  AND n.full_hash IS NULL
  AND l.is_virtual = 0
  AND l.is_active = 1
  AND (l.tier = 'TIER3_MASTER_ARCHIVE' OR CAST(sqlc.arg('all_tiers') AS INTEGER) = 1)
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryHashBackfill :execrows
UPDATE hash_backfill_attempts SET retry_at = 0
WHERE state IN ('ERROR', 'CHANGED') AND node_id IN (
    SELECT n.id
    FROM hash_backfill_attempts a
    JOIN media_nodes n ON n.id = a.node_id
    JOIN storage_locations l ON l.id = n.storage_location_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND a.state IN ('ERROR', 'CHANGED')
      AND a.size_bytes = n.size_bytes
      AND a.mtime_unix = n.mtime_unix
      AND n.full_hash IS NULL
      AND l.is_virtual = 0
      AND l.is_active = 1
      AND (l.tier = 'TIER3_MASTER_ARCHIVE' OR CAST(sqlc.arg('all_tiers') AS INTEGER) = 1));

-- name: CountFailedRehash :one
SELECT COUNT(*)
FROM full_hash_provenance p
JOIN media_nodes n ON n.id = p.node_id
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND p.source = 'AGENT'
  AND p.rehash_state IN ('ERROR', 'MISMATCH')
  AND p.full_hash = n.full_hash
  AND l.is_virtual = 0
  AND l.is_active = 1;

-- name: ListFailedRehash :many
SELECT n.id AS node_id, n.file_path,
       CAST(p.rehash_state AS TEXT) AS error,
       CAST(p.rehash_attempts AS INTEGER) AS attempts,
       CAST(COALESCE(p.rehash_checked_at, 0) AS INTEGER) AS last_attempt_at
FROM full_hash_provenance p
JOIN media_nodes n ON n.id = p.node_id
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND p.source = 'AGENT'
  AND p.rehash_state IN ('ERROR', 'MISMATCH')
  AND p.full_hash = n.full_hash
  AND l.is_virtual = 0
  AND l.is_active = 1
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryRehash :execrows
-- ERROR waits on rehash_checked_at and MISMATCH on rehash_retry_at: only
-- that one timestamp moves. Never source, full_hash, state or counters.
UPDATE full_hash_provenance
SET rehash_checked_at = CASE WHEN rehash_state = 'ERROR' THEN 0 ELSE rehash_checked_at END,
    rehash_retry_at = CASE WHEN rehash_state = 'MISMATCH' THEN 0 ELSE rehash_retry_at END
WHERE source = 'AGENT' AND rehash_state IN ('ERROR', 'MISMATCH') AND node_id IN (
    SELECT n.id
    FROM full_hash_provenance p
    JOIN media_nodes n ON n.id = p.node_id
    JOIN storage_locations l ON l.id = n.storage_location_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND p.source = 'AGENT'
      AND p.rehash_state IN ('ERROR', 'MISMATCH')
      AND p.full_hash = n.full_hash
      AND l.is_virtual = 0
      AND l.is_active = 1);

-- name: GetWorkerFingerprint :one
SELECT fingerprint
FROM worker_fingerprints
WHERE worker = sqlc.arg('worker');

-- name: UpsertWorkerFingerprint :exec
INSERT INTO worker_fingerprints (worker, fingerprint, updated_at)
VALUES (sqlc.arg('worker'), sqlc.arg('fingerprint'), unixepoch())
ON CONFLICT(worker) DO UPDATE SET
    fingerprint = excluded.fingerprint,
    updated_at = excluded.updated_at;

-- name: GetEnrichmentApplicability :one
-- Which background enrichments can apply to one node at all, ignoring any
-- stored row and any setting (GET /assets/{id}/enrichment derives
-- "notApplicable" from it). Each flag repeats the node-side rules of that
-- worker's candidate query (ListTranscribeScanCandidates,
-- ListOcrScanCandidates, ListFaceScanCandidates, ListClipScanCandidates):
-- keep them in step. is_proxy is the active, accepted PROXY_OF target test
-- the transcript, OCR and CLIP workers share, so the handler resolves such
-- a node to its master first. A *_paired flag is a RAW the worker leaves to
-- its JPEG (views of migration 00147).
SELECT
    CAST(CASE WHEN x.live = 1 AND x.is_proxy = 0
               AND x.ext IN (SELECT value FROM json_each(CAST(sqlc.arg('transcribe_exts') AS TEXT)))
              THEN 1 ELSE 0 END AS INTEGER) AS transcribe,
    CAST(CASE WHEN x.live = 1 AND x.is_proxy = 0 AND x.ocr_paired = 0 AND x.is_set_first = 0 AND x.is_set_frame = 0
               AND x.ext IN (SELECT value FROM json_each(CAST(sqlc.arg('ocr_exts') AS TEXT)))
              THEN 1 ELSE 0 END AS INTEGER) AS ocr,
    CAST(CASE WHEN x.live = 1 AND x.is_proxy = 0 AND x.faces_paired = 0 AND x.is_final_export = 0
               AND x.is_set_first = 0 AND x.is_set_frame = 0
               AND x.tier <> 'TIER2_EXPORTS'
               AND x.ext IN (
                   'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
                   'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
                   'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
                   '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
              THEN 1 ELSE 0 END AS INTEGER) AS faces,
    CAST(CASE WHEN x.live = 1 AND x.is_proxy = 0 AND x.clip_paired = 0 AND x.is_set_frame = 0
               AND x.ext IN (
                   'jpg', 'jpeg', 'png', 'gif', 'webp', 'tif', 'tiff', 'bmp', 'heic', 'heif',
                   'arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw',
                   'mp4', 'mov', 'm4v', 'mkv', 'avi', 'webm', 'wmv', 'mts', 'm2ts', 'ts',
                   '3gp', 'flv', 'mpg', 'mpeg', 'mxf')
              THEN 1 ELSE 0 END AS INTEGER) AS clip,
    x.is_proxy AS is_proxy,
    x.faces_paired AS faces_paired,
    x.ocr_paired AS ocr_paired,
    x.clip_paired AS clip_paired
FROM (
    SELECT
        CAST(CASE WHEN n.lifecycle_state IN ('ACTIVE', 'HIDDEN') AND n.superseded_by IS NULL
                  THEN 1 ELSE 0 END AS INTEGER) AS live,
        CAST(lower(ltrim(n.file_ext, '.')) AS TEXT) AS ext,
        CAST(l.tier AS TEXT) AS tier,
        CAST(EXISTS (
            SELECT 1 FROM media_edges e
            WHERE e.target_node_id = n.id AND e.is_active = 1
              AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
              AND e.relationship_type = 'PROXY_OF') AS INTEGER) AS is_proxy,
        CAST(EXISTS (
            SELECT 1 FROM media_edges e
            WHERE e.target_node_id = n.id AND e.is_active = 1
              AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
              AND e.relationship_type = 'FINAL_EXPORT'
              AND e.resolver <> 'frame_set_result') AS INTEGER) AS is_final_export,
        CAST(EXISTS (
            SELECT 1 FROM media_edges f
            WHERE f.source_node_id = n.id AND f.is_active = 1
              AND f.review_state <> 'REJECTED'
              AND f.relationship_type = 'FRAME_OF') AS INTEGER) AS is_set_first,
        CAST(EXISTS (
            SELECT 1 FROM media_edges f
            WHERE f.target_node_id = n.id AND f.is_active = 1
              AND f.review_state <> 'REJECTED'
              AND f.relationship_type = 'FRAME_OF') AS INTEGER) AS is_set_frame,
        CAST(EXISTS (SELECT 1 FROM v_face_raw_stills cp WHERE cp.raw_id = n.id) AS INTEGER) AS faces_paired,
        CAST(EXISTS (SELECT 1 FROM v_ocr_raw_stills cp WHERE cp.raw_id = n.id) AS INTEGER) AS ocr_paired,
        CAST(EXISTS (SELECT 1 FROM v_clip_raw_stills cp WHERE cp.raw_id = n.id) AS INTEGER) AS clip_paired
    FROM media_nodes n
    JOIN storage_locations l ON l.id = n.storage_location_id
    WHERE n.id = sqlc.arg('node_id')
) x;

-- name: GetFaceScanState :one
SELECT node_id, state, reason, attempts, model, stamp, frames, scanned_at, sampling, sample_step_ms
FROM face_scan_state WHERE node_id = ?1;

-- name: GetClipScanState :one
SELECT node_id, state, reason, attempts, model, stamp, frames, scanned_at, version
FROM clip_scan_state WHERE node_id = ?1;

-- name: CountRehashBacklog :one
-- Processing page's Rehash backlog: every node ListRehashCandidates would
-- claim now, counted without the cursor and the batch limit. Keep the WHERE
-- clause in step with that query.
SELECT COUNT(*)
FROM full_hash_provenance p
JOIN media_nodes n ON n.id = p.node_id
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE p.source = 'AGENT'
  AND p.full_hash = n.full_hash
  AND (p.rehash_state IS NULL
       OR (p.rehash_state = 'ERROR' AND p.rehash_checked_at < sqlc.arg(retry_before))
       OR (p.rehash_state = 'MISMATCH' AND p.rehash_retry_at <= sqlc.arg(now_unix)))
  AND s.is_virtual = 0
  AND s.is_active = 1
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- name: CountRehashDone :one
-- Live nodes whose asserted full_hash the rehash worker re-read and found
-- matching: MarkRehashMatched flips the row to SERVER and bumps
-- rehash_attempts, which a scan or backfill never does.
SELECT COUNT(*)
FROM full_hash_provenance p
JOIN media_nodes n ON n.id = p.node_id
WHERE p.source = 'SERVER'
  AND p.rehash_attempts > 0
  AND p.full_hash = n.full_hash
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- name: CountServerHashed :one
-- Live nodes whose current full_hash the server computed itself.
SELECT COUNT(*)
FROM full_hash_provenance p
JOIN media_nodes n ON n.id = p.node_id
WHERE p.source = 'SERVER'
  AND p.full_hash = n.full_hash
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- name: CountFailedReprobe :one
SELECT COUNT(*)
FROM reprobe_attempts a
JOIN media_nodes n ON n.id = a.node_id
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND a.size_bytes = n.size_bytes
  AND a.mtime_unix = n.mtime_unix
  AND a.fingerprint <> n.probe_fingerprint
  AND l.is_virtual = 0
  AND l.is_active = 1;

-- name: ListFailedReprobe :many
SELECT n.id AS node_id, n.file_path,
       CAST(a.last_error AS TEXT) AS error,
       CAST(a.attempts AS INTEGER) AS attempts,
       CAST(a.checked_at AS INTEGER) AS last_attempt_at
FROM reprobe_attempts a
JOIN media_nodes n ON n.id = a.node_id
JOIN storage_locations l ON l.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
  AND a.size_bytes = n.size_bytes
  AND a.mtime_unix = n.mtime_unix
  AND a.fingerprint <> n.probe_fingerprint
  AND l.is_virtual = 0
  AND l.is_active = 1
ORDER BY n.id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: RetryReprobe :execrows
UPDATE reprobe_attempts SET retry_at = 0
WHERE node_id IN (
    SELECT n.id
    FROM reprobe_attempts a
    JOIN media_nodes n ON n.id = a.node_id
    JOIN storage_locations l ON l.id = n.storage_location_id
    WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND (n.id = sqlc.narg('node_id') OR sqlc.narg('node_id') IS NULL)
      AND a.size_bytes = n.size_bytes
      AND a.mtime_unix = n.mtime_unix
      AND a.fingerprint <> n.probe_fingerprint
      AND l.is_virtual = 0
      AND l.is_active = 1);
