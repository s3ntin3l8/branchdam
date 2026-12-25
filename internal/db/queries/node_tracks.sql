-- name: DeleteNodeTrack :execrows
DELETE FROM node_tracks
WHERE node_id = ?1;

-- name: InsertNodeTrackPoint :exec
INSERT INTO node_tracks (
    node_id, t_ms, lat, lon, alt_rel, alt_abs,
    roll, pitch, yaw, gimbal_pitch, gimbal_yaw, gimbal_roll
)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)
ON CONFLICT(node_id, t_ms) DO UPDATE SET
    lat = excluded.lat,
    lon = excluded.lon,
    alt_rel = excluded.alt_rel,
    alt_abs = excluded.alt_abs,
    roll = excluded.roll,
    pitch = excluded.pitch,
    yaw = excluded.yaw,
    gimbal_pitch = excluded.gimbal_pitch,
    gimbal_yaw = excluded.gimbal_yaw,
    gimbal_roll = excluded.gimbal_roll;

-- name: ListNodeTrack :many
SELECT t_ms, lat, lon, alt_rel, alt_abs,
       roll, pitch, yaw, gimbal_pitch, gimbal_yaw, gimbal_roll
FROM node_tracks
WHERE node_id = ?1
ORDER BY t_ms ASC;

-- name: ListDJITrackCandidates :many
-- Live mp4/mov videos whose DJI:TrackStamp (or paired .srt DJISRT:Stamp)
-- is missing or stale. A DJI:TrackSkipped value of the current track stamp
-- joined with probe_version stands in for DJI:TrackStamp: the embedded stream
-- is permanently unreadable, and emb_skipped tells the worker not to read it
-- when a stale .srt stamp still nominates the video. A DJI:TelemetryError value
-- of the current track stamp hides the video until its retryAt. When include_unpaired is
-- 0, only videos with a paired .srt are returned.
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
    WHERE v.id > sqlc.arg('after_id')
      AND lower(ltrim(v.file_ext, '.')) IN ('mp4', 'mov')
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
SELECT st.id,
       st.file_path,
       st.size_bytes,
       CAST(coalesce(st.srt_id, 0) AS INTEGER) AS srt_id,
       CAST(coalesce(st.srt_file_path, '') AS TEXT) AS srt_file_path,
       CAST(st.srt_stamp AS TEXT) AS srt_stamp,
       CAST(st.track_stamp AS TEXT) AS track_stamp,
       CAST(st.emb_skipped AS INTEGER) AS emb_skipped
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
  )
ORDER BY st.id
LIMIT sqlc.arg('lim');
