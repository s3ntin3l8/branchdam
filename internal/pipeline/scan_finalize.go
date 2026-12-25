package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// sweepOutcome is what the MISSING sweep step tells finalizeJob. The zero value
// means the sweep was not skipped for having seen zero files.
type sweepOutcome struct {
	skippedZeroFiles bool
	// warningNeeded is set when the skip left prior ACTIVE nodes unchecked.
	warningNeeded bool
}

// sweepMissing marks the location's unseen nodes and duplicate copies MISSING.
// walkClean is the walk stage's verdict: when false, nothing is marked. seen and
// uncertain are read only after the walk and the drain have finished.
func sweepMissing(ctx context.Context, deps ScanDeps, location storage.Location, seen seenFiles, uncertain *uncertainPaths, walkClean bool) sweepOutcome {
	if !walkClean {
		return sweepOutcome{}
	}
	log := deps.logOrDiscard()

	// #225: a walk that completed without error but observed zero files is
	// not proof the location is genuinely empty -- a stale NFS handle
	// recovered as an empty directory, or a remount at the wrong subpath,
	// walks successfully with a zero count too. Unlike the walkClean guard
	// above (which catches a walk that errored outright), nothing else stands
	// between a *successful-but-empty* walk and MarkUnseenNodesMissing,
	// which would then flip every previously ACTIVE node under this location
	// to MISSING in one transaction, since none of them were "seen" this
	// pass. The call is skipped unconditionally on a zero count alone --
	// not scaled by what fraction of previously known nodes would be
	// affected -- per #225's decision to take the zero-only fix.
	if seen.count == 0 {
		return sweepOutcome{skippedZeroFiles: true, warningNeeded: hasPriorActiveNodes(ctx, deps, location, seen.jobID)}
	}

	if !seen.interrupted && ctx.Err() == nil {
		seen.copies.keepSkipped(seen.skipped)
		if marked, err := seen.copies.markMissing(ctx, deps.DB); err != nil {
			log.Error("pipeline: mark unseen duplicate copies missing", "jobID", seen.jobID, "err", err)
		} else if marked > 0 && deps.Nudge != nil {
			deps.Nudge()
		}
	}

	// The sweep runs on every successful, non-empty walk, excluding this
	// pass's seen-but-uncertain paths. A file the walk saw but failed to
	// commit never had last_seen_at bumped -- sweeping it would flip a
	// live file to MISSING and can feed a spurious RebaseMissingNodePath
	// steal -- so exclusion, not a whole-location skip, is the fix:
	// everything else this scan genuinely did not see is still swept.
	keepActive := uncertain.list()
	if len(keepActive) > 0 {
		log.Info("pipeline: excluding seen-but-uncertain paths from MISSING sweep", "jobID", seen.jobID, "excluded", len(keepActive))
	}

	// A sweep failure is logged, never fatal -- the scan itself succeeded, and
	// the node is simply swept one pass later (delayed-not-wrong).
	var swept int64
	if err := deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Exclude already-indexed housekeeping rows (which Walk skips) from
		// being flipped to MISSING. Evaluated in Go so the full filename rule
		// (including the camera .db regex) stays in mediatype.IsHousekeepingFile.
		unseenRows, err := q.ListUnseenActiveNodesForSweep(ctx, sqlcgen.ListUnseenActiveNodesForSweepParams{
			StorageLocationID: location.ID,
			LastSeenAt:        seen.startedAt,
		})
		if err != nil {
			return err
		}
		keepIDs := []int64{}
		for _, row := range unseenRows {
			if seen.skipped.covers(row.FilePath) {
				keepIDs = append(keepIDs, row.ID)
			}
			if mediatype.IsHousekeepingFile(row.FileName) {
				keepActive = append(keepActive, row.FilePath)
			}
		}
		if len(keepActive) == 0 {
			// sqlc substitutes NULL for an empty slice, and file_path NOT IN
			// (NULL) is unknown -- false -- in SQL's three-valued logic: an empty
			// list would silently disable the sweep on every clean pass. A real
			// file_path is always a non-empty absolute path, so this sentinel can
			// never match one and NOT IN stays true for every row.
			keepActive = []string{""}
		}
		jsonKeepActive, _ := json.Marshal(keepActive)
		jsonKeepIDs, _ := json.Marshal(keepIDs)
		ids, err := q.MarkUnseenNodesMissing(ctx, sqlcgen.MarkUnseenNodesMissingParams{
			StorageLocationID: location.ID,
			LastSeenAt:        seen.startedAt,
			KeepActivePaths:   string(jsonKeepActive),
			KeepIds:           string(jsonKeepIDs),
		})
		if err != nil {
			return err
		}
		swept = int64(len(ids))
		return dirty.MarkTx(ctx, q, ids...)
	}); err != nil {
		log.Error("pipeline: MISSING sweep failed (delayed-not-wrong, swept next pass)", "jobID", seen.jobID, "err", err)
	} else if swept > 0 {
		log.Info("pipeline: marked unseen nodes MISSING", "jobID", seen.jobID, "count", swept)
	}
	return sweepOutcome{}
}

