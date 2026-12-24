-- HEIC/HEIF files a worker skipped as undecodable (db.SyncStillDecoder).
-- Clearing the stamp makes the row a scan candidate again and keeps whatever
-- an earlier scan of the node stored.

-- name: RequeueSkippedHEICFaceScans :execrows
UPDATE face_scan_state SET stamp = ''
WHERE state = 'SKIPPED' AND reason LIKE 'image format not decodable%'
  AND node_id IN (
      SELECT id FROM media_nodes WHERE lower(ltrim(file_ext, '.')) IN ('heic', 'heif'));

-- name: RequeueSkippedHEICClipScans :execrows
UPDATE clip_scan_state SET stamp = ''
WHERE state = 'SKIPPED' AND reason LIKE 'image format not decodable%'
  AND node_id IN (
      SELECT id FROM media_nodes WHERE lower(ltrim(file_ext, '.')) IN ('heic', 'heif'));

-- name: RequeueSkippedHEICOcrScans :execrows
UPDATE ocr_scans SET stamp = ''
WHERE state = 'SKIPPED' AND error LIKE 'image format not decodable%'
  AND node_id IN (
      SELECT id FROM media_nodes WHERE lower(ltrim(file_ext, '.')) IN ('heic', 'heif'));
