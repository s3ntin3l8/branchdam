package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// scanRun is the state one pass shares between the walk stage, the pool jobs it
// submits, drainAndCommit and the finalize steps.
type scanRun struct {
	deps         ScanDeps
	location     storage.Location
	jobID        int64
	startedAt    int64
	differential bool
	log          *slog.Logger

	results chan Result
	// wg holds one token per file chain submitted and not yet resolved.
	wg               sync.WaitGroup
	filesSeen        atomic.Int32
	filesFailed      atomic.Int32
	cachedDuplicates atomic.Int32
	abandonedCount   atomic.Int32
	// interrupted is set when work is interrupted or refused due to shutdown:
	// - OnAbandon (jobs queued when a pool's context was cancelled)
	// - jobCtx.Done() inside Run (pool context cancelled while sending result)
	// - Submit refused while isClosed(deps.Shutdown) is true
	// - the hash stage failing while jobCtx.Err() != nil.
	// It is NOT set on ordinary submit backpressure (queue full / duplicate key
	// when shutdown has not begun).
	interrupted atomic.Bool
	uncertain   *uncertainPaths
	dedup       *workers.Deduper[string]

	// touchBatch, copySweep and changedSidecars belong to the walk goroutine
	// until the walk stage is done; the finalize steps read them only after
	// walkHandle.wait.
	touchBatch *touchBatcher
	copySweep  duplicateSweep
	// changedSidecars feeds the post-walk sidecar refresh. indexer.Walk calls
	// onFile serially and the refresh runs after it returns, so it needs no
	// lock.
	changedSidecars []string
	// skipped is what the walk could not read. Like copySweep, it belongs to
	// the walk goroutine until the walk stage is done.
	skipped skippedPaths
}

func newScanRun(ctx context.Context, deps ScanDeps, location storage.Location, jobID, startedAt int64, differential bool) *scanRun {
	r := &scanRun{
		deps:         deps,
		location:     location,
		jobID:        jobID,
		startedAt:    startedAt,
		differential: differential,
		log:          deps.logOrDiscard(),
		results:      make(chan Result, batchSize*2),
		uncertain:    newUncertainPaths(),
		dedup:        deps.Dedup,
	}
	r.touchBatch = newTouchBatcher(deps.DB, r.uncertain, &r.filesFailed, r.log)
	r.copySweep = loadDuplicateSweep(ctx, deps.DB, location.ID, r.log)
	// The per-path claim spans both stages -- see ScanDeps.Dedup. Without a
	// process-wide set, a per-scan one still covers the hash->probe window for
	// this scan's own paths.
	if r.dedup == nil {
		r.dedup = workers.NewDeduper[string]()
	}
	return r
}

// seenFiles is what one walk saw, as the MISSING sweep needs it. A file that
// was seen and committed has last_seen_at at or after startedAt; copies holds
// the known duplicate copies the walk did not come across.
type seenFiles struct {
	jobID     int64
	startedAt int64
	count     int32
	copies    duplicateSweep
	// skipped is what the walk could not read, so did not see.
	skipped skippedPaths
	// interrupted reports that shutdown cut some of the walk's work short.
	interrupted bool
}

// walkResult is the outcome of the walk stage. walkClean is the verdict the
// MISSING sweep depends on: the walk returned no error and the scan's context
// was not cancelled.
type walkResult struct {
	seen      seenFiles
	uncertain *uncertainPaths
	walkClean bool
	err       error
}

// walkHandle is a walk stage still running.
type walkHandle struct {
	done   chan struct{}
	result walkResult
}

// wait blocks until the walk and every file chain it submitted have resolved.
func (h *walkHandle) wait() walkResult {
	<-h.done
	return h.result
}

