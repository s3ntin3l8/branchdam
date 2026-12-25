// Package pipeline — trash.go implements the shared TrashAssetQueueRemovals /
// RestoreTrashedAsset operations.
//
// The HTTP DELETE /api/v1/assets/{id} endpoint, the POST /api/v1/assets/{id}/trash
// endpoint, and the agent drainer's EVENT_NODE_DELETED handler all delegate
// here. The lifecycle_state is the durable record of "the bytes are no longer
// at this path"; the .trash/<rel> move is the on-disk manifestation.
//
// TRASHED vs MISSING:
//
//   - MISSING is set by the scan watcher when a file that was at this path
//     last_seen_at is not seen this scan. The bytes are still presumed to
//     exist somewhere; we just lost track of them.
//
//   - TRASHED is set by TrashAssetQueueRemovals. The bytes have been moved into
//     <storage_root>/.trash/<rel_path> (with a collision suffix if a prior
//     trashed copy of the same relative path already lives there) and the
//     row's lifecycle_state is recorded as TRASHED, with the trash time in
//     node_trash_times. A 30-day TTL pruner (internal/prune's TrashWorker,
//     aging copies by that recorded time) is responsible for the final
//     unlink; until then, the file is restorable.
//
// TRASHED vs ARCHIVED:
//
//   - ARCHIVED is a superseded version, set by version collisions (spec
//     Pillar 3), not by a user delete. ARCHIVED rows are reachable from
//     their successor's lineage view, when they have one.
//
//   - TRASHED is the user-initiated destructive delete. The bytes have been
//     moved off the original path. TRASHED rows are NOT reachable from any
//     other node's lineage (parent_alive in v_media_edges_resolved excludes
//     TRASHED alongside MISSING/ARCHIVED) and they have no successor.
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

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Sentinel errors callers translate into HTTP responses.
//
//	asset already in the target state (idempotent re-trash / re-restore)
//	HTTP 200 with {ok:true} is preferred over 4xx for these
//
//	ErrAssetNotTrashed  / ErrAssetNotArchived : node was not in a trashable/restorable state
//	ErrAssetTrashFileMissing : node is TRASHED but the .trash/ copy is gone (or was never moved -- e.g. virtual location)
//	ErrAssetHasSuperseded : node has a superseded_by row, cannot restore
//	ErrAssetPathCollision : another live node already occupies the restore target path
var (
	ErrAssetNotTrashed       = errors.New("pipeline: asset is not in TRASHED state")
	ErrAssetTrashFileMissing = errors.New("pipeline: asset is TRASHED but its file is missing from .trash/")
	ErrAssetHasSuperseded    = errors.New("pipeline: asset has been superseded; restore forbidden")
	ErrAssetPathCollision    = errors.New("pipeline: another live asset already occupies the restore target path")
	ErrAssetAlreadyExists    = errors.New("pipeline: original file and trash copy both exist; ambiguous restore")

	// errRestoreUnresolvable marks a storage-location resolution failure in
	// restoreFromTrash so restoreLinkedExports can tolerate a cascaded
	// export/companion whose location no longer resolves (matching the
	// logical-only trash fallback), without swallowing other restore errors.
	errRestoreUnresolvable = errors.New("unresolvable storage location")

	// ErrCascadeRestoreFailed marks a failure while restoring a master's
	// linked exports, which happens AFTER the master itself was restored in
	// the same transaction. The error also wraps the nested cause (so the web
	// route still maps a collision to 409), which means a caller that treats
	// the pre-check sentinels (ErrAssetAlreadyExists, ...) as an
	// acknowledged "ignored" outcome must test this sentinel FIRST: the
	// restore is partially applied and the transaction must roll back.
	ErrCascadeRestoreFailed = errors.New("pipeline: restoring linked exports failed")
)

// TrashAssetQueueRemovals moves the master file to <root>/.trash/<rel_path>, marks the node
// TRASHED, and (when keepExports is false) moves the files of linked Tier-2
// exports -- reviewed (AUTO_ACCEPTED or CONFIRMED) FINAL_EXPORT or
// immich_export edges only, never a frame set's camera-rendered result (unless
// a person created the edge with resolver "manual") -- into .trash/ and
// marks their nodes TRASHED too. When keepExports is true, only the master
// moves -- Tier-2 exports stay ACTIVE on disk so the cloud gallery is not
// disturbed.
//
// Returns the post-trash MediaNode (with lifecycle_state = 'TRASHED'). Idempotent
// for already-TRASHED nodes (returns the existing row without touching disk).
//
// Caller owns the audit write -- pipeline does not write to the
// actor_audit log; the HTTP layer (and the agent drainer) own that so each
// caller can attach its own caller-specific context (principal, agent id).
//
// When removeFromDevices is true, a device removal is also queued for every
// node this call trashed (the master, cascaded exports and companions), in the
// same writer transaction as the trash. A node that was already TRASHED queues
// nothing.
func TrashAssetQueueRemovals(
	ctx context.Context,
	database *db.DB,
	guard *storage.Guard,
	log *slog.Logger,
	nodeID int64,
	keepExports bool,
	removeFromDevices bool,
) (sqlcgen.MediaNode, error) {
	var node sqlcgen.MediaNode
	ml := &moveLog{}
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var innerErr error
		node, innerErr = trashAssetTx(ctx, q, guard, log, nodeID, keepExports, trashOptions{}, ml)
		if innerErr != nil {
			return innerErr
		}
		if removeFromDevices {
			return QueueDeviceRemovalsTx(ctx, q, ml.trashed)
		}
		return nil
	})
	if err != nil {
		// The tx rolled back (a later step failed, or the commit itself
		// did): put every moved file back so DB and disk agree again.
		ml.undo(guard, log)
	}
	return node, err
}

// TrashOption changes how one trash treats the files.
type TrashOption func(*trashOptions)

type trashOptions struct{ archiveMove bool }

