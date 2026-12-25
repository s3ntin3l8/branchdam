package pipeline

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/metadata"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// EditLink records the lineage of a file the edit sweep has just indexed as
// nodeID, inside the transaction that inserted it. It reports false when it
// linked nothing after all.
type EditLink func(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (bool, error)

// EditLinker finds the original of a new archive file. A nil EditLink means
// the file is an ordinary new file. internal/inbox implements it.
type EditLinker interface {
	MatchEdit(ctx context.Context, r Result) (EditLink, error)
}

// maxSkippedRefreshes is how many passes retry a sidecar whose owner cannot
// be refreshed before it is left until it changes again, or to a manual scan.
const maxSkippedRefreshes = 3

// maxEditSidecarBytes bounds the read that tells branchDAM's own sidecar from
// another tool's.
const maxEditSidecarBytes = 4 << 20

type fileStamp struct {
	size    int64
	mtimeNs int64
}

// EditSweeper looks for edits and XMP changes saved straight into one archive
// location (docs/curation.md 5.3), which is otherwise never watched or swept.
//
// It differs from the differential sweep: it has no MISSING sweep and touches
// no unchanged file, so an unmounted or empty share changes nothing. It acts
// only on a photo or video no node records, and on a new or changed ".xmp".
// A file is taken once its size and mtime are the same in two passes, since it
// may still be being saved over the network. Nothing is written to the
// location: auto-inherit is off for everything the pass indexes.
//
// The state is in memory, so after a restart a pending file waits one more
// pass. Pass is not safe for concurrent use.
type EditSweeper struct {
	deps     ScanDeps
	location storage.Location
	log      *slog.Logger
	// waiting holds what the last pass saw of each file it has not recorded.
	waiting map[string]fileStamp
	// done holds files dealt with, so none is read again while unchanged:
	// branchDAM's own sidecars, and files that got no node (a touched copy of
	// a trashed file).
	done map[string]fileStamp
	// skips counts the passes a sidecar's refresh was skipped.
	skips map[string]int
}

// NewEditSweeper builds the edit sweep of one location.
func NewEditSweeper(deps ScanDeps, location storage.Location) *EditSweeper {
	deps.AutoInheritMetadata, deps.AutoInheritFn = false, nil
	return &EditSweeper{
		deps: deps, location: location, log: deps.logOrDiscard(),
		waiting: map[string]fileStamp{}, done: map[string]fileStamp{}, skips: map[string]int{},
	}
}

// Pass walks the location once. Unchanged files are not opened, and a pass
// that finds nothing to do writes nothing. A pass with work runs as an
// INCREMENTAL scan job, so it never overlaps a re-path or a differential scan.
func (s *EditSweeper) Pass(ctx context.Context) {
	media, sidecars, err := s.collect(ctx)
	if err != nil {
		s.log.Debug("pipeline: edit sweep: folder unreachable", "location", s.location.RootPath, "err", err)
		return
	}
	if len(media)+len(sidecars) == 0 {
		return
	}
	job, err := createScanJob(ctx, s.deps, s.location, "INCREMENTAL")
	if err != nil {
		if !errors.Is(err, ErrScanAlreadyRunning) && !errors.Is(err, ErrRepathInProgress) {
			s.log.Error("pipeline: edit sweep: create job", "location", s.location.RootPath, "err", err)
		}
		return
	}

	failed := 0
	record := func(path string, err error) {
		if errors.Is(err, ErrRefreshSkipped) {
			if s.skips[path]++; s.skips[path] >= maxSkippedRefreshes {
				s.log.Warn("pipeline: edit sweep: giving up on a file until it changes", "path", path, "err", err)
				s.done[path] = s.waiting[path]
			}
		}
		if err != nil {
			failed++
			s.log.Warn("pipeline: edit sweep failed for a file, retried next pass", "path", path, "err", err)
			return
		}
		s.done[path] = s.waiting[path]
		delete(s.waiting, path)
		delete(s.skips, path)
	}
	originalsFirst(media)
	// Media first: a new file reads its sidecar as it is indexed, so only
	// the other owners of a sidecar need a refresh.
	indexed := map[string]bool{}
	for rest := media; len(rest) > 0 && ctx.Err() == nil; {
		n := 1
		for n < len(rest) && unordered(rest[0], rest[n]) {
			n++
		}
		// Every file of the group is matched before any of them is recorded,
		// so none is taken as another's original.
		var group []*sweptFile
		for _, rec := range rest[:n] {
			f, err := s.prepare(ctx, rec, true)
			if err != nil {
				record(rec.Path, err)
				continue
			}
			group = append(group, f)
		}
		for _, f := range group {
			err := s.commit(ctx, f)
			indexed[f.rec.Path] = err == nil
			record(f.rec.Path, err)
		}
		rest = rest[n:]
	}
	finder := newSidecarOwnerFinder()
	for _, rec := range sidecars {
		if ctx.Err() != nil {
			break
		}
		record(rec.Path, s.sidecar(ctx, finder, rec, indexed))
	}

	done := context.WithoutCancel(ctx)
	if err := s.deps.DB.InTx(done, func(q *sqlcgen.Queries) error {
		if err := q.UpdateScanJobProgress(done, sqlcgen.UpdateScanJobProgressParams{
			ID: job.ID, FilesSeen: int64(len(media) + len(sidecars)), FilesFailed: int64(failed),
		}); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return q.CancelScanJob(done, job.ID)
		}
		return q.CompleteScanJob(done, job.ID)
	}); err != nil {
		s.log.Error("pipeline: edit sweep: terminalize job", "jobID", job.ID, "err", err)
	}
	if s.deps.Nudge != nil {
		s.deps.Nudge()
	}
}