// walkStage walks the location on its own goroutine, submitting files to the
// pools, and closes r.results once every submitted chain has resolved.
//
// The walk runs on its own goroutine so drainAndCommit can start consuming
// results while the walk is still in progress, instead of after it finishes.
// Without this, nobody reads `results` for the entire walk: once the buffer
// (batchSize*2) fills, every pool worker blocks on `results <- *result`, the
// pool's own queue then fills behind them, and Submit starts refusing --
// silently capping a scan at roughly the first
// `cap(results) + queue depth + worker count` files and reporting the rest as
// failed rather than failing the job.
//
// The caller joins the walk explicitly (walkHandle.wait) rather than relying on
// close(results) having already happened-before drainAndCommit's return, so
// that reading the walk's result is unambiguously safe -- today drainAndCommit
// has only one return path, the `!ok` branch after close(results), so the join
// is currently redundant with that happens-before edge, but it documents the
// actual requirement instead of an implicit one.
//
// That join is safe even during server shutdown (#92): a pool worker that's
// still blocked on `results <- *result` when the pool's Run(ctx) is cancelled
// unblocks via its select's `<-jobCtx.Done()` case (jobCtx is that same pool
// ctx), and a job still sitting in the pool's queue, never dequeued at all, has
// its OnAbandon hook (set on the Submit call in scanRun.submit) release the
// same wg token Run() would have. Pool.Submit also refuses any further
// submissions once the pool's own ctx is done (independent of this scan's own
// ctx, which deliberately survives shutdown -- see RunScan's
// context.WithoutCancel), so the walk goroutine's wg.Wait() is guaranteed to
// see every token it handed out eventually released, one way or another, and
// always terminates.
func walkStage(ctx context.Context, r *scanRun) *walkHandle {
	walkFn := r.deps.WalkFn
	if walkFn == nil {
		walkFn = indexer.Walk
	}

	h := &walkHandle{done: make(chan struct{})}
	go func() {
		defer close(h.done)

		// readCtx ends on this scan's own cancellation OR on server shutdown.
		// The scan's ctx deliberately survives shutdown (WithoutCancel), but a
		// walk blocked waiting for a location's read slot must not outlive the
		// pool it is submitting to.
		readCtx, stopReads := context.WithCancel(ctx)
		defer stopReads()
		if r.deps.Shutdown != nil {
			go func() {
				select {
				case <-r.deps.Shutdown:
					stopReads()
				case <-readCtx.Done():
				}
			}()
		}

		walkErr := walkFn(ctx, r.location.RootPath, func(rec indexer.Record) error {
			return r.visit(ctx, readCtx, rec)
		}, r.skipped.add)
		if walkErr == nil {
			r.refreshSidecarOwners(ctx, readCtx)
		}
		// Flush whatever's left in the touch batch regardless of walkErr --
		// every file that reached this point was genuinely seen and matched,
		// so those touches are valid even when the walk failed partway and
		// the MISSING sweep never runs.
		r.touchBatch.flush(ctx)
		r.wg.Wait()
		if n := r.abandonedCount.Load(); n > 0 {
			r.log.Warn("pipeline: jobs abandoned (pool shut down before they ran)", "count", n)
		}

		h.result = walkResult{
			seen: seenFiles{
				jobID:       r.jobID,
				startedAt:   r.startedAt,
				count:       r.filesSeen.Load(),
				copies:      r.copySweep,
				skipped:     r.skipped,
				interrupted: r.interrupted.Load(),
			},
			uncertain: r.uncertain,
			walkClean: walkErr == nil && ctx.Err() == nil,
			err:       walkErr,
		}
		close(r.results)
	}()
	return h
}

// visit is the walk callback: it decides whether rec is skipped, only touched,
// or submitted to the pools.
func (r *scanRun) visit(ctx, readCtx context.Context, rec indexer.Record) error {
	if ctx.Err() != nil {
		r.interrupted.Store(true)
		return ctx.Err()
	}
	if rec.IsSymlink {
		return nil // following a symlink is a storage.Guard-mediated decision elsewhere, not this pass's
	}
	r.filesSeen.Add(1)
	skipFullHash := false
	if copy, knownCopy := r.copySweep[rec.Path]; knownCopy {
		delete(r.copySweep, rec.Path)
		if cached, hasNode := touchUnchangedDuplicate(ctx, r.deps.DB, copy, rec, r.log); cached {
			r.cachedDuplicates.Add(1)
			if !hasNode {
				return nil
			}
			skipFullHash = true
		}
	}

	if r.differential {
		if node, unchanged := sweepUnchanged(ctx, r.deps, rec); unchanged {
			if probeStale(r.deps, node.ProbeFingerprint) {
				// The same two stages RefreshMetadata runs (hash with
				// skipFullHash=true, probe, Commit), here spread over
				// the hash and probe pools.
				r.submit(ctx, readCtx, rec, true)
				return nil
			}
			r.touchBatch.add(ctx, node.ID, rec.Path, rec.ModTime.Unix(), node.LifecycleState == "MISSING")
			return nil
		}
	}

	if r.differential && probe.IsSidecarPath(rec.Path) {
		r.changedSidecars = append(r.changedSidecars, rec.Path)
	}
	r.submit(ctx, readCtx, rec, skipFullHash)
	return nil
}