// WithArchiveMove moves the files of a writable Tier-3 archive into its
// .trash/ too, so the retention purge later deletes them. Without it an
// archive trash is logical only. The one caller is the review list's
// confirmed "move to trash" (docs/curation.md 6.5): never pass it for a
// single-asset, bulk, device or automatic trash. A read-only location stays
// logical either way.
func WithArchiveMove() TrashOption {
	return func(o *trashOptions) { o.archiveMove = true }
}

// keepsBytes reports whether a trash leaves a file on loc where it is.
func (o trashOptions) keepsBytes(loc storage.Location) bool {
	return loc.ReadOnly || (loc.Tier == "TIER3_MASTER_ARCHIVE" && !o.archiveMove)
}

// TrashAssetTx is the inner transactional body of TrashAssetQueueRemovals, extracted so
// callers already inside a transaction (the agent drainer's applyNodeDeleted
// runs inside ProcessPending's InTx) can avoid the nested-tx deadlock that
// would otherwise happen against db.DB's single-connection writer pool
// (Invariant 2).
func TrashAssetTx(
	ctx context.Context,
	q *sqlcgen.Queries,
	guard *storage.Guard,
	log *slog.Logger,
	nodeID int64,
	keepExports bool,
	opts ...TrashOption,
) (sqlcgen.MediaNode, error) {
	// Without a caller-supplied MoveLog (WithMoveLog) this owns its own and
	// undoes it when ITS steps fail. With one, the caller undoes it when its
	// enclosing transaction fails -- including AFTER this returned nil (a
	// later step or the commit failing), which this cannot see.
	// TrashAssetQueueRemovals does NOT go through here -- it calls trashAssetTx directly.
	ml, owned := moveLogFrom(ctx)
	var o trashOptions
	for _, opt := range opts {
		opt(&o)
	}
	node, err := trashAssetTx(ctx, q, guard, log, nodeID, keepExports, o, ml)
	if err != nil && owned {
		ml.undo(guard, log)
	}
	return node, err
}

func trashAssetTx(
	ctx context.Context,
	q *sqlcgen.Queries,
	guard *storage.Guard,
	log *slog.Logger,
	nodeID int64,
	keepExports bool,
	opts trashOptions,
	ml *moveLog,
) (sqlcgen.MediaNode, error) {
	loaded, err := q.GetMediaNodeByID(ctx, nodeID)
	if err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("load node %d: %w", nodeID, err)
	}
	if loaded.LifecycleState == "TRASHED" {
		return loaded, nil
	}
	if loaded.LifecycleState == "ARCHIVED" {
		return sqlcgen.MediaNode{}, fmt.Errorf("%w: cannot trash an ARCHIVED asset (id=%d); restore first", ErrAssetNotTrashed, nodeID)
	}

	if guard != nil && loaded.FilePath != "" {
		loc, resolveErr := guard.Resolve(loaded.FilePath)
		if resolveErr != nil {
			return sqlcgen.MediaNode{}, fmt.Errorf("resolve storage location for %s: %w", loaded.FilePath, resolveErr)
		}
		switch {
		case loc.IsVirtual:
			// Virtual locations have no bytes on disk to move. The TRASHED
			// state still records intent; the file path is just a
			// bookkeeping row.
		case opts.keepsBytes(loc):
			// Tier 3 master archives (unless WithArchiveMove) and read-only
			// tiers must NEVER be physically written to by a "trash" (AGENTS.md
			// invariant 3: Tier 3 IS writable by default -- for
			// server-governed ingest -- so a Tier-3 trash is a logical-only
			// operation: the row is marked TRASHED so it disappears from
			// listings, but the bytes stay on disk untouched). The original
			// PR #315 behavior was to mark the row MISSING; the TRASHED state
			// is its explicit-successor per the EVENT_NODE_DELETED → TRASHED
			// mapping.
			log.Warn("trash: skipping physical move for read-only/tier3 master; row marked TRASHED logically only",
				"nodeID", loaded.ID, "tier", loc.Tier, "path", loaded.FilePath)
		default:
			if err := moveToTrashLogged(guard, loc.RootPath, loaded.FilePath, loaded.NodeUuid, log, ml); err != nil {
				return sqlcgen.MediaNode{}, fmt.Errorf("move to trash: %w", err)
			}
		}
	}

	trashedAt := clock.Unix()

	if !keepExports {
		if err := purgeLinkedExports(ctx, q, guard, log, loaded, trashedAt, ml); err != nil {
			return sqlcgen.MediaNode{}, fmt.Errorf("purge linked exports: %w", err)
		}
	}

	if err := trashLinkedCompanions(ctx, q, guard, log, loaded.ID, trashedAt, opts, ml); err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("trash linked companions: %w", err)
	}

	if err := markTrashedAt(ctx, q, loaded.ID, trashedAt, ml); err != nil {
		return sqlcgen.MediaNode{}, err
	}

	if err := q.DeleteRemoteSyncStateForNode(ctx, loaded.ID); err != nil {
		log.Warn("delete remote sync state on trash", "nodeID", loaded.ID, "err", err)
	}

	if !keepExports {
		if err := purgeRemoteSyncStateForLinkedExports(ctx, q, loaded); err != nil {
			log.Warn("delete remote sync state for linked exports", "nodeID", loaded.ID, "err", err)
		}
	}

	updated, err := q.GetMediaNodeByID(ctx, loaded.ID)
	if err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("reload node %d: %w", loaded.ID, err)
	}
	return updated, nil
}

