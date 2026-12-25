-- name: ListCameraModelFacets :many
-- COALESCE is not a null-guard here -- the WHERE clause already excludes
-- NULL/empty camera_model -- it exists so sqlc infers []string instead of
-- []sql.NullString: camera_model is a nullable column (00001_init.sql), and
-- sqlc's SQLite type inference can't see that this query's own WHERE makes
-- the result always non-NULL.
SELECT DISTINCT COALESCE(camera_model, '') AS camera_model
FROM media_nodes
WHERE camera_model IS NOT NULL AND camera_model != '' AND lifecycle_state NOT IN ('ARCHIVED','TRASHED')
ORDER BY camera_model ASC;

-- name: ListCameraMakeFacets :many
SELECT DISTINCT COALESCE(camera_make, '') AS camera_make
FROM media_nodes
WHERE camera_make IS NOT NULL AND camera_make != '' AND lifecycle_state NOT IN ('ARCHIVED','TRASHED')
ORDER BY camera_make ASC;

-- name: HasAssetAltitudeFacet :one
-- Whether any live asset records an altitude. The altitude filter reads the
-- internal DJI track max altitude (DJISRT:MaxAltRel, falling back to
-- DJISRT:MaxAltAbs), and archived or trashed nodes are hidden by default, so
-- only an altitude on a live node offers the filter.
SELECT EXISTS (
  SELECT 1
  FROM node_metadata nm
  JOIN media_nodes n ON n.id = nm.node_id
  WHERE nm.source = 'internal'
    AND nm.key IN ('DJISRT:MaxAltRel', 'DJISRT:MaxAltAbs')
    AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
) AS has_altitude;

-- name: GetMediaNodeByID :one
-- Includes archived rows, unlike GetLiveNodeByPath -- used to verify a
-- superseded node's post-archive state (superseded_by, lifecycle_state).
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE id = ?1;

