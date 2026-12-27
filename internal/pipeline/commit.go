package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// Commit applies results to media_nodes inside a single write transaction
// (db.InTx -- the writer pool's one connection). Every Result must already
// carry its final FastHash/FullHash: Commit does no file I/O and no hash
// computation of its own, only reads and writes -- see result.go's Result
// doc for why that split matters.
//
// Per-result behavior:
//   - A live node already exists at this path with the SAME fast_hash:
//     TouchMediaNode (same content, seen again).
//   - ...but the freshly computed full_hash CONTRADICTS the stored one: the
//     bytes changed and the fast hash could not see it (a same-size in-place
//     rewrite outside the three sampled windows). The stored hash and its
//     SERVER provenance would then vouch for bytes that are no longer on
//     disk, which internal/prune would honour -- letting it delete a Tier-1
//     cache that still holds the original content. Treated as a version
//     collision: the old row is archived, the successor is inserted.
//   - ...and the stored hash was one the SERVER never vouched for (a paired
//     device's assertion, or a provenance row naming another value): such a
//     hash carries no authority, so the disagreement is not evidence of a
//     content change and the node is NOT versioned -- it keeps its identity
//     and adopts the hash the server computed. When that hash already
//     belongs to another live node and the unique index forbids storing it
//     here, the disproved hash is CLEARED instead, so the node stops
//     shadowing the content it wrongly names (see clearDisprovedFullHash).
//   - A live node already exists at this path with a DIFFERENT fast_hash:
//     version collision (docs/schema.md fix #3) -- archive the old row,
//     insert a new one, link superseded_by. Archiving happens BEFORE
//     inserting, never after: the partial unique index on file_path
//     (WHERE lifecycle_state != 'ARCHIVED') means a live old row and a live
//     new row can never coexist even for an instant within the transaction.
//   - No live node at this path, but a MISSING node elsewhere shares this
//     fast_hash: Pillar 5 move detection -- rebase that node's path in
//     place. Its id/node_uuid never change, so every edge referencing it
//     survives untouched.
//   - No live node at this path and no MISSING match: brand new node.
//
// What this function deliberately does NOT do: merge two nodes just
// because they share a fast_hash while both are live at different paths.
// That's T1 (spec 9.5) -- a fast_hash collision between two genuinely
// different files must not merge them, and Commit never even looks at
// fast_hash for that case, only at file_path (version collision) and
// MISSING-node fast_hash matches (move detection). The decision to escalate
// to full_hash when a live collision is suspected happens before Commit is
// ever called -- see scan.go's needsFullHash.
//
// uploadedByUserID is the resolved users.id that initiated this scan pass
// (browser POST /api/v1/scan -> the request's actor; SweeperSupervisor ->
// the system user; agent upload -> the pairing's owner_user_id). It is
// stamped on the new media_nodes.uploaded_by_user_id column at insert
// time so the "My uploads" filter and the "Uploaded by" column can render
// a real attribution instead of NULL. The touched/moved branches don't
// rewrite the column -- the original uploader is preserved across rescans
// for the same file path.
func Commit(ctx context.Context, database *db.DB, locationID int64, results []Result, uploadedByUserID int64, loggers ...*slog.Logger) (Stats, error) {
	log := slog.New(slog.DiscardHandler)
	if len(loggers) > 0 && loggers[0] != nil {
		log = loggers[0]
	}
	var stats Stats
	refreshed := make(map[string]*unrefreshedWrite)
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for i := range results {
			if err := commitOne(ctx, q, locationID, results[i], &stats, uploadedByUserID, refreshed, log); err != nil {
				return fmt.Errorf("commit %q: %w", results[i].Path, err)
			}
		}
		return nil
	})
	if err == nil {
		// Only now: a rolled-back refresh must be tried again.
		for path, u := range refreshed {
			inPlaceRewrites.clearUnrefreshed(path, u)
		}
	}
	return stats, err
}

func commitOne(ctx context.Context, q *sqlcgen.Queries, locationID int64, r Result, stats *Stats, uploadedByUserID int64, refreshed map[string]*unrefreshedWrite, log *slog.Logger) error {
	if err := q.InvalidateChangedDuplicateCopy(ctx, sqlcgen.InvalidateChangedDuplicateCopyParams{
		StorageLocationID: locationID, FilePath: r.Path, SizeBytes: r.Size,
		MtimeUnix: r.ModTime.Unix(), ComputedHash: r.FullHash,
	}); err != nil {
		return fmt.Errorf("invalidate changed duplicate copy: %w", err)
	}
	existing, err := q.GetLiveNodeByPath(ctx, r.Path)
	switch {
	case err == nil:
		// The server rewrote this file around the time r was read: r may
		// describe either side of that write, so only record the sighting.
		// The node's own mtime is kept, so a sweep still re-reads a file
		// that something else changed meanwhile.
		if inPlaceRewrites.overlaps(r.Path, r.rewriteMark) {
			stats.Touched++
			if existing.LifecycleState == "MISSING" {
				if err := dirty.MarkTx(ctx, q, existing.ID); err != nil {
					return err
				}
			}
			return q.TouchMediaNode(ctx, sqlcgen.TouchMediaNodeParams{ID: existing.ID, MtimeUnix: existing.MtimeUnix})
		}
		// r read a file the server wrote and could not record: refresh the
		// row first, so it is committed as unchanged content.
		if u := inPlaceRewrites.unrefreshed(r.Path); u != nil && u.describes(existing, r) {
			if err := refreshRowAfterWrite(ctx, q, existing.ID, r.Size, r.ModTime.Unix(), r.FastHash); err != nil {
				return fmt.Errorf("refresh node after in-place write: %w", err)
			}
			if existing, err = q.GetMediaNodeByID(ctx, existing.ID); err != nil {
				return fmt.Errorf("re-read refreshed node: %w", err)
			}
			refreshed[r.Path] = u
		}
		if existing.FastHash != nil && *existing.FastHash == r.FastHash {
			// The full hash is the authority on whether the bytes changed.
			// fast_hash samples only three 2 MiB windows, so a same-size
			// in-place rewrite outside them leaves the fast hash
			// bit-identical (internal/hashing). When the freshly computed
			// BLAKE3 contradicts a SERVER-vouched one, the bytes DID
			// change, and the stored full_hash -- plus the SERVER provenance
			// vouching for it -- now describes bytes that are no longer on
			// disk.
			//
			// That is not only bookkeeping. internal/prune treats a node
			// with a server-verified full_hash as a valid Tier-3 ancestor,
			// so a stale hash would let the purge delete the Tier-1 cache
			// that still holds the ORIGINAL bytes. Take the same path a
			// fast-hash change takes -- archive the old row, insert the
			// successor -- so the stale hash stops vouching.
			//
			// "the bytes DID change" holds only for a hash the SERVER
			// itself vouched for. A hash a paired device asserted (or one
			// whose provenance row no longer matches the stored value)
			// carries no authority: internal/prune honours a Tier-3
			// master's hash only while a SERVER provenance row matches it,
			// so an AGENT-only hash authorises nothing and there is no
			// stale vouch to withdraw. A disagreement there says nothing
			// about the bytes -- it is not a content change, and treating
			// it as one would archive the node on the strength of a value
			// the server never verified, stranding the node's creator
			// attribution and every edge on the archived row. The server's
			// own freshly computed hash is the truth instead (the same
			// treatment a node with no hash at all gets), and the node
			// keeps its identity.
			if fullHashContradicts(existing.FullHash, r.FullHash) {
				vouched, err := serverVouchedFullHash(ctx, q, existing)
				if err != nil {
					return err
				}
				if vouched {
					return commitContentChange(ctx, q, locationID, existing, r, stats, uploadedByUserID, log)
				}
			}
			stats.Touched++
			if existing.LifecycleState == "MISSING" {
				if err := dirty.MarkTx(ctx, q, existing.ID); err != nil {
					return err
				}
			}
			if err := q.TouchMediaNode(ctx, sqlcgen.TouchMediaNodeParams{
				ID:        existing.ID,
				MtimeUnix: r.ModTime.Unix(),
			}); err != nil {
				return err
			}
			// The full hash computed this pass, and the provenance it earns.
			//
			//   - A node with no stored hash gets the hash this pass
			//     computed: it was indexed before the hash could be
			//     computed, or a later in-place write cleared it. Dropping
			//     it left the node's Tier-1 caches permanently un-prunable.
			//   - A node whose stored hash this pass recomputed to the same
			//     value is server-computed now, even if a paired device
			//     asserted it first (#505).
			//   - A node whose stored hash this pass CONTRADICTS, and that
			//     the SERVER never vouched for, keeps its identity and
			//     adopts the server's own hash. The stored value was an
			//     unverified assertion; the server has just read the bytes,
			//     so its hash is the truth -- and overwriting it clears the
			//     bad assertion without minting a new node_uuid.
			//
			// Never replaces an existing one that the SERVER vouched for
			// (that case is a version collision above), and is skipped if
			// another live node already owns that content.
			switch {
			case r.FullHash == "":
				// Nothing to compare or store, but the SERVER vouch may
				// have to go: only the sampled fast hash matched.
				if err := withdrawUnreadVouch(ctx, q, existing, r); err != nil {
					return err
				}
			case existing.FullHash != nil && *existing.FullHash == r.FullHash:
				if err := db.RecordFullHashSource(ctx, q, existing.ID, &r.FullHash, db.HashSourceServer); err != nil {
					return fmt.Errorf("record full_hash provenance: %w", err)
				}
			default:
				skip, err := skipDuplicateContent(ctx, q, locationID, r, existing.ID, stats, log)
				if err != nil {
					return err
				}
				if skip {
					// The freshly computed hash is already held by another
					// live node, so the unique index forbids storing it
					// here. The node's own stored hash is not an
					// alternative either: the server has just read the
					// bytes and disproved it, so keeping it would (a) let
					// GetMediaNodeByFullHash match this node for the
					// wrong hash, silently declining every later file
					// whose true hash it is, and (b) never self-heal,
					// because every later pass computes the same
					// contradicting hash and takes the same skip. Clear
					// it -- see clearDisprovedFullHash.
					if err := clearDisprovedFullHash(ctx, q, existing); err != nil {
						return err
					}
				} else {
					if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
						ID:       existing.ID,
						FullHash: &r.FullHash,
					}); err != nil {
						return err
					}
					if err := db.RecordFullHashSource(ctx, q, existing.ID, &r.FullHash, db.HashSourceServer); err != nil {
						return fmt.Errorf("record full_hash provenance: %w", err)
					}
				}
			}
			// A node seen unchanged still backfills metadata: one indexed
			// while exiftool/ffprobe were absent from PATH would otherwise
			// stay permanently metadata-less, since its fast_hash never
			// changes and it always takes this branch (see #86).
			// reconcileAllMetadata (not persistAllMetadata) here: this branch
			// runs on EVERY unchanged file on EVERY scan pass, so skipping the
			// write when nothing actually changed matters (see #105). Since
			// #197 it also refreshes the promoted columns the same diff-first
			// way -- the branch is what keeps a freshly-written
			// XMP-xmpMM:DerivedFromDocumentID from getting stuck invisible in the DB.
			return reconcileAllMetadata(ctx, q, existing, r, stats, log)
		}
		// The fast hash differs, so the bytes at this path changed and the
		// node's stored full_hash no longer describes them. That holds
		// whichever way this branch ends, so the superseded row must not
		// keep vouching for bytes that are no longer there: a SERVER
		// provenance on a stale hash is exactly what internal/prune reads as
		// "this Tier-3 master still holds what it held", and acting on it
		// would let the purge delete a Tier-1 cache that still holds the
		// original content.
		//
		// Defensive: the skip case only matters when another writer raced a
		// live node with this hash in; do not remove as "unreachable".
		if skip, err := skipDuplicateContent(ctx, q, locationID, r, existing.ID, stats, log); skip || err != nil {
			if err != nil {
				return err
			}
			// The new content is already indexed elsewhere, so the unique
			// index ux_media_nodes_live_full_hash forbids a second live node
			// carrying it: no successor is inserted, the same outcome as a
			// byte-identical copy at a second path. The superseded row is
			// archived anyway.
			if err := q.ArchiveMediaNode(ctx, existing.ID); err != nil {
				return fmt.Errorf("archive superseded node: %w", err)
			}
			if err := dirty.MarkTx(ctx, q, existing.ID); err != nil {
				return err
			}
			stats.VersionCollisions++
			return nil
		}
		return commitVersionCollision(ctx, q, locationID, existing, r, stats, uploadedByUserID, log)

	case errors.Is(err, sql.ErrNoRows):
		return commitNoLiveNode(ctx, q, locationID, r, stats, uploadedByUserID, log)

	default:
		return fmt.Errorf("get live node by path: %w", err)
	}
}