// RestoreTrashedAsset moves the file back from .trash/<rel> to the original
// path, sets lifecycle_state back to ACTIVE, and restores the linked exports
// that this node's own keepExports=false TrashAssetQueueRemovals call cascaded into the
// trash (recorded in trash_cascades). Exports trashed independently stay
// trashed.
//
// Idempotent for already-ACTIVE nodes (returns the existing row). Returns
// ErrAssetNotTrashed / ErrAssetTrashFileMissing / ErrAssetHasSuperseded /
// ErrAssetPathCollision for the respective failure modes.
func RestoreTrashedAsset(
	ctx context.Context,
	database *db.DB,
	guard *storage.Guard,
	log *slog.Logger,
	nodeID int64,
) (sqlcgen.MediaNode, error) {
	var node sqlcgen.MediaNode
	// A rolled-back tx (a later DB step, or the commit) must also put the
	// restored file back into .trash/, or the row stays TRASHED with its
	// bytes at the original path.
	ml := &moveLog{}
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var innerErr error
		node, innerErr = restoreTrashedAssetTx(ctx, q, guard, log, nodeID, ml)
		return innerErr
	})
	if err != nil {
		ml.undo(guard, log)
	}
	return node, err
}

// RestoreTrashedAssetTx is the inner transactional body of RestoreTrashedAsset.
// See TrashAssetTx's doc comment for why this exists.
//
// A caller that attaches a MoveLog via WithMoveLog owns undoing it when ITS
// enclosing transaction fails; otherwise this undoes its own moves on error.
func RestoreTrashedAssetTx(
	ctx context.Context,
	q *sqlcgen.Queries,
	guard *storage.Guard,
	log *slog.Logger,
	nodeID int64,
) (sqlcgen.MediaNode, error) {
	ml, owned := moveLogFrom(ctx)
	node, err := restoreTrashedAssetTx(ctx, q, guard, log, nodeID, ml)
	if err != nil && owned {
		ml.undo(guard, log)
	}
	return node, err
}

func restoreTrashedAssetTx(
	ctx context.Context,
	q *sqlcgen.Queries,
	guard *storage.Guard,
	log *slog.Logger,
	nodeID int64,
	ml *moveLog,
) (sqlcgen.MediaNode, error) {
	loaded, err := q.GetMediaNodeByID(ctx, nodeID)
	if err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("load node %d: %w", nodeID, err)
	}
	if loaded.LifecycleState != "TRASHED" {
		return sqlcgen.MediaNode{}, fmt.Errorf("%w: node %d lifecycle_state=%s", ErrAssetNotTrashed, nodeID, loaded.LifecycleState)
	}

	if purged, err := q.IsNodePurged(ctx, nodeID); err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("check purge record: %w", err)
	} else if purged {
		return sqlcgen.MediaNode{}, fmt.Errorf("%w (id=%d)", ErrAssetPurged, nodeID)
	}

	if loaded.SupersededBy.Valid && loaded.SupersededBy.Int64 != 0 {
		return sqlcgen.MediaNode{}, fmt.Errorf("%w: node %d superseded by %d", ErrAssetHasSuperseded, nodeID, loaded.SupersededBy.Int64)
	}

	live, err := q.GetLiveNodeByPath(ctx, loaded.FilePath)
	if err == nil && live.ID != nodeID {
		return sqlcgen.MediaNode{}, fmt.Errorf("%w: node %d already occupies %s", ErrAssetPathCollision, live.ID, loaded.FilePath)
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.MediaNode{}, fmt.Errorf("check live node by path: %w", err)
	}

	if guard != nil && loaded.FilePath != "" {
		if err := restoreFromTrash(guard, loaded.FilePath, loaded.NodeUuid, log, ml); err != nil {
			return sqlcgen.MediaNode{}, err
		}
	}

	if err := markUntrashed(ctx, q, loaded.ID); err != nil {
		return sqlcgen.MediaNode{}, err
	}
	// The device has not removed its copy yet (or never will): drop the
	// removals still waiting for it.
	if err := q.CancelPendingRemovalsForNode(ctx, loaded.ID); err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("cancel pending device removals: %w", err)
	}
	// If this node was itself cascade-trashed as some master's export, it
	// is back now: close that cascade so the master's later restore cannot
	// resurrect a subsequent, independent trash of this node.
	if err := q.CloseTrashCascadesForExport(ctx, loaded.ID); err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("close trash cascade: %w", err)
	}

	if err := restoreLinkedExports(ctx, q, guard, log, loaded.ID, ml); err != nil {
		// Both sentinels stay addressable: callers that map the cause
		// (the web route's 409) and callers that must tell a late
		// cascade failure from a pre-check one (the agent drainer).
		return sqlcgen.MediaNode{}, fmt.Errorf("%w: %w", ErrCascadeRestoreFailed, err)
	}

	updated, err := q.GetMediaNodeByID(ctx, loaded.ID)
	if err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("reload node %d: %w", loaded.ID, err)
	}
	return updated, nil
}

// markTrashedAt flips nodeID to TRASHED and records trashedAt in
// node_trash_times, in the caller's transaction. Passing the same trashedAt
// for a parent and its cascaded companions/exports guarantees they expire in
// the same retention purge pass.
func markTrashedAt(ctx context.Context, q *sqlcgen.Queries, nodeID, trashedAt int64, ml *moveLog) error {
	if err := q.MarkNodeTrashed(ctx, nodeID); err != nil {
		return fmt.Errorf("mark node trashed: %w", err)
	}
	if err := q.RecordNodeTrashedAt(ctx, sqlcgen.RecordNodeTrashedAtParams{
		NodeID:    nodeID,
		TrashedAt: sql.NullInt64{Int64: trashedAt, Valid: true},
	}); err != nil {
		return fmt.Errorf("record trash time: %w", err)
	}
	ml.recordTrashed(nodeID)
	// The publish reconciler removes the copy of a trashed file.
	return dirty.MarkTx(ctx, q, nodeID)
}

// markUntrashed is markTrashedAt's inverse: ACTIVE again, trash time cleared.
func markUntrashed(ctx context.Context, q *sqlcgen.Queries, nodeID int64) error {
	if err := q.UntrashNode(ctx, nodeID); err != nil {
		return fmt.Errorf("untrash node: %w", err)
	}
	if err := q.ClearNodeTrashed(ctx, nodeID); err != nil {
		return fmt.Errorf("clear trash time: %w", err)
	}
	return dirty.MarkTx(ctx, q, nodeID)
}