// originalsFirst orders new files so an original is recorded before an export
// named after it: RAWs first, then shorter stems, then, to the second, the
// file written first, since an export is saved after its original.
func originalsFirst(recs []indexer.Record) {
	slices.SortStableFunc(recs, func(a, b indexer.Record) int {
		aRaw, aStem := orderKey(a)
		bRaw, bStem := orderKey(b)
		return cmp.Or(cmp.Compare(aRaw, bRaw), cmp.Compare(len(aStem), len(bStem)),
			cmp.Compare(a.ModTime.Unix(), b.ModTime.Unix()), cmp.Compare(aStem, bStem))
	})
}

// unordered reports whether nothing says which of two new files is the
// original: the same stem, the same kind, written in the same second.
func unordered(a, b indexer.Record) bool {
	aRaw, aStem := orderKey(a)
	bRaw, bStem := orderKey(b)
	return aRaw == bRaw && aStem == bStem && a.ModTime.Unix() == b.ModTime.Unix()
}

// orderKey is a file's rank by kind (RAWs first) and its lower-cased stem.
func orderKey(r indexer.Record) (raw int, stem string) {
	name := filepath.Base(r.Path)
	ext := filepath.Ext(name)
	if !mediatype.IsRaw(ext) {
		raw = 1
	}
	return raw, strings.ToLower(strings.TrimSuffix(name, ext))
}

// collect walks the location (Lstat only) and returns the settled files there
// is something to do for.
func (s *EditSweeper) collect(ctx context.Context) (media, sidecars []indexer.Record, err error) {
	copies := loadDuplicateSweep(ctx, s.deps.DB, s.location.ID, s.log)
	walkFn := s.deps.WalkFn
	if walkFn == nil {
		walkFn = indexer.Walk
	}
	waiting := map[string]fileStamp{}
	// An unreadable root is the walk's error; a skipped path below it is just
	// not looked at, since nothing here reads absence as a deletion.
	err = walkFn(ctx, s.location.RootPath, func(rec indexer.Record) error {
		ext := filepath.Ext(rec.Path)
		isSidecar := probe.IsSidecarPath(rec.Path)
		if rec.IsSymlink || (!isSidecar && !mediatype.IsImage(ext) && !mediatype.IsRaw(ext) && !mediatype.IsVideo(ext)) {
			return nil
		}
		stamp := fileStamp{rec.Size, rec.ModTime.UnixNano()}
		if s.done[rec.Path] == stamp || s.known(ctx, rec, isSidecar, copies) {
			return nil
		}
		// A nested location's files are its own.
		if !s.ours(rec.Path) {
			return nil
		}
		waiting[rec.Path] = stamp
		if last, seen := s.waiting[rec.Path]; !seen || last != stamp {
			// A new change gets its own retries.
			delete(s.skips, rec.Path)
			return nil
		}
		if !isSidecar {
			media = append(media, rec)
			return nil
		}
		if s.ownSidecar(rec.Path) {
			s.done[rec.Path] = stamp
			delete(waiting, rec.Path)
			return nil
		}
		sidecars = append(sidecars, rec)
		return nil
	}, nil)
	if err != nil {
		return nil, nil, err
	}
	s.waiting = waiting
	return media, sidecars, nil
}

// ours reports whether path belongs to the swept location itself.
func (s *EditSweeper) ours(path string) bool {
	loc, err := s.deps.Guard.Resolve(path)
	return err == nil && loc.ID == s.location.ID && !s.deps.Guard.IsReserved(path)
}

// known reports whether there is nothing to do for rec. A photo or video with
// a node is left to scans, changed or not; a sidecar is known while its size
// and mtime are the recorded ones. Unindexed duplicates and logically trashed
// files are known too, so they are not read on every pass. A failed lookup
// counts as known.
func (s *EditSweeper) known(ctx context.Context, rec indexer.Record, isSidecar bool, copies duplicateSweep) bool {
	node, err := s.deps.DB.Reader.GetLiveNodeByPath(ctx, rec.Path)
	if err == nil {
		if !isSidecar {
			return true
		}
		// sweepUnchanged's comparison, whatever the node's state.
		return node.MtimeUnix == rec.ModTime.Unix() && node.SizeBytes == rec.Size
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return true
	}
	if c, ok := copies[rec.Path]; ok && c.SizeBytes == rec.Size && c.MtimeUnix == rec.ModTime.Unix() {
		return true
	}
	latest, err := s.deps.DB.Reader.GetLatestNodeByPath(ctx, rec.Path)
	if err != nil {
		return !errors.Is(err, sql.ErrNoRows)
	}
	// A purged file put back is new again, as for a scan (nodePurged).
	return latest.LifecycleState == "TRASHED" && latest.MtimeUnix == rec.ModTime.Unix() &&
		latest.SizeBytes == rec.Size && !nodePurged(ctx, s.deps.DB.Reader, latest.ID)
}

