-- name: CreateScanJob :one
-- started_by_user_id (param 3) is the per-scan attribution FK: the
-- resolved user for POST /api/v1/scan, the system user for the
-- background SweeperSupervisor's INCREMENTAL passes, NULL for the
-- always-RUNNING WATCH rows (WatcherSupervisor never sets it; those are
-- long-lived server-owned rows, not user actions).
--
INSERT INTO scan_jobs (storage_location_id, kind, state, started_at, updated_at, started_by_user_id)
VALUES (?1, ?2, 'RUNNING', unixepoch(), unixepoch(), ?3)
RETURNING id, storage_location_id, kind, state, files_seen, files_hashed,
          files_failed, edges_created, started_at, finished_at, last_error, updated_at,
       started_by_user_id, files_duplicate;

-- name: CountRunningScansForLocationByKind :one
-- #163/#226: called inside the same transaction as CreateScanJob (see
-- pipeline.createScanJob) so the check-then-insert is one atomic unit, not
-- just an accident of the writer pool being single-connection. Parameterized
-- on kind (rather than hardcoded to 'FULL_SCAN') since #226 added a second
-- HTTP-triggered path (POST /api/v1/scan {differential:true}) that creates
-- an INCREMENTAL job directly, which needs the same same-kind guard a
-- FULL_SCAN already got -- SweeperSupervisor's own INCREMENTAL passes are
-- still serialized by its own ticker loop (sweeper.go), so this check is a
-- no-op there, not a behavior change. WATCH jobs are excluded by the
-- caller only ever passing FULL_SCAN or INCREMENTAL here -- they're already
-- singleton-per-location via WatcherSupervisor.Start's sync.Once and are
-- long-lived by design, so they must not block (or be blocked by) either.
SELECT COUNT(*)
       FROM scan_jobs
WHERE storage_location_id = ?1 AND kind = ?2 AND state = 'RUNNING';

-- name: UpdateScanJobProgress :exec
UPDATE scan_jobs
SET files_seen = ?2, files_hashed = ?3, files_failed = ?4, edges_created = ?5, files_duplicate = ?6, updated_at = unixepoch()
WHERE id = ?1;

-- name: CompleteScanJob :exec
UPDATE scan_jobs SET state = 'COMPLETED', finished_at = unixepoch(), updated_at = unixepoch() WHERE id = ?1;

-- name: CompleteScanJobWithWarning :exec
-- #225: used when the MISSING sweep is skipped because the walk saw zero
-- files. The scan itself still completed cleanly -- state stays COMPLETED,
-- not FAILED, since a walk *error* is a distinct, already-handled failure
-- mode (see FailScanJob) -- but last_error carries a human-readable note so
-- an operator can tell "swept nothing because there was genuinely nothing to
-- see" apart from "swept nothing because the walk aborted."
UPDATE scan_jobs SET state = 'COMPLETED', last_error = ?2, finished_at = unixepoch(), updated_at = unixepoch() WHERE id = ?1;

-- name: FailScanJob :exec
UPDATE scan_jobs SET state = 'FAILED', last_error = ?2, finished_at = unixepoch(), updated_at = unixepoch() WHERE id = ?1;

-- name: CancelScanJob :exec
-- Phase 1 (#32): a WATCH job torn down by a clean shutdown ends CANCELLED,
-- not FAILED -- only a watcher that died on its own is a failure.
UPDATE scan_jobs SET state = 'CANCELLED', finished_at = unixepoch(), updated_at = unixepoch() WHERE id = ?1;

-- name: ReconcileOrphanedScanJobs :execrows
-- Every row still 'RUNNING' at process startup, before this process has
-- created any scan_jobs row of its own, was left behind by a previous
-- process that never reached a terminal state -- SIGKILL, OOM-kill,
-- container hard-stop, power loss. A WATCH row is RUNNING for its entire
-- process lifetime by design, so this is the only place its state ever
-- gets cleaned up after a crash. Reuses FAILED rather than adding a new
-- enum state (see issue #88's scope note): last_error distinguishes this
-- from a genuine processing failure. Must run before
-- WatcherSupervisor.Start creates any fresh WATCH row for the same
-- location, or a reconciled row and a fresh row could momentarily both
-- claim to represent "the" watch state for it. ix_scan_jobs_active
-- (state, started_at DESC) backs this WHERE clause.
UPDATE scan_jobs
SET state = 'FAILED', last_error = ?1, finished_at = unixepoch(), updated_at = unixepoch()
WHERE state = 'RUNNING';

-- name: GetScanJob :one
SELECT id, storage_location_id, kind, state, files_seen, files_hashed,
       files_failed, edges_created, started_at, finished_at, last_error, updated_at,
       started_by_user_id, files_duplicate
FROM scan_jobs
WHERE id = ?1;

-- name: ListRecentScanJobs :many
SELECT id, storage_location_id, kind, state, files_seen, files_hashed,
       files_failed, edges_created, started_at, finished_at, last_error, updated_at,
       started_by_user_id, files_duplicate
FROM scan_jobs
ORDER BY started_at DESC
LIMIT ?1;

-- name: CountRunningScanJobs :one
-- Scans only: WATCH rows are RUNNING for their whole life and
-- TAG_SUGGESTIONS jobs read no storage.
SELECT COUNT(*)
       FROM scan_jobs WHERE state = 'RUNNING' AND kind IN ('FULL_SCAN', 'INCREMENTAL');

-- name: CountRunningJobsByKind :one
-- Called in the same transaction as CreateScanJob for a job kind that runs
-- one at a time (TAG_SUGGESTIONS).
SELECT COUNT(*) FROM scan_jobs WHERE state = 'RUNNING' AND kind = ?1;

-- name: GetLatestJobByKind :one
SELECT id, storage_location_id, kind, state, files_seen, files_hashed,
       files_failed, edges_created, started_at, finished_at, last_error, updated_at,
       started_by_user_id, files_duplicate
FROM scan_jobs
WHERE kind = ?1
ORDER BY id DESC
LIMIT 1;

-- name: ListScanJobsFiltered :many
SELECT id, storage_location_id, kind, state, files_seen, files_hashed,
       files_failed, edges_created, started_at, finished_at, last_error, updated_at,
       started_by_user_id, files_duplicate
FROM scan_jobs
WHERE (sqlc.narg('kind') IS NULL OR kind = sqlc.narg('kind'))
  AND (sqlc.narg('state') IS NULL OR state = sqlc.narg('state'))
ORDER BY started_at DESC
LIMIT ?1 OFFSET ?2;

-- name: CountScanJobsFiltered :one
SELECT COUNT(*)
FROM scan_jobs
WHERE (sqlc.narg('kind') IS NULL OR kind = sqlc.narg('kind'))
  AND (sqlc.narg('state') IS NULL OR state = sqlc.narg('state'));

-- name: PruneOldZeroEventWatchJobs :execrows
-- Prunes historical CANCELLED or FAILED WATCH jobs that saw zero files and
-- are older than the cutoff timestamp, preventing unbounded table accumulation
-- across server restarts while preserving active or eventful jobs.
DELETE FROM scan_jobs
WHERE kind = 'WATCH'
  AND state IN ('CANCELLED', 'FAILED')
  AND files_seen = 0
  AND finished_at IS NOT NULL
  AND finished_at < ?1;