// TrashTimeLookup returns the purge worker's view of the DB
// (prune.TrashTimeFunc): when the .trash/ copy at path, inside the
// storage location rooted at locRoot, was trashed. The owning node is
// found by the full node_uuid moveToTrashLogged embeds in the copy's name and
// must be TRASHED now, have a recorded trash time, and map back to exactly
// this path via trashPathFor. Anything else -- legacy 8-char names, a
// restored or rebased node, a file nobody owns -- reports known=false and
// the worker falls back to the file's mtime. Each such fallback is logged
// at DEBUG (path, the node_uuid parsed from the name if any, and why), so a
// copy purged by mtime instead of by its recorded trash time can be traced.
// A nil log discards.
func TrashTimeLookup(database *db.DB, log *slog.Logger) func(ctx context.Context, locRoot, path string) (time.Time, bool, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return func(ctx context.Context, locRoot, path string) (time.Time, bool, error) {
		row, nodeUUID, reason, err := trashCopyOwner(ctx, database, locRoot, path)
		if err != nil {
			return time.Time{}, false, err
		}
		if reason != "" {
			log.DebugContext(ctx, "trash purge: no recorded trash time for .trash/ copy, aging it by mtime",
				"path", path, "nodeUuid", nodeUUID, "reason", reason)
			return time.Time{}, false, nil
		}
		return time.Unix(row.TrashedAt.Int64, 0).UTC(), true, nil
	}
}

// TrashHoldLookup is the retention purge's guard (prune.TrashHoldFunc): a
// non-empty reason means the .trash/ copy at path is the only verified copy of
// a pruned local-scratch file and must not be deleted.
func TrashHoldLookup(database *db.DB) func(ctx context.Context, locRoot, path string) (string, error) {
	return func(ctx context.Context, locRoot, path string) (string, error) {
		row, _, unowned, err := trashCopyOwner(ctx, database, locRoot, path)
		if err != nil || unowned != "" {
			return "", err
		}
		held, err := database.Reader.ListPrunedNodesHeldByCopy(ctx, row.ID)
		if err != nil {
			return "", fmt.Errorf("check pruned copies of node %d: %w", row.ID, err)
		}
		if len(held) == 0 {
			return "", nil
		}
		return fmt.Sprintf("node %d is the only verified copy of pruned node(s) %v", row.ID, held), nil
	}
}

// trashCopyOwner finds the TRASHED node whose .trash/ copy path is. A
// non-empty unowned says why there is none.
func trashCopyOwner(ctx context.Context, database *db.DB, locRoot, path string) (row sqlcgen.GetTrashedNodeTrashTimeRow, nodeUUID, unowned string, err error) {
	nodeUUID, ok := nodeUUIDFromTrashName(path)
	if !ok {
		return row, "", "no node_uuid in file name", nil
	}
	row, err = database.Reader.GetTrashedNodeTrashTime(ctx, nodeUUID)
	if errors.Is(err, sql.ErrNoRows) {
		return row, nodeUUID, "no TRASHED node with a recorded trash time", nil
	}
	if err != nil {
		return row, nodeUUID, "", fmt.Errorf("look up trash time for %s: %w", nodeUUID, err)
	}
	rel, err := filepath.Rel(locRoot, row.FilePath)
	if err != nil || !filepath.IsLocal(rel) || trashPathFor(locRoot, rel, nodeUUID) != filepath.Clean(path) {
		return row, nodeUUID, "node's trash path is not this file", nil //nolint:nilerr // a path outside locRoot is just not this node's copy
	}
	return row, nodeUUID, "", nil
}

