-- name: DeleteNodeTrack :execrows
DELETE FROM node_tracks
WHERE node_id = ?1;

-- name: InsertNodeTrackPoint :exec
INSERT INTO node_tracks (node_id, t_ms, lat, lon, alt_rel, alt_abs)
VALUES (?1, ?2, ?3, ?4, ?5, ?6)
ON CONFLICT(node_id, t_ms) DO UPDATE SET
    lat = excluded.lat,
    lon = excluded.lon,
    alt_rel = excluded.alt_rel,
    alt_abs = excluded.alt_abs;

-- name: ListNodeTrack :many
SELECT t_ms, lat, lon, alt_rel, alt_abs
FROM node_tracks
WHERE node_id = ?1
ORDER BY t_ms ASC;

-- name: ListPairedDJIVideos :many
-- Video nodes paired to a DJI .srt node by the same rule as ListUnreadDJITelemetry:
-- active, non-rejected PROXY_OF from an mp4/mov in the same directory with the
-- same stem.
SELECT DISTINCT v.id
FROM media_edges e
JOIN media_nodes srt ON srt.id = e.target_node_id
JOIN media_nodes v ON v.id = e.source_node_id
WHERE e.target_node_id = ?1
  AND e.relationship_type = 'PROXY_OF'
  AND e.review_state <> 'REJECTED'
  AND e.is_active = 1
  AND lower(ltrim(srt.file_ext, '.')) = 'srt'
  AND lower(ltrim(v.file_ext, '.')) IN ('mp4', 'mov')
  AND srt.filename_stem = v.filename_stem
  AND substr(srt.file_path, 1, length(srt.file_path) - length(srt.file_name))
      = substr(v.file_path, 1, length(v.file_path) - length(v.file_name))
  AND v.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED');
