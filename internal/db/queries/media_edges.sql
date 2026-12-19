-- name: WouldCreateCycle :one
-- Walk the proposed child's descendants; if the proposed PARENT is already a
-- descendant of the proposed CHILD, the new edge would close a cycle. Used
-- by internal/graph (PR 7) inside the same write transaction as the edge
-- insert -- DB.InTx's single writer connection is what makes this
-- check-then-insert sound without extra application-level locking.
-- Audio companion replacement ignores only the stale stem edges that the
-- writer must retire via InactivateAudioCompanionReverseEdges before insert.
--
-- The bare-parameter anchor `SELECT sqlc.arg(...)` needed an explicit alias
-- to satisfy sqlc's SQLite parser -- see docs/schema.md's sqlc risk note.
WITH RECURSIVE descendants(id) AS (
    SELECT sqlc.arg(child_node_id) AS id
    UNION
    SELECT e.target_node_id
    FROM media_edges e
    JOIN descendants d ON e.source_node_id = d.id
    WHERE e.is_active = 1
      AND NOT (
          CAST(sqlc.arg(replace_audio_companion_reverse) AS BOOLEAN)
          AND e.source_node_id = sqlc.arg(child_node_id)
          AND e.target_node_id = sqlc.arg(parent_node_id)
          AND e.relationship_type IN ('DERIVED_FROM', 'PROXY_OF')
          AND e.resolver = 'filename_stem'
          AND e.review_state IN ('NEEDS_REVIEW', 'AUTO_ACCEPTED')
      )
)
SELECT EXISTS(SELECT 1 FROM descendants WHERE id = sqlc.arg(parent_node_id)) AS would_cycle;