// fullHashContradicts reports whether r's freshly computed full hash
// disagrees with the one stored on the node. A node with no stored hash --
// never hashed, or cleared by an in-place write
// (RefreshMediaNodeAfterInPlaceWrite) -- contradicts nothing: the value is
// simply absent, and the touched branch's existing "store the hash we now
// have" case handles it.
func fullHashContradicts(stored *string, computed string) bool {
	return computed != "" && stored != nil && *stored != "" && *stored != computed
}

// serverVouchedFullHash reports whether node's stored full_hash is one the
// SERVER itself verified: a full_hash_provenance row whose source is SERVER
// and whose recorded hash is the node's CURRENT stored hash.
//
// Both halves matter. The source says who computed the value -- a paired
// device's assertion is AGENT and authorises nothing until internal/rehash
// re-reads the file and matches it -- and the recorded hash says the row
// still vouches for the value the node stores NOW, not for an older one it
// once vouched for.
//
// was_server counts as SERVER here: the server did compute this value for
// this node, and only a move to a file it has not read withdrew the
// authority to prune. Bytes that contradict it are changed content, and
// adopting their hash in place would let the node vouch for caches derived
// from the original.
//
// A node with no stored hash, no provenance row, or a row that names another
// hash is not vouched for: there is no SERVER assertion about its current
// hash, so a disagreement with the hash this pass computed says nothing about
// whether the bytes changed.
func serverVouchedFullHash(ctx context.Context, q *sqlcgen.Queries, node sqlcgen.MediaNode) (bool, error) {
	if node.FullHash == nil || *node.FullHash == "" {
		return false, nil
	}
	prov, err := q.GetFullHashProvenance(ctx, node.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read full_hash provenance: %w", err)
	}
	computed := prov.Source == db.HashSourceServer || prov.WasServer == 1
	return computed && prov.FullHash == *node.FullHash, nil
}

// commitContentChange handles a node whose bytes changed in place while its
// fast_hash stayed the same -- the same-size rewrite the fast hash cannot
// see. It mirrors commitVersionCollision (archive the superseded row, insert
// the successor) because the situation is the same one: the content at this
// path is no longer the content the node describes.
//
// The difference is the duplicate-content case: when the new content is
// already indexed at another live path, the unique index
// ux_media_nodes_live_full_hash forbids a second live node carrying that
// hash. The superseded row is archived anyway -- its stored hash no longer
// describes the bytes on disk and must stop vouching for them -- and no
// successor is inserted, which is how a byte-identical copy at a second path
// is already handled (skipDuplicateContent).
func commitContentChange(ctx context.Context, q *sqlcgen.Queries, locationID int64, existing sqlcgen.MediaNode, r Result, stats *Stats, uploadedByUserID int64, log *slog.Logger) error {
	if skip, err := skipDuplicateContent(ctx, q, locationID, r, existing.ID, stats, log); err != nil {
		return err
	} else if skip {
		if err := q.ArchiveMediaNode(ctx, existing.ID); err != nil {
			return fmt.Errorf("archive superseded node: %w", err)
		}
		if err := dirty.MarkTx(ctx, q, existing.ID); err != nil {
			return err
		}
		stats.VersionCollisions++
		return nil
	}
	return commitVersionCollision(ctx, q, locationID, existing, r, stats, uploadedByUserID, log)
}

func commitVersionCollision(ctx context.Context, q *sqlcgen.Queries, locationID int64, existing sqlcgen.MediaNode, r Result, stats *Stats, uploadedByUserID int64, log *slog.Logger) error {
	// Archive first -- see Commit's doc comment for why the order matters.
	if err := q.ArchiveMediaNode(ctx, existing.ID); err != nil {
		return fmt.Errorf("archive superseded node: %w", err)
	}
	newNode, err := insertNewNode(ctx, q, locationID, r, uploadedByUserID, existing.ID, log)
	if err != nil {
		return fmt.Errorf("insert successor node: %w", err)
	}
	if err := q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{
		ID:           existing.ID,
		SupersededBy: sql.NullInt64{Int64: newNode.ID, Valid: true},
	}); err != nil {
		return fmt.Errorf("link superseded_by: %w", err)
	}
	if err := carryOverCompanionEdges(ctx, q, existing.ID, newNode.ID, log); err != nil {
		return err
	}
	if err := carryOverCollectionItems(ctx, q, existing.ID, newNode.ID); err != nil {
		return err
	}
	if err := carryOverPublishOverride(ctx, q, existing.ID, newNode.ID); err != nil {
		return err
	}
	if err := carryOverEditVersions(ctx, q, existing.ID, newNode.ID); err != nil {
		return err
	}
	if err := carryOverFinal(ctx, q, existing.ID, newNode.ID); err != nil {
		return err
	}
	if err := carryOverRejectedLocations(ctx, q, existing.ID, newNode.ID); err != nil {
		return err
	}
	stats.VersionCollisions++
	return nil
}

// carryOverCollectionItems copies a superseded node's hand-picked
// collection items to its successor, in the transaction that links them. An
// item the successor already has is kept.
func carryOverCollectionItems(ctx context.Context, q *sqlcgen.Queries, supersededID, successorID int64) error {
	if err := q.CopySavedSearchItems(ctx, sqlcgen.CopySavedSearchItemsParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over collection items of node %d: %w", supersededID, err)
	}
	return nil
}

// carryOverPublishOverride copies a superseded node's manual publish choice
// and pin to its successor, in the transaction that links them, along with an
// open device delete that hides it.
func carryOverPublishOverride(ctx context.Context, q *sqlcgen.Queries, supersededID, successorID int64) error {
	if err := q.CopyPublishOverride(ctx, sqlcgen.CopyPublishOverrideParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over publish override of node %d: %w", supersededID, err)
	}
	if err := q.MoveOpenDeviceDelete(ctx, sqlcgen.MoveOpenDeviceDeleteParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over device delete of node %d: %w", supersededID, err)
	}
	return nil
}

// carryOverEditVersions hands a superseded node's edit version row, and the
// rows of the edits made from it, to its successor.
func carryOverEditVersions(ctx context.Context, q *sqlcgen.Queries, supersededID, successorID int64) error {
	if err := q.MoveEditVersionNode(ctx, sqlcgen.MoveEditVersionNodeParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over edit version of node %d: %w", supersededID, err)
	}
	if err := q.MoveEditVersionOriginal(ctx, sqlcgen.MoveEditVersionOriginalParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over edits of node %d: %w", supersededID, err)
	}
	return nil
}

// carryOverFinal keeps a film a film across versions, with the clips its
// manifest named.
func carryOverFinal(ctx context.Context, q *sqlcgen.Queries, supersededID, successorID int64) error {
	if err := q.CopyFinal(ctx, sqlcgen.CopyFinalParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over final of node %d: %w", supersededID, err)
	}
	if err := q.CopyFinalReferences(ctx, sqlcgen.CopyFinalReferencesParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over clips of final %d: %w", supersededID, err)
	}
	// A person's decisions on the clip links outlive the version they were
	// made on; the manifest would otherwise bring back a rejected one.
	if err := q.CopyReviewedUsedInEdges(ctx, sqlcgen.CopyReviewedUsedInEdgesParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over clip reviews of final %d: %w", supersededID, err)
	}
	return graph.RecomputeStatusFromPersistedEdges(ctx, q, successorID)
}

