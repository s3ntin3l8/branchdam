package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Sentinel errors of PurgeTrashedAsset.
var (
	// ErrAssetPurged: the node was permanently deleted; it cannot be
	// restored (restoreTrashedAssetTx) or purged again.
	ErrAssetPurged = errors.New("pipeline: asset was permanently deleted")
	// ErrPurgeReadOnly: the node's storage location is read-only, so its
	// bytes cannot be unlinked.
	ErrPurgeReadOnly = errors.New("pipeline: asset is on a read-only location; cannot delete permanently")
	// ErrPurgeFileChanged: the trashed node's bytes are still at its
	// original path (a Tier-3 trash is logical-only) but the file there is
	// not the one the node recorded, or a live node now owns that path.
	ErrPurgeFileChanged = errors.New("pipeline: the file at the asset's path changed since it was trashed; not deleting it")

	// ErrPurgeOnlyVerifiedCopy: the file is the only verified copy of a
	// pruned local-scratch file.
	ErrPurgeOnlyVerifiedCopy = errors.New("pipeline: asset is the only verified copy of a pruned file; not deleting it")

	// errPurgeUnresolvable marks a storage-location resolution failure in
	// planPurge so a companion on an unmounted/removed location can be purged
	// logically without blocking the parent's purge.
	errPurgeUnresolvable = errors.New("unresolvable storage location")
)

// PurgeResult reports what PurgeTrashedAsset removed.
type PurgeResult struct {
	Node sqlcgen.MediaNode
	// PurgedCompanions lists any cascaded companions purged alongside Node.
	PurgedCompanions []sqlcgen.MediaNode
	// Removed lists the paths unlinked from disk (empty when the bytes were
	// already gone or the location is virtual).
	Removed []string
	// Leftover lists paths still on disk after the node was recorded purged:
	// .trash/ copies whose unlink failed, a legacy-named .trash/ copy
	// (never unlinked by a purge), or a cascaded companion path on a
	// read-only/unresolvable location whose bytes were left untouched. The
	// node stays purged (it can no longer be restored); the files are logged
	// for an operator or retention.
	Leftover []string
}