// nodeUUIDFromTrashName extracts the node_uuid trashPathFor embeds in a
// .trash/ file name: <stem>.<uuid><ext>, or <name>.<uuid> for a file with
// no extension (whose uuid then reads as the extension).
func nodeUUIDFromTrashName(path string) (string, bool) {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	if id := strings.TrimPrefix(ext, "."); isUUID(id) {
		return id, true
	}
	stem := strings.TrimSuffix(base, ext)
	const n = 36 // canonical UUID length
	if len(stem) <= n || stem[len(stem)-n-1] != '.' {
		return "", false
	}
	if id := stem[len(stem)-n:]; isUUID(id) {
		return id, true
	}
	return "", false
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

// trashPathFor returns the .trash/ location for a node's copy of relPath:
// <root>/.trash/<stem>.<nodeUUID><ext>. The FULL uuid is embedded: the first
// 8 hex chars of a UUIDv7 are the top of its millisecond timestamp (a ~65s
// bucket), so two nodes trashing the same rel_path within that window used
// to get the same name and the second os.Rename silently clobbered the first.
func trashPathFor(rootPath, relPath, nodeUUID string) string {
	ext := filepath.Ext(relPath)
	return filepath.Join(rootPath, ".trash", strings.TrimSuffix(relPath, ext)+"."+nodeUUID+ext)
}

// legacyTrashPathFor is the pre-fix 8-char-suffix name. Files already in
// .trash/ were written with it, so restore still honours it as a fallback.
func legacyTrashPathFor(rootPath, relPath, nodeUUID string) string {
	short := nodeUUID
	if len(short) > 8 {
		short = short[:8]
	}
	ext := filepath.Ext(relPath)
	return filepath.Join(rootPath, ".trash", strings.TrimSuffix(relPath, ext)+"."+short+ext)
}

// MoveLog is the exported handle for a caller that runs TrashAssetTx /
// RestoreTrashedAssetTx inside its own transaction and must undo the file
// moves if that transaction rolls back.
type MoveLog = moveLog

type moveLogKey struct{}

// WithMoveLog returns ctx carrying a fresh MoveLog. Pass it to TrashAssetTx /
// RestoreTrashedAssetTx, and call Undo on the returned log if the enclosing
// transaction fails.
func WithMoveLog(ctx context.Context) (context.Context, *MoveLog) {
	ml := &moveLog{}
	return context.WithValue(ctx, moveLogKey{}, ml), ml
}

// Trashed lists the nodes recorded as flipped to TRASHED, for
// QueueDeviceRemovalsTx.
func (m *moveLog) Trashed() []int64 { return m.trashed }

// DryRun stops the trashes that use this log from touching any file. The
// caller must roll its transaction back.
func (m *moveLog) DryRun() { m.dryRun = true }

// Undo renames every recorded move back (newest first, best effort).
func (m *moveLog) Undo(guard *storage.Guard, log *slog.Logger) { m.undo(guard, log) }

// moveLogFrom returns the caller-supplied log, or a fresh one this call owns
// (owned == true => this call is responsible for undoing it on failure).
func moveLogFrom(ctx context.Context) (ml *moveLog, owned bool) {
	if v, ok := ctx.Value(moveLogKey{}).(*moveLog); ok && v != nil {
		return v, false
	}
	return &moveLog{}, true
}

// moveLog records the file moves a trash operation has made so they can be
// undone if the surrounding DB transaction fails: the moves are real
// filesystem renames, but a rollback only reverts rows. Without this a
// failed trash left the node ACTIVE in the DB with its file sitting in
// .trash/ (later marked MISSING by the sweeper).
type moveLog struct {
	moves []trashMove
	// trashed lists every node this call flipped to TRASHED (the master,
	// cascaded exports and companions), for QueueDeviceRemovalsTx.
	trashed []int64
	// dryRun makes a trash record what it would flip without moving a file;
	// the caller rolls its transaction back.
	dryRun bool
	// ops is the test seam of the no-clobber moves back; the zero value uses
	// the Guard's methods.
	ops storage.MoveOps
}

func (m *moveLog) recordTrashed(nodeID int64) {
	if m != nil {
		m.trashed = append(m.trashed, nodeID)
	}
}

type trashMove struct{ from, to string }

// moveOps is nil-safe: a restore without a log uses the Guard's methods.
func (m *moveLog) moveOps() storage.MoveOps {
	if m == nil {
		return storage.MoveOps{}
	}
	return m.ops
}

func (m *moveLog) record(from, to string) {
	if m != nil {
		m.moves = append(m.moves, trashMove{from: from, to: to})
	}
}

// undo renames every recorded move back, newest first, best effort. It never
// overwrites: a file that has since appeared at the old path is kept, and the
// moved copy stays where the move put it.
func (m *moveLog) undo(guard *storage.Guard, log *slog.Logger) {
	if m == nil {
		return
	}
	for i := len(m.moves) - 1; i >= 0; i-- {
		mv := m.moves[i]
		if err := guard.MoveNoReplace(mv.to, mv.from, log, m.ops); err != nil {
			log.Error("trash: failed to undo file move after rollback; file remains at its moved path",
				"from", mv.to, "to", mv.from, "err", err)
		}
	}
	m.moves = nil
}

// moveToTrashLogged moves filePath to <rootPath>/.trash/<rel_path>.<nodeUUID>.<ext>,
// creating the .trash/ directory tree as needed. The nodeUUID is embedded in
// the filename so each trashed node's bytes are uniquely identifiable on disk
// without consulting the DB -- critical for the collision case where the same
// rel_path has been trashed twice for two different node_uuids (Hermes
// review, trash.go:333 in the original implementation).
//
// If the source file is missing on disk, this logs a warning and returns nil --
// the DB row's TRASHED state is still the durable record of intent; the user
// (or an upstream sync) may have already moved the file. Refusing the trash
// in that case would leave the row in an ACTIVE/MISSING limbo forever.
//
// A move is recorded in ml (may be nil) so a failed transaction can put the
// file back.
func moveToTrashLogged(guard *storage.Guard, rootPath, filePath, nodeUUID string, log *slog.Logger, ml *moveLog) error {
	relPath, err := filepath.Rel(rootPath, filePath)
	if err != nil || strings.HasPrefix(relPath, "..") {
		return fmt.Errorf("compute rel path for %s under %s: %w", filePath, rootPath, err)
	}
	if nodeUUID == "" {
		return fmt.Errorf("moveToTrashLogged requires a non-empty nodeUUID for filename-uniqueness")
	}
	if ml != nil && ml.dryRun {
		return nil
	}
	// Embed the node_uuid in the trash filename so the same rel_path can
	// be trashed by N nodes with N distinct, recoverable copies.
	trashPath := trashPathFor(rootPath, relPath, nodeUUID)
	// Stat before making .trash/: on an unmounted location the source reads
	// as missing, and a directory made in the empty mountpoint would let the
	// purge's reconcile pass take the location for mounted.
	if _, statErr := os.Stat(filePath); statErr != nil {
		if os.IsNotExist(statErr) {
			log.Warn("trash: source file already missing on disk, marking TRASHED anyway", "path", filePath)
			return nil
		}
		return fmt.Errorf("stat source %s: %w", filePath, statErr)
	}
	if err := guard.MkdirAll(filepath.Dir(trashPath), 0o755); err != nil {
		return fmt.Errorf("mkdir .trash parent: %w", err)
	}
	if err := guard.Rename(filePath, trashPath); err != nil {
		return fmt.Errorf("rename %s -> %s: %w", filePath, trashPath, err)
	}
	ml.record(filePath, trashPath)
	// The retention clock is node_trash_times.trashed_at (markTrashed),
	// not this mtime. Stamping it still keeps the purge's mtime fallback
	// -- for copies no TRASHED node owns -- counting from the move, so a
	// failure here is only worth a warning.
	now := clock.Now().UTC()
	if chErr := guard.Chtimes(trashPath, now, now); chErr != nil {
		log.Warn("stamp trash mtime", "path", trashPath, "err", chErr)
	}
	return nil
}

// restoreFromTrash moves a trashed file back to its original path. The trash
// filename is deterministic given (rel_path, node_uuid) (see moveToTrashLogged), so
// we can compute the exact .trash path without scanning. Returns
// ErrAssetTrashFileMissing if no .trash copy can be found (TTL expired and
// the pruner already removed it).
//
// Three terminal cases:
//   - original path missing, trash copy present: rename trash -> original.
//     This is the normal restore.
//   - original path present, no trash copy: the trashed node was logical-only
//     (Tier 3 master archive or read-only tier -- bytes never moved). The
//     row's TRASHED state was the user-visible signal; nothing to do on
//     disk. Silent no-op, log info.
//   - original path present AND trash copy present: ambiguous -- a re-ingest
//     or manual copy may have placed new bytes at the original path while a
//     trash copy still exists. Returning ErrAssetAlreadyExists forces the
//     caller (HTTP layer / drainer) to surface the conflict to the user
//     instead of silently overwriting one copy with the other. Same shape
//     as the live-path collision check earlier in the restore pipeline.
//
// A file that appears at the original path after the stats is not overwritten
// either: the move itself refuses (storage.Guard.MoveNoReplace) with the same error.
func restoreFromTrash(guard *storage.Guard, filePath, nodeUUID string, log *slog.Logger, ml *moveLog) error {
	loc, err := guard.Resolve(filePath)
	if err != nil {
		return fmt.Errorf("resolve %s: %w: %w", filePath, errRestoreUnresolvable, err)
	}
	if loc.IsVirtual {
		return nil
	}
	if nodeUUID == "" {
		return fmt.Errorf("restoreFromTrash requires a non-empty nodeUUID")
	}
	relPath, err := filepath.Rel(loc.RootPath, filePath)
	if err != nil || strings.HasPrefix(relPath, "..") {
		return fmt.Errorf("compute rel path for %s under %s: %w", filePath, loc.RootPath, err)
	}

	trashPath := trashPathFor(loc.RootPath, relPath, nodeUUID)
	if _, statErr := os.Stat(trashPath); os.IsNotExist(statErr) {
		// Copies trashed before the full-uuid naming change.
		if legacy := legacyTrashPathFor(loc.RootPath, relPath, nodeUUID); legacy != trashPath {
			if _, lerr := os.Stat(legacy); lerr == nil {
				trashPath = legacy
			}
		}
	}

	originalExists := false
	if _, statErr := os.Stat(filePath); statErr == nil {
		originalExists = true
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("stat original %s: %w", filePath, statErr)
	}

	trashExists := false
	if _, err := os.Stat(trashPath); err == nil {
		trashExists = true
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", trashPath, err)
	}

	switch {
	case !originalExists && trashExists:
		// Normal restore: rename .trash/<rel>.<uuid>.<ext> -> <rel>.<ext>.
		if err := guard.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
			return fmt.Errorf("mkdir restore parent: %w", err)
		}
		if err := guard.MoveNoReplace(trashPath, filePath, log, ml.moveOps()); err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%w: a file appeared at %s during restore; trash copy %s kept: %w", ErrAssetAlreadyExists, filePath, trashPath, err)
			}
			return fmt.Errorf("rename %s -> %s: %w", trashPath, filePath, err)
		}
		ml.record(trashPath, filePath)
		log.Info("restored from trash", "from", trashPath, "to", filePath)
		return nil

	case originalExists && !trashExists:
		// Logical-only trash (Tier 3 / read-only / virtual tier): the bytes
		// never moved because they were protected. The DB row was marked
		// TRASHED as a user-visible signal; nothing to do on disk.
		log.Info("restore: file already at original path (logical-only trash); no disk move needed",
			"path", filePath)
		return nil

	case !originalExists && !trashExists:
		return fmt.Errorf("%w: %s", ErrAssetTrashFileMissing, trashPath)

	default:
		// originalExists && trashExists: ambiguous. Refuse to silently
		// clobber either copy. Caller decides what to do.
		return fmt.Errorf("%w: original path %s and trash copy %s both exist; refusing to silently clobber", ErrAssetAlreadyExists, filePath, trashPath)
	}
}