// carryOverCompanionEdges copies companion edges (and any human REJECTED
// companion edges) from a superseded node to its successor in the same writer
// transaction. Copying preserves CONFIRMED and REJECTED review states so
// subsequent graph.Engine passes cannot downgrade CONFIRMED or reactivate
// REJECTED.
func carryOverCompanionEdges(ctx context.Context, q *sqlcgen.Queries, oldParentID, newParentID int64, log *slog.Logger) error {
	companions, err := q.ListCompanionsOfNode(ctx, oldParentID)
	if err != nil {
		return fmt.Errorf("list companions of superseded node %d: %w", oldParentID, err)
	}
	edges, err := q.ListCompanionEdgesToCopy(ctx, oldParentID)
	if err != nil {
		return fmt.Errorf("list companion edges to copy for node %d: %w", oldParentID, err)
	}
	if len(edges) == 0 {
		return nil
	}
	companionSet := make(map[int64]bool, len(companions))
	for _, c := range companions {
		companionSet[c.ID] = true
	}
	for _, e := range edges {
		if e.ReviewState != "REJECTED" && !companionSet[e.TargetNodeID] {
			continue
		}
		wouldCycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{
			ChildNodeID:  e.TargetNodeID,
			ParentNodeID: newParentID,
		})
		if err != nil {
			return fmt.Errorf("cycle check %d->%d: %w", newParentID, e.TargetNodeID, err)
		}
		if wouldCycle {
			log.Warn("commit: copied companion edge would close a cycle, skipping",
				"parent", newParentID, "child", e.TargetNodeID, "rel", e.RelationshipType)
			continue
		}
		if err := q.CopyMediaEdgeToSource(ctx, sqlcgen.CopyMediaEdgeToSourceParams{
			SourceNodeID:     newParentID,
			TargetNodeID:     e.TargetNodeID,
			RelationshipType: e.RelationshipType,
			Confidence:       e.Confidence,
			Tier:             e.Tier,
			Resolver:         e.Resolver,
			EvidenceJson:     e.EvidenceJson,
			ReviewState:      e.ReviewState,
			ReviewedAt:       e.ReviewedAt,
			ReviewedBy:       e.ReviewedBy,
			IsActive:         e.IsActive,
			ReviewSource:     e.ReviewSource,
		}); err != nil {
			return fmt.Errorf("copy companion edge %d->%d: %w", newParentID, e.TargetNodeID, err)
		}
	}
	return nil
}

func commitNoLiveNode(ctx context.Context, q *sqlcgen.Queries, locationID int64, r Result, stats *Stats, uploadedByUserID int64, log *slog.Logger) error {
	// An ARCHIVED row is a superseded version, not a user delete (that is
	// TRASHED), so it never suppresses a file found at its path: the file is
	// indexed like any other. That includes a path whose node was archived
	// without a successor because its new bytes were already held elsewhere.
	// No repair pass exists for rows an earlier release left ARCHIVED by
	// mistake: the next commit of the file indexes it (docs/schema.md).
	//
	// Explicit uploads (r.IngestOverNonLive) skip both lookups: the bytes were
	// just uploaded to a free path on disk, so re-ingesting over a history row
	// must create a fresh, unlinked ACTIVE node. For a TRASHED row whose bytes
	// remain in .trash/, the TRASHED row is kept and a later
	// RestoreTrashedAsset will deliberately return ErrAssetPathCollision rather
	// than overwriting the new upload.
	//
	// predecessor is the archived row the new node supersedes, if any.
	var predecessor int64
	if !r.IngestOverNonLive {
		latest, err := q.GetLatestNodeByPath(ctx, r.Path)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("get latest node by path: %w", err)
		}
		// A row that already has a successor (which may since have been
		// renamed away) keeps it.
		if latest.LifecycleState == "ARCHIVED" && !latest.SupersededBy.Valid {
			predecessor = latest.ID
		}
		if latest.LifecycleState == "TRASHED" &&
			(r.FastHash == "" || (latest.FastHash != nil && *latest.FastHash == r.FastHash)) &&
			!nodePurged(ctx, q, latest.ID) {
			// Logical-only trash (Tier 3 / read-only: the bytes were never moved)
			// leaves the file where it was, so every later scan sees it again.
			// Unchanged bytes at a TRASHED path are the user's trash, not new
			// content: don't index them as a fresh node beside the TRASHED row
			// (that undid the trash and made a later restore collide). Changed
			// content still falls through and is indexed as a new ACTIVE node,
			// deliberately not linked via superseded_by: a trashed path whose
			// bytes were replaced is new content the user did not delete. A
			// permanently deleted (purged) row is not the user's trash any more:
			// a file put back at its path is indexed as a new node (nodePurged
			// above).
			return nil
		}
	}

	if r.FastHash != "" {
		candidates, err := q.ListMissingNodesByFastHash(ctx, &r.FastHash)
		if err != nil {
			return fmt.Errorf("list missing nodes by fast_hash: %w", err)
		}
		for _, missing := range candidates {
			if !movePlausible(missing.StorageLocationID, missing.FullHash, locationID, r.FullHash) {
				continue
			}
			if skip, err := skipDuplicateContent(ctx, q, locationID, r, missing.ID, stats, log); skip || err != nil {
				return err
			}
			rows, err := q.RebaseMissingNodePath(ctx, sqlcgen.RebaseMissingNodePathParams{
				ID:                missing.ID,
				FilePath:          r.Path,
				FileName:          r.FileName,
				StorageLocationID: locationID,
				MtimeUnix:         r.ModTime.Unix(),
			})
			if err != nil {
				return err
			}
			if rows != 1 {
				continue // refused: not a move
			}
			if err := dirty.MarkTx(ctx, q, missing.ID); err != nil {
				return err
			}
			stats.Moved++
			if err := db.RecordNodePathHistory(ctx, q, missing.ID, missing.FilePath, r.Path, db.PathOriginScan, fullHashMatched(missing.FullHash, r.FullHash)); err != nil {
				return fmt.Errorf("record node path history: %w", err)
			}
			if r.FullHash != "" {
				if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
					ID:       missing.ID,
					FullHash: &r.FullHash,
				}); err != nil {
					return err
				}
				if err := db.RecordFullHashSource(ctx, q, missing.ID, &r.FullHash, db.HashSourceServer); err != nil {
					return fmt.Errorf("record full_hash provenance: %w", err)
				}
			} else {
				// No full hash this pass: only the sampled fast hash matched, so
				// the server has not verified the stored one against this file.
				if err := q.MarkFullHashUnverified(ctx, missing.ID); err != nil {
					return fmt.Errorf("mark full_hash unverified: %w", err)
				}
				if missing.FullHash != nil && *missing.FullHash != "" && missing.IndexingStatus != "INDEXED_FULL" {
					if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
						ID:       missing.ID,
						FullHash: missing.FullHash,
					}); err != nil {
						return err
					}
				}
			}
			// SetNodeCreator uses ON CONFLICT DO NOTHING (first-writer-wins), so this
			// backfills creator attribution when rebasing a scan-created node without
			// overwriting an existing device's ownership.
			if r.CreatorAgentID != "" {
				if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{
					NodeUuid: missing.NodeUuid,
					AgentID:  r.CreatorAgentID,
				}); err != nil {
					return fmt.Errorf("record node creator: %w", err)
				}
				if err := q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{
					NodeID:  missing.ID,
					AgentID: r.CreatorAgentID,
				}); err != nil {
					return fmt.Errorf("record node origin: %w", err)
				}
			}
			// A rebased node backfills metadata the same way a touched one
			// does -- see the touched branch above, #86, and #105.
			return reconcileAllMetadata(ctx, q, missing, r, stats, log)
		}
	}

	if skip, err := skipDuplicateContent(ctx, q, locationID, r, 0, stats, log); skip || err != nil {
		return err
	}
	newNode, err := insertNewNode(ctx, q, locationID, r, uploadedByUserID, predecessor, log)
	if err != nil {
		return err
	}
	stats.Inserted++
	if predecessor == 0 {
		return nil
	}
	if err := q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{
		ID:           predecessor,
		SupersededBy: sql.NullInt64{Int64: newNode.ID, Valid: true},
	}); err != nil {
		return fmt.Errorf("link superseded_by: %w", err)
	}
	if err := carryOverCollectionItems(ctx, q, predecessor, newNode.ID); err != nil {
		return err
	}
	if err := carryOverPublishOverride(ctx, q, predecessor, newNode.ID); err != nil {
		return err
	}
	if err := carryOverEditVersions(ctx, q, predecessor, newNode.ID); err != nil {
		return err
	}
	if err := carryOverFinal(ctx, q, predecessor, newNode.ID); err != nil {
		return err
	}
	return carryOverRejectedLocations(ctx, q, predecessor, newNode.ID)
}

// movePlausible decides whether a vanished node (nodeLocID, nodeFull) is
// plausibly the same file as a newly seen one (locID, newFull) when their
// 64-bit fast hashes match. A fast hash alone is not evidence of identity:
//   - both full hashes present: they must be equal, and then the file may
//     legitimately have moved across storage locations;
//   - otherwise: only a move within the SAME location counts, so a copy
//     dropped into one tier cannot steal a node (with its edges and
//     lineage) from an unrelated location -- e.g. a Tier-3 master whose
//     NAS path reads as missing because the mount is down.
func movePlausible(nodeLocID int64, nodeFull *string, locID int64, newFull string) bool {
	if nodeFull != nil && *nodeFull != "" && newFull != "" {
		return *nodeFull == newFull
	}
	return nodeLocID == locID
}

// fullHashMatched reports whether a move was matched by full hash, not by the
// sampled fast hash alone: both sides carry one and they are equal.
func fullHashMatched(nodeFull *string, newFull string) bool {
	return newFull != "" && nodeFull != nil && *nodeFull == newFull
}

