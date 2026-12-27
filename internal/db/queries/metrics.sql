-- Backs GET /api/v1/metrics (internal/httpapi/metrics.go). COUNT queries only.

-- name: CountImmichSyncByStatus :many
SELECT sync_status, COUNT(*) AS total
FROM remote_sync_state
WHERE remote = 'IMMICH'
GROUP BY sync_status;

-- name: CountThumbnailBacklog :one
-- What ListPendingThumbnails claims, rows waiting out a retry included.
SELECT COUNT(*)
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.thumb_state = 'PENDING'
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND s.tier <> 'TIER0_LOCAL_STAGING';

-- name: CountPendingCaptureOffsets :one
SELECT COUNT(*) FROM pending_capture_offset;

-- name: CountPendingCaptureClockWork :one
-- Both queues internal/captureclock drains: one row per camera still being
-- projected and one per node waiting for its edges to be re-resolved.
SELECT CAST((SELECT COUNT(*) FROM pending_camera_clock_offsets)
          + (SELECT COUNT(*) FROM pending_capture_time_resolution) AS INTEGER);

-- name: CountPendingCameraNameReapply :one
SELECT COUNT(*) FROM pending_camera_name_reapply;

-- name: CountCaptureTZBackfillPending :one
-- ListCaptureTZBackfillCandidates nodes that have no zone applied yet. The
-- job re-reads the others too, but they are not waiting for it.
SELECT COUNT(*)
FROM media_nodes n
JOIN node_metadata src ON src.node_id = n.id AND src.source = 'internal'
    AND src.key = 'internal:capture_time_source' AND src.value = 'exif_local'
WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND n.captured_at_unix IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM node_metadata z
                  WHERE z.node_id = n.id AND z.source = 'internal' AND z.key = 'internal:capture_tz');

-- name: CountLatestScanJobFailed :one
-- 1 when the newest job of the kind ended FAILED, so a later good run clears it.
SELECT COUNT(*)
FROM scan_jobs j
WHERE j.id = (SELECT l.id FROM scan_jobs l WHERE l.kind = ?1 ORDER BY l.started_at DESC, l.id DESC LIMIT 1)
  AND j.state = 'FAILED';

-- name: CountDJITrackSkipped :one
-- Live videos whose embedded telemetry is permanently skipped, or whose last
-- telemetry read failed and is waiting for a retry.
SELECT COUNT(DISTINCT m.node_id)
FROM node_metadata m
JOIN media_nodes n ON n.id = m.node_id
WHERE m.source = 'internal' AND m.key IN ('DJI:TrackSkipped', 'DJI:TelemetryError')
  AND CASE WHEN m.key = 'DJI:TelemetryError'
           THEN CAST(json_extract(m.value, '$.retryAt') AS INTEGER) > unixepoch()
           ELSE 1 END
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED', 'MISSING');

