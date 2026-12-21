-- name: ListPendingThumbnails :many
-- Claim eligible PENDING thumbnails oldest-first by id, using 00007's
-- partial pending index. Skip rows in backoff, rows at the retry limit,
-- and lifecycle states without live media to read.
--
-- Joined against storage_locations to exclude TIER0_LOCAL_STAGING (#231):
-- workstation-local staging a future offline-ingest agent may record a node
-- for before its bytes have synced anywhere server-visible. Without this,
-- the worker claims a node whose file the server can never open, fails,
-- and burns a retry (and real read I/O against whatever remote/NFS tier it
-- probes) every pass until thumb_attempts hits its bound -- self-limiting
-- but noisy, and never productive. No other tier is excluded here: Tier 1
-- scratch, Tier 2 exports, Tier 3 masters, and PROJECTS are all
-- server-readable.
SELECT n.id, n.node_uuid, n.file_path, n.thumb_attempts,
       CAST(COALESCE((SELECT nm.value FROM node_metadata nm WHERE nm.node_id = n.id AND nm.source = 'internal' AND nm.key = 'internal:color_profile' LIMIT 1), '') AS TEXT) AS color_profile,
       CAST(COALESCE((SELECT nm.value FROM node_metadata nm WHERE nm.node_id = n.id AND nm.source = 'ffprobe' AND nm.key = 'ffprobe:hdr' LIMIT 1), '') AS TEXT) AS hdr,
       CAST(COALESCE(n.camera_model, '') AS TEXT) AS camera_model
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.thumb_state = 'PENDING'
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND n.thumb_attempts < sqlc.arg(thumb_attempts)
  AND n.thumb_next_attempt_unix <= sqlc.arg(now_unix)
  AND s.tier <> 'TIER0_LOCAL_STAGING'
ORDER BY n.id
LIMIT sqlc.arg(batch_size);

-- name: ListStaleReadyThumbnails :many
-- Claim eligible READY thumbnails whose thumb_version predates the current
-- thumbs.GenerationVersion, in keyset id order. Uses the same lifecycle and
-- storage tier filters as ListPendingThumbnails, and is drained only when
-- ListPendingThumbnails returns nothing claimable so new files come first.
-- A failed regeneration leaves the row READY with a retry deadline and the
-- target version in thumb_capability; it is skipped until the deadline,
-- unless the target version has changed since.
SELECT n.id, n.node_uuid, n.file_path, n.thumb_attempts, n.thumb_capability,
       CAST(COALESCE((SELECT nm.value FROM node_metadata nm WHERE nm.node_id = n.id AND nm.source = 'internal' AND nm.key = 'internal:color_profile' LIMIT 1), '') AS TEXT) AS color_profile,
       CAST(COALESCE((SELECT nm.value FROM node_metadata nm WHERE nm.node_id = n.id AND nm.source = 'ffprobe' AND nm.key = 'ffprobe:hdr' LIMIT 1), '') AS TEXT) AS hdr,
       CAST(COALESCE(n.camera_model, '') AS TEXT) AS camera_model
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.thumb_state = 'READY'
  AND n.id > sqlc.arg(after_id)
  AND n.thumb_version <> sqlc.arg(version)
  AND (n.thumb_capability <> sqlc.arg(version)
       OR n.thumb_next_attempt_unix <= sqlc.arg(now_unix))
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND s.tier <> 'TIER0_LOCAL_STAGING'
ORDER BY n.id
LIMIT sqlc.arg(batch_size);

-- name: SetThumbState :exec
-- The caller passes the retry deadline for PENDING attempts, or the
-- capability fingerprint for terminal failures. Both are cleared on READY,
-- and thumb_version is stamped with the generation version that produced it.
-- A READY row backing off from a failed regeneration reuses thumb_capability
-- for the target generation version; see DelayReadyThumbRegeneration.
UPDATE media_nodes
SET thumb_state = ?2, thumb_attempts = ?3, thumb_next_attempt_unix = ?4,
    thumb_capability = ?5, thumb_version = ?6, updated_at = unixepoch()
WHERE id = ?1;

-- name: StampReadyThumbVersion :execrows
-- Stamp thumb_version on a READY node after background regeneration
-- succeeded or used up its attempts, clearing the retry state so a later
-- version starts fresh, and bumping updated_at so handleThumbnail's ETag
-- advances. Guarded on
-- thumb_state = 'READY' so a concurrent InvalidateThumbnail (moving the
-- node back to PENDING for a real file change) wins and is not
-- overwritten by an in-flight stale-READY regeneration.
UPDATE media_nodes
SET thumb_version = ?2, thumb_attempts = 0, thumb_next_attempt_unix = 0,
    thumb_capability = '', updated_at = unixepoch()
WHERE id = ?1
  AND thumb_state = 'READY';

-- name: DelayReadyThumbRegeneration :execrows
-- Record a failed regeneration that will be retried. The row stays READY with
-- its old thumb_version and JPEG; thumb_capability holds the version the
-- attempts were made for. Do not clear it while the retry is outstanding: the
-- claim treats a different value as not delayed, which re-arms every retry.
-- updated_at is untouched because nothing visible
-- changed. Guarded like StampReadyThumbVersion.
UPDATE media_nodes
SET thumb_attempts = sqlc.arg(thumb_attempts),
    thumb_next_attempt_unix = sqlc.arg(next_attempt_unix),
    thumb_capability = sqlc.arg(version)
WHERE id = sqlc.arg(id)
  AND thumb_state = 'READY';

-- name: ResetOutdatedThumbRegenerationRetries :exec
-- At startup, drop retry state recorded for a different target version, so a
-- version that comes back later does not resume an old attempt count.
UPDATE media_nodes
SET thumb_attempts = 0, thumb_next_attempt_unix = 0, thumb_capability = ''
WHERE thumb_state = 'READY'
  AND thumb_capability <> ''
  AND thumb_capability <> sqlc.arg(version);

-- name: RequeueStaleTerminalThumbnails :many
-- Bound each startup writer transaction and resume after the last id
-- updated. The empty fingerprint on pre-migration rows is also stale.
-- Reset dormant nodes too so the retry is ready when they become claimable.
UPDATE media_nodes
SET thumb_state = 'PENDING', thumb_attempts = 0, thumb_next_attempt_unix = 0,
    thumb_capability = '', thumb_version = '', updated_at = unixepoch()
WHERE id IN (
    SELECT n.id FROM media_nodes n
    WHERE n.thumb_state IN ('FAILED', 'UNSUPPORTED')
      AND n.id > sqlc.arg(after_id)
      AND n.thumb_capability <> sqlc.arg(capability)
    ORDER BY n.id
    LIMIT sqlc.arg(batch_size)
)
RETURNING media_nodes.id;

-- name: CountClaimableTerminalThumbnails :one
-- Count only nodes that ListPendingThumbnails can claim once reset.
-- Run in the same writer transaction as RequeueTerminalThumbnails.
SELECT count(*)
FROM media_nodes n
JOIN storage_locations s ON s.id = n.storage_location_id
WHERE n.thumb_state IN ('FAILED', 'UNSUPPORTED')
  AND n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND s.tier <> 'TIER0_LOCAL_STAGING';

-- name: RequeueTerminalThumbnails :exec
-- Reset terminal rows with any fingerprint, including dormant nodes.
UPDATE media_nodes
SET thumb_state = 'PENDING', thumb_attempts = 0, thumb_next_attempt_unix = 0,
    thumb_capability = '', thumb_version = '', updated_at = unixepoch()
WHERE thumb_state IN ('FAILED', 'UNSUPPORTED');

-- name: RequeueColorProfileThumbnails :execrows
-- Requeue thumbnails only for nodes carrying the given internal:color_profile
-- (e.g. when the default display LUT for dlog_m is uploaded, replaced or
-- removed), leaving out nodes whose camera has a LUT of its own. excluded_cameras
-- is a JSON array of camera names; '[]' leaves nothing out.
UPDATE media_nodes
SET thumb_state = 'PENDING', thumb_attempts = 0, thumb_next_attempt_unix = 0,
    thumb_capability = '', thumb_version = '', updated_at = unixepoch()
WHERE id IN (
    SELECT nm.node_id FROM node_metadata nm
    WHERE nm.source = 'internal'
      AND nm.key = 'internal:color_profile'
      AND nm.value = sqlc.arg(color_profile)
)
  AND COALESCE(camera_model, '') NOT IN (SELECT je.value FROM json_each(sqlc.arg(excluded_cameras)) je);

-- name: RequeueColorProfileCameraThumbnails :execrows
-- Requeue thumbnails only for nodes with the given internal:color_profile
-- and camera_model (a camera's own display LUT was uploaded or removed).
UPDATE media_nodes
SET thumb_state = 'PENDING', thumb_attempts = 0, thumb_next_attempt_unix = 0,
    thumb_capability = '', thumb_version = '', updated_at = unixepoch()
WHERE id IN (
    SELECT nm.node_id FROM node_metadata nm
    WHERE nm.source = 'internal'
      AND nm.key = 'internal:color_profile'
      AND nm.value = sqlc.arg(color_profile)
)
  AND camera_model = sqlc.arg(camera_model);

-- name: ListLUTProfileCameras :many
-- Cameras with live footage in a colour profile, with their node counts.
SELECT CAST(n.camera_model AS TEXT) AS camera_model, COUNT(DISTINCT n.id) AS node_count
FROM media_nodes n
JOIN node_metadata nm ON nm.node_id = n.id
 AND nm.source = 'internal'
 AND nm.key = 'internal:color_profile'
 AND nm.value = sqlc.arg(color_profile)
WHERE n.lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND COALESCE(n.camera_model, '') <> ''
GROUP BY n.camera_model
ORDER BY n.camera_model;

-- name: InvalidateThumbnail :exec
-- Resets a node's thumbnail generation state to PENDING with attempts
-- zeroed, so internal/thumbs.Worker regenerates it on its next pass. The
-- Cache.Write path is os.CreateTemp + os.Rename to the same node_uuid path,
-- so regeneration overwrites the stale file atomically -- no separate
-- Cache.Delete is needed alongside this reset. Called from
-- internal/httpapi's refreshNodeAfterInPlaceWrite (the one place a node's
-- fast_hash changes while its node_uuid is preserved: the inherit-metadata
-- endpoint's post-write DB sync, #188) and from internal/pipeline when a
-- re-read changes internal:color_profile or ffprobe:hdr, which picks the
-- display transform the thumbnail was rendered with.
UPDATE media_nodes
SET thumb_state = 'PENDING', thumb_attempts = 0, thumb_next_attempt_unix = 0,
    thumb_capability = '', thumb_version = '', updated_at = unixepoch()
WHERE id = ?1;