// skipDuplicateContent reports whether r's content (full_hash) is already
// held by a DIFFERENT live (ACTIVE/HIDDEN) node -- the exact predicate of the
// unique index ux_media_nodes_live_full_hash. Inserting or rebasing onto it
// would violate that index, and because Commit runs a whole batch in one
// transaction the violation used to roll back every other file in the batch
// -- on every scan, since the duplicate never goes away. A byte-identical
// copy at a second path is counted and left unindexed instead. selfID is the
// node that would receive the hash (0 for a brand-new node), whose own
// ownership of the hash is not a duplicate. Only meaningful when a full hash
// was computed for this pass (Tier 3, or a fast-hash collision).
func skipDuplicateContent(ctx context.Context, q *sqlcgen.Queries, locationID int64, r Result, selfID int64, stats *Stats, log *slog.Logger) (bool, error) {
	if r.FullHash == "" {
		return false, nil
	}
	// ByFullHash: about the bytes on disk now, never a node's ingest hash.
	existing, err := q.GetMediaNodeByFullHash(ctx, &r.FullHash)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check duplicate full_hash: %w", err)
	}
	if existing.ID == selfID {
		return false, nil
	}
	if err := q.UpsertDuplicateCopy(ctx, sqlcgen.UpsertDuplicateCopyParams{
		StorageLocationID: locationID,
		FilePath:          r.Path,
		SizeBytes:         r.Size,
		MtimeUnix:         r.ModTime.Unix(),
		FullHash:          r.FullHash,
		HolderNodeID:      existing.ID,
	}); err != nil {
		return false, fmt.Errorf("record duplicate copy: %w", err)
	}
	stats.Duplicates++
	log.Debug("pipeline: identical content already indexed at another path; not indexing this copy",
		"path", r.Path, "existingNodeID", existing.ID, "existingPath", existing.FilePath)
	return true, nil
}

// clearDisprovedFullHash removes a stored full_hash the server has just
// disproved, together with the provenance row that asserts it.
//
// Called from the touched branch's default case: the freshly computed hash
// contradicts the stored one, and it cannot be stored either -- another
// live node already holds it, and the unique index
// ux_media_nodes_live_full_hash forbids a second live node carrying it.
//
// The stored value is then known to be wrong, and keeping it is what makes
// the node shadow the content it wrongly names: GetMediaNodeByFullHash
// would match this node for the stale hash, so a later file whose TRUE
// hash is that one would be silently declined, with nothing in the log
// beyond a duplicate counter. It also never self-heals -- every later pass
// computes the same contradicting hash and takes the same skip.
//
// The node keeps its identity, its node_uuid, its edges and its
// attribution: only the hash goes. A node with no full_hash authorises
// nothing (internal/prune honours a Tier-3 master's hash only while a
// SERVER provenance row matches its CURRENT value), which is the safe
// direction to err in -- the node is de-duplicated rather than credited
// with a hash nobody verified.
//
// The provenance row is deleted only when it names the disproved value. A
// row naming an older hash is already inert -- every consumer joins the
// provenance on the node's current full_hash -- and is the historical
// record of a hash the server really did compute, so it is kept.
func clearDisprovedFullHash(ctx context.Context, q *sqlcgen.Queries, node sqlcgen.MediaNode) error {
	if node.FullHash == nil || *node.FullHash == "" {
		return nil
	}
	if err := q.ClearMediaNodeFullHash(ctx, node.ID); err != nil {
		return fmt.Errorf("clear disproved full_hash: %w", err)
	}
	if err := q.DeleteFullHashProvenance(ctx, sqlcgen.DeleteFullHashProvenanceParams{
		NodeID:   node.ID,
		FullHash: *node.FullHash,
	}); err != nil {
		return fmt.Errorf("delete disproved full_hash provenance: %w", err)
	}
	return nil
}

// IndexingStatusFor is the indexing_status a freshly inserted node gets for
// the full_hash value it is stored with: INDEXED_FULL once a BLAKE3 content
// hash is stored, INDEXED_SHALLOW (fast hash and metadata only) when
// fullHash is nil or empty. Every media_nodes insert passes the exact value
// it writes to full_hash, so the two columns cannot disagree: the scanner,
// the upload engine, the agent drainer's EVENT_NODE_CREATED and
// EVENT_PATH_REBASED inserts, and POST /api/v1/agent/rebase all go through
// this rule, and an uploaded file is indistinguishable from the same file
// found by a scan.
//
// INDEXED_FULL says only that a full hash is known, not who computed it or
// from what. The scanner hashes the file it reads from disk; the upload
// engine hashes the received stream while writing it (an io.MultiWriter
// over the file and the hasher), not a re-read of the file once it is on
// disk; and an agent insert stores a hash the device merely asserted.
// full_hash_provenance (migration 00041) is what tells these apart, and
// only by who computed the value: SERVER for the scanner and the upload
// engine (the server hashed those bytes itself, so no device can assert a
// wrong value for them), AGENT for a device's assertion until
// internal/rehash re-reads the file. Neither column records an on-disk
// re-read of an upload.
func IndexingStatusFor(fullHash *string) string {
	if fullHash != nil && *fullHash != "" {
		return "INDEXED_FULL"
	}
	return "INDEXED_SHALLOW"
}

// insertNewNode inserts r as a new node. predecessorID names the node the new
// one supersedes, or 0.
func insertNewNode(ctx context.Context, q *sqlcgen.Queries, locationID int64, r Result, uploadedByUserID, predecessorID int64, log *slog.Logger) (sqlcgen.MediaNode, error) {
	id, err := clock.NewV7()
	if err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("mint node_uuid: %w", err)
	}

	var fullHash *string
	if r.FullHash != "" {
		fullHash = &r.FullHash
	}
	indexingStatus := IndexingStatusFor(fullHash)

	var sourcePathHash *string
	if r.SourcePathHash != "" {
		sourcePathHash = &r.SourcePathHash
	}

	params := sqlcgen.InsertMediaNodeParams{
		NodeUuid:           id.String(),
		StorageLocationID:  locationID,
		FilePath:           r.Path,
		FileName:           r.FileName,
		FileExt:            r.FileExt,
		SizeBytes:          r.Size,
		MtimeUnix:          r.ModTime.Unix(),
		FastHash:           &r.FastHash,
		FullHash:           fullHash,
		IndexingStatus:     indexingStatus,
		GraphStatus:        "UNLINKED",
		LifecycleState:     "ACTIVE",
		OriginalDocumentID: nullString(r.OriginalDocumentID),
		DocumentID:         nullString(r.DocumentID),
		DerivedFromID:      nullString(r.DerivedFromID),
		CameraMake:         nullString(r.Make),
		CameraModel:        nullString(r.CameraModel),
		CameraSerial:       nullString(r.SerialNumber),
		LensModel:          nullString(r.LensModel),
		FilenameStem:       nullString(naming.Stem(r.FileName)),
		SourcePathHash:     sourcePathHash,
		UploadedByUserID:   sql.NullInt64{Int64: uploadedByUserID, Valid: uploadedByUserID != 0},
		UploadCameraModel:  nullString(r.UploadCameraModel),
		ProbeFingerprint:   r.ProbeFingerprint,
	}
	if r.PHash != nil {
		params.Phash = sql.NullInt64{Int64: *r.PHash, Valid: true}
	}
	if r.CapturedAt != nil {
		params.CapturedAtUnix = sql.NullInt64{Int64: r.CapturedAt.Unix(), Valid: true}
	}
	if r.UploadCapturedAtUnix != nil {
		params.UploadCapturedAtUnix = sql.NullInt64{Int64: *r.UploadCapturedAtUnix, Valid: true}
	}

	node, err := q.InsertMediaNode(ctx, params)
	if err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("insert media node: %w", err)
	}
	if err := db.RecordFullHashSource(ctx, q, node.ID, fullHash, db.HashSourceServer); err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("record full_hash provenance: %w", err)
	}
	if r.CreatorAgentID != "" {
		if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{
			NodeUuid: node.NodeUuid,
			AgentID:  r.CreatorAgentID,
		}); err != nil {
			return sqlcgen.MediaNode{}, fmt.Errorf("record node creator: %w", err)
		}
	}
	if err := recordNodeOrigin(ctx, q, node.ID, r, predecessorID); err != nil {
		return sqlcgen.MediaNode{}, fmt.Errorf("record node origin: %w", err)
	}
	if err := dirty.MarkTx(ctx, q, node.ID); err != nil {
		return sqlcgen.MediaNode{}, err
	}
	if err := persistAllMetadata(ctx, q, node.ID, r, log); err != nil {
		return sqlcgen.MediaNode{}, err
	}
	return node, nil
}

func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

const metadataCap = 64 // per-node metadata row cap -- overflow is logged, never fatal

// cappedSortedKeys returns kv's keys in sorted order, truncated to maxRows.
// Sorting first makes truncation deterministic; logging the drop at DEBUG
// (never an error) means one over-tagged file can't fail a whole scan.
// Shared by persistMetadata and reconcileMetadata so the cap is applied
// identically regardless of which write path is used -- see reconcileMetadata's
// doc comment for why the cap must be applied BEFORE any unchanged-value diff.
func cappedSortedKeys(kv map[string]string, maxRows int, nodeID int64, source string, log *slog.Logger) []string {
	if len(kv) == 0 || maxRows <= 0 {
		return nil
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > maxRows {
		log.Debug("pipeline: node_metadata overflow dropped", "nodeID", nodeID, "source", source, "dropped", len(keys)-maxRows)
		keys = keys[:maxRows]
	}
	return keys
}

// persistMetadata writes kv as node_metadata rows inside the caller's write
// transaction, in sorted-key order so cap truncation is deterministic.
// Overflow past maxRows is logged at DEBUG and dropped, never an error --
// one over-tagged file must not fail a whole scan. That "logged and dropped"
// guarantee covers cap overflow only: a hard insert error still aborts the
// enclosing Commit transaction, so node and metadata land together or not at
// all. Used where the node is known brand new (insertNewNode and
// commitVersionCollision's successor) -- there every row is unconditionally
// new, so reconcileMetadata's pre-read-and-diff below would be pure overhead.
// The inherit-metadata backfill (PersistExifMetadata, #157) is an intentional
// additional caller on an EXISTING node: a single on-demand request, where
// the idempotent upsert is negligible cost next to the reconcile pre-read
// and diff the per-scan touch/rebase path pays.
func persistMetadata(ctx context.Context, q *sqlcgen.Queries, nodeID int64, source string, kv map[string]string, maxRows int, log *slog.Logger) error {
	for _, k := range cappedSortedKeys(kv, maxRows, nodeID, source, log) {
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: nodeID, Source: source, Key: k, Value: kv[k],
		}); err != nil {
			return fmt.Errorf("insert node_metadata %s/%s: %w", source, k, err)
		}
	}
	return nil
}