// ownSidecar reports whether the sidecar at path is branchDAM's own write.
func (s *EditSweeper) ownSidecar(path string) bool {
	f, err := s.deps.Guard.OpenRead(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	doc, err := io.ReadAll(io.LimitReader(f, maxEditSidecarBytes))
	return err == nil && metadata.WrittenByBranchdam(doc)
}

// sidecar refreshes the files a changed sidecar belongs to, then records the
// sidecar itself: in that order, so a failed refresh is retried.
func (s *EditSweeper) sidecar(ctx context.Context, finder *sidecarOwnerFinder, rec indexer.Record, indexed map[string]bool) error {
	for _, owner := range finder.owners(ctx, s.deps, rec.Path) {
		if indexed[owner.Path] {
			continue
		}
		if err := RefreshMetadata(ctx, s.deps, s.location, owner); err != nil {
			return fmt.Errorf("refresh %s: %w", owner.Path, err)
		}
	}
	f, err := s.prepare(ctx, rec, false)
	if err != nil {
		return err
	}
	return s.commit(ctx, f)
}

// sweptFile is a file read and matched, waiting to be recorded. Its path stays
// claimed until commit.
type sweptFile struct {
	rec     indexer.Record
	result  *Result
	link    EditLink
	release func()
}

// prepare reads one new or changed file as a scan does and, with matchEdit,
// looks for the one original it is an edit of. A file it returns must be
// passed to commit.
//
// It hashes and probes on the caller's goroutine, not on deps.Pool and
// deps.ProbePool: one file at a time keeps originals recorded before their
// exports and leaves the pools to scans and uploads. A large first pass is
// therefore slow and holds the INCREMENTAL job until it ends.
func (s *EditSweeper) prepare(ctx context.Context, rec indexer.Record, matchEdit bool) (f *sweptFile, err error) {
	unclaim := func() {}
	if s.deps.Dedup != nil {
		if !s.deps.Dedup.Claim(rec.Path) {
			return nil, errors.New("the path is being processed")
		}
		unclaim = func() { s.deps.Dedup.Release(rec.Path) }
	}
	defer func() {
		if err != nil {
			unclaim()
		}
	}()
	release := func() {}
	if s.deps.ReadLimiter != nil {
		rel, ok := s.deps.ReadLimiter.Acquire(ctx, s.location.ID)
		if !ok {
			return nil, ctx.Err()
		}
		release = rel
	}
	result, err := s.deps.hashStage(ctx, s.location, rec, false)
	release()
	if err != nil {
		return nil, err
	}
	probeFile(ctx, s.deps, rec, result, false)

	f = &sweptFile{rec: rec, result: result, release: unclaim}
	if matchEdit && s.deps.EditLinker != nil {
		if f.link, err = s.deps.EditLinker.MatchEdit(ctx, *result); err != nil {
			return nil, fmt.Errorf("match an original: %w", err)
		}
	}
	return f, nil
}

// commit records a prepared file. A new node with a link gets its lineage in
// the same transaction; a file with none goes to the graph engine like any
// other.
func (s *EditSweeper) commit(ctx context.Context, f *sweptFile) error {
	defer f.release()
	rec, result, link := f.rec, f.result, f.link
	linked := false
	err := s.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		var stats Stats
		if err := commitOne(ctx, q, s.location.ID, *result, &stats, s.deps.StartedByUserID,
			map[string]*unrefreshedWrite{}, s.log); err != nil {
			return err
		}
		// Only a new node: a move or a duplicate is not a new edit.
		if link == nil || stats.Inserted != 1 {
			return nil
		}
		node, err := q.GetLiveNodeByPath(ctx, rec.Path)
		if err != nil {
			return err
		}
		linked, err = link(ctx, q, node.ID)
		return err
	})
	if err != nil {
		return err
	}
	switch {
	case s.deps.Engine == nil:
	case linked:
		// The edit has its parent; only files waiting for it are resolved.
		node, err := s.deps.DB.Reader.GetLiveNodeByPath(ctx, rec.Path)
		if err == nil {
			_, err = s.deps.Engine.ResolveDependents(ctx, toGraphNode(node), map[int64]struct{}{})
		}
		if err != nil {
			s.log.Warn("pipeline: edit sweep: resolve dependents", "path", rec.Path, "err", err)
		}
	default:
		resolveEdgesForBatch(ctx, s.deps, []Result{*result}, s.log)
	}
	return nil
}