-- name: CountGeotagCandidates :one
-- The geotag location pass's backlog: ListGeotagCandidates without its
-- cursor and limit. Keep it in step with that query
-- (TestMetricsGeotagCountsMatchWorkerQueries).
WITH base AS (
    SELECT n.id AS node_id,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLatitude') AS own_lat,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = n.id AND m.source = 'exiftool' AND m.key = 'Composite:GPSLongitude') AS own_lon,
           (SELECT e.target_node_id FROM media_edges e
            JOIN media_nodes srt ON srt.id = e.target_node_id
            WHERE e.source_node_id = n.id AND e.relationship_type = 'PROXY_OF'
              AND e.review_state <> 'REJECTED' AND e.is_active = 1
              AND lower(ltrim(n.file_ext, '.')) IN ('mp4', 'mov')
              AND lower(ltrim(srt.file_ext, '.')) = 'srt'
              AND srt.filename_stem = n.filename_stem
              AND substr(srt.file_path, 1, length(srt.file_path) - length(srt.file_name))
                  = substr(n.file_path, 1, length(n.file_path) - length(n.file_name))
              AND EXISTS (SELECT 1 FROM node_metadata st
                          WHERE st.node_id = srt.id AND st.source = 'internal'
                            AND st.key = 'DJISRT:Status' AND st.value = 'ok')
            ORDER BY e.id LIMIT 1) AS dji_node_id,
           (SELECT e.source_node_id FROM media_edges e
            WHERE e.target_node_id = n.id
              AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
              AND e.is_active = 1
              AND e.tier IN (1, 2)
              AND e.relationship_type IN ('DERIVED_FROM', 'FINAL_EXPORT', 'CAMERA_PAIR', 'PROXY_OF', 'FRAME_OF')
              AND (EXISTS (SELECT 1 FROM node_locations sl WHERE sl.node_id = e.source_node_id)
                   OR EXISTS (SELECT 1 FROM media_nodes src
                              WHERE src.id = e.source_node_id
                                AND src.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
                                AND src.superseded_by IS NULL
                                AND lower(ltrim(src.file_ext, '.')) IN (
                                    SELECT value FROM json_each(CAST(sqlc.arg('exts') AS TEXT)))))
            ORDER BY e.confidence DESC,
                     (e.resolver = 'manual') DESC,
                     CASE WHEN e.resolver = 'manual' THEN -e.id ELSE e.id END ASC
            LIMIT 1) AS parent_id
    FROM media_nodes n
    WHERE n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
      AND n.superseded_by IS NULL
),
src AS (
    SELECT b.node_id,
           (b.own_lat BETWEEN -90 AND 90 AND b.own_lon BETWEEN -180 AND 180
            AND NOT (b.own_lat = 0 AND b.own_lon = 0)) AS own_ok,
           b.own_lat, b.own_lon,
           b.dji_node_id,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = b.dji_node_id AND m.source = 'internal' AND m.key = 'DJISRT:GPSLatitude') AS dji_lat,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = b.dji_node_id AND m.source = 'internal' AND m.key = 'DJISRT:GPSLongitude') AS dji_lon,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = b.node_id AND m.source = 'internal' AND m.key = 'DJI:GPSLatitude') AS emb_lat,
           (SELECT CAST(m.value AS REAL) FROM node_metadata m
            WHERE m.node_id = b.node_id AND m.source = 'internal' AND m.key = 'DJI:GPSLongitude') AS emb_lon,
           b.parent_id, pl.lat AS parent_lat, pl.lon AS parent_lon
    FROM base b
    LEFT JOIN node_locations pl ON pl.node_id = b.parent_id
),
want AS (
    SELECT s.node_id,
           CASE WHEN s.own_ok THEN 'exif'
                WHEN s.dji_lat BETWEEN -90 AND 90 AND s.dji_lon BETWEEN -180 AND 180
                     AND NOT (s.dji_lat = 0 AND s.dji_lon = 0) THEN 'dji_srt'
                WHEN s.emb_lat BETWEEN -90 AND 90 AND s.emb_lon BETWEEN -180 AND 180
                     AND NOT (s.emb_lat = 0 AND s.emb_lon = 0) THEN 'dji_srt'
                WHEN s.parent_lat IS NOT NULL THEN 'lineage'
                ELSE '' END AS source
    , s.own_lat, s.own_lon, s.dji_lat, s.dji_lon, s.dji_node_id,
      (s.dji_lat BETWEEN -90 AND 90 AND s.dji_lon BETWEEN -180 AND 180
       AND NOT (s.dji_lat = 0 AND s.dji_lon = 0)) AS dji_ok,
      s.emb_lat, s.emb_lon, s.parent_id, s.parent_lat, s.parent_lon
    FROM src s
),
resolved AS (
    SELECT w.node_id, w.source,
           CASE w.source
               WHEN 'exif' THEN w.own_lat
               WHEN 'dji_srt' THEN CASE WHEN w.dji_ok THEN w.dji_lat ELSE w.emb_lat END
               WHEN 'lineage' THEN w.parent_lat
           END AS lat,
           CASE w.source
               WHEN 'exif' THEN w.own_lon
               WHEN 'dji_srt' THEN CASE WHEN w.dji_ok THEN w.dji_lon ELSE w.emb_lon END
               WHEN 'lineage' THEN w.parent_lon
           END AS lon,
           CASE w.source
               WHEN 'dji_srt' THEN CASE WHEN w.dji_ok THEN w.dji_node_id ELSE w.node_id END
               WHEN 'lineage' THEN w.parent_id
           END AS source_node_id
    FROM want w
)
SELECT COUNT(*)
FROM resolved r
LEFT JOIN node_locations c ON c.node_id = r.node_id
WHERE (c.source = 'user' AND c.geocoder_version <> sqlc.arg('version'))
   OR (c.node_id IS NULL AND r.source <> '')
   OR (c.node_id IS NOT NULL AND c.source <> 'user' AND (
          r.source <> c.source
          OR r.lat IS NOT c.lat
          OR r.lon IS NOT c.lon
          OR coalesce(r.source_node_id, 0) <> coalesce(c.source_node_id, 0)
          OR (r.source <> '' AND c.geocoder_version <> sqlc.arg('version'))));