// persistAllMetadata writes both r's exiftool and ffprobe metadata against
// nodeID unconditionally. Only for the two call sites where nodeID is known
// brand new (insertNewNode, commitVersionCollision's successor) -- for a
// touched/rebased node (see #86), use reconcileAllMetadata instead so an
// unchanged file doesn't rewrite every row on every scan pass (#105).
func persistAllMetadata(ctx context.Context, q *sqlcgen.Queries, nodeID int64, r Result, log *slog.Logger) error {
	exif := exifMetadata(r)
	if err := persistMetadata(ctx, q, nodeID, "exiftool", exif, metadataCap, log); err != nil {
		return err
	}
	if err := persistMetadata(ctx, q, nodeID, "ffprobe", ffprobeMetadata(r), metadataCap, log); err != nil {
		return err
	}
	if err := persistMetadata(ctx, q, nodeID, "internal", internalMetadata(r), metadataCap, log); err != nil {
		return err
	}
	if err := refreshRawModelClockOffset(ctx, q, nodeID); err != nil {
		return err
	}
	if err := refreshEmbeddedFields(ctx, q, nodeID, exif, nil, r.ExifProbed); err != nil {
		return err
	}
	return refreshEmbeddedTags(ctx, q, nodeID, exif, nil, r.ExifProbed)
}

// refreshRawModelClockOffset projects the clock offset keyed by the file's own
// model onto a node stored under another camera name. The insert and update
// queries see only camera_model, so this runs once the raw row is written. A
// reconcile also calls it when the raw row was removed, so the applied offset
// follows the view; the query no-ops when the offset is unchanged.
func refreshRawModelClockOffset(ctx context.Context, q *sqlcgen.Queries, nodeID int64) error {
	if err := q.RefreshNodeClockOffset(ctx, nodeID); err != nil {
		return fmt.Errorf("refresh clock offset for raw camera model: %w", err)
	}
	// The clock offset and the metadata this node was just written with are
	// what the local capture offset reads, so resolve it from them here.
	if _, _, err := captureoffset.ApplyOwn(ctx, q, nodeID); err != nil {
		return fmt.Errorf("resolve capture offset: %w", err)
	}
	return nil
}

// expireMovedSuggestions expires the pending location proposals computed from
// before's capture time or clock offset if the node's stored ones differ now.
func expireMovedSuggestions(ctx context.Context, q *sqlcgen.Queries, before sqlcgen.MediaNode) error {
	if err := q.ExpirePendingSuggestionsIfCaptureMoved(ctx, sqlcgen.ExpirePendingSuggestionsIfCaptureMovedParams{
		NodeID:                before.ID,
		PreviousCorrectedUnix: before.CapturedAtCorrectedUnix,
		PreviousOffsetSeconds: before.CaptureClockOffsetSeconds,
	}); err != nil {
		return fmt.Errorf("expire location suggestions of node %d: %w", before.ID, err)
	}
	return nil
}

// refreshEmbeddedTags re-derives nodeID's embedded tags (internal/tags) in
// the caller's transaction when a keyword key (probe.KeywordKeys) in exif is
// new or differs from prior (nil: every keyword key counts as new). A
// keyword key in prior that this probe no longer reports is deleted first:
// the file's keywords were removed, and node_metadata is otherwise
// upsert-only. Only a pass where exiftool actually ran (probed, from
// Result.ExifProbed) deletes: exiftool absent or failing never does, while a
// file whose only allowlisted tags were its keywords still loses them. Lineage below the node follows on the
// coalesced people/tag loop (internal/sync), not per committed file.
func refreshEmbeddedTags(ctx context.Context, q *sqlcgen.Queries, nodeID int64, exif map[string]string, prior map[metadataRowKey]string, probed bool) error {
	changed := false
	for key := range probe.KeywordKeys {
		old, seen := prior[metadataRowKey{"exiftool", key}]
		v, ok := exif[key]
		switch {
		case !ok && seen && probed:
			if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: nodeID, Source: "exiftool", Key: key}); err != nil {
				return fmt.Errorf("delete node_metadata %s: %w", key, err)
			}
			changed = true
		case ok && (!seen || old != v):
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if _, err := tags.RefreshEmbeddedTx(ctx, q, []int64{nodeID}); err != nil {
		return fmt.Errorf("refresh embedded tags: %w", err)
	}
	return nil
}

// refreshEmbeddedFields re-derives nodeID's embedded asset_fields rows
// (internal/fields) in the caller's transaction when a field key
// (fields.MetadataKeys) in exif is new or differs from prior (nil: every
// key counts as new). A user value on the same field is never touched, so
// it stays effective while the file's value updates underneath it.
//
// As for keywords, a field key in prior that this probe no longer reports
// is deleted first (the file's caption or rating was removed), but only on
// a pass where exiftool actually ran (probed).
func refreshEmbeddedFields(ctx context.Context, q *sqlcgen.Queries, nodeID int64, exif map[string]string, prior map[metadataRowKey]string, probed bool) error {
	changed := false
	for key := range fields.MetadataKeys {
		old, seen := prior[metadataRowKey{"exiftool", key}]
		v, ok := exif[key]
		switch {
		case !ok && seen && probed:
			if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: nodeID, Source: "exiftool", Key: key}); err != nil {
				return fmt.Errorf("delete node_metadata %s: %w", key, err)
			}
			changed = true
		case ok && (!seen || old != v):
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if _, err := fields.RefreshEmbeddedTx(ctx, q, []int64{nodeID}); err != nil {
		return fmt.Errorf("refresh embedded fields: %w", err)
	}
	return nil
}

// reconcileMetadata writes only the rows in kv (after the same sort+cap
// persistMetadata applies) whose value differs from -- or is absent from --
// prior. prior is keyed by (source, key) and covers the node's full existing
// row set, read once by reconcileAllMetadata before either source is
// reconciled. The cap MUST be applied before this diff, not after: a key
// truncated past metadataCap must never be compared against prior, or a
// large, stable metadata set would spuriously "change" every pass as its
// tail keys sort in and out of the capped window. Returns the number of rows
// actually upserted, for Stats.MetadataWritten.
func reconcileMetadata(ctx context.Context, q *sqlcgen.Queries, nodeID int64, source string, kv map[string]string, maxRows int, prior map[metadataRowKey]string, log *slog.Logger) (int, error) {
	written := 0
	for _, k := range cappedSortedKeys(kv, maxRows, nodeID, source, log) {
		v := kv[k]
		if old, ok := prior[metadataRowKey{source, k}]; ok && old == v {
			continue // unchanged -- see #105, skip the redundant write
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: nodeID, Source: source, Key: k, Value: v,
		}); err != nil {
			return written, fmt.Errorf("insert node_metadata %s/%s: %w", source, k, err)
		}
		written++
	}
	return written, nil
}

// metadataRowKey is node_metadata's natural key minus node_id (the read in
// reconcileAllMetadata is already scoped to one node_id).
type metadataRowKey struct {
	source string
	key    string
}

