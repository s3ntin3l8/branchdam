-- +goose Up
-- A face a person moved into an unnamed group has no other trace of that
-- decision (assigned_by is only set for named people).
ALTER TABLE face_appearances ADD COLUMN moved_by_hand INTEGER NOT NULL DEFAULT 0
    CHECK (moved_by_hand IN (0, 1));
-- The face, smart search and on-screen text workers analyse a camera's
-- RAW+JPEG shot once (issue #1848): a RAW with an accepted CAMERA_PAIR edge to
-- a JPEG/HEIC is left out as a candidate and shows the still's results.
--
-- Direction: CAMERA_PAIR runs RAW (source) -> still (target), and here the
-- SOURCE takes from the TARGET. PROXY_OF is the other way round (the target
-- takes from the source); the v_*_inheritance views below bring both into one
-- (node_id takes from master_id) shape, so no consumer has to know.
--
-- A later rebuild of media_edges or media_nodes must drop and recreate these
-- views.

-- Every pair whose still could stand in at all.
CREATE VIEW v_camera_pair_stills AS
SELECT e.source_node_id AS raw_id, e.target_node_id AS still_id
FROM media_edges e
JOIN media_nodes r ON r.id = e.source_node_id
JOIN media_nodes s ON s.id = e.target_node_id
WHERE e.relationship_type = 'CAMERA_PAIR' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND s.lifecycle_state IN ('ACTIVE', 'HIDDEN') AND s.superseded_by IS NULL
  AND lower(ltrim(r.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
  AND lower(ltrim(s.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif');

-- The still each worker would analyse itself (its candidate query's
-- eligibility rules, without the scan bookkeeping), lowest id when a RAW has
-- several. A still that is no candidate leaves the RAW a candidate, and so
-- does one the worker cannot analyse: its current file version was skipped
-- as unreadable, or failed MaxAttempts (3) times. For OCR a skip saying
-- "no text" is a finished read, not an unreadable file.

-- Keep in step with ListFaceScanCandidates.
CREATE VIEW v_face_pair_eligible AS
SELECT p.raw_id, p.still_id
FROM v_camera_pair_stills p
JOIN media_nodes s ON s.id = p.still_id
JOIN storage_locations l ON l.id = s.storage_location_id
WHERE l.tier <> 'TIER2_EXPORTS'
  AND NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = p.still_id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type IN ('PROXY_OF', 'FINAL_EXPORT')
        AND e.resolver <> 'frame_set_result')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = p.still_id AND f.is_active = 1
        AND f.review_state <> 'REJECTED' AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = p.still_id AND f.is_active = 1
        AND f.review_state <> 'REJECTED' AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM face_scan_state x
      JOIN media_nodes m ON m.id = x.node_id
      WHERE x.node_id = p.still_id
        AND x.stamp = CAST(m.mtime_unix AS TEXT) || ':' || CAST(m.size_bytes AS TEXT)
        AND ((x.state = 'FAILED' AND x.attempts >= 3) OR x.state = 'SKIPPED'));

CREATE VIEW v_face_raw_stills AS
SELECT p.raw_id, p.still_id FROM v_face_pair_eligible p
WHERE NOT EXISTS (SELECT 1 FROM v_face_pair_eligible q
                  WHERE q.raw_id = p.raw_id AND q.still_id < p.still_id);

-- Keep in step with ListClipScanCandidates.
CREATE VIEW v_clip_pair_eligible AS
SELECT p.raw_id, p.still_id
FROM v_camera_pair_stills p
WHERE NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = p.still_id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type = 'PROXY_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = p.still_id AND f.is_active = 1
        AND f.review_state <> 'REJECTED' AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM clip_scan_state x
      JOIN media_nodes m ON m.id = x.node_id
      WHERE x.node_id = p.still_id
        AND x.stamp = CAST(m.mtime_unix AS TEXT) || ':' || CAST(m.size_bytes AS TEXT)
        AND ((x.state = 'FAILED' AND x.attempts >= 3) OR x.state = 'SKIPPED'));

CREATE VIEW v_clip_raw_stills AS
SELECT p.raw_id, p.still_id FROM v_clip_pair_eligible p
WHERE NOT EXISTS (SELECT 1 FROM v_clip_pair_eligible q
                  WHERE q.raw_id = p.raw_id AND q.still_id < p.still_id);

-- Keep in step with ListOcrScanCandidates.
CREATE VIEW v_ocr_pair_eligible AS
SELECT p.raw_id, p.still_id
FROM v_camera_pair_stills p
WHERE NOT EXISTS (
      SELECT 1 FROM media_edges e
      WHERE e.target_node_id = p.still_id AND e.is_active = 1
        AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
        AND e.relationship_type = 'PROXY_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.target_node_id = p.still_id AND f.is_active = 1
        AND f.review_state <> 'REJECTED' AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM media_edges f
      WHERE f.source_node_id = p.still_id AND f.is_active = 1
        AND f.review_state <> 'REJECTED' AND f.relationship_type = 'FRAME_OF')
  AND NOT EXISTS (
      SELECT 1 FROM ocr_scans x
      JOIN media_nodes m ON m.id = x.node_id
      WHERE x.node_id = p.still_id
        AND x.stamp = CAST(m.mtime_unix AS TEXT) || ':' || CAST(m.size_bytes AS TEXT)
        AND ((x.state = 'FAILED' AND x.attempts >= 3)
             OR (x.state = 'SKIPPED' AND x.error NOT LIKE 'no text%')));

CREATE VIEW v_ocr_raw_stills AS
SELECT p.raw_id, p.still_id FROM v_ocr_pair_eligible p
WHERE NOT EXISTS (SELECT 1 FROM v_ocr_pair_eligible q
                  WHERE q.raw_id = p.raw_id AND q.still_id < p.still_id);

-- node_id shows what master_id's analysis found. via: 0 = node_id is
-- master_id's proxy, 1 = node_id is a RAW and master_id its still, 2 = node_id
-- is a proxy of such a RAW.
CREATE VIEW v_face_inheritance AS
SELECT e.target_node_id AS node_id, e.source_node_id AS master_id, 0 AS via
FROM media_edges e
WHERE e.relationship_type = 'PROXY_OF' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
UNION ALL
SELECT p.raw_id AS node_id, p.still_id AS master_id, 1 AS via
FROM v_face_raw_stills p
UNION ALL
SELECT e.target_node_id AS node_id, p.still_id AS master_id, 2 AS via
FROM media_edges e
JOIN v_face_raw_stills p ON p.raw_id = e.source_node_id
WHERE e.relationship_type = 'PROXY_OF' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED');

CREATE VIEW v_clip_inheritance AS
SELECT e.target_node_id AS node_id, e.source_node_id AS master_id, 0 AS via
FROM media_edges e
WHERE e.relationship_type = 'PROXY_OF' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
UNION ALL
SELECT p.raw_id AS node_id, p.still_id AS master_id, 1 AS via
FROM v_clip_raw_stills p
UNION ALL
SELECT e.target_node_id AS node_id, p.still_id AS master_id, 2 AS via
FROM media_edges e
JOIN v_clip_raw_stills p ON p.raw_id = e.source_node_id
WHERE e.relationship_type = 'PROXY_OF' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED');

CREATE VIEW v_ocr_inheritance AS
SELECT e.target_node_id AS node_id, e.source_node_id AS master_id, 0 AS via
FROM media_edges e
WHERE e.relationship_type = 'PROXY_OF' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
UNION ALL
SELECT p.raw_id AS node_id, p.still_id AS master_id, 1 AS via
FROM v_ocr_raw_stills p
UNION ALL
SELECT e.target_node_id AS node_id, p.still_id AS master_id, 2 AS via
FROM media_edges e
JOIN v_ocr_raw_stills p ON p.raw_id = e.source_node_id
WHERE e.relationship_type = 'PROXY_OF' AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED');

-- +goose Down
ALTER TABLE face_appearances DROP COLUMN moved_by_hand;
DROP VIEW v_ocr_inheritance;
DROP VIEW v_clip_inheritance;
DROP VIEW v_face_inheritance;
DROP VIEW v_ocr_raw_stills;
DROP VIEW v_ocr_pair_eligible;
DROP VIEW v_clip_raw_stills;
DROP VIEW v_clip_pair_eligible;
DROP VIEW v_face_raw_stills;
DROP VIEW v_face_pair_eligible;
DROP VIEW v_camera_pair_stills;