-- name: DescendantNodeIDs :many
-- Same recursive walk as WouldCreateCycle, but returns the whole descendant
-- set of root_node_id in one query instead of one CTE per candidate parent.
-- Reconciling a Resolve timeline snapshot (issue #448) tests many candidate
-- source nodes against the SAME target in one transaction; the target never
-- changes mid-reconciliation (new edges only add incoming edges to it, which
-- cannot add to what is reachable FORWARD from it), so callers can run this
-- once per timeline and hold the result in memory for every candidate's
-- cycle check instead of re-running WouldCreateCycle per candidate.
-- The CAST is not a runtime coercion -- root_node_id is always an int64 id
-- -- it exists so sqlc infers the anchor column (and so the whole CTE) as
-- INTEGER instead of falling back to interface{}.
WITH RECURSIVE descendants(id) AS (
    SELECT CAST(sqlc.arg(root_node_id) AS INTEGER) AS id
    UNION
    SELECT e.target_node_id
    FROM media_edges e
    JOIN descendants d ON e.source_node_id = d.id
    WHERE e.is_active = 1
)
SELECT descendants.id FROM descendants;

-- name: ListAuditQueue :many
-- The audit queue (spec sec. 7) is this query over review_state, not a second
-- table. v_media_edges_resolved's parent_missing works for every
-- relationship_type -- the spec's deleted trigger never did. See
-- docs/schema.md fix #4.
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       resolver, evidence_json, parent_alive, parent_missing
FROM v_media_edges_resolved
WHERE review_state = 'NEEDS_REVIEW'
  AND parent_lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND child_lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
ORDER BY confidence DESC, id ASC
LIMIT ?1 OFFSET ?2;

-- name: ListAuditQueueDetailed :many
-- Keyset (cursor) pagination: when `before_id` is non-zero, only rows
-- ordered AFTER the (confidence, id) cursor are returned. Ordering is
-- (confidence DESC, id ASC); "after" means strictly greater in the
-- lexicographic order. When `before_id` is 0, the first page is returned
-- (no cursor constraint).
--
-- Edges with a trashed or archived parent or child are left out of the queue,
-- the total and the review_source view alike (a read-side hide: the rows are
-- untouched, so a restore brings them back).
--
-- `OFFSET` is for jumping to a page number; it applies only with a zero
-- `before_id` (the handler refuses both together) and walks the same order.
--
-- Keyset over offset: a confirm/reject while the user is on page N
-- shifts the offset window in the offset-based query, so page N+1 may
-- duplicate or skip rows. Keyset pagination is stable across mutations
-- because the cursor is a row identity, not a position.
--
-- The tie-break for same-confidence rows uses `e.id > cursor.id` (not `<`)
-- because the ordering is `id ASC`: within a confidence tier, the lower
-- id comes first, so "after" the cursor means higher id. A `<` tie-break
-- would duplicate rows on the previous page and skip the rows that should
-- be on this one.
--
-- `total` is returned as a column on every row via a separate subquery,
-- avoiding a second COUNT(*) query per page turn and the race where a
-- confirmation between the list and the count makes total disagree with
-- what the list shows. It ignores the cursor, so total is the same on
-- every page (see below for the filters it does apply).
--
-- The cursor names one edge; its sort key is read from that row, so the
-- keyset is (capture gap, id) for sort=delta and (confidence, id) otherwise.
-- It is resolved in a CTE first, then the main
-- query references it, rather than inlining `SELECT confidence, id FROM
-- media_edges WHERE id = ...` as a subquery at each of its two use sites
-- below -- clearer to read and cheaper to plan than repeating the same
-- lookup twice per row. (An earlier version of this comment attributed the
-- CTE to a sqlc v1.31.1 placeholder-counting bug; disproven by issue #413's
-- fix -- sqlc.arg(before_id) used twice below, once inside the CTE and once
-- in the outer WHERE, correctly collapses to a single BeforeID field.)
--
-- Optional server-side filters (tier, resolver, relationship_type,
-- min_confidence, review_source) are resolved once in the f CTE -- each
-- CAST so sqlc types the param -- and applied identically to total_rows
-- and the page, so total is the size of the FILTERED queue and keyset
-- paging walks only the filtered rows. NULL means "no filter".
-- review_source is the exception: when it is set, the page is edges with
-- that source (an assistant confirm is CONFIRMED, so it has left
-- NEEDS_REVIEW) instead of the NEEDS_REVIEW queue. When it is NULL the
-- queue predicate is unchanged.
--
-- sort picks the order: anything but 'delta' is the default (confidence
-- DESC, id ASC); 'delta' is the capture-time gap between the two endpoints,
-- abs(source - target) of captured_at_corrected_unix, ascending, edges with
-- no gap (either endpoint undated) last, id ASC as the tie-break. The cursor
-- row's own sort key is looked up in the cursor CTE, so beforeId still names
-- one edge and the keyset is (sort key, id) for the chosen sort. The
-- gap expression is spelled out each time: SQLite has no lateral join to
-- name it once.
WITH f(tier, resolver, relationship_type, min_confidence, review_source, sort) AS (
  SELECT CAST(sqlc.narg(tier) AS INTEGER) AS tier,
         CAST(sqlc.narg(resolver) AS TEXT) AS resolver,
         CAST(sqlc.narg(relationship_type) AS TEXT) AS relationship_type,
         CAST(sqlc.narg(min_confidence) AS REAL) AS min_confidence,
         CAST(sqlc.narg(review_source) AS TEXT) AS review_source,
         CAST(sqlc.arg(sort) AS TEXT) AS sort
),
cursor(cd, id, dl) AS (
  SELECT m.confidence AS cd, m.id AS id,
         abs(cs.captured_at_corrected_unix - ct.captured_at_corrected_unix) AS dl
  FROM media_edges m
  JOIN media_nodes cs ON cs.id = m.source_node_id
  JOIN media_nodes ct ON ct.id = m.target_node_id
  WHERE m.id = CAST(sqlc.arg(before_id) AS INTEGER)
),
total_rows AS (
  SELECT COUNT(*) AS n
  FROM v_media_edges_resolved e, f
  WHERE ((f.review_source IS NULL AND e.review_state = 'NEEDS_REVIEW')
         OR (f.review_source IS NOT NULL AND e.review_source = f.review_source))
    AND e.parent_lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
    AND e.child_lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
    AND (f.tier IS NULL OR e.tier = f.tier)
    AND (f.resolver IS NULL OR e.resolver = f.resolver)
    AND (f.relationship_type IS NULL OR e.relationship_type = f.relationship_type)
    AND (f.min_confidence IS NULL OR e.confidence >= f.min_confidence)
)
SELECT e.id, e.source_node_id, e.target_node_id, e.relationship_type, e.confidence,
       e.tier, e.resolver, e.evidence_json, e.review_source, e.parent_alive, e.parent_missing,
       sn.node_uuid AS source_node_uuid, sn.file_name AS source_file_name, sn.file_path AS source_file_path,
       sn.captured_at_corrected_unix AS source_captured_at_unix, sn.capture_utc_offset_min AS source_capture_utc_offset_min, sn.camera_model AS source_camera_model,
       sn.phash AS source_phash, sn.thumb_state AS source_thumb_state,
       sn.thumb_version AS source_thumb_version, sn.updated_at AS source_updated_at,
       tn.node_uuid AS target_node_uuid, tn.file_name AS target_file_name, tn.file_path AS target_file_path,
       tn.captured_at_corrected_unix AS target_captured_at_unix, tn.capture_utc_offset_min AS target_capture_utc_offset_min, tn.camera_model AS target_camera_model,
       tn.phash AS target_phash, tn.thumb_state AS target_thumb_state,
       tn.thumb_version AS target_thumb_version, tn.updated_at AS target_updated_at,
       (SELECT n FROM total_rows) AS total
FROM v_media_edges_resolved e
JOIN media_nodes sn ON e.source_node_id = sn.id
JOIN media_nodes tn ON e.target_node_id = tn.id
CROSS JOIN f
WHERE ((f.review_source IS NULL AND e.review_state = 'NEEDS_REVIEW')
       OR (f.review_source IS NOT NULL AND e.review_source = f.review_source))
  AND e.parent_lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND e.child_lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND (f.tier IS NULL OR e.tier = f.tier)
  AND (f.resolver IS NULL OR e.resolver = f.resolver)
  AND (f.relationship_type IS NULL OR e.relationship_type = f.relationship_type)
  AND (f.min_confidence IS NULL OR e.confidence >= f.min_confidence)
  AND (CAST(sqlc.arg(before_id) AS INTEGER) = 0
       OR (f.sort <> 'delta'
           AND (e.confidence < (SELECT cd FROM cursor)
                OR (e.confidence = (SELECT cd FROM cursor) AND e.id > (SELECT id FROM cursor))))
       OR (f.sort = 'delta'
           AND (((SELECT dl FROM cursor) IS NOT NULL
                 AND (abs(sn.captured_at_corrected_unix - tn.captured_at_corrected_unix) IS NULL
                      OR abs(sn.captured_at_corrected_unix - tn.captured_at_corrected_unix) > (SELECT dl FROM cursor)
                      OR (abs(sn.captured_at_corrected_unix - tn.captured_at_corrected_unix) = (SELECT dl FROM cursor)
                          AND e.id > (SELECT id FROM cursor))))
                OR ((SELECT dl FROM cursor) IS NULL
                    AND abs(sn.captured_at_corrected_unix - tn.captured_at_corrected_unix) IS NULL
                    AND e.id > (SELECT id FROM cursor)))))
ORDER BY CASE WHEN f.sort = 'delta'
              THEN abs(sn.captured_at_corrected_unix - tn.captured_at_corrected_unix) IS NULL
              ELSE 0 END ASC,
         CASE WHEN f.sort = 'delta'
              THEN abs(sn.captured_at_corrected_unix - tn.captured_at_corrected_unix)
              ELSE -e.confidence END ASC,
         e.id ASC
LIMIT ?1 OFFSET ?2;

-- name: ListAuditQueueResolvers :many
-- Distinct resolvers across the whole NEEDS_REVIEW queue, for the audit
-- page's resolver filter -- the options must come from the server now that
-- filtering is server-side, not from whichever page happens to be loaded.
-- Active edges only, like the queue's own view (v_media_edges_resolved), and
-- without edges whose parent or child is trashed or archived (hidden from the
-- queue, so their resolvers are not filter options either).
SELECT DISTINCT resolver
FROM v_media_edges_resolved
WHERE review_state = 'NEEDS_REVIEW'
  AND parent_lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
  AND child_lifecycle_state NOT IN ('TRASHED', 'ARCHIVED')
ORDER BY resolver ASC;


-- name: ListAncestors :many
-- Recursively list ancestor node IDs.
-- Anchor SELECT explicitly names/aliases all columns to satisfy sqlc's SQLite parser.
-- The CAST is not a runtime coercion -- root_id is always an int64 id -- it
-- exists so sqlc infers the anchor column (and so the whole CTE) as INTEGER
-- instead of falling back to interface{}.
WITH RECURSIVE ancestors(id) AS (
    SELECT CAST(sqlc.arg(root_id) AS INTEGER) AS id
    UNION
    SELECT e.source_node_id
    FROM media_edges e
    JOIN ancestors a ON e.target_node_id = a.id
    JOIN media_nodes n ON e.source_node_id = n.id
    WHERE e.is_active = 1 AND e.review_state <> 'REJECTED'
      AND n.lifecycle_state NOT IN ('ARCHIVED','TRASHED')
)
SELECT ancestors.id FROM ancestors;

-- name: ListVerifiedTier3Ancestors :many
-- Walks ancestor lineage target->source for node ?1 and returns every live
-- ancestor on a TIER3_MASTER_ARCHIVE location with a verified full_hash --
-- server-computed, exactly ListPrunableNodes' full_hash_provenance check
-- (#505), so an asserted hash can't authorise the purge at Execute time
-- either.
-- The walk is ListPrunableNodes' exactly: only CONFIRMED and AUTO_ACCEPTED
-- edges (NEEDS_REVIEW/REJECTED never authorise a purge), only the cache
-- relationships PROXY_OF/DERIVED_FROM/DUPLICATE_OF (never PROJECT_SIDECAR or
-- FINAL_EXPORT), and only through live (ACTIVE or HIDDEN) nodes.
-- Used by internal/prune.Execute to re-verify the ancestor file on disk (via
-- os.Lstat) immediately before deleting the candidate (#246, #352).
WITH RECURSIVE ancestors(ancestor_id) AS (
    SELECT ?1 AS ancestor_id
    UNION
    SELECT e.source_node_id AS ancestor_id
    FROM media_edges e
    JOIN ancestors a ON e.target_node_id = a.ancestor_id
    JOIN media_nodes n ON e.source_node_id = n.id
    WHERE e.is_active = 1 AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND e.relationship_type IN ('PROXY_OF', 'DERIVED_FROM', 'DUPLICATE_OF')
      AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
)
SELECT media_nodes.id, media_nodes.file_path, media_nodes.storage_location_id,
       media_nodes.mtime_unix, media_nodes.size_bytes
FROM media_nodes
WHERE media_nodes.id IN (SELECT ancestor_id FROM ancestors)
  AND media_nodes.id <> ?1
  AND media_nodes.storage_location_id IN (SELECT id FROM storage_locations WHERE tier = 'TIER3_MASTER_ARCHIVE')
  AND media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND media_nodes.full_hash IS NOT NULL
  AND length(media_nodes.full_hash) = 64
  AND EXISTS (
    SELECT 1 FROM full_hash_provenance p
    WHERE p.node_id = media_nodes.id
      AND p.source = 'SERVER'
      AND p.full_hash = media_nodes.full_hash
  );

-- name: ListDescendants :many
-- Recursively list descendant node IDs.
-- Anchor SELECT explicitly names/aliases all columns to satisfy sqlc's SQLite parser.
-- The CAST is not a runtime coercion -- root_id is always an int64 id -- it
-- exists so sqlc infers the anchor column (and so the whole CTE) as INTEGER
-- instead of falling back to interface{}.
WITH RECURSIVE descendants(id) AS (
    SELECT CAST(sqlc.arg(root_id) AS INTEGER) AS id
    UNION
    SELECT e.target_node_id
    FROM media_edges e
    JOIN descendants d ON e.source_node_id = d.id
    JOIN media_nodes n ON e.target_node_id = n.id
    WHERE e.is_active = 1 AND e.review_state <> 'REJECTED'
      AND n.lifecycle_state NOT IN ('ARCHIVED','TRASHED')
)
SELECT descendants.id FROM descendants;







-- name: ListNodesByIDs :many
-- Column list matches the media_nodes table exactly (including
-- source_path_hash, added by 00015_source_path_hash.sql) so sqlc maps this
-- to the shared MediaNode struct instead of minting a one-off Row type.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE id IN (SELECT value FROM json_each(CAST(?1 AS TEXT)))
  AND lifecycle_state NOT IN ('ARCHIVED','TRASHED');

-- name: ListEdgesForNodes :many
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       review_state, resolver, review_source
FROM media_edges
WHERE source_node_id IN (SELECT value FROM json_each(CAST(?1 AS TEXT)))
  AND target_node_id IN (SELECT value FROM json_each(CAST(?1 AS TEXT)))
  AND review_state <> 'REJECTED' AND is_active = 1;

-- name: ListEdgesByMultipleTargets :many
-- Batch lookup of edges by a JSON-encoded array of target_node_ids, used by
-- handleAssetLineage's bounded BFS to fetch every parent edge at depth d+1
-- in one query rather than one per node. Excludes REJECTED edges here (not
-- in Go) so a rejected lineage link can never re-admit its source node into
-- the traversal via a later level.
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE target_node_id IN (SELECT value FROM json_each(CAST(?1 AS TEXT)))
  AND review_state <> 'REJECTED' AND is_active = 1;

-- name: ListEdgesByMultipleSources :many
-- See ListEdgesByMultipleTargets above; this is the symmetric query for
-- children edges at depth d+1.
SELECT id, source_node_id, target_node_id, relationship_type, confidence,
       tier, resolver, evidence_json, review_state, reviewed_at, reviewed_by,
       created_at, updated_at, is_active, review_source
FROM media_edges
WHERE source_node_id IN (SELECT value FROM json_each(CAST(?1 AS TEXT)))
  AND review_state <> 'REJECTED' AND is_active = 1;