// reconcileAllMetadata is persistAllMetadata's counterpart for a node that
// might already have metadata: the touched branch (commitOne) and the
// rebase/move branch (commitNoLiveNode, watcher.rebaseIfMoved), both #86's
// backfill paths. It pre-reads the node's existing rows in the same write
// transaction and only upserts rows that are new or genuinely changed --
// InsertNodeMetadata's ON CONFLICT DO UPDATE keeps a naive persistAllMetadata
// call correct here too, just wastefully so: every unchanged file on every
// scan pass was otherwise rewriting its full metadata set (#105).
//
// Since #197 it also refreshes media_nodes' promoted EXIF/XMP columns
// (camera_model, lens_model, camera_serial, original_document_id, document_id,
// derived_from_id) from the freshly-probed Result, with the same diff-first,
// non-empty-values-only contract as the node_metadata reconcile. This is what
// makes #188 safe: an in-place metadata write (inherit-metadata) now refreshes
// fast_hash so the node touches instead of version-colliding, and the touch
// repopulates the columns -- including a XMP-xmpMM:DerivedFromDocumentID that, before
// #188, only reached media_nodes.derived_from_id because the collision happened
// to re-run insertNewNode.
//
// It also resets the node's thumbnail and READY preview clip when the re-read
// changes internal:color_profile or ffprobe:hdr (regenerateOnDisplayChange).
//
// stats may be nil (watcher.rebaseIfMoved has no *Stats in scope, being
// called from inside an InTx closure returning bare error) -- in that case
// the written counts are logged at DEBUG instead of accumulated.
func reconcileAllMetadata(ctx context.Context, q *sqlcgen.Queries, node sqlcgen.MediaNode, r Result, stats *Stats, log *slog.Logger) error {
	exif := exifMetadata(r)
	ffprobe := ffprobeMetadata(r)
	internal := internalMetadata(r)
	// A successful audio probe must be able to delete cover rows even when
	// this pass derives no ffprobe keys of its own. exiftool's size rows
	// are deleted only when exiftool actually ran.
	clearAudioPicture := mediatype.IsAudio(r.FileExt) && (r.FFProbe != nil || r.ExifProbed)
	if len(exif) > 0 || len(ffprobe) > 0 || len(internal) > 0 || r.ExifProbed || clearAudioPicture {
		// Only spend a ListNodeMetadata read on the writer connection when
		// the probe actually derived rows to diff against. The pre-#105
		// persistAllMetadata path made zero DB calls when neither tool
		// produced anything (cappedSortedKeys' len(kv)==0 short-circuit);
		// reconcileAllMetadata must preserve that. A node that derives
		// nothing on this pass -- exiftool/ffprobe absent from PATH, or a
		// genuinely probe-less file -- skips the read and simply keeps its
		// existing rows untouched. A pass where exiftool ran but reported
		// nothing allowlisted (r.ExifProbed) still reads: a file whose only
		// allowlisted tags were its keywords must lose them once removed.
		prior, err := metadataByKey(ctx, q, node.ID)
		if err != nil {
			return err
		}
		// A hand-set capture time keeps its source: the probe's own source
		// row would turn it back into a file time (the time itself is held by
		// UpdateMediaNodePromotedColumns' guard).
		if prior[metadataRowKey{"internal", probe.CaptureTimeSourceMetadataKey}] == probe.CaptureSourceUser {
			delete(internal, probe.CaptureTimeSourceMetadataKey)
		}

		written, err := reconcileMetadata(ctx, q, node.ID, "exiftool", exif, metadataCap, prior, log)
		if err != nil {
			return err
		}
		n, err := reconcileMetadata(ctx, q, node.ID, "ffprobe", ffprobe, metadataCap, prior, log)
		if err != nil {
			return err
		}
		written += n
		if clearAudioPicture {
			if err := clearStaleAudioPictureMetadata(ctx, q, node.ID, ffprobe, exif, prior, r.FFProbe != nil, r.ExifProbed); err != nil {
				return err
			}
		}
		m, err := reconcileMetadata(ctx, q, node.ID, "internal", internal, metadataCap, prior, log)
		if err != nil {
			return err
		}
		written += m
		if r.ExifProbed {
			if err := clearStaleConflictMetadata(ctx, q, node.ID, internal, prior); err != nil {
				return err
			}
			if err := clearStaleEditSettings(ctx, q, node.ID, internal, prior); err != nil {
				return err
			}
			if !r.ContainerOrientationUnknown {
				if err := clearStaleContainerOrientation(ctx, q, node.ID, internal, prior); err != nil {
					return err
				}
			}
		}
		if err := refreshEmbeddedTags(ctx, q, node.ID, exif, prior, r.ExifProbed); err != nil {
			return err
		}
		if err := refreshEmbeddedFields(ctx, q, node.ID, exif, prior, r.ExifProbed); err != nil {
			return err
		}
		if err := regenerateOnDisplayChange(ctx, q, node.ID, ffprobe, internal, prior); err != nil {
			return err
		}

		if stats != nil {
			stats.MetadataWritten += written
		} else if written > 0 {
			log.Debug("pipeline: node_metadata reconciled", "nodeID", node.ID, "written", written)
		}
	}

	// Promoted-column reconcile runs even when r derives no free-form rows: a
	// file whose only EXIF field is a promoted one (e.g. Model) still needs
	// its media_nodes column refreshed -- and when the probe is absent, the
	// non-empty-only rule inside reconcilePromotedColumns makes this a no-op.
	if refreshed, err := reconcilePromotedColumns(ctx, q, node, r); err != nil {
		return err
	} else if refreshed {
		if stats != nil {
			stats.PromotedColumnsRefreshed++
		} else {
			log.Debug("pipeline: media_nodes promoted columns reconciled", "nodeID", node.ID)
		}
	}
	// After the promoted columns: their update recomputes the offset from the
	// stored camera_model alone.
	if err := refreshRawModelClockOffset(ctx, q, node.ID); err != nil {
		return err
	}
	if err := expireMovedSuggestions(ctx, q, node); err != nil {
		return err
	}
	if r.ProbeFingerprint != "" && r.ProbeFingerprint != node.ProbeFingerprint {
		if err := q.UpdateMediaNodeProbeFingerprint(ctx, sqlcgen.UpdateMediaNodeProbeFingerprintParams{
			ID:               node.ID,
			ProbeFingerprint: r.ProbeFingerprint,
		}); err != nil {
			return fmt.Errorf("update media_nodes probe_fingerprint: %w", err)
		}
	}
	return nil
}

// regenerateOnDisplayChange resets a node's thumbnail and preview clip when a
// re-read changed a value the display transform is chosen from
// (internal:color_profile, ffprobe:hdr), so the next worker pass renders them
// with the right transform. An absent row counts as "". A probe that derives
// no value for a key leaves the stored row alone (reconcileMetadata never
// deletes), so only a derived value that differs from prior counts as a change.
// InvalidatePreviewClip touches only a READY clip. The regeneration overwrites
// the cached files, so no cache delete is needed.
func regenerateOnDisplayChange(ctx context.Context, q *sqlcgen.Queries, nodeID int64, ffprobe, internal map[string]string, prior map[metadataRowKey]string) error {
	changed := false
	if v, ok := internal[probe.ColorProfileMetadataKey]; ok && v != prior[metadataRowKey{"internal", probe.ColorProfileMetadataKey}] {
		changed = true
	}
	if v, ok := ffprobe[probe.FFProbeKeyHDR]; ok && v != prior[metadataRowKey{"ffprobe", probe.FFProbeKeyHDR}] {
		changed = true
	}
	if !changed {
		return nil
	}
	if err := q.InvalidateThumbnail(ctx, nodeID); err != nil {
		return fmt.Errorf("invalidate thumbnail after display-profile change: %w", err)
	}
	if err := q.InvalidatePreviewClip(ctx, nodeID); err != nil {
		return fmt.Errorf("invalidate preview clip after display-profile change: %w", err)
	}
	return nil
}

func metadataByKey(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (map[metadataRowKey]string, error) {
	rows, err := q.ListNodeMetadata(ctx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("list node_metadata for reconcile: %w", err)
	}
	byKey := make(map[metadataRowKey]string, len(rows))
	for _, row := range rows {
		byKey[metadataRowKey{row.Source, row.Key}] = row.Value
	}
	return byKey, nil
}

// audioPictureKeys are the ffprobe rows that come from a video stream.
// Standalone audio never writes them; a later probe deletes any already stored.
var audioPictureKeys = map[string]struct{}{
	"width": {}, "height": {}, "video_codec": {},
	probe.FFProbeKeyFPS:            {},
	probe.FFProbeKeyFrameRate:      {},
	probe.FFProbeKeyAvgFrameRate:   {},
	probe.FFProbeKeyRotation:       {},
	probe.FFProbeKeyColorTransfer:  {},
	probe.FFProbeKeyColorPrimaries: {},
	probe.FFProbeKeyColorSpace:     {},
	probe.FFProbeKeyPixFmt:         {},
	probe.FFProbeKeyBitDepth:       {},
	probe.FFProbeKeyHDR:            {},
}

// clearStaleAudioPictureMetadata deletes picture rows a previous probe
// stored for an audio file. Both sources are otherwise upsert-only, so
// dropping the keys from the writers would leave the cover in place.
// ffprobe keys are removed only when ffprobe ran this pass, and exiftool
// width/height only when exiftool ran. A key still derived is kept.
func clearStaleAudioPictureMetadata(ctx context.Context, q *sqlcgen.Queries, nodeID int64, ffprobe, exif map[string]string, prior map[metadataRowKey]string, probedFF, probedExif bool) error {
	for row := range prior {
		switch {
		case row.source == "ffprobe" && probedFF:
			if _, picture := audioPictureKeys[row.key]; !picture {
				continue
			}
			if _, keep := ffprobe[row.key]; keep {
				continue
			}
		case row.source == "exiftool" && probedExif && (row.key == "width" || row.key == "height"):
			if _, keep := exif[row.key]; keep {
				continue
			}
		default:
			continue
		}
		if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: nodeID, Source: row.source, Key: row.key}); err != nil {
			return fmt.Errorf("delete stale audio picture metadata %s/%s: %w", row.source, row.key, err)
		}
	}
	return nil
}

// editSettingsAtKey is the internal metadata row that marks a file whose XMP
// sidecar holds develop settings, with the sidecar's mtime (v_edit_state).
const editSettingsAtKey = "internal:lc_settings_at"

// clearStaleEditSettings deletes the develop settings marker a probe no longer
// finds. Call it only after a probe that ran exiftool.
func clearStaleEditSettings(ctx context.Context, q *sqlcgen.Queries, nodeID int64, internal map[string]string, prior map[metadataRowKey]string) error {
	if _, stored := prior[metadataRowKey{"internal", editSettingsAtKey}]; !stored || internal[editSettingsAtKey] != "" {
		return nil
	}
	if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: nodeID, Source: "internal", Key: editSettingsAtKey}); err != nil {
		return fmt.Errorf("delete node_metadata %s: %w", editSettingsAtKey, err)
	}
	return nil
}

// Remove old warnings that the latest probe no longer reports.
func clearStaleContainerOrientation(ctx context.Context, q *sqlcgen.Queries, nodeID int64, internal map[string]string, prior map[metadataRowKey]string) error {
	key := probe.ContainerOrientationMetadataKey
	if _, stored := prior[metadataRowKey{"internal", key}]; !stored || internal[key] != "" {
		return nil
	}
	if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: nodeID, Source: "internal", Key: key}); err != nil {
		return fmt.Errorf("delete node_metadata %s: %w", key, err)
	}
	return nil
}

func clearStaleConflictMetadata(ctx context.Context, q *sqlcgen.Queries, nodeID int64, internal map[string]string, prior map[metadataRowKey]string) error {
	deleteRow := func(row metadataRowKey) error {
		if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: nodeID, Source: row.source, Key: row.key}); err != nil {
			return fmt.Errorf("delete stale node_metadata %s: %w", row.key, err)
		}
		return nil
	}
	for row := range prior {
		if row.source != "internal" || (!strings.HasPrefix(row.key, probe.ConflictMetadataPrefix) && !strings.HasPrefix(row.key, probe.ConflictSidecarPrefix) &&
			row.key != CaptureTZMetadataKey && row.key != CaptureTZSourceMetadataKey && row.key != cameramodel.RawKey &&
			row.key != probe.CaptureFileOffsetMetadataKey) {
			continue
		}
		if _, ok := internal[row.key]; !ok {
			if err := deleteRow(row); err != nil {
				return err
			}
		}
	}
	return nil
}