// refreshSidecarOwners re-probes the media files of this pass's new or changed
// sidecars.
//
// #733: an XMP sidecar's tags are merged into its media file's probe
// (probe.SidecarPath), so a new or changed sidecar must re-probe that media
// file in this same pass -- even when the media file itself is unchanged and
// the differential sweep just touched it instead. A full scan needs nothing
// extra: it probes every file, so changedSidecars stays empty there. Run after
// the walk, not inline, so the media file's own visit has already happened
// whichever order the two names sort in. Only owners whose node still matches
// the disk are refreshed (sidecarOwnerFinder.owners): one that changed itself
// was already submitted by its own visit, and one that appeared after the walk
// passed its slot is left to the next pass rather than hashed unsettled.
// skipFullHash: the owner's bytes are known unchanged (its node matches size and
// mtime), so this is a metadata-only refresh -- the existing full_hash is kept,
// never re-read for a rating edit. The sidecar's own node is handled by visit
// exactly as any other file.
func (r *scanRun) refreshSidecarOwners(ctx, readCtx context.Context) {
	if len(r.changedSidecars) == 0 {
		return
	}
	finder := newSidecarOwnerFinder()
	for _, sidecar := range r.changedSidecars {
		if ctx.Err() != nil {
			break
		}
		for _, owner := range finder.owners(ctx, r.deps, sidecar) {
			r.submit(ctx, readCtx, owner, true)
		}
	}
}

// submit hands one file to the hash pool. It runs on the walk goroutine.
func (r *scanRun) submit(ctx, readCtx context.Context, rec indexer.Record, skipFullHash bool) {
	// The per-path claim spans BOTH stages: the hash pool releases its own key
	// as soon as the hash half returns, which is exactly when the probe half
	// starts, so a second scan submitting this path in that window must still
	// be refused.
	if !r.dedup.Claim(rec.Path) {
		r.uncertain.add(rec.Path)
		r.filesFailed.Add(1)
		if isClosed(r.deps.Shutdown) {
			r.interrupted.Store(true)
		}
		r.log.Warn("pipeline: submit refused (duplicate in flight or pool shutting down)", "path", rec.Path)
		return
	}

	// The location's read slot is acquired here, on the producer, not inside
	// the hash job: a worker that blocked on the semaphore would still occupy a
	// worker slot while it waited, so a deep queue for one limited location
	// could starve every other location exactly as the shared pool did before.
	releaseSlot, slotOK := r.deps.ReadLimiter.Acquire(readCtx, r.location.ID)
	if !slotOK {
		r.dedup.Release(rec.Path)
		r.uncertain.add(rec.Path)
		r.filesFailed.Add(1)
		r.interrupted.Store(true) // Acquire only refuses when ctx is done
		return
	}

	r.wg.Add(1)
	chain := &fileChain{run: r, rec: rec, skipFullHash: skipFullHash, releaseSlot: releaseSlot}
	submitted := r.deps.Pool.SubmitWait(ctx, workers.Job[string]{
		Key: rec.Path,
		Run: chain.hash,
		// OnAbandon covers the case Run never even starts: the job was
		// accepted into the hash pool's queue but the pool shut down before a
		// worker dequeued it. Same bookkeeping as a refused submit, so the walk
		// goroutine's wg.Wait() still sees this token released.
		OnAbandon: chain.abandon,
	})
	if !submitted {
		chain.releaseSlotOnce()
		r.uncertain.add(rec.Path)
		r.filesFailed.Add(1)
		if isClosed(r.deps.Shutdown) {
			r.interrupted.Store(true)
		}
		// SubmitWait already waited out a merely-full queue, so a refusal here
		// is a duplicate in-flight path, the scan's own ctx ending, or the pool
		// shutting down. If deps.Shutdown is already closed it is recorded as
		// interrupted by shutdown; otherwise the scan can still complete.
		r.log.Warn("pipeline: submit refused (duplicate in flight or pool shutting down)", "path", rec.Path)
		chain.finish()
	}
}