// isCascadeExportEdge reports whether a master's trash may cascade over edge:
// a FINAL_EXPORT or immich_export edge that is AUTO_ACCEPTED or CONFIRMED.
// A frame_set_result edge never cascades, even once confirmed: it points at a
// timelapse or panorama the camera rendered itself, an original that cannot be
// exported again. Callers also check isFrameSetResultExport so a non-manual
// FINAL_EXPORT written by another resolver (such as heuristic_spatial_temporal)
// to a set's rendered result does not cascade either. NEEDS_REVIEW is an
// unreviewed guess and REJECTED is a human saying "not linked"; trashing a
// file the user never agreed belongs to the master is data loss, so both are
// skipped. ListEdgesBySource already drops inactive edges.
func isCascadeExportEdge(edge sqlcgen.MediaEdge) bool {
	if edge.Resolver == (graph.FrameSetResultResolver{}).Name() {
		return false
	}
	if edge.RelationshipType != "FINAL_EXPORT" && edge.Resolver != "immich_export" {
		return false
	}
	return edge.ReviewState == "AUTO_ACCEPTED" || edge.ReviewState == "CONFIRMED"
}

// isFrameSetResultExport reports whether edge points to a camera-rendered
// result of parent's frame set, even when another automated resolver (such as
// heuristic_spatial_temporal) wrote the FINAL_EXPORT row. Manual and
// immich_export edges are never treated as set results.
func isFrameSetResultExport(ctx context.Context, q *sqlcgen.Queries, parent sqlcgen.MediaNode, edge sqlcgen.MediaEdge, exp sqlcgen.MediaNode) (bool, error) {
	if edge.RelationshipType != "FINAL_EXPORT" || edge.Resolver == "manual" || edge.Resolver == "immich_export" {
		return false, nil
	}
	return graph.IsFrameSetResult(ctx, q, parent, exp)
}

