package pipeline

import (
	"context"
	"errors"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// ErrRefreshSkipped means RefreshMetadata left the node alone because the
// file no longer is the one the node describes (size, mtime or fast hash
// differ, or the node is no longer live), or because another stage already
// holds the path. A changed file is the scan's job, not a metadata refresh.
var ErrRefreshSkipped = errors.New("pipeline: metadata refresh skipped")

// probeStale reports whether a node recorded under fingerprint has to be
// re-read for the current prober. It is the one predicate the differential
// sweep (runScan) and the background re-read worker (internal/reprobe)
// both use, next to RefreshMetadata, so the two cannot drift. An empty
// current fingerprint (no prober) is never stale.
func probeStale(deps ScanDeps, recorded string) bool {
	fp := deps.probeFingerprint()
	return fp != "" && recorded != fp
}

// RefreshMetadata re-reads one unchanged file's metadata: the hash stage
// with skipFullHash=true (fast_hash only, so Commit sees the node's own
// fast_hash and takes the touched branch), the probe stage, and a normal
// Commit, which writes the new probe_fingerprint. The node's full_hash,
// fast_hash and identity never change: if the bytes on disk are not the
// ones the node describes it returns ErrRefreshSkipped without writing.
//
// This is what the differential sweep submits for an unchanged file whose
// probe_fingerprint is stale (there through the hash and probe pools, in
// the same two stages) and what internal/reprobe runs one file at a time.
// rec is the file's current size and mtime, which the caller took through
// storage.Guard; location is the Guard-resolved location of rec.Path.
// Every read goes through deps.Guard; nothing is written to the file (auto-inherit is switched off for the edge pass).
func RefreshMetadata(ctx context.Context, deps ScanDeps, location storage.Location, rec indexer.Record) error {
	if deps.DB == nil || deps.Guard == nil {
		return errors.New("pipeline: RefreshMetadata needs a database and a storage guard")
	}
	node, err := deps.DB.Reader.GetLiveNodeByPath(ctx, rec.Path)
	if err != nil {
		return fmt.Errorf("%w: no live node at %s: %v", ErrRefreshSkipped, rec.Path, err)
	}
	if !nodeMatchesRecord(node, rec) {
		return fmt.Errorf("%w: %s changed since it was indexed", ErrRefreshSkipped, rec.Path)
	}

	if deps.Dedup != nil {
		if !deps.Dedup.Claim(rec.Path) {
			return fmt.Errorf("%w: %s is being processed", ErrRefreshSkipped, rec.Path)
		}
		defer deps.Dedup.Release(rec.Path)
	}
	// Like the scan, hold the read slot for the hash stage only, so a slow
	// probe cannot starve a scan's reads of the same location.
	release := func() {}
	if deps.ReadLimiter != nil {
		rel, ok := deps.ReadLimiter.Acquire(ctx, location.ID)
		if !ok {
			return ctx.Err()
		}
		release = rel
	}
	result, err := deps.hashStage(ctx, location, rec, true)
	release()
	if err != nil {
		return err
	}
	// The node's bytes must be what was just read: Commit would otherwise
	// archive the node and insert a successor for a fast_hash change.
	if node.FastHash == nil || *node.FastHash != result.FastHash {
		return fmt.Errorf("%w: %s fast hash differs from the node's", ErrRefreshSkipped, rec.Path)
	}
	probeFile(ctx, deps, rec, result, true)

	log := deps.logOrDiscard()
	if _, err := Commit(ctx, deps.DB, location.ID, []Result{*result}, deps.StartedByUserID, log); err != nil {
		return err
	}
	if deps.Engine != nil {
		// Never auto-inherit here: it rewrites the file in place and clears
		// full_hash, which a metadata refresh must not do.
		deps.AutoInheritMetadata, deps.AutoInheritFn = false, nil
		resolveEdgesForBatch(ctx, deps, []Result{*result}, log)
	}
	return nil
}

// nodeMatchesRecord reports whether node is a live, unsuperseded node that
// still records rec's size and whole-second mtime.
func nodeMatchesRecord(node sqlcgen.MediaNode, rec indexer.Record) bool {
	switch node.LifecycleState {
	case "ACTIVE", "HIDDEN":
	default:
		return false
	}
	return node.MtimeUnix == rec.ModTime.Unix() && node.SizeBytes == rec.Size
}