// hasPriorActiveNodes decides whether a zero-files sweep skip is worth a
// warning, and logs the skip either way.
//
// A brand-new, genuinely empty location (first-ever scan, zero previously known
// nodes) must not be misreported as a possible vanished mount --
// MarkUnseenNodesMissing would have affected zero rows for it regardless, so the
// skip is a no-op either way. CountMediaNodesFiltered (existing query, backing
// the audit/asset list filters) already gives an exact ACTIVE-node count scoped
// to this location -- the same population MarkUnseenNodesMissing would have
// targeted -- so reusing it here, rather than adding a new query, is what lets
// the warning be conditioned on "there was something to lose" instead of firing
// unconditionally.
func hasPriorActiveNodes(ctx context.Context, deps ScanDeps, location storage.Location, jobID int64) bool {
	log := deps.logOrDiscard()
	priorActive, err := deps.DB.Reader.CountMediaNodesFiltered(ctx, sqlcgen.CountMediaNodesFilteredParams{
		LifecycleState:    sql.NullString{String: `["ACTIVE"]`, Valid: true},
		StorageLocationID: sql.NullString{String: fmt.Sprintf("[%d]", location.ID), Valid: true},
	})
	if err != nil {
		// Can't tell whether prior live nodes exist -- err on the side of
		// surfacing the warning rather than silently swallowing a
		// possible vanished-mount signal.
		log.Warn("pipeline: count prior ACTIVE nodes for zero-files sweep skip (assuming warning applies)", "jobID", jobID, "locationID", location.ID, "err", err)
		priorActive = 1
	}
	if priorActive > 0 {
		log.Warn("pipeline: skipping MISSING sweep -- scan saw zero files, possible unmounted or misconfigured storage location", "jobID", jobID, "locationID", location.ID, "locationRoot", location.RootPath, "priorActiveNodes", priorActive)
		return true
	}
	log.Info("pipeline: skipping MISSING sweep -- scan saw zero files, but the location has no prior ACTIVE nodes to lose (first scan of a genuinely empty location)", "jobID", jobID, "locationID", location.ID, "locationRoot", location.RootPath)
	return false
}

// pruneArchivedMetadata is #89: prune node_metadata rows belonging to ARCHIVED
// nodes. ARCHIVED nodes are superseded versions that no longer participate in
// the live graph; their metadata grows monotonically with editing activity.
// Runs after the MISSING sweep (which may archive further nodes) so the pruning
// scope is as broad as possible. A failure here is non-fatal -- the metadata is
// simply pruned on the next pass.
func pruneArchivedMetadata(ctx context.Context, deps ScanDeps, jobID int64) {
	log := deps.logOrDiscard()
	var pruned int64
	if err := deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		pruned, err = q.PruneArchivedNodeMetadata(ctx)
		return err
	}); err != nil {
		log.Error("pipeline: prune archived node_metadata failed (delayed-not-wrong)", "jobID", jobID, "err", err)
	} else if pruned > 0 {
		log.Info("pipeline: pruned node_metadata for archived nodes", "jobID", jobID, "count", pruned)
	}
}