-- name: CountDJITrackCandidates :one
-- The geotag telemetry read's backlog: ListDJITrackCandidates without its
-- cursor and limit. Keep it in step with that query.
WITH paired AS (
    SELECT v.id,
           v.file_path,
           v.size_bytes,
           (SELECT srt.id FROM media_edges e
            JOIN media_nodes srt ON srt.id = e.target_node_id
            WHERE e.source_node_id = v.id
              AND e.relationship_type = 'PROXY_OF'
              AND e.review_state <> 'REJECTED'
              AND e.is_active = 1
              AND lower(ltrim(srt.file_ext, '.')) = 'srt'
              AND srt.filename_stem = v.filename_stem
              AND substr(srt.file_path, 1, length(srt.file_path) - length(srt.file_name))
                  = substr(v.file_path, 1, length(v.file_path) - length(v.file_name))
              AND srt.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED', 'MISSING')
            ORDER BY e.id LIMIT 1) AS srt_id,
           CAST(v.mtime_unix AS TEXT) || ':' || CAST(v.size_bytes AS TEXT) AS video_stamp
    FROM media_nodes v
    WHERE lower(ltrim(v.file_ext, '.')) IN ('mp4', 'mov')
      AND v.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED', 'MISSING')
),
stamped AS (
    SELECT p.id,
           p.file_path,
           p.size_bytes,
           p.srt_id,
           s.file_path AS srt_file_path,
           CASE WHEN s.id IS NOT NULL
                THEN CAST(s.mtime_unix AS TEXT) || ':' || CAST(s.size_bytes AS TEXT)
                ELSE '' END AS srt_stamp,
           p.video_stamp || '|' ||
           CASE WHEN s.id IS NOT NULL
                THEN CAST(s.id AS TEXT) || ':' || CAST(s.mtime_unix AS TEXT) || ':' || CAST(s.size_bytes AS TEXT)
                ELSE '' END AS track_stamp
    FROM paired p
    LEFT JOIN media_nodes s ON s.id = p.srt_id
),
marked AS (
    SELECT st.id,
           st.file_path,
           st.size_bytes,
           st.srt_id,
           st.srt_file_path,
           st.srt_stamp,
           st.track_stamp,
           EXISTS (
               SELECT 1 FROM node_metadata m
               WHERE m.node_id = st.id AND m.source = 'internal' AND m.key = 'DJI:TrackSkipped'
                 AND m.value = st.track_stamp || '|' || CAST(sqlc.arg('probe_version') AS TEXT)
           ) AS emb_skipped
    FROM stamped st
)
SELECT COUNT(*)
FROM marked st
WHERE (sqlc.arg('include_unpaired') = 1 OR st.srt_id IS NOT NULL)
  AND NOT EXISTS (
      SELECT 1 FROM node_metadata m
      WHERE m.node_id = st.id AND m.source = 'internal' AND m.key = 'DJI:TelemetryError'
        AND json_extract(m.value, '$.stamp') = st.track_stamp
        AND CAST(json_extract(m.value, '$.retryAt') AS INTEGER) > unixepoch()
  )
  AND (
      (
          st.emb_skipped = 0 AND NOT EXISTS (
              SELECT 1 FROM node_metadata m
              WHERE m.node_id = st.id AND m.source = 'internal' AND m.key = 'DJI:TrackStamp'
                AND m.value = st.track_stamp
          )
      )
      OR (
          st.srt_id IS NOT NULL AND NOT EXISTS (
              SELECT 1 FROM node_metadata m
              WHERE m.node_id = st.srt_id AND m.source = 'internal' AND m.key = 'DJISRT:Stamp'
                AND m.value = st.srt_stamp
          )
      )
  );