// reconcilePromotedColumns refreshes media_nodes' promoted EXIF/XMP columns
// (camera_model, lens_model, camera_serial, original_document_id, document_id,
// derived_from_id, captured_at_unix) and phash from a freshly-probed Result, on
// the touched/rebased branches that never re-run insertNewNode (#197, #204).
//
// captured_at_unix uses the same overwrite-on-differ contract as the other
// six, not fill-only-when-NULL. That needed reasoning through, since it's the
// one promoted column HeuristicSpatialTemporalResolver queries directly via
// ix_media_nodes_camera_time:
//
//   - Edges are never deleted and UpsertMediaEdge only ever raises confidence
//     (MAX(excluded, stored)), so re-resolution is monotone: it can upgrade
//     or leave an edge, never downgrade or delete one. A captured_at_unix
//     that changes here can therefore strand an already-committed Tier-3
//     edge whose ±2s window no longer holds -- at its old (still valid at
//     the time) confidence, not corrupted -- with nothing to walk it back.
//     Accepted: leaving a superseded edge in place, for a human REJECT to
//     clear, is this repo's universal posture for edges already (no
//     deletes, no cascades), and a fill-only-when-NULL rule would buy safety
//     from this case at the cost of an unexplainable asymmetry against the
//     six sibling columns plus never letting a camera-clock correction
//     propagate.
//   - Re-resolution is one-directional: resolveEdgesForBatch re-resolves
//     every node committed in the current scan batch (touched nodes
//     included), so the node whose captured_at_unix just changed is
//     re-resolved in the same pass -- but nodes that already resolved
//     *against* it are not. A repaired blind spot on this node's own next
//     resolve, not a retroactive fix for its peers.
//   - inherit-metadata copies a parent's camera_serial/lens_model/captured
//     time into the child, so promoting captured_at_unix can make the child
//     score a "match" against the very parent whose timestamp it just
//     inherited (0.70 base + 0.10 same lens + 0.09 pHash = 0.89, above
//     Tier-3's 0.85 auto-accept). This is benign: every resolver (both
//     Tier-2 ones and this one) derives Candidate.Rel from the same
//     inferRelationship(childFileName, childExt, parentExt) -- a pure
//     function of the pair -- so this Tier-3 candidate always lands in the
//     same (parent, child, rel) group mergeCandidates already collapses via
//     MAX(confidence), never a second edge alongside the stronger Tier-2 one
//     PickWinningParent selected.
//
// No data-correction migration (contrast #132's 00006) is needed for
// existing rows: a stale or NULL captured_at_unix here is repaired by the
// node's very next Touched pass, unlike an edge already written
// AUTO_ACCEPTED, which UpsertMediaEdge's confidence-only-increases rule can
// never fix via rescan alone.
//
// Only a NON-EMPTY fresh value may overwrite a column, and only when it
// differs from what's stored: a probe that ran but genuinely found no value
// for a tag -- or a probe that never ran at all (exiftool absent from PATH) --
// must not clear a column. This is the same one-directional contract
// reconcileMetadata applies to node_metadata (never delete, only add/update
// changed values), so an absent probe degrades to a no-op rather than a
// destructive wipe. phash follows the same rule: a nil Result.PHash never clears
// a stored phash, and a non-nil differing Result.PHash updates media_nodes.phash
// via UpdateMediaNodePHash. Returns true when an UPDATE (promoted columns,
// phash, or both) was actually issued.
func reconcilePromotedColumns(ctx context.Context, q *sqlcgen.Queries, node sqlcgen.MediaNode, r Result) (bool, error) {
	params := sqlcgen.UpdateMediaNodePromotedColumnsParams{ID: node.ID}
	changed := false
	assign := func(fresh string, stored sql.NullString, target *sql.NullString) {
		if fresh != "" && stored.String != fresh {
			*target = sql.NullString{String: fresh, Valid: true}
			changed = true
		} else {
			*target = stored
		}
	}
	assign(r.OriginalDocumentID, node.OriginalDocumentID, &params.OriginalDocumentID)
	assign(r.DocumentID, node.DocumentID, &params.DocumentID)
	assign(r.DerivedFromID, node.DerivedFromID, &params.DerivedFromID)
	assign(r.Make, node.CameraMake, &params.CameraMake)
	assign(r.CameraModel, node.CameraModel, &params.CameraModel)
	assign(r.SerialNumber, node.CameraSerial, &params.CameraSerial)
	assign(r.LensModel, node.LensModel, &params.LensModel)

	// captured_at_unix is INTEGER, not TEXT, and Result carries it as a
	// *time.Time -- it can't go through assign's sql.NullString closure.
	// Same non-empty-only contract: a nil CapturedAt (exiftool absent from
	// PATH, or a file with genuinely no DateTimeOriginal) must not clear a
	// stored value.
	params.CapturedAtUnix = node.CapturedAtUnix
	if r.CapturedAt != nil && !r.CapturedAt.IsZero() {
		if fresh := r.CapturedAt.Unix(); !node.CapturedAtUnix.Valid || node.CapturedAtUnix.Int64 != fresh {
			params.CapturedAtUnix = sql.NullInt64{Int64: fresh, Valid: true}
			changed = true
		}
	}

	if changed {
		if err := q.UpdateMediaNodePromotedColumns(ctx, params); err != nil {
			return false, fmt.Errorf("refresh media_nodes promoted columns: %w", err)
		}
	}

	phashChanged := false
	if r.PHash != nil && (!node.Phash.Valid || node.Phash.Int64 != *r.PHash) {
		if err := q.UpdateMediaNodePHash(ctx, sqlcgen.UpdateMediaNodePHashParams{
			ID:    node.ID,
			Phash: sql.NullInt64{Int64: *r.PHash, Valid: true},
		}); err != nil {
			return false, fmt.Errorf("refresh media_nodes phash: %w", err)
		}
		phashChanged = true
	}

	return changed || phashChanged, nil
}

// exifMetadata assembles the source='exiftool' rows for a fresh node: the
// typed fields (grouped tag names) plus the allowlisted Raw subset.
func exifMetadata(r Result) map[string]string {
	kv := make(map[string]string, len(r.ExifRaw)+7)
	if r.Make != "" {
		kv["EXIF:Make"] = r.Make
	}
	if r.LensModel != "" {
		kv["EXIF:LensModel"] = r.LensModel
	}
	if r.SerialNumber != "" {
		kv["EXIF:SerialNumber"] = r.SerialNumber
	}
	if r.GPSLatitude != nil {
		kv["Composite:GPSLatitude"] = strconv.FormatFloat(*r.GPSLatitude, 'f', -1, 64)
	}
	if r.GPSLongitude != nil {
		kv["Composite:GPSLongitude"] = strconv.FormatFloat(*r.GPSLongitude, 'f', -1, 64)
	}
	for key, v := range map[string]*float64{
		"Composite:GPSAltitude": r.GPSAltitude,
		"DJI:RelativeAltitude":  r.RelativeAltitude,
		"DJI:AbsoluteAltitude":  r.AbsoluteAltitude,
	} {
		if v != nil {
			kv[key] = strconv.FormatFloat(*v, 'f', -1, 64)
		}
	}
	if !mediatype.IsAudio(r.FileExt) && r.ImageWidth > 0 && r.ImageHeight > 0 {
		kv["width"] = strconv.Itoa(r.ImageWidth)
		kv["height"] = strconv.Itoa(r.ImageHeight)
	}
	// The allowlist is re-applied here (not only in selectExifRaw) so the
	// unit test can bypass selectExifRaw by feeding ExifRaw directly, and so
	// hand-built Results are filtered too -- defense-in-depth so the two
	// filters can't drift.
	for k, v := range r.ExifRaw {
		if exifRawAllowlist[k] {
			kv[k] = v
		}
	}
	return kv
}

// ffprobeMetadata assembles the source='ffprobe' rows for a fresh node.
// Structured fields only -- size_bytes is already a column, and RawJSON is
// out of scope by design (#34).
//
// Standalone audio keeps the container and audio-stream rows (duration,
// codecs, channels, sample rate, start timecode). A cover image is a video
// stream to ffprobe; those picture and production fields are not stored,
// so an embedded cover cannot give the file dimensions or a video grade.
func ffprobeMetadata(r Result) map[string]string {
	f := r.FFProbe
	if f == nil {
		return nil
	}
	// picture is false for an audio extension. parseFFProbeJSON already skips
	// a stream with disposition.attached_pic set, so this gate only binds a
	// cover reported as an ordinary video stream (attached_pic 0). A genuine
	// video that happens to carry an audio extension loses these rows: the
	// extension is what the library calls audio.
	picture := !mediatype.IsAudio(r.FileExt)
	kv := make(map[string]string, 20)
	if f.FormatName != "" {
		kv["format_name"] = f.FormatName
	}
	if f.DurationSeconds != nil {
		kv["duration_seconds"] = strconv.FormatFloat(*f.DurationSeconds, 'f', -1, 64)
	}
	if picture && f.VideoCodec != "" {
		kv["video_codec"] = f.VideoCodec
	}
	if f.AudioCodec != "" {
		kv["audio_codec"] = f.AudioCodec
	}
	if picture && f.Width > 0 {
		kv["width"] = strconv.Itoa(f.Width)
	}
	if picture && f.Height > 0 {
		kv["height"] = strconv.Itoa(f.Height)
	}
	// Video production fields (#741), under stable "ffprobe:" keys
	// (docs/schema.md "Video production fields").
	// The web/agent upload path (internal/httpapi/upload_engine.go) writes
	// only format_name, video_codec and audio_codec; an uploaded clip gains
	// these rows on the next full scan of its location.
	set := func(key, v string) {
		if v != "" {
			kv[key] = v
		}
	}
	if picture && f.FPS != nil {
		// Three decimals: 30000/1001 reads "29.97", which is how an editor
		// names it; the exact rationals are ffprobe:avg_frame_rate and
		// ffprobe:frame_rate.
		kv[probe.FFProbeKeyFPS] = strconv.FormatFloat(math.Round(*f.FPS*1000)/1000, 'f', -1, 64)
	}
	if picture {
		set(probe.FFProbeKeyFrameRate, f.FrameRate)
		set(probe.FFProbeKeyAvgFrameRate, f.AvgFrameRate)
		if f.Rotation != nil {
			kv[probe.FFProbeKeyRotation] = strconv.Itoa(*f.Rotation)
		}
		set(probe.FFProbeKeyColorTransfer, f.ColorTransfer)
		set(probe.FFProbeKeyColorPrimaries, f.ColorPrimaries)
		set(probe.FFProbeKeyColorSpace, f.ColorSpace)
		set(probe.FFProbeKeyPixFmt, f.PixFmt)
		if f.BitDepth > 0 {
			kv[probe.FFProbeKeyBitDepth] = strconv.Itoa(f.BitDepth)
		}
		set(probe.FFProbeKeyHDR, f.HDR())
	}
	set(probe.FFProbeKeyStartTimecode, f.StartTimecode)
	if f.AudioChannels > 0 {
		kv[probe.FFProbeKeyAudioChannels] = strconv.Itoa(f.AudioChannels)
	}
	if f.AudioSampleRate > 0 {
		kv[probe.FFProbeKeyAudioSampleRate] = strconv.Itoa(f.AudioSampleRate)
	}
	return kv
}