// finalizeJob moves the scan_jobs row to its terminal state. A walk error ends
// the job CANCELLED or FAILED; otherwise it is CANCELLED or COMPLETED.
func finalizeJob(ctx context.Context, r *scanRun, walkErr error, sweep sweepOutcome, total Stats) {
	deps, log, jobID := r.deps, r.log, r.jobID
	if walkErr != nil {
		finalizeFailedWalk(ctx, r, walkErr)
		return
	}

	// #99 / #353: a scan that lost work to a mid-shutdown pool close is
	// CANCELLED, not COMPLETED -- mirroring watchLocation's own
	// CANCELLED-by-default convention (watcher.go) for a clean-shutdown
	// termination, as opposed to FAILED for a genuine error (the walkErr
	// branch, finalizeFailedWalk).
	//
	// Audit finding G6 (#345 / #353): we distinguish "shutdown before work
	// finished" (in-flight work or submissions were cancelled/aborted by
	// shutdown, tracked by interrupted) from "work completed with failures"
	// (all batches drained and committed, filesFailed > 0 due to genuine
	// errors or prior backpressure). If no work was interrupted by shutdown,
	// the scan terminalizes as COMPLETED even if shutdown was signaled
	// after all batches finished.
	//
	// The three-state contract this produces:
	//   CANCELLED  -- clean shutdown; work in-flight was interrupted before completion.
	//   FAILED     -- a genuine walk error, OR the process died
	//                 before terminalizing at all and reconcileOrphanedScanJobs
	//                 (cmd/branchdam, #88) flipped the orphaned RUNNING row
	//                 at the next boot.
	interruptedByShutdown := r.interrupted.Load() || errors.Is(ctx.Err(), context.Canceled)

	var warnings []string
	// #225: only set when there were prior ACTIVE nodes this pass would
	// otherwise have swept -- a genuinely empty, never-before-seen location
	// gets a plain COMPLETED.
	if sweep.warningNeeded {
		warnings = append(warnings, fmt.Sprintf("MISSING sweep skipped: scan saw zero files under %s (possible unmounted or misconfigured storage location) -- no nodes were marked MISSING this pass", r.location.RootPath))
	}
	if w := r.skipped.warning(); w != "" {
		warnings = append(warnings, w)
	}

	// CompleteScanJob/CancelScanJob runs in its own transaction, after the
	// sweep: the two are deliberately not atomic. A crash between them
	// leaves the job RUNNING with already-swept nodes -- status-only rows,
	// the swept rows are already correctly MISSING, and the next scan
	// re-sweeps harmlessly. Gating the sweep and the terminal write behind
	// one transaction would instead widen the "RUNNING forever" failure
	// window on a mid-write crash.
	if err := deps.DB.InTx(context.WithoutCancel(ctx), func(q *sqlcgen.Queries) error {
		switch {
		case interruptedByShutdown:
			return q.CancelScanJob(context.WithoutCancel(ctx), jobID)
		case len(warnings) > 0:
			// Distinguishable, on the job row itself, from a walkErr abort --
			// this scan reaches COMPLETED (it did complete, cleanly), not
			// FAILED, but last_error still carries a note an operator can see
			// without cross-referencing server logs.
			return q.CompleteScanJobWithWarning(context.WithoutCancel(ctx), sqlcgen.CompleteScanJobWithWarningParams{
				ID:        jobID,
				LastError: sql.NullString{String: strings.Join(warnings, "; "), Valid: true},
			})
		default:
			return q.CompleteScanJob(context.WithoutCancel(ctx), jobID)
		}
	}); err != nil {
		log.Error("pipeline: terminalize scan job", "jobID", jobID, "cancelled", interruptedByShutdown, "sweepSkippedZeroFiles", sweep.skippedZeroFiles, "sweepWarningNeeded", sweep.warningNeeded, "err", err)
	}
	log.Info("pipeline: scan finished", "jobID", jobID, "seen", r.filesSeen.Load(), "failed", r.filesFailed.Load(),
		"cancelled", interruptedByShutdown, "inserted", total.Inserted, "touched", total.Touched,
		"versionCollisions", total.VersionCollisions, "moved", total.Moved, "edgesCreated", total.EdgesCreated, "duplicates", total.Duplicates,
		"metadataWritten", total.MetadataWritten, "promotedColumnsRefreshed", total.PromotedColumnsRefreshed,
		"differential", r.differential, "sweepTouched", r.touchBatch.total, "sweepSkippedZeroFiles", sweep.skippedZeroFiles,
		"sweepWarningNeeded", sweep.warningNeeded)
}

// finalizeFailedWalk terminalizes a job whose walk returned an error.
func finalizeFailedWalk(ctx context.Context, r *scanRun, walkErr error) {
	deps, log, jobID := r.deps, r.log, r.jobID
	if errors.Is(walkErr, context.Canceled) || r.interrupted.Load() {
		log.Info("pipeline: scan cancelled", "location", r.location.RootPath, "jobID", jobID)
		if err := deps.DB.InTx(context.WithoutCancel(ctx), func(q *sqlcgen.Queries) error {
			return q.CancelScanJob(context.WithoutCancel(ctx), jobID)
		}); err != nil {
			log.Error("pipeline: cancel scan job", "jobID", jobID, "err", err)
		}
		if deps.Nudge != nil {
			deps.Nudge()
		}
		return
	}
	log.Error("pipeline: walk failed", "location", r.location.RootPath, "err", walkErr)
	// A walk that failed partway means the sweep cannot know which nodes
	// were genuinely unseen vs. just not reached -- sweep never runs. The
	// job is failed in its own transaction, so it reaches a terminal state
	// barring a failure of the terminalizing write itself -- which only
	// happens when the DB is failing, and there is nothing else the scan
	// can do about it.
	if err := deps.DB.InTx(context.WithoutCancel(ctx), func(q *sqlcgen.Queries) error {
		return q.FailScanJob(context.WithoutCancel(ctx), sqlcgen.FailScanJobParams{ID: jobID, LastError: sql.NullString{String: walkErr.Error(), Valid: true}})
	}); err != nil {
		log.Error("pipeline: fail scan job", "jobID", jobID, "err", err)
	}
}