// PurgeTrashedAsset permanently deletes a TRASHED node: it unlinks the
// node's bytes and records the node in node_purges, which hides it from
// every asset list and makes restore refuse it. The row itself stays
// (invariant 1). Cascaded companions (open trash_cascades row from this
// parent, still TRASHED) are purged with the parent and listed in
// PurgeResult.PurgedCompanions; cascaded exports still are not and stay
// trashed and restorable on their own.
//
// The bytes are the node's .trash/ copy (a legacy-named copy is left to
// the retention purge, see planPurge). A Tier-3
// master's trash is logical-only unless the review list moved it
// (WithArchiveMove), so its bytes are then still at the original path: that
// file is unlinked only when no
// live node owns the path and its size and mtime still match the node, so
// a file re-ingested or replaced there is never deleted
// (ErrPurgeFileChanged). For the parent node, a read-only location is
// refused before any disk access; a virtual one has no bytes. A cascaded
// companion whose location is read-only or unresolvable does not block
// the parent's purge: it is recorded purged logically (cascade closed)
// and its bytes on disk are left untouched. Every unlink goes through guard.
//
// Order (skill section 1: no file I/O held on the writer if avoidable):
// the .trash/ copies are found outside any transaction; a short writer
// transaction re-checks the node and records the purge (the claim); then
// the copies are unlinked. Once claimed no restore can bring a copy back
// (restore refuses purged nodes) and the scanner never walks .trash/, so
// unlinking after the commit is safe. The one exception is a Tier-3
// original: it sits at a live path the scanner and a restore both act on,
// so its re-check (live owner, size, mtime) and unlink run inside the
// claim, like trashAssetTx's own moves.
//
// A node whose bytes are the only verified copy of a pruned local-scratch
// file is refused (ErrPurgeOnlyVerifiedCopy), companions included.
func PurgeTrashedAsset(
	ctx context.Context,
	database *db.DB,
	guard *storage.Guard,
	log *slog.Logger,
	nodeID int64,
	purgedBy sql.NullInt64,
) (PurgeResult, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	var res PurgeResult
	node, err := database.Reader.GetMediaNodeByID(ctx, nodeID)
	if err != nil {
		return res, fmt.Errorf("load node %d: %w", nodeID, err)
	}
	res.Node = node
	if node.LifecycleState != "TRASHED" {
		return res, fmt.Errorf("%w (id=%d, state=%s)", ErrAssetNotTrashed, nodeID, node.LifecycleState)
	}
	plan, err := planPurge(guard, node)
	if err != nil {
		return res, err
	}

	type compPurgeTarget struct {
		node sqlcgen.MediaNode
		plan purgePlan
	}
	compPlans := make(map[int64]compPurgeTarget)
	companions, err := database.Reader.ListCompanionsOfNode(ctx, nodeID)
	if err != nil {
		return res, fmt.Errorf("list companions of node %d: %w", nodeID, err)
	}
	if len(companions) > 0 {
		openIDs, err := database.Reader.ListOpenTrashCascadeExports(ctx, nodeID)
		if err != nil {
			return res, fmt.Errorf("list open trash cascades for %d: %w", nodeID, err)
		}
		openSet := make(map[int64]bool, len(openIDs))
		for _, id := range openIDs {
			openSet[id] = true
		}
		for _, comp := range companions {
			if !openSet[comp.ID] || comp.LifecycleState != "TRASHED" {
				continue
			}
			purged, err := database.Reader.IsNodePurged(ctx, comp.ID)
			if err != nil {
				return res, fmt.Errorf("check purge record for companion %d: %w", comp.ID, err)
			}
			if purged {
				continue
			}
			cp, err := planPurge(guard, comp)
			if err != nil {
				switch {
				case errors.Is(err, ErrPurgeReadOnly):
					log.Warn("trash: companion location is read-only; purging logically only",
						"companionID", comp.ID, "path", comp.FilePath, "err", err)
					cp = purgePlan{leftovers: planReadOnlyLeftovers(guard, comp)}
				case errors.Is(err, errPurgeUnresolvable):
					log.Warn("trash: companion location is unresolvable; purging logically only",
						"companionID", comp.ID, "path", comp.FilePath, "err", err)
					cp = purgePlan{leftovers: []string{comp.FilePath}}
				default:
					return res, err
				}
			}
			compPlans[comp.ID] = compPurgeTarget{node: comp, plan: cp}
		}
	}

	var claimedCompanions []sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		res.Removed = nil
		claimedCompanions = nil
		cur, err := q.GetMediaNodeByID(ctx, nodeID)
		if err != nil {
			return fmt.Errorf("reload node %d: %w", nodeID, err)
		}
		if cur.LifecycleState != "TRASHED" {
			return fmt.Errorf("%w (id=%d, state=%s)", ErrAssetNotTrashed, nodeID, cur.LifecycleState)
		}
		if cur.FilePath != node.FilePath {
			return fmt.Errorf("%w: node %d moved to %s", ErrPurgeFileChanged, nodeID, cur.FilePath)
		}
		purged, err := q.IsNodePurged(ctx, nodeID)
		if err != nil {
			return fmt.Errorf("check purge record: %w", err)
		}
		if purged {
			return fmt.Errorf("%w (id=%d)", ErrAssetPurged, nodeID)
		}
		// Every guard runs before the first unlink: a rollback cannot bring
		// back a Tier-3 original.
		guarded := []int64{}
		if plan.original || len(plan.trashCopies) > 0 {
			guarded = append(guarded, nodeID)
		}
		for id, target := range compPlans {
			if target.plan.original || len(target.plan.trashCopies) > 0 {
				guarded = append(guarded, id)
			}
		}
		for _, id := range guarded {
			held, err := q.ListPrunedNodesHeldByCopy(ctx, id)
			if err != nil {
				return fmt.Errorf("check pruned copies of node %d: %w", id, err)
			}
			if len(held) > 0 {
				return fmt.Errorf("%w (id=%d, pruned=%v)", ErrPurgeOnlyVerifiedCopy, id, held)
			}
		}
		if plan.original {
			removed, err := unlinkTier3Original(ctx, q, guard, cur)
			if err != nil {
				return err
			}
			if removed {
				res.Removed = append(res.Removed, cur.FilePath)
			}
		}
		if err := q.RecordNodePurged(ctx, sqlcgen.RecordNodePurgedParams{NodeID: nodeID, PurgedByUserID: purgedBy}); err != nil {
			return err
		}

		curCompanions, err := q.ListCompanionsOfNode(ctx, nodeID)
		if err != nil {
			return fmt.Errorf("reload companions of node %d: %w", nodeID, err)
		}
		if len(curCompanions) > 0 {
			openIDs, err := q.ListOpenTrashCascadeExports(ctx, nodeID)
			if err != nil {
				return fmt.Errorf("reload open trash cascades for %d: %w", nodeID, err)
			}
			openSet := make(map[int64]bool, len(openIDs))
			for _, id := range openIDs {
				openSet[id] = true
			}
			for _, comp := range curCompanions {
				if !openSet[comp.ID] || comp.LifecycleState != "TRASHED" {
					continue
				}
				cPurged, err := q.IsNodePurged(ctx, comp.ID)
				if err != nil {
					return fmt.Errorf("check purge record for companion %d: %w", comp.ID, err)
				}
				if cPurged {
					continue
				}
				target, ok := compPlans[comp.ID]
				if !ok {
					return fmt.Errorf("%w: companion %d state changed during purge", ErrPurgeFileChanged, comp.ID)
				}
				if comp.FilePath != target.node.FilePath {
					return fmt.Errorf("%w: companion %d moved to %s", ErrPurgeFileChanged, comp.ID, comp.FilePath)
				}
				if target.plan.original {
					removed, err := unlinkTier3Original(ctx, q, guard, comp)
					if err != nil {
						return err
					}
					if removed {
						res.Removed = append(res.Removed, comp.FilePath)
					}
				}
				if err := q.RecordNodePurged(ctx, sqlcgen.RecordNodePurgedParams{NodeID: comp.ID, PurgedByUserID: purgedBy}); err != nil {
					return fmt.Errorf("record purge for companion %d: %w", comp.ID, err)
				}
				if err := q.CloseTrashCascadesForExport(ctx, comp.ID); err != nil {
					return fmt.Errorf("close trash cascade for companion %d: %w", comp.ID, err)
				}
				claimedCompanions = append(claimedCompanions, comp)
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	res.PurgedCompanions = claimedCompanions

	for _, p := range plan.trashCopies {
		if err := guard.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Error("trash: node purged but its .trash/ copy could not be removed; delete it by hand",
				"nodeID", nodeID, "path", p, "err", err)
			res.Leftover = append(res.Leftover, p)
			continue
		}
		res.Removed = append(res.Removed, p)
	}
	if plan.legacy != "" {
		log.Warn("trash: node purged; its legacy-named .trash/ copy is left for the retention purge (the name may be another node's)",
			"nodeID", nodeID, "path", plan.legacy)
		res.Leftover = append(res.Leftover, plan.legacy)
	}
	for _, comp := range claimedCompanions {
		cp := compPlans[comp.ID].plan
		for _, p := range cp.trashCopies {
			if err := guard.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Error("trash: companion purged but its .trash/ copy could not be removed; delete it by hand",
					"nodeID", comp.ID, "path", p, "err", err)
				res.Leftover = append(res.Leftover, p)
				continue
			}
			res.Removed = append(res.Removed, p)
		}
		if cp.legacy != "" {
			log.Warn("trash: companion purged; its legacy-named .trash/ copy is left for the retention purge (the name may be another node's)",
				"nodeID", comp.ID, "path", cp.legacy)
			res.Leftover = append(res.Leftover, cp.legacy)
		}
		res.Leftover = append(res.Leftover, cp.leftovers...)
	}
	for _, p := range res.Removed {
		log.Info("trash: permanently deleted", "nodeID", nodeID, "path", p)
	}
	return res, nil
}