-- name: GetLiveNodeByPath :one
-- The live-path lookup a scan does for every file: is there already a
-- non-archived node at this exact path? Backed by ux_media_nodes_live_path
-- (docs/schema.md fix #3).
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE file_path = ?1 AND lifecycle_state NOT IN ('ARCHIVED','TRASHED');

-- name: ListMissingNodesByFastHash :many
-- Pillar 5 move detection: a file vanished (lifecycle_state='MISSING') and
-- a new file elsewhere hashes the same -- likely the same file, moved.
-- Returns a few candidates (oldest first); the caller decides which one is
-- plausibly the same file (same location, or matching full_hash) -- a fast
-- hash alone must not steal a node from an unrelated location.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE fast_hash = ?1 AND lifecycle_state = 'MISSING'
ORDER BY id
LIMIT 8;

-- name: ListLiveNodesByFastHash :many
-- T1 (spec 9.5): before assuming two same-fast_hash files at DIFFERENT live
-- paths are the same content, the pipeline needs every other live node
-- sharing that fast_hash so it can escalate to full_hash and compare.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE fast_hash = ?1 AND lifecycle_state NOT IN ('ARCHIVED','TRASHED');

-- name: ListLiveNodesByDocumentID :many
-- Tier-2 xmpOriginalDocumentID resolver: a child's XMP:OriginalDocumentID
-- matching a candidate parent's document_id is a near-certain lineage
-- signal (confidence 0.95).
--
-- Capped at ?2 rows. A document_id names one original document, so a
-- legitimate group is small; the cap bounds what a pathological group
-- (a file with a forged or colliding document_id) can cost. The
-- resolver logs when the cap is actually hit.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE document_id = ?1 AND lifecycle_state NOT IN ('ARCHIVED','TRASHED')
LIMIT ?2;

-- name: ListFilenameStemsForBackfill :many
SELECT id, file_name, filename_stem
FROM media_nodes
WHERE id > sqlc.arg(after_id) AND filename_stem IS NOT NULL
ORDER BY id LIMIT sqlc.arg(batch_size);

-- name: UpdateBackfilledFilenameStem :execrows
UPDATE media_nodes SET filename_stem = sqlc.arg(new_stem)
WHERE id = sqlc.arg(id) AND file_name = sqlc.arg(file_name)
  AND filename_stem = sqlc.arg(old_stem);

-- name: ListLiveNodesByFilenameStem :many
-- Tier-2 filenameStem resolver: candidate parents sharing a normalized
-- filename stem with the child, scored further by capture day / camera /
-- directory match in internal/graph. Capped at ?2 rows -- defense in depth
-- on top of (not instead of) versionSuffixRe's own -\d{1,2} bound
-- (internal/pipeline/commit.go), which narrows but does not close the
-- over-collapse bug class: an unpadded 1-2 digit hyphen-numbering scheme
-- can still produce a large same-stem batch. FilenameStemResolver logs
-- when this cap is actually hit.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE filename_stem = ?1 AND lifecycle_state NOT IN ('ARCHIVED','TRASHED')
LIMIT ?2;

-- name: ListCompanionMastersByCreatorAgent :many
-- Upload companion placement: live nodes in the target location whose
-- filename_stem matches the companion (or inner master name for name.ext.xmp)
-- and that were created by the same paired device, newest node id first.
SELECT m.id, m.file_path, m.file_name
FROM media_nodes m
JOIN node_creators nc ON nc.node_uuid = m.node_uuid
WHERE m.storage_location_id = sqlc.arg(storage_location_id)
  AND m.filename_stem IN (sqlc.arg(stem1), sqlc.arg(stem2))
  AND m.lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND nc.agent_id = sqlc.arg(agent_id)
ORDER BY m.id DESC;

-- name: ListCompanionMastersByUploaderUser :many
-- Upload companion placement: live nodes in the target location whose
-- filename_stem matches the companion (or inner master name for name.ext.xmp)
-- and that were uploaded by the same user, newest node id first.
SELECT m.id, m.file_path, m.file_name
FROM media_nodes m
WHERE m.storage_location_id = sqlc.arg(storage_location_id)
  AND m.filename_stem IN (sqlc.arg(stem1), sqlc.arg(stem2))
  AND m.lifecycle_state NOT IN ('ARCHIVED','TRASHED')
  AND m.uploaded_by_user_id = sqlc.arg(user_id)
ORDER BY m.id DESC;

-- name: ListTier3Candidates :many
-- Tier-3 spatial-temporal resolver candidate lookup: live nodes sharing
-- a camera serial, or a model when one serial is missing, within the
-- corrected capture-time window. Model lookup is enabled for video and for editor-export stills.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE (camera_serial = sqlc.narg(serial)
       OR (camera_model = sqlc.narg(model)
           AND (NULLIF(camera_serial, '') IS NULL OR sqlc.narg(serial) IS NULL)))
  AND captured_at_corrected_unix >= sqlc.narg(from_unix)
  AND captured_at_corrected_unix <= sqlc.narg(to_unix)
  AND id <> sqlc.arg(exclude_id)
  AND lifecycle_state NOT IN ('ARCHIVED','TRASHED');

-- name: ListDJIResultCandidatesByName :many
-- Live, unsuperseded nodes of one storage location whose file name sorts
-- between name_from and name_to. DJI file names are fixed width
-- (DJI_YYYYMMDDHHMMSS_NNNN_D.ext), so that range is a camera wall-clock range.
-- Backs the camera-clock match of a frame set's rendered video.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE storage_location_id = sqlc.arg(storage_location_id)
  AND file_name >= sqlc.arg(name_from)
  AND file_name <= sqlc.arg(name_to)
  AND superseded_by IS NULL
  AND lifecycle_state NOT IN ('ARCHIVED','TRASHED');

-- name: ListLiveNodesByFileName :many
-- Look up live media nodes sharing exact file_name for fallback path matching.
--
-- Capped at ?2 rows. A file name is NOT unique -- the same name appears
-- in many directories, and a phone camera reuses names -- so this can
-- legitimately match many rows. The cap bounds the work; the caller
-- treats a result that is not exactly one row as an ambiguous match and
-- skips it, so truncating a large group to a cap of ?2 (which is
-- greater than one) cannot turn an ambiguous match into a wrong one.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE file_name = ?1 AND lifecycle_state NOT IN ('ARCHIVED','TRASHED')
LIMIT ?2;

-- name: UpdateMediaNodeGraphStatus :exec
UPDATE media_nodes SET graph_status = ?2, updated_at = unixepoch() WHERE id = ?1;

-- name: InsertMediaNode :one
INSERT INTO media_nodes (
    node_uuid, storage_location_id, file_path, file_name, file_ext,
    size_bytes, mtime_unix, fast_hash, full_hash, phash,
    indexing_status, graph_status, lifecycle_state,
    original_document_id, document_id, derived_from_id,
    captured_at_unix, camera_make, camera_model, filename_stem,
    camera_serial, lens_model, source_path_hash,
    uploaded_by_user_id, capture_clock_offset_seconds,
    upload_camera_model, upload_captured_at_unix, probe_fingerprint,
    first_seen_at, last_seen_at, created_at, updated_at
) VALUES (
    ?1, ?2, ?3, ?4, ?5,
    ?6, ?7, ?8, ?9, ?10,
    ?11, ?12, ?13,
    ?14, ?15, ?16,
    ?17, ?18, ?19, ?20, ?21, ?22, ?23,
    ?24, COALESCE((SELECT offset_seconds FROM camera_clock_offsets
                  WHERE camera = COALESCE(NULLIF(?21, ''), ?19)), 0),
    ?25, ?26, ?27,
    unixepoch(), unixepoch(), unixepoch(), unixepoch()
)
RETURNING id, node_uuid, storage_location_id, file_path, file_name, file_ext,
          size_bytes, mtime_unix, fast_hash, full_hash, phash,
          indexing_status, graph_status, lifecycle_state, superseded_by,
          original_document_id, document_id, derived_from_id,
          captured_at_unix, camera_model, filename_stem,
          first_seen_at, last_seen_at, created_at, updated_at,
          camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
          uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make,
          upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min;

-- name: ArchiveMediaNode :exec
-- Step 1 of a version collision (docs/schema.md fix #3): archive the OLD
-- row FIRST, before inserting the new one. The partial unique index
-- (WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED')) means a live row and a new live
-- row can never share file_path even for an instant within the
-- transaction -- archiving first, not after, is what keeps that true.
UPDATE media_nodes SET lifecycle_state = 'ARCHIVED', updated_at = unixepoch() WHERE id = ?1;

-- name: UnarchiveMediaNode :exec
-- Restores an archived media node back to ACTIVE state.
UPDATE media_nodes SET lifecycle_state = 'ACTIVE', updated_at = unixepoch() WHERE id = ?1;

-- name: SetSupersededBy :exec
-- Step 3 of a version collision: link the archived row to its successor,
-- once the successor's id is known (i.e. after InsertMediaNode).
UPDATE media_nodes SET superseded_by = ?2, updated_at = unixepoch() WHERE id = ?1;

-- name: RebaseMissingNodePath :execrows
-- Pillar 5 move detection, applied: the id and node_uuid never change, so
-- every edge referencing this node (as parent or child) survives the move
-- untouched -- no CASCADE, no rewrite needed.
-- Refuses ARCHIVED/TRASHED rows: they are retired states, and a stale
-- earlier read must not resurrect them by rebasing. Returns the number of
-- rows changed: 0 means refused, and the caller must not report a move.
UPDATE media_nodes
SET file_path = ?2, file_name = ?3, storage_location_id = ?4,
    lifecycle_state = 'ACTIVE', mtime_unix = ?5,
    last_seen_at = unixepoch(), updated_at = unixepoch()
WHERE id = ?1 AND lifecycle_state NOT IN ('ARCHIVED', 'TRASHED');

-- name: TouchMediaNode :exec
-- Same content at the same path, seen again on a later scan. Records that
-- and, if the row was MISSING (a file re-created at its old path), reactivates
-- it in place -- a MISSING row found alive again is not a version collision
-- and must not stay MISSING.
--
-- The WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED') clause and MISSING-only CASE
-- make #226's now-possible concurrent FULL_SCAN + manual differential
-- INCREMENTAL against the same Tier-3 location safe rather than merely
-- untested: if a concurrent FULL_SCAN archives this node (a version
-- collision on the same path) between the differential sweep's
-- sweepUnchanged check and its deferred touchBatcher flush, this UPDATE
-- matches zero rows against the now-ARCHIVED row id. The touch is a clean
-- no-op, never updating dead audit trail timestamps or resurrecting into
-- a live duplicate alongside the FULL_SCAN's freshly inserted successor
-- row. See TestConcurrentFullScanArchiveDoesNotResurrectViaDifferentialTouch
-- in internal/pipeline for the regression test.
UPDATE media_nodes
SET mtime_unix = ?2, last_seen_at = unixepoch(),
    lifecycle_state = CASE WHEN lifecycle_state = 'MISSING' THEN 'ACTIVE' ELSE lifecycle_state END,
    updated_at = unixepoch()
WHERE lifecycle_state NOT IN ('ARCHIVED','TRASHED') AND id = ?1;

-- name: UpdateMediaNodeFullHash :exec
-- Escalation path for T1: computed lazily, only when fast_hash collides
-- with another live node or the file lives on a TIER3_MASTER_ARCHIVE
-- location (docs/schema.md fix #8's full_hash policy).
UPDATE media_nodes SET full_hash = ?2, indexing_status = 'INDEXED_FULL', updated_at = unixepoch() WHERE id = ?1;

-- name: ClearMediaNodeFullHash :exec
-- The counterpart of UpdateMediaNodeFullHash, which cannot express the
-- clearing case: it always writes a hash and always sets
-- indexing_status = 'INDEXED_FULL'. A node whose hash is cleared holds no
-- full hash at all, so its indexing_status goes back to INDEXED_SHALLOW --
-- the value pipeline.IndexingStatusFor(nil) pairs with an absent hash.
-- Leaving it INDEXED_FULL would claim a full hash the row no longer carries.
--
-- Used when the server has just disproved the stored hash but cannot store
-- the correct one either, because another live node already holds it and
-- the unique index ux_media_nodes_live_full_hash forbids a second live node
-- carrying the same hash. The node keeps its identity, its node_uuid, its
-- edges and its attribution; only the hash goes.
--
-- Clearing is the safe direction to err in: a node with no full_hash
-- authorises nothing (internal/prune honours a Tier-3 master's hash only
-- while a SERVER provenance row matches its CURRENT value), whereas a node
-- holding a hash the server has disproved shadows the content it wrongly
-- names -- GetMediaNodeByFullHash matches it, so a later file whose true
-- hash is that one is silently declined.
UPDATE media_nodes
SET full_hash = NULL,
    indexing_status = CASE WHEN indexing_status = 'INDEXED_FULL' THEN 'INDEXED_SHALLOW' ELSE indexing_status END,
    updated_at = unixepoch()
WHERE id = ?1;

-- name: RefreshMediaNodeAfterInPlaceWrite :exec
-- The metadata-inheritance endpoint (#54) is the first server-initiated
-- filesystem write: it rewrites a child's file in place via exiftool, which
-- changes size_bytes/mtime_unix/fast_hash on disk. Without this update the
-- next scan's commitOne sees a changed fast_hash at the same path and treats
-- it as a version collision -- archiving the node and minting a new
-- node_uuid, which strands every media_edges row (including a human
-- CONFIRMED/REJECTED review decision) on the archived row. Called once,
-- immediately after the write succeeds, so the DB and the file agree before
-- any scan observes the change.
--
-- full_hash is always cleared and INDEXED_FULL is downgraded to
-- INDEXED_SHALLOW: the write changed the file's bytes, so any previously
-- computed BLAKE3 full_hash no longer matches it. Once fast_hash agrees
-- again this row takes commitOne's Touched branch on the next scan, which
-- never recomputes full_hash on its own (needsFullHash escalates based on
-- current tier/collision state, not on the node's prior indexing_status) --
-- so a stale full_hash would otherwise persist forever, masquerading as a
-- verified integrity fingerprint it no longer is (docs/schema.md fix #8).
--
-- ingest_full_hash, ingest_fast_hash and ingest_size_bytes keep the hashes
-- and size being replaced, for upload dedup (GetMediaNodeByContentHash) and
-- fast-hash pre-screen (HasLiveNodeByFastHash) only. The first rewrite wins,
-- so they stay the values of the bytes as they arrived. The right-hand sides
-- of one UPDATE all see the old row, so reading full_hash, fast_hash and
-- size_bytes here is safe. All three ingest columns are set together on the
-- same rewrite, only while ingest_full_hash is still NULL and full_hash is
-- non-NULL. A hash internal/rehash has disproved (MISMATCH) never described
-- the file, so none of the three are kept: matching it would discard a good
-- re-import. All three CASE WHEN arms below must stay identical and change
-- together (sqlc's SQLite parser rejects a WITH CTE on UPDATE).
UPDATE media_nodes
SET size_bytes = ?2, mtime_unix = ?3, fast_hash = ?4,
    ingest_full_hash = CASE WHEN ingest_full_hash IS NULL AND full_hash IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM full_hash_provenance p
        WHERE p.node_id = media_nodes.id AND p.full_hash = media_nodes.full_hash
          AND p.rehash_state = 'MISMATCH'
    ) THEN full_hash ELSE ingest_full_hash END,
    ingest_fast_hash = CASE WHEN ingest_full_hash IS NULL AND full_hash IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM full_hash_provenance p
        WHERE p.node_id = media_nodes.id AND p.full_hash = media_nodes.full_hash
          AND p.rehash_state = 'MISMATCH'
    ) THEN fast_hash ELSE ingest_fast_hash END,
    ingest_size_bytes = CASE WHEN ingest_full_hash IS NULL AND full_hash IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM full_hash_provenance p
        WHERE p.node_id = media_nodes.id AND p.full_hash = media_nodes.full_hash
          AND p.rehash_state = 'MISMATCH'
    ) THEN size_bytes ELSE ingest_size_bytes END,
    full_hash = NULL,
    indexing_status = CASE WHEN indexing_status = 'INDEXED_FULL' THEN 'INDEXED_SHALLOW' ELSE indexing_status END,
    last_seen_at = unixepoch(), updated_at = unixepoch()
WHERE id = ?1;

-- name: UpdateMediaNodePromotedColumns :exec
-- #197: the touched/rebased branches' backfill (reconcileAllMetadata ->
-- reconcilePromotedColumns, internal/pipeline/commit.go) refreshes the
-- promoted EXIF/XMP columns from a freshly-probed Result. Before #188 these
-- columns were repopulated incidentally whenever an in-place metadata write
-- (e.g. inherit-metadata) forced a version collision on the next scan; now
-- that the write refreshes fast_hash instead (RefreshMediaNodeAfterInPlaceWrite),
-- the node takes commitOne's Touched branch and would otherwise keep its
-- insert-time values forever -- including a XMP-xmpMM:DerivedFromDocumentID written by
-- inherit-metadata that never reaches media_nodes.derived_from_id.
--
-- captured_at_unix (#204) is included on the same overwrite-on-differ
-- contract as the other six, not fill-only-when-NULL: UpsertMediaEdge's
-- confidence = MAX(excluded, stored) makes re-resolution monotone (it can
-- only upgrade or leave an edge, never downgrade or delete one), so a value
-- that changes here can at worst strand an already-committed Tier-3 edge at
-- its old confidence -- not corrupt it -- while a NULL that never gets
-- promoted is a permanent, not just temporary, blind spot for
-- HeuristicSpatialTemporalResolver. See reconcilePromotedColumns' doc
-- comment for the full reasoning, including why the inherit-metadata path's
-- circular evidence (a child temporally matching the parent because the
-- parent's own timestamp was just copied into it) is benign: every resolver
-- derives Rel from the same inferRelationship, so a Tier-3 candidate always
-- merges into the same (parent, child, rel) group as any stronger Tier-2
-- edge and never creates a second one.
--
-- The caller passes effective values: a column whose fresh probe value was
-- empty or unchanged is passed through as the node's current value, so this
-- query is only ever reached with at least one genuine change.
UPDATE media_nodes SET
    original_document_id = ?2,
    document_id = ?3,
    derived_from_id = ?4,
    camera_make = ?5,
    camera_model = ?6,
    camera_serial = ?7,
    lens_model = ?8,
    -- A hand-set capture time (source 'user') is never overwritten by a probe:
    -- the time, its camera clock offset and the naming marker stay as they are.
    captured_at_unix = CASE WHEN (EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = media_nodes.id AND hs.source = 'internal' AND hs.key = 'internal:capture_time_source' AND hs.value = 'user')) THEN captured_at_unix ELSE ?9 END,
    capture_clock_offset_seconds = CASE WHEN (EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = media_nodes.id AND hs.source = 'internal' AND hs.key = 'internal:capture_time_source' AND hs.value = 'user')) THEN capture_clock_offset_seconds ELSE COALESCE((SELECT offset_seconds FROM camera_clock_offsets
        WHERE camera = COALESCE(NULLIF(?7, ''), ?6)), 0) END,
    upload_camera_model = CASE WHEN camera_model IS NOT ?6 THEN NULL ELSE upload_camera_model END,
    upload_captured_at_unix = CASE WHEN (EXISTS (SELECT 1 FROM node_metadata hs WHERE hs.node_id = media_nodes.id AND hs.source = 'internal' AND hs.key = 'internal:capture_time_source' AND hs.value = 'user')) THEN upload_captured_at_unix WHEN captured_at_unix IS NOT ?9 THEN NULL ELSE upload_captured_at_unix END,
    updated_at = unixepoch()
WHERE id = ?1;

-- name: UpdateMediaNodePHash :exec
-- Called from reconcilePromotedColumns on the scan's touched/rebased branch
-- under the overwrite-on-differ contract against media_nodes.phash. Kept
-- separate from UpdateMediaNodePromotedColumns because phash is not always
-- probed on every pass (it is gated by DisablePerceptualHash, and for videos by
-- phashStillValid in scan.go), so promoted EXIF columns and phash reconcile
-- independently; bumps updated_at when phash changes, matching
-- UpdateMediaNodePromotedColumns.
UPDATE media_nodes
SET phash = ?2, updated_at = unixepoch()
WHERE id = ?1;

-- name: UpdateMediaNodeProbeFingerprint :exec
UPDATE media_nodes
SET probe_fingerprint = ?2, updated_at = unixepoch()
WHERE id = ?1;

-- name: MarkNodeMissing :exec
-- Only live nodes go MISSING. A caller's earlier read (reader pool) can be
-- stale by the time this write runs; without the guard a node that was
-- trashed or archived in between was silently flipped to MISSING.
UPDATE media_nodes SET lifecycle_state = 'MISSING', updated_at = unixepoch()
WHERE id = ?1 AND lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- name: MarkNodeTrashed :exec
-- pipeline.TrashAssetQueueRemovals calls this on the master node and on every linked
-- FINAL_EXPORT/immich_export edge target whose edge is AUTO_ACCEPTED or
-- CONFIRMED (when keepExports=false), never a frame_set_result edge. The
-- pipeline function has already moved the bytes to <root>/.trash/<rel>
-- before this UPDATE; the lifecycle_state change is the durable record
-- that the file is no longer at its original path.
UPDATE media_nodes SET lifecycle_state = 'TRASHED', updated_at = unixepoch() WHERE id = ?1;

-- name: UntrashNode :exec
-- pipeline.RestoreTrashedAsset calls this on the master node and on each
-- export that master's own trash cascaded (trash_cascades), in the same
-- transaction. The pipeline function
-- has already moved the bytes back from .trash/<rel> to the original
-- path before this UPDATE; the lifecycle_state change is the durable
-- record that the asset is queryable again.
UPDATE media_nodes SET lifecycle_state = 'ACTIVE', updated_at = unixepoch() WHERE id = ?1;

-- name: ListUnseenActiveNodesForSweep :many
-- Returns active nodes whose last_seen_at predates a scan's started_at so the
-- pipeline can exclude housekeeping filenames (which the walk intentionally
-- skips) from the MISSING sweep using mediatype.IsHousekeepingFile.
SELECT id, file_path, file_name
FROM media_nodes
WHERE storage_location_id = ?1
  AND lifecycle_state = 'ACTIVE'
  AND last_seen_at < ?2;

-- name: MarkUnseenNodesMissing :many
-- Phase 1 (#31): at the end of a clean full scan, every ACTIVE node under the
-- scanned storage location whose last_seen_at predates the scan's start is
-- gone. TouchMediaNode/InsertMediaNode/RebaseMissingNodePath all bump
-- last_seen_at on every node the walk actually saw and committed, so anything
-- still old here was genuinely unseen this scan. KeepActive is the pass's
-- seen-but-uncertain set -- paths the walk saw but did not reliably commit
-- (processFile error, submit refused, dropped result, batch Commit failure) --
-- and is excluded from the sweep: a file on disk with a stale last_seen_at is
-- not proof it's gone. KeepActive paths are passed as a JSON array string
-- to json_each(sqlc.arg(keep_active_paths)) to remain within SQLite
-- per-statement parameter bounds.
-- KeepIds is a JSON array of the ids of unseen nodes at or under a path the walk
-- could not read. The pipeline matches those in Go, on the stored path bytes.
-- Scoped by storage_location_id so a scan of one mount never touches another.
-- unixepoch() is 1s granularity, so a node last seen in a scan that happened
-- to end in the SAME wall-clock second as this scan's start may survive one
-- extra scan -- it is swept the next round, which is delayed-not-wrong.
UPDATE media_nodes
SET lifecycle_state = 'MISSING', updated_at = unixepoch()
WHERE storage_location_id = ?1
  AND lifecycle_state = 'ACTIVE'
  AND last_seen_at < ?2
  AND file_path NOT IN (SELECT value FROM json_each(CAST(sqlc.arg(keep_active_paths) AS TEXT)))
  AND id NOT IN (SELECT value FROM json_each(CAST(sqlc.arg(keep_ids) AS TEXT)))
RETURNING id;

-- name: GetMediaNodeByUUID :one
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE node_uuid = ?1;

-- name: GetAgentServableNodeByUUID :one
-- Backs GET /api/v1/agent/assets/{nodeUuid}/content: the node, only when
-- ListAgentAssets would list it (live ACTIVE/HIDDEN, not superseded, not a
-- companion folded under a live parent). No row otherwise.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes n
WHERE n.node_uuid = ?1
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND NOT EXISTS (SELECT 1 FROM companion_nodes AS comp
                  JOIN media_nodes pn ON pn.id = comp.parent_id
                  WHERE comp.node_id = n.id
                    AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'));

-- name: GetMediaNodeByFilePath :one
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE file_path = ?1 AND lifecycle_state NOT IN ('ARCHIVED','TRASHED');

-- name: RebaseNodePathByUUID :exec
-- A device re-points its node. Call it through agent.RebaseNodeTx, which also
-- withdraws the server's verification of the stored full_hash.
UPDATE media_nodes
SET file_path = ?2, file_name = ?3, storage_location_id = ?4,
    lifecycle_state = 'ACTIVE', mtime_unix = ?5, size_bytes = ?6,
    last_seen_at = unixepoch(), updated_at = unixepoch()
WHERE node_uuid = ?1;

-- name: ListPrunableNodes :many
-- #61's TTL cache pruning eligibility: a Tier-1 node past its TTL
-- (mtime_unix < cutoff_unix) is only a candidate if a LIVE ancestor on a
-- TIER3_MASTER_ARCHIVE location has a verified (non-NULL, 64-hex) full_hash.
-- "Verified" means server-computed (#505): full_hash_provenance must vouch
-- for the ancestor's current full_hash with source = 'SERVER'. A hash a
-- paired device only asserted authorises nothing until internal/rehash has
-- re-read the file and matched it.
-- "live" matches v_media_edges_resolved's own parent_alive definition --
-- ACTIVE or HIDDEN, deliberately not the looser "!= ARCHIVED" -- so a
-- vanished (MISSING) or archived Tier-3 master can never authorize a purge.
-- Ancestor, not "same full_hash": walks media_edges target->source,
-- mirroring ListAncestors' direction convention, but stricter on three
-- counts:
--   * only CONFIRMED or AUTO_ACCEPTED edges count -- a NEEDS_REVIEW edge is
--     an unreviewed guess and must never authorise deleting a file;
--   * only cache relationships count: PROXY_OF, DERIVED_FROM and
--     DUPLICATE_OF, i.e. a copy or rendition of the master's bytes.
--     PROJECT_SIDECAR (a project file or .xmp is the CHILD of the media it
--     references, at 1.00) and FINAL_EXPORT (finished work, not
--     reproducible from the master alone) never make a node prunable, so a
--     verified Tier-3 master can't authorise deleting the edit decisions
--     or exports hanging off it;
--   * every node on the walk must be live (ACTIVE or HIDDEN), the same
--     definition the Tier-3 ancestor itself must meet -- a chain that only
--     connects through a MISSING, ARCHIVED or TRASHED node doesn't
--     describe the file currently on disk.
-- Project files (.drp, .fcpxml, .edl, .prproj, .dam.json -- the
-- internal/projectfile registry), .xmp sidecars, .srt flight-telemetry
-- sidecars and .aac audio files are never candidates, whatever edge links
-- them. They can hold edit decisions, telemetry or sound absent from the master.
-- Matched on file_name, not file_ext, because scans store file_ext
-- lowercase without the dot while agent events store it as sent.
-- Tier-1-only and prunable-only are already schema-enforced
-- (00001_init.sql's CHECK (tier = 'TIER1_LOCAL_SCRATCH' OR prunable = 0)) --
-- not re-checked here; the caller only invokes this against a location it
-- already knows is prunable.
--
-- Every column in each anchor SELECT is explicitly named/aliased -- sqlc's
-- SQLite parser fails with `*ast.ResTarget has nil name` otherwise (see
-- docs/schema.md's sqlc risk note). "64-hex" is enforced here as
-- length(full_hash) = 64 only, matching the schema's own CHECK exactly
-- (docs/schema.md) -- sqlc's SQLite grammar does not support GLOB
-- ("no viable alternative at input 'GLOB'"), and full_hash is only ever
-- written by internal/hashing.FullHash, which always emits lowercase hex.
WITH RECURSIVE lineage(root, id) AS (
    SELECT n.id AS root, n.id AS id
    FROM media_nodes n
    WHERE n.storage_location_id = ?1
      AND n.lifecycle_state = 'ACTIVE'
      AND n.mtime_unix < ?2
    UNION
    SELECT l.root AS root, e.source_node_id AS id
    FROM media_edges e
    JOIN lineage l ON e.target_node_id = l.id
    JOIN media_nodes a ON a.id = e.source_node_id
    WHERE e.is_active = 1 AND e.review_state IN ('CONFIRMED', 'AUTO_ACCEPTED')
      AND e.relationship_type IN ('PROXY_OF', 'DERIVED_FROM', 'DUPLICATE_OF')
      AND a.lifecycle_state IN ('ACTIVE', 'HIDDEN')
)
SELECT n.id, n.node_uuid, n.file_path, n.file_name, n.size_bytes,
       n.mtime_unix, n.storage_location_id
FROM media_nodes n
WHERE n.storage_location_id = ?1
  AND n.lifecycle_state = 'ACTIVE'
  AND n.mtime_unix < ?2
  AND lower(n.file_name) NOT LIKE '%.drp'
  AND lower(n.file_name) NOT LIKE '%.fcpxml'
  AND lower(n.file_name) NOT LIKE '%.edl'
  AND lower(n.file_name) NOT LIKE '%.prproj'
  AND lower(n.file_name) NOT LIKE '%.dam.json'
  AND lower(n.file_name) NOT LIKE '%.xmp'
  AND lower(n.file_name) NOT LIKE '%.srt'
  AND lower(n.file_name) NOT LIKE '%.aac'
  AND EXISTS (
    SELECT 1
    FROM lineage l
    JOIN media_nodes m ON m.id = l.id
    JOIN storage_locations s ON s.id = m.storage_location_id
    JOIN full_hash_provenance p ON p.node_id = m.id
    WHERE l.root = n.id
      AND l.id <> n.id
      AND s.tier = 'TIER3_MASTER_ARCHIVE'
      AND m.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND m.full_hash IS NOT NULL
      AND length(m.full_hash) = 64
      AND p.source = 'SERVER'
      AND p.full_hash = m.full_hash
  )
ORDER BY n.id;

-- name: GetMediaNodeByFullHash :one
-- Strict dedup: find an active or hidden node with the given BLAKE3 full_hash.
-- Excludes ARCHIVED and MISSING nodes so re-ingesting removed content creates a fresh node.
-- location_root_path is the node's storage location root, so a caller can
-- report the location-relative path (upload dedup, check-content). LEFT JOIN:
-- a missing location row must not turn a dedup hit into a miss.
SELECT media_nodes.id, media_nodes.node_uuid, media_nodes.file_path, media_nodes.lifecycle_state,
       media_nodes.indexing_status, media_nodes.size_bytes, media_nodes.storage_location_id,
       media_nodes.full_hash,
       storage_locations.root_path AS location_root_path
FROM media_nodes
LEFT JOIN storage_locations ON storage_locations.id = media_nodes.storage_location_id
WHERE media_nodes.full_hash = ?1
  AND media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
LIMIT 1;

-- name: GetMediaNodeByContentHash :one
-- Offer dedup: "a client is offering these bytes, do we already hold them?"
-- Like GetMediaNodeByFullHash, but also matches ingest_full_hash, the hash a
-- node had before the server rewrote its file in place. A full_hash match
-- wins. An ingest_full_hash match says nothing about the bytes on disk now:
-- never use this to verify a file, to authorise a prune, or to guard a
-- full_hash write against ux_media_nodes_live_full_hash.
SELECT media_nodes.id, media_nodes.node_uuid, media_nodes.file_path, media_nodes.lifecycle_state,
       media_nodes.indexing_status, media_nodes.size_bytes, media_nodes.storage_location_id,
       media_nodes.full_hash,
       storage_locations.root_path AS location_root_path
FROM media_nodes
LEFT JOIN storage_locations ON storage_locations.id = media_nodes.storage_location_id
WHERE (media_nodes.full_hash = ?1 OR media_nodes.ingest_full_hash = ?1)
  AND media_nodes.lifecycle_state IN ('ACTIVE', 'HIDDEN')
ORDER BY media_nodes.full_hash IS ?1 DESC, media_nodes.id
LIMIT 1;

-- name: GetTrashedNodeByContentHash :one
-- Offer dedup for a device upload: "do we hold these bytes only as a trashed
-- node?" Same columns, match and ordering as GetMediaNodeByContentHash, but
-- over TRASHED nodes that have not been purged (no node_purges row). A purged
-- node stays TRASHED, and its content counts as new again, so it never
-- matches. Only consulted after the live lookup missed, so a live holder
-- always wins. Never use this to verify a file or to authorise a prune.
SELECT media_nodes.id, media_nodes.node_uuid, media_nodes.file_path, media_nodes.lifecycle_state,
       media_nodes.indexing_status, media_nodes.size_bytes, media_nodes.storage_location_id,
       media_nodes.full_hash,
       storage_locations.root_path AS location_root_path
FROM media_nodes
LEFT JOIN storage_locations ON storage_locations.id = media_nodes.storage_location_id
WHERE (media_nodes.full_hash = ?1 OR media_nodes.ingest_full_hash = ?1)
  AND media_nodes.lifecycle_state = 'TRASHED'
  AND NOT EXISTS (SELECT 1 FROM node_purges p WHERE p.node_id = media_nodes.id)
ORDER BY media_nodes.full_hash IS ?1 DESC, media_nodes.id
LIMIT 1;

-- name: BackfillMediaNodeUploader :execrows
-- Sets uploaded_by_user_id on a node that dedup returned unchanged, so a
-- dedup'd upload from an authenticated/paired identity still gets
-- attribution even though the row itself predates it. The IS NULL guard
-- makes this idempotent and means it can never clobber an existing
-- attribution -- first real uploader identity wins, matching the
-- write-once intent documented at pipeline.Commit's rescan path (which
-- never has an uploader identity to offer in the first place).
UPDATE media_nodes
SET uploaded_by_user_id = ?2
WHERE id = ?1
  AND uploaded_by_user_id IS NULL;

-- name: GetMediaNodeByFastHash :one
SELECT id
FROM media_nodes
WHERE fast_hash = ?1
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN')
LIMIT 1;

-- name: HasLiveNodeByFastHash :one
-- Backs the fast-only pre-screen of GET /api/v1/agent/check-content:
-- does any live (ACTIVE or HIDDEN) node carry this xxHash64 fast_hash (or
-- ingest_fast_hash from before an in-place rewrite), served by the partial
-- indexes ix_media_nodes_fast_hash and ix_media_nodes_ingest_fast_hash?
-- size_bytes = 0 means "unknown" on either side: a caller passes 0 when it
-- has no size, and a stored 0 (an agent event that omitted sizeBytes) or
-- NULL ingest_size_bytes is not allowed to hide a candidate. Returns only a
-- boolean -- never the node's identity or path -- because a fast hash is not
-- proof of content; the caller must confirm with the full hash.
SELECT CAST((
    EXISTS(
        SELECT 1
        FROM media_nodes m1
        WHERE m1.fast_hash = CAST(sqlc.arg(fast_hash) AS TEXT)
          AND m1.lifecycle_state IN ('ACTIVE', 'HIDDEN')
          AND (CAST(sqlc.arg(size_bytes) AS INTEGER) = 0
               OR m1.size_bytes = 0
               OR m1.size_bytes = CAST(sqlc.arg(size_bytes) AS INTEGER))
    )
    OR EXISTS(
        SELECT 1
        FROM media_nodes m2
        WHERE m2.ingest_fast_hash = CAST(sqlc.arg(fast_hash) AS TEXT)
          AND m2.lifecycle_state IN ('ACTIVE', 'HIDDEN')
          AND (CAST(sqlc.arg(size_bytes) AS INTEGER) = 0
               OR m2.ingest_size_bytes IS NULL
               OR m2.ingest_size_bytes = 0
               OR m2.ingest_size_bytes = CAST(sqlc.arg(size_bytes) AS INTEGER))
    )
) AS BOOLEAN) AS possible_match;

-- name: HasTrashedNodeByFastHash :one
-- Trashed sibling of HasLiveNodeByFastHash for the check-content fast-hash
-- pre-screen: does a TRASHED node that has not been purged carry this
-- fast_hash (or ingest_fast_hash), with the same size rules? Boolean only,
-- never the node's identity: the client confirms with the full hash.
SELECT CAST((
    EXISTS(
        SELECT 1
        FROM media_nodes m1
        WHERE m1.fast_hash = CAST(sqlc.arg(fast_hash) AS TEXT)
          AND m1.lifecycle_state = 'TRASHED'
          AND NOT EXISTS (SELECT 1 FROM node_purges p1 WHERE p1.node_id = m1.id)
          AND (CAST(sqlc.arg(size_bytes) AS INTEGER) = 0
               OR m1.size_bytes = 0
               OR m1.size_bytes = CAST(sqlc.arg(size_bytes) AS INTEGER))
    )
    OR EXISTS(
        SELECT 1
        FROM media_nodes m2
        WHERE m2.ingest_fast_hash = CAST(sqlc.arg(fast_hash) AS TEXT)
          AND m2.lifecycle_state = 'TRASHED'
          AND NOT EXISTS (SELECT 1 FROM node_purges p2 WHERE p2.node_id = m2.id)
          AND (CAST(sqlc.arg(size_bytes) AS INTEGER) = 0
               OR m2.ingest_size_bytes IS NULL
               OR m2.ingest_size_bytes = 0
               OR m2.ingest_size_bytes = CAST(sqlc.arg(size_bytes) AS INTEGER))
    )
) AS BOOLEAN) AS possible_match;

-- name: GetMediaNodeBySourcePathHash :one
-- Agent dedup: find an active or hidden node with the given SHA-256 source_path_hash.
-- Excludes ARCHIVED and MISSING nodes so re-ingesting removed content creates a fresh node.
SELECT id, node_uuid, file_path, lifecycle_state, indexing_status
FROM media_nodes
WHERE source_path_hash = ?1
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN')
ORDER BY id DESC
LIMIT 1;

-- name: ListMediaNodeStatusesByUUIDs :many
-- Backs POST /api/v1/agent/node-status: bulk status check for a batch of UUIDs.
-- Returns node_uuid, lifecycle_state, full_hash, storage location tier, and
-- whether full_hash is server-computed (full_hash_provenance vouches for the
-- current value with source = 'SERVER') -- the same predicate
-- ListPrunableNodes applies to a Tier-3 ancestor (#505). ingest_full_hash is
-- reported as-is for a client to compare its own copy against; it is never
-- part of the verified predicate.
SELECT n.node_uuid, n.lifecycle_state, n.full_hash, n.ingest_full_hash, s.tier,
       CAST(EXISTS (
           SELECT 1 FROM full_hash_provenance p
           WHERE p.node_id = n.id AND p.source = 'SERVER' AND p.full_hash = n.full_hash
       ) AS INTEGER) AS hash_server_verified
FROM media_nodes n
LEFT JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.node_uuid IN (SELECT value FROM json_each(CAST(sqlc.arg(node_uuids) AS TEXT)));

-- name: ListAgentAssets :many
-- Backs GET /api/v1/agent/assets: one keyset page of live nodes for a paired
-- device. Live is ACTIVE or HIDDEN and not superseded; a live companion of a
-- live parent folds away, exactly as in GET /api/v1/assets (orphaned
-- companions list normally). Ordered newest first by (created_at, id); the
-- cursor is the last row's pair, so a node ingested between two pages sorts
-- ahead of it and never shifts a later page. name_query is a plain substring
-- (empty matches all; lower() folds ASCII only). verified is the same
-- predicate ListMediaNodeStatusesByUUIDs reports.
SELECT n.id, n.node_uuid, n.full_hash, n.file_name, n.file_ext, n.size_bytes,
       n.captured_at_unix, n.created_at, n.lifecycle_state, s.tier,
       CAST(EXISTS (
           SELECT 1 FROM full_hash_provenance p
           WHERE p.node_id = n.id AND p.source = 'SERVER' AND p.full_hash = n.full_hash
       ) AS INTEGER) AS hash_server_verified
FROM media_nodes n
LEFT JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND NOT EXISTS (SELECT 1 FROM companion_nodes AS comp
                  JOIN media_nodes pn ON pn.id = comp.parent_id
                  WHERE comp.node_id = n.id
                    AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))
  AND instr(lower(n.file_name), lower(sqlc.arg(name_query))) > 0
  AND (n.created_at < sqlc.arg(after_created_at)
       OR (n.created_at = sqlc.arg(after_created_at) AND n.id < sqlc.arg(after_id)))
ORDER BY n.created_at DESC, n.id DESC
LIMIT sqlc.arg(row_limit);

-- name: GetAgentAsset :one
-- Backs GET /api/v1/agent/assets/{nodeUuid}: one node by UUID under exactly
-- the visibility of ListAgentAssets (live, not superseded, not a companion
-- folded under a live parent), with the detail columns the list leaves out.
SELECT n.id, n.node_uuid, n.full_hash, n.file_name, n.file_ext, n.size_bytes,
       n.captured_at_unix, n.captured_at_corrected_unix, n.created_at,
       n.lifecycle_state, n.camera_make, n.camera_model, n.lens_model,
       n.thumb_state, s.tier,
       CAST(EXISTS (
           SELECT 1 FROM full_hash_provenance p
           WHERE p.node_id = n.id AND p.source = 'SERVER' AND p.full_hash = n.full_hash
       ) AS INTEGER) AS hash_server_verified
FROM media_nodes n
LEFT JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.node_uuid = sqlc.arg(node_uuid)
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.superseded_by IS NULL
  AND NOT EXISTS (SELECT 1 FROM companion_nodes AS comp
                  JOIN media_nodes pn ON pn.id = comp.parent_id
                  WHERE comp.node_id = n.id
                    AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'));

-- name: IsAgentListedNode :one
-- Whether ListAgentAssets would list this node: the same live predicate
-- (ACTIVE or HIDDEN, not superseded, not a companion folded under a live
-- parent). Gates GET /api/v1/agent/assets/{nodeUuid}/thumbnail so a device
-- can fetch a picture only of what it can list. Keep in step with
-- ListAgentAssets.
SELECT CAST(EXISTS (
    SELECT 1 FROM media_nodes n
    WHERE n.id = sqlc.arg(node_id)
      AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
      AND n.superseded_by IS NULL
      AND NOT EXISTS (SELECT 1 FROM companion_nodes AS comp
                      JOIN media_nodes pn ON pn.id = comp.parent_id
                      WHERE comp.node_id = n.id
                        AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'))
) AS INTEGER) AS listed;

-- name: GetLatestNodeByPath :one
-- Retrieves the most recent media node at a given path, including archived rows.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE file_path = ?1
ORDER BY id DESC
LIMIT 1;

-- name: ListLiveNodeIDsUnderPrefix :many
-- Live nodes whose file_path lies in the half-open range [?1, ?2). The watcher
-- passes "<dir>/" and the exclusive upper bound of that prefix range -- the
-- prefix with its final byte incremented, which sorts immediately after
-- every path under the directory on EVERY platform (a '0' suffix only
-- worked on POSIX, where '/' is 0x2F and '0' is 0x30; on Windows the
-- separator is '\' (0x5C), so '0' sorted BEFORE it and the range came out
-- empty). A range scan so it can use idx_media_nodes_file_path.
SELECT id FROM media_nodes
WHERE file_path >= ?1 AND file_path < ?2
  AND lifecycle_state IN ('ACTIVE', 'HIDDEN');

-- name: ListUnlinkedNodesByOriginalDocumentID :many
-- Reverse lookup when a master with document_id arrives: find live UNLINKED
-- children whose XMP:OriginalDocumentID matches it, capped at ?2 rows.
SELECT id, node_uuid, storage_location_id, file_path, file_name, file_ext,
       size_bytes, mtime_unix, fast_hash, full_hash, phash,
       indexing_status, graph_status, lifecycle_state, superseded_by,
       original_document_id, document_id, derived_from_id,
       captured_at_unix, camera_model, filename_stem,
       first_seen_at, last_seen_at, created_at, updated_at,
       camera_serial, lens_model, thumb_state, thumb_attempts, source_path_hash,
       uploaded_by_user_id, thumb_next_attempt_unix, thumb_capability, capture_clock_offset_seconds, captured_at_corrected_unix, camera_make, upload_camera_model, upload_captured_at_unix, probe_fingerprint, thumb_version, ingest_full_hash, ingest_fast_hash, ingest_size_bytes, preview_clip_state, preview_clip_version, preview_clip_attempts, preview_clip_next_attempt_unix, capture_utc_offset_min
FROM media_nodes
WHERE original_document_id = ?1
  AND lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
  AND (graph_status = 'UNLINKED'
       OR (graph_status = 'NEEDS_REVIEW' AND NOT EXISTS (
           -- only CLIP proposals (internal/graph/clip.go) in review: they
           -- must not hide the node from the reverse-lineage pass.
           SELECT 1 FROM media_edges e
           WHERE e.target_node_id = media_nodes.id AND e.is_active = 1
             AND e.review_state <> 'REJECTED' AND e.resolver <> 'clip_similarity')))
ORDER BY id
LIMIT ?2;

-- name: ListMediaNodesForRepath :many
-- Lists all non-archived media nodes on a storage location for re-path planning.
-- Ordered so live rows precede TRASHED rows at the same path, then by id DESC.
SELECT id, file_path, file_name, file_ext, lifecycle_state,
       captured_at_unix, camera_make, camera_model, lens_model,
       upload_captured_at_unix, upload_camera_model
FROM media_nodes
WHERE storage_location_id = ?1
  AND lifecycle_state <> 'ARCHIVED'
ORDER BY file_path ASC,
         CASE WHEN lifecycle_state = 'TRASHED' THEN 1 ELSE 0 END ASC,
         id DESC;

-- name: ListOrphanedCompanionIDs :many
-- Returns the subset of node_ids (JSON array) that are orphaned companions:
-- a companion with no live (ACTIVE/HIDDEN) parent on any companion edge.
SELECT n.id
FROM media_nodes n
WHERE n.id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND EXISTS (SELECT 1 FROM companion_nodes AS comp WHERE comp.node_id = n.id)
  AND NOT EXISTS (SELECT 1 FROM companion_nodes AS comp
                  JOIN media_nodes pn ON pn.id = comp.parent_id
                  WHERE comp.node_id = n.id
                    AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN'));

-- name: ListCompanionsOfNode :many
-- Returns the companion nodes of parent ?1 (view companion_nodes), in any
-- lifecycle state.
-- Process .aac last so trash checks a shared audio companion after its
-- other video parent (.lrf) has been trashed in the same cascade.
-- For the same reason a companion with companions of its own goes first: a
-- frame a person confirmed under an earlier first frame has both as parents.
-- Keep the ORDER BY in sync with ListFrameSetMembers, which replays this walk.
SELECT DISTINCT n.id, n.node_uuid, n.storage_location_id, n.file_path, n.file_name, n.file_ext,
       n.size_bytes, n.mtime_unix, n.fast_hash, n.full_hash, n.phash,
       n.indexing_status, n.graph_status, n.lifecycle_state, n.superseded_by,
       n.original_document_id, n.document_id, n.derived_from_id,
       n.captured_at_unix, n.camera_model, n.filename_stem,
       n.first_seen_at, n.last_seen_at, n.created_at, n.updated_at,
       n.camera_serial, n.lens_model, n.thumb_state, n.thumb_attempts, n.source_path_hash,
       n.uploaded_by_user_id, n.thumb_next_attempt_unix, n.thumb_capability, n.capture_clock_offset_seconds, n.captured_at_corrected_unix, n.camera_make, n.upload_camera_model, n.upload_captured_at_unix, n.probe_fingerprint, n.thumb_version, n.ingest_full_hash, n.ingest_fast_hash, n.ingest_size_bytes, n.preview_clip_state, n.preview_clip_version, n.preview_clip_attempts, n.preview_clip_next_attempt_unix, n.capture_utc_offset_min
FROM media_nodes n
JOIN companion_nodes AS comp ON comp.node_id = n.id
WHERE comp.parent_id = ?1
ORDER BY lower(ltrim(n.file_ext, '.')) = 'aac',
         EXISTS (SELECT 1 FROM companion_nodes AS own WHERE own.parent_id = n.id) DESC,
         n.id;

-- name: HasOtherLiveCompanionParent :one
-- Reports whether companion_id has at least one live (ACTIVE/HIDDEN) parent
-- other than exclude_parent_id (view companion_nodes).
SELECT EXISTS (
  SELECT 1
  FROM companion_nodes AS comp
  JOIN media_nodes pn ON pn.id = comp.parent_id
  WHERE comp.node_id = sqlc.arg(companion_id)
    AND pn.id <> sqlc.arg(exclude_parent_id)
    AND pn.lifecycle_state IN ('ACTIVE', 'HIDDEN')
) AS has_other;

-- name: ListPlacedFrameSetPaths :many
-- Upload naming: paths of live frames under a timelapse or panorama set folder
-- in one location, lowest frame name first. The stem range selects one kind of
-- frame through ix_media_nodes_stem; the unary plus keeps the planner off the
-- location index. A missing frame does not decide where its set lives. The
-- caller confirms the folder is the direct parent.
SELECT m.file_path
FROM media_nodes m
WHERE m.filename_stem >= sqlc.arg(stem_from)
  AND m.filename_stem < sqlc.arg(stem_to)
  AND +m.storage_location_id = sqlc.arg(storage_location_id)
  AND m.lifecycle_state IN ('ACTIVE','HIDDEN')
  AND instr(m.file_path, sqlc.arg(folder_segment)) > 0
ORDER BY m.filename_stem, m.id
LIMIT 8;

-- name: ListMetadataConflictIDs :many
-- Returns the subset of node_ids (JSON array) with at least one recorded
-- metadata conflict (the hasMetadataConflicts list filter's condition).
SELECT DISTINCT nm.node_id
FROM node_metadata nm
WHERE nm.node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND nm.source = 'internal'
  AND nm.key GLOB 'internal:conflict:*';

-- name: ListCompanionCounts :many
-- The number of companions of each node in node_ids (JSON array) that has
-- any. Trashed and archived companions are not counted.
SELECT comp.parent_id, COUNT(DISTINCT comp.node_id) AS companions
FROM companion_nodes AS comp
JOIN media_nodes n ON n.id = comp.node_id
WHERE comp.parent_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND n.lifecycle_state NOT IN ('ARCHIVED', 'TRASHED')
GROUP BY comp.parent_id;

-- name: ListCameraPairSourceIDs :many
-- The subset of node_ids (JSON array) that are the source of an active,
-- accepted/confirmed CAMERA_PAIR edge from a still RAW to a live JPEG/HEIC
-- target. Matches companion_nodes so the RAW+JPEG badge never shows unless
-- the camera JPEG/HEIC is folded.
SELECT DISTINCT e.source_node_id
FROM media_edges e
JOIN media_nodes s ON s.id = e.source_node_id
JOIN media_nodes t ON t.id = e.target_node_id
WHERE e.source_node_id IN (SELECT value FROM json_each(CAST(sqlc.arg(node_ids) AS TEXT)))
  AND e.relationship_type = 'CAMERA_PAIR'
  AND e.is_active = 1
  AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
  AND t.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND lower(ltrim(s.file_ext, '.')) IN ('arw', 'cr2', 'cr3', 'nef', 'dng', 'raf', 'rw2', 'orf', 'pef', 'srw')
  AND lower(ltrim(t.file_ext, '.')) IN ('jpg', 'jpeg', 'heic', 'heif');

-- name: ListFrameSetMembers :many
-- Every companion of each node in node_ids (JSON array) that heads a frame
-- set, in the order ListCompanionsOfNode lists them. The caller picks the
-- frames a whole-set trash or restore moves (httpapi loadFrameSets): under a
-- trashed first frame those are the cascaded frames, otherwise it replays the
-- trash walk, which needs companions that are not frames too. holders is a
-- JSON array of the companion's other live parents. A node that is itself
-- folded under a live first frame heads no set of its own.
-- Keep the ORDER BY after parent_id in sync with ListCompanionsOfNode.
SELECT comp.parent_id AS first_id,
       sqlc.embed(t),
       CAST(f.lifecycle_state = 'TRASHED' AS INTEGER) AS first_trashed,
       CAST(EXISTS (SELECT 1 FROM media_edges e
               WHERE e.source_node_id = f.id AND e.target_node_id = t.id
                 AND e.relationship_type = 'FRAME_OF'
                 AND e.is_active = 1
                 AND e.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')) AS INTEGER) AS is_frame,
       CAST(EXISTS (SELECT 1 FROM trash_cascades c
               WHERE c.parent_node_id = f.id AND c.export_node_id = t.id
                 AND c.restored_at IS NULL) AS INTEGER) AS cascaded,
       CAST((SELECT json_group_array(op.id) FROM companion_nodes AS other
             JOIN media_nodes op ON op.id = other.parent_id
             WHERE other.node_id = t.id
               AND other.parent_id <> f.id
               AND op.lifecycle_state IN ('ACTIVE', 'HIDDEN')) AS TEXT) AS holders
FROM (SELECT DISTINCT node_id, parent_id FROM companion_nodes
      WHERE parent_id IN (SELECT value FROM json_each(sqlc.arg(node_ids)))) AS comp
JOIN media_nodes f ON f.id = comp.parent_id
JOIN media_nodes t ON t.id = comp.node_id
WHERE EXISTS (SELECT 1 FROM media_edges fe
              WHERE fe.source_node_id = f.id
                AND fe.relationship_type = 'FRAME_OF'
                AND fe.is_active = 1
                AND fe.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED'))
  AND NOT EXISTS (SELECT 1 FROM media_edges pe
                  JOIN media_nodes p ON p.id = pe.source_node_id
                  WHERE pe.target_node_id = f.id
                    AND pe.relationship_type = 'FRAME_OF'
                    AND pe.is_active = 1
                    AND pe.review_state IN ('AUTO_ACCEPTED', 'CONFIRMED')
                    AND p.lifecycle_state IN ('ACTIVE', 'HIDDEN'))
ORDER BY comp.parent_id,
         lower(ltrim(t.file_ext, '.')) = 'aac',
         EXISTS (SELECT 1 FROM companion_nodes AS own WHERE own.parent_id = t.id) DESC,
         t.id;