// purgeLinkedExports moves the files for every Tier-2 export node linked to
// the master via a reviewed FINAL_EXPORT or immich_export edge (see
// isCascadeExportEdge and isFrameSetResultExport) into .trash/ and marks those
// nodes TRASHED. The caller
// runs MarkNodeTrashed on the master AFTER this returns. Each export trashed
// here is recorded in trash_cascades against the master, so restoring the
// master brings back exactly these exports (restoreLinkedExports) and not
// ones the user trashed on their own.
//
// Note: this runs inside the same transaction as the master's MarkNodeTrashed
// call. If a linked export's file is in a read-only tier (Immich's exports
// can be on TIER2_EXPORTS which is read-write per the storage policy), the
// guard refuses the Remove and the transaction rolls back.
func purgeLinkedExports(ctx context.Context, q *sqlcgen.Queries, guard *storage.Guard, log *slog.Logger, parent sqlcgen.MediaNode, trashedAt int64, ml *moveLog) error {
	edges, err := q.ListEdgesBySource(ctx, parent.ID)
	if err != nil {
		return fmt.Errorf("list edges by source: %w", err)
	}
	for _, edge := range edges {
		if !isCascadeExportEdge(edge) {
			continue
		}
		exp, err := q.GetMediaNodeByID(ctx, edge.TargetNodeID)
		if err != nil {
			log.Warn("load export node", "nodeID", edge.TargetNodeID, "err", err)
			continue
		}
		isSetResult, err := isFrameSetResultExport(ctx, q, parent, edge, exp)
		if err != nil {
			return fmt.Errorf("check frame set result for export %d: %w", exp.ID, err)
		}
		if isSetResult {
			continue
		}
		if exp.LifecycleState == "TRASHED" || exp.LifecycleState == "MISSING" {
			continue
		}
		// A published copy is the reconciler's to remove: trashing the
		// master marks its group dirty.
		if published, err := q.IsPublishedCopyNode(ctx, sql.NullInt64{Int64: exp.ID, Valid: true}); err != nil {
			return fmt.Errorf("check published copy %d: %w", exp.ID, err)
		} else if published != 0 {
			continue
		}
		// Exports share the .trash/ buffer with the master so a restore
		// of the master also restores its exports atomically (the master's
		// restoreLinkedExports pass looks up .trash/<export rel> just like
		// the master's own move). For read-only, virtual or Tier-3 tiers
		// there is no bytes to move -- mirror the master's read-only/tier3
		// logical-only trash path and leave the export ACTIVE on disk.
		//
		// Tier 3 needs its own clause, not just loc.ReadOnly: AGENTS.md
		// invariant 3 makes a Tier-3 archive WRITABLE by default (the
		// readOnly flag and a :ro mount are opt-in), so a writable Tier-3
		// location would otherwise have its bytes physically renamed into
		// .trash/ -- a write into the master archive that the master path
		// above refuses to make.
		if guard != nil && exp.FilePath != "" {
			expLoc, resolveErr := guard.Resolve(exp.FilePath)
			if resolveErr != nil {
				log.Warn("resolve export location", "path", exp.FilePath, "err", resolveErr)
				continue
			}
			if expLoc.ReadOnly || expLoc.IsVirtual || expLoc.Tier == "TIER3_MASTER_ARCHIVE" {
				log.Warn("trash: skipping read-only/virtual/tier3 export; leaving ACTIVE on disk",
					"exportID", exp.ID, "tier", expLoc.Tier, "path", exp.FilePath)
				continue
			}
			if err := moveToTrashLogged(guard, expLoc.RootPath, exp.FilePath, exp.NodeUuid, log, ml); err != nil {
				return fmt.Errorf("move export to trash: %w", err)
			}
		}
		if err := markTrashedAt(ctx, q, exp.ID, trashedAt, ml); err != nil {
			return fmt.Errorf("export: %w", err)
		}
		if err := q.RecordTrashCascade(ctx, sqlcgen.RecordTrashCascadeParams{ParentNodeID: parent.ID, ExportNodeID: exp.ID}); err != nil {
			return fmt.Errorf("record trash cascade: %w", err)
		}
		if err := q.DeleteRemoteSyncStateForNode(ctx, exp.ID); err != nil {
			log.Warn("delete remote sync state for export", "nodeID", exp.ID, "err", err)
		}
	}
	return nil
}

// trashLinkedCompanions cascades a parent's trash to every companion
// (.srt/.lrf on PROXY_OF, .xmp on PROJECT_SIDECAR, .aac on DERIVED_FROM
// from a video) that has no other live (ACTIVE/HIDDEN) parent. Companions
// cascade regardless of keepExports and use the same Guard rules as the parent
// (virtual, read-only and, without WithArchiveMove, Tier-3 are marked TRASHED
// logically without touching disk bytes). Already-TRASHED, ARCHIVED, and MISSING companions are skipped and get
// no cascade row. httpapi loadFrameSets replays these skip rules to count a
// frame set; change them there too.
func trashLinkedCompanions(ctx context.Context, q *sqlcgen.Queries, guard *storage.Guard, log *slog.Logger, parentID, trashedAt int64, opts trashOptions, ml *moveLog) error {
	companions, err := q.ListCompanionsOfNode(ctx, parentID)
	if err != nil {
		return fmt.Errorf("list companions of node %d: %w", parentID, err)
	}
	for _, comp := range companions {
		if comp.LifecycleState == "TRASHED" || comp.LifecycleState == "ARCHIVED" || comp.LifecycleState == "MISSING" {
			continue
		}
		hasOther, err := q.HasOtherLiveCompanionParent(ctx, sqlcgen.HasOtherLiveCompanionParentParams{
			CompanionID:     comp.ID,
			ExcludeParentID: parentID,
		})
		if err != nil {
			return fmt.Errorf("check other live parent for companion %d: %w", comp.ID, err)
		}
		if hasOther {
			continue
		}
		if guard != nil && comp.FilePath != "" {
			compLoc, resolveErr := guard.Resolve(comp.FilePath)
			if resolveErr != nil {
				log.Warn("trash: skipping physical move for unresolvable companion; row marked TRASHED logically only",
					"companionID", comp.ID, "path", comp.FilePath, "err", resolveErr)
			} else {
				switch {
				case compLoc.IsVirtual:
					// Virtual locations have no bytes on disk.
				case opts.keepsBytes(compLoc):
					log.Warn("trash: skipping physical move for read-only/tier3 companion; row marked TRASHED logically only",
						"companionID", comp.ID, "tier", compLoc.Tier, "path", comp.FilePath)
				default:
					if err := moveToTrashLogged(guard, compLoc.RootPath, comp.FilePath, comp.NodeUuid, log, ml); err != nil {
						return fmt.Errorf("move companion to trash: %w", err)
					}
				}
			}
		}
		if err := markTrashedAt(ctx, q, comp.ID, trashedAt, ml); err != nil {
			return fmt.Errorf("companion %d: %w", comp.ID, err)
		}
		if err := q.RecordTrashCascade(ctx, sqlcgen.RecordTrashCascadeParams{ParentNodeID: parentID, ExportNodeID: comp.ID}); err != nil {
			return fmt.Errorf("record trash cascade for companion %d: %w", comp.ID, err)
		}
		if err := q.DeleteRemoteSyncStateForNode(ctx, comp.ID); err != nil {
			log.Warn("delete remote sync state for companion", "nodeID", comp.ID, "err", err)
		}
	}
	return nil
}