// purgePlan is what PurgeTrashedAsset will unlink for one node.
type purgePlan struct {
	// trashCopies are the node's existing .trash/ copies, unlinked after
	// the claim commits.
	trashCopies []string
	// original: a Tier-3 logical-only trash; node.FilePath is unlinked
	// inside the claim.
	original bool
	// legacy is a legacy-named .trash/ copy that is never unlinked here
	// (see planPurge); it is reported in PurgeResult.Leftover.
	legacy string
	// leftovers are paths intentionally left untouched on disk (e.g. a
	// companion on a read-only or unresolvable location) and reported in
	// PurgeResult.Leftover once claimed.
	leftovers []string
}

// planReadOnlyLeftovers finds which on-disk copy (or copies) of a read-only
// companion exist so PurgeTrashedAsset can report the real leftover path(s)
// -- including .trash/ copies moved before the location was made read-only --
// without touching them.
func planReadOnlyLeftovers(guard *storage.Guard, node sqlcgen.MediaNode) []string {
	if guard == nil || node.FilePath == "" {
		return nil
	}
	loc, err := guard.Resolve(node.FilePath)
	if err != nil {
		return []string{node.FilePath}
	}
	rel, err := filepath.Rel(loc.RootPath, node.FilePath)
	if err != nil || !filepath.IsLocal(rel) {
		return []string{node.FilePath}
	}
	var trashCandidates []string
	current := trashPathFor(loc.RootPath, rel, node.NodeUuid)
	trashCandidates = append(trashCandidates, current)
	if legacy := legacyTrashPathFor(loc.RootPath, rel, node.NodeUuid); legacy != current {
		trashCandidates = append(trashCandidates, legacy)
	}

	var out []string
	for _, p := range trashCandidates {
		if _, statErr := os.Lstat(p); statErr == nil || !errors.Is(statErr, os.ErrNotExist) {
			out = append(out, p)
		}
	}
	if len(out) > 0 {
		return out
	}
	// No .trash/ copy exists (logical-only trash); report the original path if present.
	if _, statErr := os.Lstat(node.FilePath); statErr == nil || !errors.Is(statErr, os.ErrNotExist) {
		out = append(out, node.FilePath)
	}
	return out
}