// fileChain is one file's trip through the hash and probe stages.
type fileChain struct {
	run          *scanRun
	rec          indexer.Record
	skipFullHash bool
	releaseSlot  func()

	finishOnce sync.Once
	slotOnce   sync.Once
}

// finish releases the chain's bookkeeping exactly once: its wg token and its
// per-path claim. Exactly one of the hash job's Run, the probe job's Run, an
// OnAbandon on either pool, or a refused handoff calls it.
func (c *fileChain) finish() {
	c.finishOnce.Do(func() {
		c.run.dedup.Release(c.rec.Path)
		c.run.wg.Done()
	})
}

func (c *fileChain) releaseSlotOnce() { c.slotOnce.Do(c.releaseSlot) }

// abandon is the OnAbandon hook of both stages' jobs. Abandons are counted, not
// logged individually here -- a shutdown with a full queue (queueDepth defaults
// to 1024) would otherwise emit one Warn line per queued file; walkStage logs a
// single summary line after wg.Wait() instead.
func (c *fileChain) abandon() {
	c.releaseSlotOnce()
	c.run.uncertain.add(c.rec.Path)
	c.run.filesFailed.Add(1)
	c.run.abandonedCount.Add(1)
	c.run.interrupted.Store(true)
	c.finish()
}

// deliver sends a finished Result to drainAndCommit. A send that loses to
// shutdown is the one path that must record the failure while still holding the
// job's context.
func (c *fileChain) deliver(jobCtx context.Context, result *Result) {
	select {
	case c.run.results <- *result:
	case <-jobCtx.Done():
		// jobCtx is the pool's own Run context, so its Done() firing can only
		// mean the pool is shutting down -- safe to record directly, no race
		// with deps.Shutdown.
		c.run.uncertain.add(c.rec.Path)
		c.run.filesFailed.Add(1)
		c.run.interrupted.Store(true)
	}
}

func (c *fileChain) recordFailure(jobCtx context.Context, err error) {
	if errors.Is(err, ErrFileChangedDuringHash) {
		// Still being written: skip (not a failure) and keep it out of the
		// MISSING sweep; the next scan or the watcher's event for the finished
		// write indexes it.
		c.run.uncertain.add(c.rec.Path)
		c.run.log.Info("pipeline: file changed while hashing, skipping until it settles", "path", c.rec.Path)
		return
	}
	c.run.uncertain.add(c.rec.Path)
	c.run.filesFailed.Add(1)
	if jobCtx.Err() != nil {
		c.run.interrupted.Store(true)
	}
	c.run.log.Warn("pipeline: index file failed", "path", c.rec.Path, "err", err)
}

// hash is the hash job's Run: hash the file, then probe it inline or hand it to
// the probe stage.
func (c *fileChain) hash(jobCtx context.Context) error {
	r := c.run
	hashed, err := r.deps.hashStage(jobCtx, r.location, c.rec, c.skipFullHash)
	c.releaseSlotOnce()
	if err != nil {
		c.recordFailure(jobCtx, err)
		c.finish()
		return err
	}
	if r.deps.ProbePool == nil {
		c.probe(jobCtx, hashed)
		return nil
	}
	// Hand the hashed file to the probe stage. SubmitWait applies backpressure
	// only while the probe queue is full; a closed pool, a cancelled ctx or a
	// duplicate key refuse immediately. The claim stays held throughout, so the
	// probe job owns it until its Run/OnAbandon calls finish.
	handedOff := r.deps.ProbePool.SubmitWait(jobCtx, workers.Job[string]{
		Key: c.rec.Path,
		Run: func(probeCtx context.Context) error {
			c.probe(probeCtx, hashed)
			return nil
		},
		OnAbandon: c.abandon,
	})
	if !handedOff {
		// Probe pool shutting down (or ctx cancelled): no probe job owns the
		// token or the claim.
		r.uncertain.add(c.rec.Path)
		r.filesFailed.Add(1)
		if jobCtx.Err() != nil || isClosed(r.deps.Shutdown) {
			r.interrupted.Store(true)
		}
		r.log.Warn("pipeline: probe handoff refused (pool shutting down)", "path", c.rec.Path)
		c.finish()
	}
	return nil
}

// probe is the chain's last step: probe, deliver, release.
func (c *fileChain) probe(ctx context.Context, hashed *Result) {
	probeFile(ctx, c.run.deps, c.rec, hashed, c.skipFullHash)
	c.deliver(ctx, hashed)
	c.finish()
}