func purgeRemoteSyncStateForLinkedExports(ctx context.Context, q *sqlcgen.Queries, parent sqlcgen.MediaNode) error {
	edges, err := q.ListEdgesBySource(ctx, parent.ID)
	if err != nil {
		return err
	}
	for _, edge := range edges {
		if !isCascadeExportEdge(edge) {
			continue
		}
		exp, err := q.GetMediaNodeByID(ctx, edge.TargetNodeID)
		if err != nil {
			return err
		}
		isSetResult, err := isFrameSetResultExport(ctx, q, parent, edge, exp)
		if err != nil {
			return err
		}
		if isSetResult {
			continue
		}
		if err := q.DeleteRemoteSyncStateForNode(ctx, edge.TargetNodeID); err != nil {
			return err
		}
	}
	return nil
}

// restoreLinkedExports restores the exports and companions this master's own
// trash cascaded into .trash/ (the open trash_cascades rows recorded on
// trash), moving their files back from .trash/<rel> to the original path.
// An export or companion the user trashed on its own -- before or after the
// master -- has no such row and stays in the trash.
//
// In both non-fatal failure cases below, the cascade row is closed (spent
// either way) so the master's restore succeeds as a whole and a warning is
// logged:
//   - ErrAssetTrashFileMissing (TTL pruner may have already purged the .trash/
//     copy): the row's lifecycle_state still flips back to ACTIVE; the user
//     can re-export if needed.
//   - errRestoreUnresolvable (storage location no longer resolves): the row is
//     left TRASHED (continue, do not flip to ACTIVE) so any .trash/ copy stays
//     accounted for by its recorded trash time and can be restored on its own
//     once the location resolves.
func restoreLinkedExports(ctx context.Context, q *sqlcgen.Queries, guard *storage.Guard, log *slog.Logger, parentID int64, ml *moveLog) error {
	exportIDs, err := q.ListOpenTrashCascadeExports(ctx, parentID)
	if err != nil {
		return fmt.Errorf("list trash cascades: %w", err)
	}
	for _, expID := range exportIDs {
		exp, err := q.GetMediaNodeByID(ctx, expID)
		if err != nil {
			log.Warn("load export node", "nodeID", expID, "err", err)
			continue
		}
		// Whatever state the export is in now, this cascade is spent: a
		// later, independent trash of the export must not be undone by
		// this master's next restore.
		if err := q.CloseTrashCascadesForExport(ctx, exp.ID); err != nil {
			return fmt.Errorf("close trash cascade for export %d: %w", exp.ID, err)
		}
		if exp.LifecycleState != "TRASHED" {
			continue
		}
		// A permanently deleted export stays deleted.
		if purged, err := q.IsNodePurged(ctx, exp.ID); err != nil {
			return fmt.Errorf("check purge record for export %d: %w", exp.ID, err)
		} else if purged {
			continue
		}
		if guard != nil && exp.FilePath != "" {
			if err := restoreFromTrash(guard, exp.FilePath, exp.NodeUuid, log, ml); err != nil {
				switch {
				case errors.Is(err, ErrAssetTrashFileMissing):
					log.Warn("trash copy for export is missing (TTL expired or never moved); export restored logically only -- re-export may be needed",
						"exportID", exp.ID, "filePath", exp.FilePath)
				case errors.Is(err, errRestoreUnresolvable):
					log.Warn("trash: location for cascaded export/companion does not resolve; leaving TRASHED so any .trash/ copy stays accounted for",
						"exportID", exp.ID, "filePath", exp.FilePath, "err", err)
					continue
				default:
					return fmt.Errorf("restore export %s: %w", exp.FilePath, err)
				}
			}
		}
		if err := markUntrashed(ctx, q, exp.ID); err != nil {
			return fmt.Errorf("export: %w", err)
		}
		// The master's trash queued removals for this cascaded node too.
		if err := q.CancelPendingRemovalsForNode(ctx, exp.ID); err != nil {
			return fmt.Errorf("cancel pending device removals for export: %w", err)
		}
	}
	return nil
}

// QueueDeviceRemovalsTx queues a pending removal, for each node, on every
// active (non-revoked) pairing that created it or holds an alias for it,
// except the device whose own event trashed it. It runs in the caller's
// writer transaction, after the nodes are marked TRASHED.
func QueueDeviceRemovalsTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) error {
	for _, id := range nodeIDs {
		// Creator first: a device that is both keeps the uuid it created.
		if err := q.QueueCreatorRemovals(ctx, id); err != nil {
			return fmt.Errorf("queue creator removals for node %d: %w", id, err)
		}
		if err := q.QueueAliasRemovals(ctx, id); err != nil {
			return fmt.Errorf("queue alias removals for node %d: %w", id, err)
		}
	}
	return nil
}