// planPurge finds node's bytes on disk. No database access.
func planPurge(guard *storage.Guard, node sqlcgen.MediaNode) (purgePlan, error) {
	var plan purgePlan
	if guard == nil || node.FilePath == "" {
		return plan, nil
	}
	loc, err := guard.Resolve(node.FilePath)
	if err != nil {
		return plan, fmt.Errorf("resolve storage location for %s: %w: %w", node.FilePath, errPurgeUnresolvable, err)
	}
	if loc.IsVirtual {
		return plan, nil
	}
	if loc.ReadOnly {
		return plan, fmt.Errorf("%w (%s)", ErrPurgeReadOnly, loc.Name)
	}
	rel, err := filepath.Rel(loc.RootPath, node.FilePath)
	if err != nil || !filepath.IsLocal(rel) {
		return plan, fmt.Errorf("compute rel path for %s under %s: %w", node.FilePath, loc.RootPath, err)
	}

	current := trashPathFor(loc.RootPath, rel, node.NodeUuid)
	if info, err := os.Lstat(current); err == nil && info.Mode().IsRegular() {
		plan.trashCopies = append(plan.trashCopies, current)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return plan, fmt.Errorf("stat %s: %w", current, err)
	}
	// A copy under the legacy 8-char name (trashed before the full-uuid
	// naming) is never unlinked here: two nodes trashed in the same ~65s
	// window share that name, and nothing on disk tells whose it is (the
	// trash stamped its mtime). Restore may guess, because a wrong guess
	// only moves a file back; a purge would destroy another node's only
	// copy. The retention purge still ages such a copy by its mtime.
	legacy := legacyTrashPathFor(loc.RootPath, rel, node.NodeUuid)
	legacyExists := false
	if legacy != current {
		if _, err := os.Lstat(legacy); err == nil {
			legacyExists = true
			plan.legacy = legacy
		} else if !errors.Is(err, os.ErrNotExist) {
			return plan, fmt.Errorf("stat %s: %w", legacy, err)
		}
	}
	// Only a logical Tier-3 trash leaves the bytes at the original path. On any
	// other tier the trash moved them, so a file there now is someone
	// else's (put back by hand, not yet scanned) and is never touched.
	if len(plan.trashCopies) == 0 && !legacyExists && loc.Tier == "TIER3_MASTER_ARCHIVE" {
		if _, err := os.Lstat(node.FilePath); err == nil {
			plan.original = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return plan, fmt.Errorf("stat %s: %w", node.FilePath, err)
		}
	}
	return plan, nil
}

// unlinkTier3Original removes a Tier-3 logical-only trash's original file,
// on the writer (see PurgeTrashedAsset), after checking it is still the
// node's: a regular file with the node's size and mtime that no live node
// owns. Already gone is fine (removed=false).
func unlinkTier3Original(ctx context.Context, q *sqlcgen.Queries, guard *storage.Guard, node sqlcgen.MediaNode) (removed bool, err error) {
	if _, err := q.GetLiveNodeByPath(ctx, node.FilePath); err == nil {
		return false, fmt.Errorf("%w: a live asset owns %s", ErrPurgeFileChanged, node.FilePath)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("check live owner of %s: %w", node.FilePath, err)
	}
	info, err := os.Lstat(node.FilePath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", node.FilePath, err)
	}
	if !info.Mode().IsRegular() || info.Size() != node.SizeBytes || info.ModTime().Unix() != node.MtimeUnix {
		return false, fmt.Errorf("%w: %s", ErrPurgeFileChanged, node.FilePath)
	}
	if err := guard.Remove(node.FilePath); err != nil {
		return false, fmt.Errorf("remove %s: %w", node.FilePath, err)
	}
	return true, nil
}

