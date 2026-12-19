-- +goose Up
-- One-off recovery of the ingest hash for files the server rewrote in place
-- before 00083 existed (#1269). Metadata inheritance cleared the rewritten
-- node's full_hash, so the next upload of the untouched original looked new
-- and was stored as a collision-renamed copy "<stem>_<N><ext>". That copy
-- holds exactly the hash we lost, so it is recorded as the original node's
-- ingest hash. Dedup hint only (like ingest_full_hash everywhere): nothing is
-- trashed, no full_hash is touched, and prune authorisation never reads it.
--
-- A live node qualifies as the copy when its name matches
-- ^(.+)_(\d{1,2})(\.[^.]+)$ and a live sibling named $1$3 sits in the same
-- directory of the same location, was uploaded by the same device
-- (node_creators.agent_id), and was rewritten since (mtime_unix later than
-- created_at). The sibling must not already carry an ingest hash. The lowest
-- copy id wins when several copies match one sibling. The three ingest_*
-- columns are set together, as RefreshMediaNodeAfterInPlaceWrite does.
-- A goose SQL migration cannot log; the recovered count is not reported.
WITH base AS (
    -- rtrim(name, replace(name, '.', '')) strips every trailing non-dot
    -- character, leaving the name up to and including its last dot. The
    -- extension comes from file_name, not file_ext, whose casing and dot
    -- differ between ingest paths.
    SELECT c.id AS copy_id, c.storage_location_id AS loc_id, c.full_hash, c.fast_hash,
           c.size_bytes, cr.agent_id,
           substr(c.file_path, 1, length(c.file_path) - length(c.file_name)) AS dir,
           substr(rtrim(c.file_name, replace(c.file_name, '.', '')), 1,
                  length(rtrim(c.file_name, replace(c.file_name, '.', ''))) - 1) AS stem_n,
           substr(c.file_name, length(rtrim(c.file_name, replace(c.file_name, '.', '')))) AS ext
    FROM media_nodes c
    JOIN node_creators cr ON cr.node_uuid = c.node_uuid
    WHERE c.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND c.full_hash IS NOT NULL
      -- A hash internal/rehash disproved never described the file; like
      -- RefreshMediaNodeAfterInPlaceWrite, do not keep it as an ingest hash.
      AND NOT EXISTS (SELECT 1 FROM full_hash_provenance p
                      WHERE p.node_id = c.id AND p.full_hash = c.full_hash
                        AND p.rehash_state = 'MISMATCH')
),
copies AS (
    SELECT copy_id, loc_id, full_hash, fast_hash, size_bytes, agent_id, dir,
           substr(stem_n, 1, length(stem_n) - 2) || ext AS sibling_name
    FROM base
    WHERE length(ext) > 1 AND stem_n GLOB '?*_[0-9]'
    UNION ALL
    SELECT copy_id, loc_id, full_hash, fast_hash, size_bytes, agent_id, dir,
           substr(stem_n, 1, length(stem_n) - 3) || ext AS sibling_name
    FROM base
    WHERE length(ext) > 1 AND stem_n GLOB '?*_[0-9][0-9]'
),
pairs AS (
    SELECT s.id AS sibling_id, MIN(copies.copy_id) AS copy_id
    FROM copies
    JOIN media_nodes s
      ON s.storage_location_id = copies.loc_id
     AND s.file_name = copies.sibling_name
     AND substr(s.file_path, 1, length(s.file_path) - length(s.file_name)) = copies.dir
     AND s.lifecycle_state IN ('ACTIVE', 'HIDDEN')
     AND s.ingest_full_hash IS NULL
     AND s.mtime_unix > s.created_at
     AND s.id <> copies.copy_id
    JOIN node_creators scr ON scr.node_uuid = s.node_uuid AND scr.agent_id = copies.agent_id
    GROUP BY s.id
)
UPDATE media_nodes
SET ingest_full_hash = (SELECT c.full_hash FROM media_nodes c
                        JOIN pairs p ON p.copy_id = c.id WHERE p.sibling_id = media_nodes.id),
    ingest_fast_hash = (SELECT c.fast_hash FROM media_nodes c
                        JOIN pairs p ON p.copy_id = c.id WHERE p.sibling_id = media_nodes.id),
    ingest_size_bytes = (SELECT c.size_bytes FROM media_nodes c
                         JOIN pairs p ON p.copy_id = c.id WHERE p.sibling_id = media_nodes.id)
WHERE id IN (SELECT sibling_id FROM pairs)
  AND ingest_full_hash IS NULL;

-- +goose Down
-- Data-only backfill; the recovered hashes are not distinguishable from ones
-- recorded at rewrite time, so there is nothing safe to undo.
SELECT 1;