// internalMetadata assembles the source='internal' rows derived from probe
// fields (such as which tag produced captured_at_unix or where a video pHash
// frame was sampled).
func internalMetadata(r Result) map[string]string {
	kv := make(map[string]string, 2+2*len(r.MetadataConflicts))
	for key, conflict := range r.MetadataConflicts {
		kv[probe.ConflictMetadataPrefix+key] = conflict.Embedded
		kv[probe.ConflictSidecarPrefix+key] = conflict.Sidecar
	}
	if r.CapturedAtSource != "" {
		kv[probe.CaptureTimeSourceMetadataKey] = r.CapturedAtSource
	}
	if r.CaptureFileOffsetMin != nil {
		kv[probe.CaptureFileOffsetMetadataKey] = strconv.Itoa(*r.CaptureFileOffsetMin)
	}
	if r.CaptureTZ != "" {
		kv[CaptureTZMetadataKey] = r.CaptureTZ
		kv[CaptureTZSourceMetadataKey] = r.CaptureTZSource
	}
	if r.PHashSource != "" {
		kv[probe.PHashSourceMetadataKey] = r.PHashSource
	}
	if r.CameraModelRaw != "" {
		kv[cameramodel.RawKey] = r.CameraModelRaw
	}
	if r.EditSettingsAt != nil {
		kv[editSettingsAtKey] = strconv.FormatInt(*r.EditSettingsAt, 10)
	}
	if r.ContainerOrientation != 0 {
		kv[probe.ContainerOrientationMetadataKey] = strconv.Itoa(r.ContainerOrientation)
	}
	if r.FFProbe != nil && r.FFProbe.ColorProfile != "" {
		kv[probe.ColorProfileMetadataKey] = r.FFProbe.ColorProfile
	}
	if r.FFProbe != nil && r.FFProbe.DJIExposure != nil {
		e := r.FFProbe.DJIExposure
		if e.ISO != "" {
			kv[probe.DJIKeyISO] = e.ISO
		}
		if e.ISORange != "" {
			kv[probe.DJIKeyISORange] = e.ISORange
		}
		if e.ShutterSpeed != "" {
			kv[probe.DJIKeyShutterSpeed] = e.ShutterSpeed
		}
		if e.ColorTemperature != "" {
			kv[probe.DJIKeyColorTemperature] = e.ColorTemperature
		}
		if e.FNumber != "" {
			kv[probe.DJIKeyFNumber] = e.FNumber
		}
	}
	if len(kv) == 0 {
		return nil
	}
	return kv
}

// PersistExifMetadata upserts a node's exiftool-derived metadata rows from a
// probe.ExifResult, reusing the scan's own allowlist + row cap. Used by the
// inherit-metadata endpoint (#54) so node_metadata stays consistent with a
// file that was just rewritten in place -- otherwise the DB metadata store
// and a second inheritance would re-plan from stale (empty) values until the
// next scan. The caller owns bounding ctx (the httpapi handler wraps the
// exiftool re-read in InheritWriteTimeout): this function does no deadline
// of its own, matching probe.Exif's contract.
//
// Deliberately does NOT touch media_nodes' promoted columns at all,
// including captured_at_unix (#204, resolved). One write path owns
// promotion: the scan's touched/rebased backfill (reconcileAllMetadata ->
// reconcilePromotedColumns) refreshes every promoted column -- camera_model,
// camera_serial, lens_model, original_document_id, document_id,
// derived_from_id, and captured_at_unix -- from a freshly-probed file, and
// #188 keeps fast_hash in agreement so an in-place write (this endpoint)
// takes that Touched branch on the next scan instead of colliding. Giving
// this endpoint a second, on-demand path to the same columns would be
// redundant at best; #185 already flagged this backfill as best-effort
// (logged, not returned) and ctx-derived, so it's a strictly less reliable
// place to promote from than the scan itself. The practical effect: after an
// inherit-metadata call, a child's node_metadata carries an inherited
// EXIF:DateTimeOriginal (via ExifRaw/exifRawAllowlist, not through this
// Result literal -- CapturedAt/CameraModel are intentionally left unset
// here) while captured_at_unix and the other promoted columns stay at their
// prior values until the next scan promotes them. LoadTagSet is unaffected
// in the meantime (it prefers node_metadata), so this is a temporary
// divergence between the two metadata stores, not a live bug in the
// inheritance endpoint itself.
func PersistExifMetadata(ctx context.Context, database *db.DB, nodeID int64, exif *probe.ExifResult, log *slog.Logger) error {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if exif == nil {
		return nil
	}
	r := Result{
		Make:                 exif.Make,
		LensModel:            exif.LensModel,
		SerialNumber:         exif.SerialNumber,
		GPSLatitude:          exif.GPSLatitude,
		GPSLongitude:         exif.GPSLongitude,
		GPSAltitude:          exif.GPSAltitude,
		RelativeAltitude:     exif.RelativeAltitude,
		AbsoluteAltitude:     exif.AbsoluteAltitude,
		ImageWidth:           exif.Width,
		ImageHeight:          exif.Height,
		CapturedAtSource:     exif.CapturedAtSource,
		CaptureFileOffsetMin: exif.CapturedAtOffsetMin,
		ContainerOrientation: exif.ContainerOrientation,
		EditSettingsAt:       exif.EditSettingsAt,
		ExifRaw:              selectExifRaw(exif.Raw),
		MetadataConflicts:    exif.MetadataConflicts,
		ExifProbed:           true,

		ContainerOrientationUnknown: exif.ContainerOrientationUnknown,
	}
	return database.InTx(ctx, func(q *sqlcgen.Queries) error {
		prior, err := metadataByKey(ctx, q, nodeID)
		if err != nil {
			return err
		}
		kv := exifMetadata(r)
		if err := persistMetadata(ctx, q, nodeID, "exiftool", kv, metadataCap, log); err != nil {
			return err
		}
		internal := internalMetadata(r)
		if internal == nil {
			internal = make(map[string]string, 2)
		}
		if prior[metadataRowKey{"internal", probe.CaptureTimeSourceMetadataKey}] == probe.CaptureSourceUser {
			delete(internal, probe.CaptureTimeSourceMetadataKey) // a hand-set time keeps its source
		}
		// This path re-reads tags only; it never resolves the capture zone,
		// so the zone a scan or the backfill recorded must survive it. Its
		// stored instant is already corrected, and without these rows the
		// backfill would read it as a wall time and shift it again.
		// The raw model likewise: this path never sets CameraModel.
		for _, key := range []string{CaptureTZMetadataKey, CaptureTZSourceMetadataKey, cameramodel.RawKey} {
			if v, ok := prior[metadataRowKey{"internal", key}]; ok {
				internal[key] = v
			}
		}
		if err := persistMetadata(ctx, q, nodeID, "internal", internal, metadataCap, log); err != nil {
			return err
		}
		if err := clearStaleConflictMetadata(ctx, q, nodeID, internal, prior); err != nil {
			return err
		}
		if err := clearStaleEditSettings(ctx, q, nodeID, internal, prior); err != nil {
			return err
		}
		if !r.ContainerOrientationUnknown {
			if err := clearStaleContainerOrientation(ctx, q, nodeID, internal, prior); err != nil {
				return err
			}
		}
		if err := refreshEmbeddedFields(ctx, q, nodeID, kv, prior, true); err != nil {
			return err
		}
		if err := refreshEmbeddedTags(ctx, q, nodeID, kv, prior, true); err != nil {
			return err
		}
		if _, _, err := captureoffset.ApplyOwn(ctx, q, nodeID); err != nil {
			return fmt.Errorf("resolve capture offset: %w", err)
		}
		return nil
	})
}

// nodePurged reports whether nodeID was permanently deleted (node_purges).
// A lookup error counts as not purged, which keeps the scan's older,
// conservative "unchanged bytes at a trashed path are the user's trash".
func nodePurged(ctx context.Context, q *sqlcgen.Queries, nodeID int64) bool {
	purged, err := q.IsNodePurged(ctx, nodeID)
	return err == nil && purged
}

// carryOverRejectedLocations keeps a person's rejected location suggestions
// in force across versions, both those made for the superseded node and those
// based on it, and withdraws the ones still open.
func carryOverRejectedLocations(ctx context.Context, q *sqlcgen.Queries, supersededID, successorID int64) error {
	if err := q.ExpireSupersededPendingSuggestions(ctx, supersededID); err != nil {
		return fmt.Errorf("expire open locations of node %d: %w", supersededID, err)
	}
	if err := q.MoveRejectedSuggestionsNode(ctx, sqlcgen.MoveRejectedSuggestionsNodeParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over rejected locations of node %d: %w", supersededID, err)
	}
	if err := q.MoveRejectedSuggestionsBasis(ctx, sqlcgen.MoveRejectedSuggestionsBasisParams{
		SupersededID: supersededID, SuccessorID: successorID,
	}); err != nil {
		return fmt.Errorf("carry over rejected locations based on node %d: %w", supersededID, err)
	}
	if err := q.MoveRejectedSuggestionsBasisAfter(ctx, sqlcgen.MoveRejectedSuggestionsBasisAfterParams{
		SupersededID: sql.NullInt64{Int64: supersededID, Valid: true},
		SuccessorID:  sql.NullInt64{Int64: successorID, Valid: true},
	}); err != nil {
		return fmt.Errorf("carry over rejected locations based on node %d: %w", supersededID, err)
	}
	return nil
}