// rootPresent reports whether a location root exists and holds something:
// an unmounted location is often an empty mountpoint.
func rootPresent(root string) bool {
	entries, err := os.ReadDir(root)
	return err == nil && len(entries) > 0
}

// trashCopyGone reports whether a TRASHED node's bytes are verifiably gone:
// no .trash/ copy under either name and nothing at the original path, on a
// writable, non-virtual location whose root is present (an unmounted
// location reads as empty and must not count).
func trashCopyGone(guard *storage.Guard, filePath, nodeUUID string, present func(root string) bool) bool {
	if guard == nil || filePath == "" || nodeUUID == "" {
		return false
	}
	loc, err := guard.Resolve(filePath)
	if err != nil || loc.IsVirtual || loc.ReadOnly || !present(loc.RootPath) {
		return false
	}
	rel, err := filepath.Rel(loc.RootPath, filePath)
	if err != nil || !filepath.IsLocal(rel) || strings.HasPrefix(rel, ".trash") {
		return false
	}
	for _, p := range []string{filePath, trashPathFor(loc.RootPath, rel, nodeUUID), legacyTrashPathFor(loc.RootPath, rel, nodeUUID)} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// ReconciledPurge is one node ReconcilePurgedTrash marked purged.
type ReconciledPurge struct {
	ID       int64
	NodeUUID string
	FilePath string
}

// ReconcilePurgedTrash marks purged every TRASHED, not yet purged node
// trashed before cutoff whose bytes are verifiably gone (trashCopyGone):
// the retention purge unlinked its .trash/ copy, or the file was removed
// by hand. Each node is re-checked on the writer (still TRASHED at the same
// path, not purged, trash time still before cutoff) before it is recorded,
// by the system (no user). onPurged, if set, gets the nodes marked in a
// pass (once, when any were) -- main uses it to audit them, drop their
// thumbnails and broadcast the change. Returns how many it marked.
func ReconcilePurgedTrash(database *db.DB, guard *storage.Guard, onPurged func(ctx context.Context, nodes []ReconciledPurge)) func(ctx context.Context, cutoff time.Time) (int, error) {
	return func(ctx context.Context, cutoff time.Time) (int, error) {
		cutoffUnix := sql.NullInt64{Int64: cutoff.Unix(), Valid: true}
		rows, err := database.Reader.ListExpiredUnpurgedTrashedNodes(ctx, cutoffUnix)
		if err != nil {
			return 0, fmt.Errorf("list expired trashed nodes: %w", err)
		}
		roots := map[string]bool{}
		present := func(root string) bool {
			ok, seen := roots[root]
			if !seen {
				ok = rootPresent(root)
				roots[root] = ok
			}
			return ok
		}
		var marked []ReconciledPurge
		defer func() {
			if len(marked) > 0 && onPurged != nil {
				onPurged(ctx, marked)
			}
		}()
		for _, r := range rows {
			if ctx.Err() != nil {
				return len(marked), ctx.Err()
			}
			if !trashCopyGone(guard, r.FilePath, r.NodeUuid, present) {
				continue
			}
			recorded := false
			err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				node, err := q.GetMediaNodeByID(ctx, r.ID)
				if err != nil {
					return err
				}
				if node.LifecycleState != "TRASHED" || node.FilePath != r.FilePath {
					return nil
				}
				if purged, err := q.IsNodePurged(ctx, r.ID); err != nil || purged {
					return err
				}
				tt, err := q.GetNodeTrashTime(ctx, r.ID)
				if err != nil {
					return err
				}
				if !tt.TrashedAt.Valid || tt.TrashedAt.Int64 >= cutoffUnix.Int64 {
					return nil // restored and trashed again since the listing
				}
				recorded = true
				return q.RecordNodePurged(ctx, sqlcgen.RecordNodePurgedParams{NodeID: r.ID})
			})
			if err != nil {
				return len(marked), fmt.Errorf("record purge of node %d: %w", r.ID, err)
			}
			if recorded {
				marked = append(marked, ReconciledPurge{ID: r.ID, NodeUUID: r.NodeUuid, FilePath: r.FilePath})
			}
		}
		return len(marked), nil
	}
}
