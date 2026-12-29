package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// batchSize and batchInterval match the build plan's batching policy:
// commit every 64 results or 250ms, whichever comes first, so the single
// writer connection isn't hammered per file.
const (
	batchSize     = 64
	batchInterval = 250 * time.Millisecond
	probeTimeout  = probe.ProbeTimeout
)

// ScanDeps bundles what a scan needs. Pool (the hash stage) and, when set,
// ProbePool (the probe stage) are expected to already be running (Run called
// once at server startup, shared across scans) -- RunScan only submits to
// them, never starts or stops them. A file's hash half runs on Pool and is
// then handed to ProbePool, so a long BLAKE3 read on a NAS no longer holds a
// worker that a quick exiftool pass could have used, and vice versa. When
// ProbePool is nil the probe half runs inline on the hash worker: that is
// the single-pool behavior existing tests and small deployments keep.
// Engine is optional: nil skips edge resolution entirely, which existing
// tests use to isolate node-commit behavior from internal/graph.
type ScanDeps struct {
	DB     *db.DB
	Guard  *storage.Guard
	Prober *probe.Prober
	// Pool is the hash stage's worker pool.
	Pool *workers.Pool[string]
	// ProbePool is the probe stage's worker pool. nil runs the probe half
	// inline on the hash worker (the pre-split single-pool behavior).
	ProbePool *workers.Pool[string]
	// Dedup, when set, is shared by every scan and both stages so a path
	// stays claimed from its hash submission until its probe result is
	// delivered. nil gives each scan its own instance, which still covers
	// both stages within that scan.
	Dedup *workers.Deduper[string]
	// ReadLimiter bounds per-location hash-stage concurrency
	// (storageLocations[].maxConcurrentReads). nil means unlimited.
	ReadLimiter *ReadLimiter
	Engine      *graph.Engine
	// CaptureZones returns the live zone settings (config cameraTimezones and
	// metadata.defaultTimezone) a zone-less capture time is resolved with
	// (ResolveCaptureZone). nil resolves every such time in UTC, as before.
	CaptureZones func() ZoneSettings
	// CameraNames returns the live camera name table (built-in defaults plus
	// config cameraNames) a file's camera model is stored under. nil holds the
	// built-in defaults only.
	CameraNames           func() *cameramodel.Names
	FullHashPolicy        string // "always" | "tier3_and_collision" (default) | "never"
	DisablePerceptualHash bool   // when true, disables pHash extraction for images
	Log                   *slog.Logger

	// EditLinker gives a file the edit sweep indexes its lineage
	// (EditSweeper). Nil, every new file is an ordinary one.
	EditLinker EditLinker
	fullHash   func(io.Reader) (string, error) // defaults to hashing.FullHash

	// WalkFn is the directory-walk function RunScan uses, defaulting to
	// indexer.Walk. Overridable in tests to force a mid-walk error -- the
	// data-loss failure mode the MISSING sweep must never fire on.
	WalkFn func(ctx context.Context, root string, onFile func(indexer.Record) error, onSkip func(path string, isDir bool, err error)) error

	// hashFn overrides the hash stage (hashFile) for tests that need to
	// observe per-location hash concurrency without real file I/O. It runs
	// exactly where hashFile would, inside the hash pool's slot, so a test
	// limiter test still exercises the real submission and read-limit
	// path. nil uses hashFile.
	hashFn func(ctx context.Context, deps ScanDeps, location storage.Location, rec indexer.Record) (*Result, error)

	// Tracker, if set, is joined via Tracker.Wait() by cmd/branchdam before
	// the deferred db.Close() -- so an in-flight scan's final writes
	// (MISSING sweep, CompleteScanJob) always land on a still-open database,
	// the same guarantee WatcherSupervisor.Wait already gives watch
	// consumers. Optional: nil means untracked, which is fine for tests that
	// don't exercise shutdown ordering.
	Tracker *ScanTracker

	// Nudge, if set, is called by drainAndCommit after any flush that
	// changed something -- a committed batch, or files_seen advancing since
	// the last report -- so the SSE hub can prompt the SPA to re-fetch
	// instead of waiting on the 15s poll safety net. Mirrors
	// WatcherSupervisor's nudge parameter. Optional: nil is a no-op.
	Nudge func()

	// Shutdown, if set, is closed when the server begins an orderly
	// shutdown -- cmd/branchdam wires this to its signal context's Done()
	// channel, the same context passed to Pool.Run. It is deliberately NOT
	// the context runScan does its work under: RunScan wraps the caller's
	// ctx in context.WithoutCancel precisely so a request cancellation (or
	// this scan's own ctx) can't kill a scan, and reusing that ctx here
	// would silently reintroduce the thing WithoutCancel exists to prevent.
	// A plain <-chan struct{} rather than a context makes that mixing
	// structurally impossible -- there's no cancellation to accidentally
	// pass through. Used to distinguish a shutdown-interrupted scan
	// (terminalized CANCELLED) from ordinary backpressure or completed scans
	// with failures (terminalized COMPLETED with a nonzero files_failed) --
	// see runScan's #99/#353 note.
	// Optional: nil means never shutting down, matching every existing test.
	Shutdown <-chan struct{}

	// StartedByUserID is the resolved users.id that initiated this scan.
	// For an HTTP-triggered scan (POST /api/v1/scan), the route resolves
	// the request Principal via internal/users.ResolveOrCreate and sets
	// this. For background scans (SweeperSupervisor's INCREMENTAL passes,
	// any future operator-initiated scan without a request Principal),
	// the caller sets the system user id. WatcherSupervisor's RUNNING
	// WATCH rows are inserted directly with started_by_user_id NULL --
	// they're long-lived server-owned rows, not user actions.
	// Optional: 0 means "no user attribution" -- matches pre-attribution
	// callers (existing tests, the SweeperSupervisor if it doesn't wire
	// the system user yet).
	StartedByUserID int64

	// AutoInheritMetadata controls whether newly-created AUTO_ACCEPTED Tier 1/2
	// edges automatically trigger EXIF/XMP metadata inheritance. Test hook:
	// static override when AutoInheritFn is nil.
	AutoInheritMetadata bool

	// AutoInheritFn, if provided, dynamically resolves whether automated metadata
	// inheritance is enabled (e.g. from a live settings.Store). Takes precedence over
	// AutoInheritMetadata when non-nil.
	AutoInheritFn func() bool
}

func (d ScanDeps) shouldAutoInherit() bool {
	if d.AutoInheritFn != nil {
		return d.AutoInheritFn()
	}
	return d.AutoInheritMetadata
}

func (d ScanDeps) InheritDeps() InheritDeps {
	return InheritDeps{
		DB:     d.DB,
		Guard:  d.Guard,
		Prober: d.Prober,
		Log:    d.Log,

		CameraNames: d.CameraNames,
	}
}

// ScanTracker joins every in-flight RunScan goroutine, mirroring
// WatcherSupervisor's wg/Wait pattern for the same reason: a background job
// that outlives the request which started it also needs an explicit join
// point during server shutdown, since nothing else waits for it.
type ScanTracker struct {
	wg      sync.WaitGroup
	mu      sync.Mutex
	cancels map[int64]context.CancelFunc
}

func (t *ScanTracker) add()  { t.wg.Add(1) }
func (t *ScanTracker) done() { t.wg.Done() }

func (t *ScanTracker) Register(jobID int64, cancel context.CancelFunc) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancels == nil {
		t.cancels = make(map[int64]context.CancelFunc)
	}
	t.cancels[jobID] = cancel
}

func (t *ScanTracker) register(jobID int64, cancel context.CancelFunc) {
	t.Register(jobID, cancel)
}

func (t *ScanTracker) unregister(jobID int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.cancels, jobID)
}

// Cancel cancels the in-flight scan job with the given ID. Returns true if
// the job was registered and cancelled, or false if not found / already completed.
func (t *ScanTracker) Cancel(jobID int64) bool {
	t.mu.Lock()
	cancel, ok := t.cancels[jobID]
	t.mu.Unlock()
	if !ok {
		return false
	}
	cancel()
	return true
}

// Wait blocks until every RunScan goroutine started against this tracker
// has finished -- including its final DB writes. Call after the pool's
// context has been cancelled (so in-flight jobs resolve one way or another,
// see Pool.Submit/OnAbandon) and before closing the database.
func (t *ScanTracker) Wait() { t.wg.Wait() }

// RunScan creates a scan_jobs row and returns its id immediately; the walk
// and all hashing/committing happen in a background goroutine. Callers
// (internal/httpapi, PR 9) are expected to respond 202 with the returned
// job id right away -- this function never blocks on the scan itself.
func RunScan(ctx context.Context, deps ScanDeps, location storage.Location) (int64, error) {
	return startScanAsync(ctx, deps, location, "FULL_SCAN", false)
}

// RunSweep is RunScan's low-priority differential counterpart (#60): a file
// whose (mtime_unix, size_bytes) still match its stored ACTIVE node is
// TouchMediaNode'd directly without opening, hashing, or routing through
// Commit, unless its stored probe_fingerprint is stale (or an XMP sidecar
// changed), in which case it is submitted with skipFullHash=true so metadata is
// re-read without re-computing full_hash. A changed or new file takes the
// ordinary hash+Commit path.
// Creates a scan_jobs row with kind='INCREMENTAL' and reuses the exact same
// clean-completion-gated MISSING sweep and #89 node_metadata pruning as a
// full scan -- see runScan's differential parameter and sweep.go's
// sweepUnchanged/touchBatcher.
//
// SweeperSupervisor does not call this: its own per-location loop calls
// createScanJob + runScan directly and synchronously, so passes can never
// overlap (see sweeper.go). RunSweep exists for symmetry with RunScan and
// so callers that want a single fire-and-forget sweep (tests, a future
// manual-trigger endpoint) don't need to reach into pipeline internals.
func RunSweep(ctx context.Context, deps ScanDeps, location storage.Location) (int64, error) {
	return startScanAsync(ctx, deps, location, "INCREMENTAL", true)
}

// startScanAsync creates the scan_jobs row synchronously, then runs the
// walk/hash/commit work in a background goroutine and returns the job id
// immediately. differential is passed through to runScan explicitly rather
// than derived from kind -- an unrecognized kind string must never silently
// fall back to FULL_SCAN semantics under a mislabeled row.
func startScanAsync(ctx context.Context, deps ScanDeps, location storage.Location, kind string, differential bool) (int64, error) {
	job, err := createScanJob(ctx, deps, location, kind)
	if err != nil {
		return 0, err
	}

	// The scan is a background job, not a request: it must outlive the HTTP
	// request context that started it, or the first canceled ctx (the walk's
	// per-entry check, any InTx) kills it mid-flight and the job never
	// completes. context.WithoutCancel keeps the values but drops the
	// cancellation -- shutdown is the pool's concern, not the request's
	// (Pool.Submit/OnAbandon resolve every in-flight job at shutdown; see
	// runScan). Tracker.add/done, if a Tracker is set, is what lets
	// cmd/branchdam actually wait for that resolution to finish before
	// closing the database -- add() happens synchronously here, before the
	// goroutine starts, so a Wait() call racing immediately after this
	// function returns can never miss it.
	scanCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if deps.Tracker != nil {
		deps.Tracker.add()
		deps.Tracker.register(job.ID, cancel)
	}
	go func() {
		defer cancel()
		if deps.Tracker != nil {
			defer deps.Tracker.done()
			defer deps.Tracker.unregister(job.ID)
		}
		runScan(scanCtx, deps, location, job.ID, job.StartedAt, differential)
	}()
	return job.ID, nil
}

// ErrScanAlreadyRunning is returned by createScanJob (and so by RunScan and
// RunSweep) when a job of the same kind is already RUNNING for the same
// storage location (#163, widened by #226). Two concurrent POSTs to
// /api/v1/scan for one location otherwise each walk it independently;
// workers.Pool.Submit dedups by file path, so the second scan's submissions
// are silently refused for every file, leaving a confusing large
// files_failed count with no indication why. Rejecting the second scan
// outright is clearer and fail-safe: ReconcileOrphanedScanJobs already flips
// any stale RUNNING row to FAILED at startup, so a crashed process can never
// permanently strand a location behind this guard.
var ErrScanAlreadyRunning = errors.New("a scan is already running for this storage location")

// ErrRepathInProgress is returned by createScanJob while an archive re-path
// run holds the location, or left unfinished moves on it: a scan would mark
// moved files MISSING or index their second names as new.
var ErrRepathInProgress = errors.New("an archive re-path is running or unfinished for this storage location; wait for it, or restart the server to finish it")

// createScanJob inserts the scan_jobs row for a new pass. Shared by
// startScanAsync (FULL_SCAN/INCREMENTAL, fire-and-forget) and
// SweeperSupervisor.runOneSweep (INCREMENTAL, synchronous). The
// already-running check covers both kind == "FULL_SCAN" and kind ==
// "INCREMENTAL" -- WATCH jobs are excluded (never passed here) since
// they're already singleton-per-location via WatcherSupervisor.Start's
// sync.Once and are long-lived by design. INCREMENTAL was added to the
// guard by #226: SweeperSupervisor's own INCREMENTAL passes stay serialized
// by its own ticker loop regardless (so this check is a permanent no-op on
// that path), but #226 also lets an HTTP request create an INCREMENTAL job
// directly (POST /api/v1/scan {differential:true} against a Tier-3
// location) -- without this guard, two concurrent differential requests
// against the same location would both walk it independently, same failure
// mode #163 already fixed for FULL_SCAN.
//
// This guard is deliberately same-kind-only: a FULL_SCAN and a manually
// triggered differential INCREMENTAL can still run concurrently against the
// same location (impossible before #226, since manual INCREMENTAL didn't
// exist). That's a safe combination, not an oversight -- but the safety
// comes from a genuinely separate mechanism, not from anything in this
// guard. A file the differential sweep routes through Pool.Submit is
// covered the same way #163 already covers two concurrent FULL_SCANs
// (Submit's per-path dedup refuses the loser, marking its path
// seen-but-uncertain, which excludes it from the MISSING sweep). But most
// of a mostly-unchanged Tier-3 archive's files never reach Pool.Submit at
// all -- sweepUnchanged routes them straight to touchBatcher.add, which has
// no dedup or refusal handling of its own. What actually makes that path
// safe against a concurrent FULL_SCAN's version collision is
// TouchMediaNode's own MISSING-only CASE (internal/db/queries/media_nodes.sql):
// a touch that lands on a node the concurrent FULL_SCAN just archived is a
// no-op on lifecycle_state, never a resurrection into a live duplicate
// alongside the FULL_SCAN's freshly inserted successor row. See that
// query's comment and TestConcurrentFullScanArchiveDoesNotResurrectViaDifferentialTouch
// (internal/pipeline) for the regression test proving it.
func createScanJob(ctx context.Context, deps ScanDeps, location storage.Location, kind string) (sqlcgen.ScanJob, error) {
	var job sqlcgen.ScanJob
	err := deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		blocks, err := q.CountRepathBlocks(ctx, location.ID)
		if err != nil {
			return fmt.Errorf("check re-path: %w", err)
		}
		if blocks > 0 {
			return ErrRepathInProgress
		}
		if kind == "FULL_SCAN" || kind == "INCREMENTAL" {
			// Checked inside the same transaction as the insert below so the
			// check-then-create is one atomic unit -- the writer pool being
			// single-connection makes this safe today, but the transaction
			// is what makes it correct, not an accident of that connection
			// count.
			running, err := q.CountRunningScansForLocationByKind(ctx, sqlcgen.CountRunningScansForLocationByKindParams{
				StorageLocationID: sql.NullInt64{Int64: location.ID, Valid: true},
				Kind:              kind,
			})
			if err != nil {
				return fmt.Errorf("count running scans: %w", err)
			}
			if running > 0 {
				return ErrScanAlreadyRunning
			}
		}
		j, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: location.ID, Valid: true},
			Kind:              kind,
			StartedByUserID:   sql.NullInt64{Int64: deps.StartedByUserID, Valid: deps.StartedByUserID != 0},
		})
		job = j
		return err
	})
	if err != nil {
		if errors.Is(err, ErrScanAlreadyRunning) || errors.Is(err, ErrRepathInProgress) {
			return sqlcgen.ScanJob{}, err
		}
		return sqlcgen.ScanJob{}, fmt.Errorf("create scan job: %w", err)
	}
	return job, nil
}

// uncertainPaths is the pass's seen-but-uncertain set: every path the walk
// saw but that was not reliably committed (processFile error, submit refused,
// dropped result, batch Commit failure). It is concurrency-safe because the
// walk callback and the pool goroutines write to it while drainAndCommit and
// finalize read it. The MISSING sweep excludes these paths -- a file on disk
// with a stale last_seen_at is not proof it's gone, and the sweep is the only
// automated force that flips a node to MISSING.
type uncertainPaths struct {
	mu    sync.Mutex
	paths map[string]struct{}
}

func newUncertainPaths() *uncertainPaths {
	return &uncertainPaths{paths: make(map[string]struct{})}
}

func (u *uncertainPaths) add(path string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.paths[path] = struct{}{}
}

func (u *uncertainPaths) list() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]string, 0, len(u.paths))
	for p := range u.paths {
		out = append(out, p)
	}
	return out
}

// runScan is the shared core behind both RunScan (FULL_SCAN) and RunSweep
// (INCREMENTAL): differential, when true, makes the walk callback check
// each file against its stored node before ever submitting it to the pool
// -- see sweepUnchanged and touchBatcher in sweep.go. Everything after the
// walk (drainAndCommit, the walk-error guard, the seen-but-uncertain
// exclusion, MarkUnseenNodesMissing, PruneArchivedNodeMetadata,
// terminalization) is identical for both kinds; that's deliberate -- #60's
// entire point is reusing the same clean-completion-gated MISSING sweep,
// not approximating it.
func runScan(ctx context.Context, deps ScanDeps, location storage.Location, jobID, startedAt int64, differential bool) {
	r := newScanRun(ctx, deps, location, jobID, startedAt, differential)

	// The walk is still running while drainAndCommit consumes its results.
	walk := walkStage(ctx, r)
	total, sidecarPaths := drainAndCommit(ctx, deps, location.ID, jobID, r.results, &r.filesSeen, &r.filesFailed, &r.cachedDuplicates, r.uncertain, r.log)
	walked := walk.wait()

	var sweep sweepOutcome
	if walked.err == nil {
		retrySidecarEdges(ctx, r, sidecarPaths, &total)
		sweep = sweepMissing(ctx, deps, location, walked.seen, walked.uncertain, walked.walkClean)
		pruneArchivedMetadata(ctx, deps, jobID)
	}
	finalizeJob(ctx, r, walked.err, sweep, total)
}

// isClosed reports whether ch has been closed, without blocking. A nil
// channel (ScanDeps.Shutdown unset) reads as never closed -- select on a nil
// channel case simply never fires, so this is nil-safe by construction.
func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// drainAndCommit reads results as they arrive and commits every batchSize
// items or batchInterval, whichever comes first, updating scan_jobs
// progress -- and nudging the SSE hub, if deps.Nudge is set -- after each
// flush that changed anything. A ticker firing over an empty buf still
// reports files_seen alone rather than doing nothing: with the hash pool
// capped and a single video's probe (on the separate probe pool) able to run
// for tens of seconds, results can lag the walk by a long stretch, and the
// old "empty buf means nothing to do" early return left files_seen --
// already incrementing in memory -- unreported for that entire stretch.
func drainAndCommit(ctx context.Context, deps ScanDeps, locationID, jobID int64, results <-chan Result, filesSeen, filesFailed, cachedDuplicates *atomic.Int32, uncertain *uncertainPaths, log *slog.Logger) (Stats, []string) {
	var total Stats
	var sidecarPaths []string
	buf := make([]Result, 0, batchSize)
	var lastReportedDuplicates int
	var lastReportedSeen int32 = -1 // forces the very first flush to always report

	flush := func() {
		committedBatch := len(buf) > 0
		if committedBatch {
			stats, err := Commit(ctx, deps.DB, locationID, buf, deps.StartedByUserID, log)
			total.Inserted += stats.Inserted
			total.Touched += stats.Touched
			total.VersionCollisions += stats.VersionCollisions
			total.Moved += stats.Moved
			total.MetadataWritten += stats.MetadataWritten
			total.PromotedColumnsRefreshed += stats.PromotedColumnsRefreshed
			if err != nil {
				// The whole batch failed to land -- every path in it stays
				// seen-but-uncertain and must be excluded from the MISSING
				// sweep, or a live file with a stale last_seen_at gets flipped
				// to MISSING and can feed a spurious RebaseMissingNodePath steal.
				log.Error("pipeline: commit batch", "err", err)
				filesFailed.Add(int32(len(buf)))
				for _, r := range buf {
					uncertain.add(r.Path)
				}
			} else {
				total.Duplicates += stats.Duplicates
				if deps.Engine != nil {
					created, sp := resolveEdgesForBatch(ctx, deps, buf, log)
					total.EdgesCreated += created
					sidecarPaths = append(sidecarPaths, sp...)
				}
			}
			buf = buf[:0]
		}

		seen := filesSeen.Load()
		duplicates := total.Duplicates + int(cachedDuplicates.Load())
		if !committedBatch && seen == lastReportedSeen && duplicates == lastReportedDuplicates {
			return // nothing changed since the last report: no write, no nudge
		}

		err := deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
			return q.UpdateScanJobProgress(ctx, sqlcgen.UpdateScanJobProgressParams{
				ID:             jobID,
				FilesSeen:      int64(seen),
				FilesHashed:    int64(total.Inserted + total.Touched + total.VersionCollisions + total.Moved),
				FilesFailed:    int64(filesFailed.Load()),
				FilesDuplicate: int64(duplicates),
				EdgesCreated:   int64(total.EdgesCreated),
			})
		})
		if err != nil {
			log.Error("pipeline: update scan job progress", "err", err)
			return // the write didn't land -- retry on the next tick, so don't advance lastReportedSeen
		}
		lastReportedSeen = seen
		lastReportedDuplicates = duplicates
		if deps.Nudge != nil {
			deps.Nudge()
		}
	}

	ticker := time.NewTicker(batchInterval)
	defer ticker.Stop()

	for {
		select {
		case r, ok := <-results:
			if !ok {
				flush()
				total.Duplicates += int(cachedDuplicates.Load())
				return total, sidecarPaths
			}
			buf = append(buf, r)
			if len(buf) >= batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// retrySidecarEdges is #169: retry every project-sidecar node once more now
// that every batch in the whole scan has committed, adding any new edges to
// total and to the job row.
//
// A sidecar processed in an earlier batch than the media node(s) it references
// can't resolve that reference within its own batch -- the target genuinely
// isn't in the DB yet -- and resolveEdgesForBatch's per-batch attempt silently
// drops that candidate rather than retrying it (see resolvers.go's
// ProjectSidecarResolver.resolveReference). ResolveAndCommit is idempotent (an
// already-created edge upserts as "existed", not duplicated), so retrying is
// always safe; cost is bounded by how many sidecar files this scan actually
// saw, not by the scan's total size. Every sidecar path is retried
// unconditionally, not just the ones whose first attempt created zero edges: a
// sidecar with multiple references (e.g. an .edl listing several clips) could
// have resolved some and missed only a later one, and resolveEdgesForBatch's
// return value doesn't distinguish "resolved nothing" from "resolved some" --
// only unconditional retry covers that partial case too.
func retrySidecarEdges(ctx context.Context, r *scanRun, sidecarPaths []string, total *Stats) {
	deps, log, jobID := r.deps, r.log, r.jobID
	if deps.Engine == nil || len(sidecarPaths) == 0 {
		return
	}
	var retryCreated int
	for _, p := range sidecarPaths {
		retryCreated += resolveNodeEdges(ctx, deps, p, log, nil)
	}
	if retryCreated == 0 {
		return
	}
	// CompleteScanJob only ever writes state/finished_at -- it never touches
	// edges_created -- so without this extra write the retry's edges would
	// never reach scan_jobs at all, even though they're already committed to
	// media_edges. This write and CompleteScanJob's are sequenced, not
	// concurrent: this runs to completion before the sweep/prune/terminalize
	// steps even start.
	total.EdgesCreated += retryCreated
	if err := deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateScanJobProgress(ctx, sqlcgen.UpdateScanJobProgressParams{
			ID:             jobID,
			FilesSeen:      int64(r.filesSeen.Load()),
			FilesHashed:    int64(total.Inserted + total.Touched + total.VersionCollisions + total.Moved),
			FilesFailed:    int64(r.filesFailed.Load()),
			FilesDuplicate: int64(total.Duplicates),
			EdgesCreated:   int64(total.EdgesCreated),
		})
	}); err != nil {
		log.Error("pipeline: update scan job progress after sidecar retry", "jobID", jobID, "err", err)
	}
	if deps.Nudge != nil {
		deps.Nudge()
	}
}

// resolveEdgesForBatch runs edge resolution for every node just committed
// in buf, returning how many of the resulting edges were newly created --
// as opposed to an existing edge whose confidence/evidence was merely
// refreshed -- which is what scan_jobs.edges_created reports. This is the
// join point between node ingestion (this package) and lineage resolution
// (internal/graph) -- Commit only ever writes media_nodes rows; nothing
// else in the scan flow would otherwise ever call graph.Engine. One extra
// read per node (re-fetching the live row by path) keeps this decoupled
// from Commit's internals rather than threading node IDs back out of it.
//
// Also returns every project-sidecar path seen in buf (#169): a sidecar
// committed in an earlier batch than the media node(s) it references can't
// resolve that reference yet -- ProjectSidecarResolver.resolveReference's
// DB lookup genuinely finds nothing because the target hasn't been
// committed -- and that failure is silent by design (see resolvers.go), not
// retried within this batch. runScan retries every returned sidecar path
// once more after the whole scan's batches have all landed, which is what
// actually closes the race; resolveEdgesForBatch itself only collects the
// candidates for that retry.
func resolveEdgesForBatch(ctx context.Context, deps ScanDeps, buf []Result, log *slog.Logger) (created int, sidecarPaths []string) {
	// One shared set per batch: a stem group of S files used to re-resolve
	// every still-UNLINKED sibling once per member (O(S^2) resolver runs and
	// writer transactions); now each sibling is revisited at most once.
	revisited := make(map[int64]struct{})
	for _, r := range buf {
		if _, ok := projectfile.GetParser(r.Path); ok {
			sidecarPaths = append(sidecarPaths, r.Path)
		}
		created += resolveNodeEdges(ctx, deps, r.Path, log, revisited)
	}
	return created, sidecarPaths
}

// ResolveNodeEdges re-fetches the live node at path, resolves its lineage
// edges via deps.Engine, runs auto-inheritance when enabled, and re-evaluates
// unlinked same-stem siblings (reverse lineage pass). Returns how many edges
// were newly created.
func ResolveNodeEdges(ctx context.Context, deps ScanDeps, path string, revisited map[int64]struct{}) int {
	if deps.Engine == nil {
		return 0
	}
	return resolveNodeEdges(ctx, deps, path, deps.logOrDiscard(), revisited)
}

// resolveNodeEdges re-fetches the live node at path and runs edge
// resolution for it once, returning how many of the resulting edges were
// newly created. Shared by resolveEdgesForBatch (the ordinary per-batch
// path) and runScan's end-of-scan sidecar retry (#169) so both go through
// the identical re-fetch-then-resolve sequence.
//
// revisited (may be nil) records siblings already re-resolved by the reverse
// lineage pass so a caller looping over many nodes of one stem group does not
// repeat that work for each of them.
func resolveNodeEdges(ctx context.Context, deps ScanDeps, path string, log *slog.Logger, revisited map[int64]struct{}) int {
	node, err := deps.DB.Reader.GetLiveNodeByPath(ctx, path)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if latest, lErr := deps.DB.Reader.GetLatestNodeByPath(ctx, path); lErr == nil && latest.LifecycleState == "ARCHIVED" {
				return 0
			}
		}
		log.Warn("pipeline: resolve edges: re-fetch node", "path", path, "err", err)
		return 0
	}
	edges, n, err := deps.Engine.ResolveAndCommit(ctx, toGraphNode(node))
	if err != nil {
		log.Warn("pipeline: resolve edges", "path", path, "err", err)
		return 0
	}
	// A companion child is refused by InheritMetadata itself (ErrIsCompanionFile)
	// and logged below as an expected skip.
	if deps.shouldAutoInherit() && hasEligibleInheritanceParent(edges) {
		if _, err := InheritMetadata(ctx, deps.InheritDeps(), node.ID); err != nil {
			var rErr *ErrPostWriteRefreshFailed
			switch {
			case errors.As(err, &rErr):
				log.Error("pipeline: CRITICAL: auto-inherit wrote file but post-write refresh failed; retrying immediate fallback refresh to prevent version collision", "path", path, "nodeID", node.ID, "err", err)
				RetryPostWriteRefresh(ctx, deps.DB, deps.Guard, log, node.ID)
			case IsExpectedInheritSkip(err):
				// Omit path: ResolveNodeEdges is called from HTTP upload handlers where path
				// is tainted by request headers (CodeQL go/cleartext-logging & go/log-injection).
				log.Debug("pipeline: auto-inherit metadata skipped", slog.Int64("nodeID", node.ID), "err", err)
			default:
				log.Error("pipeline: auto-inherit metadata failed", "path", path, "nodeID", node.ID, "err", err)
			}
		}
	}

	created := n

	// Reverse lineage resolution: when a potential parent node (e.g. master
	// camera RAW) is ingested, previously ingested UNLINKED dependents
	// (sidecars/manifests referencing its base name, same-stem siblings, or
	// XMP OriginalDocumentID children) are re-evaluated.
	if depCreated, depErr := deps.Engine.ResolveDependents(ctx, toGraphNode(node), revisited); depErr != nil {
		deps.logOrDiscard().Warn("pipeline: reverse lineage resolve failed", "node_id", node.ID, "err", depErr)
	} else {
		created += depCreated
	}

	return created
}

func hasEligibleInheritanceParent(edges []sqlcgen.MediaEdge) bool {
	for i := range edges {
		e := &edges[i]
		if (e.ReviewState == "AUTO_ACCEPTED" || e.ReviewState == "CONFIRMED") && e.Tier != 3 && ValidParentRelationships[e.RelationshipType] {
			return true
		}
	}
	return false
}

func toGraphNode(n sqlcgen.MediaNode) graph.Node {
	return graph.ToNode(n)
}

// needsFullHash decides whether Result.FullHash should be computed for this
// file, per docs/schema.md fix #8's policy. tier is the location's tier
// string (`storage.Location.Tier`) -- Tier 3 (`TIER3_MASTER_ARCHIVE`) always
// escalates to a BLAKE3 read to back the bit-for-bit verification promise
// pruning and dual-copy ingest both depend on. Keying on the tier (not
// the `ReadOnly` config flag) keeps the verification promise intact
// regardless of whether a Tier 3 location is mounted `:rw` for
// server-governed ingest or `:ro` for archive-only deployments. hasCollision
// is true when another LIVE node already shares this file's fast_hash at a
// different path (T1, spec 9.5 -- duplicate detection must never be decided
// by 64 bits alone). An unrecognized policy string falls back to the same
// behavior as the default "tier3_and_collision", not to "never" -- silently
// skipping integrity verification because of a config typo would be the
// wrong failure mode.
func needsFullHash(policy string, tier string, hasCollision bool) bool {
	switch policy {
	case "always":
		return true
	case "never":
		return false
	default:
		return tier == "TIER3_MASTER_ARCHIVE" || hasCollision
	}
}

// processFile runs both halves of the off-transaction work for one file:
// hashFile (open through storage.Guard, fast_hash, and the optional
// full_hash escalation) followed by probeFile (exiftool, ffprobe and the
// perceptual hash). The scan path runs the halves on two separate worker
// pools -- ScanDeps.Pool for hashing, ScanDeps.ProbePool for probing -- so a
// long hash and a slow probe never occupy the same slot; the watcher calls
// this combined function because it already serializes per location, and a
// deployment with no ProbePool wired keeps the old single-pool behavior.
// Neither half runs inside a database transaction.
//
// ErrFileChangedDuringHash means the file's size or mtime no longer matched
// the walk/watch record once hashing finished: it was still being written (or
// replaced), so any hash computed from it is for bytes that are already
// stale. Not a failure -- the writer's further events/next scan pick it up.
var ErrFileChangedDuringHash = errors.New("pipeline: file changed while being hashed")

type processOptions struct {
	precomputedFullHash string
	skipFullHash        bool
}

// ProcessOption configures ProcessFile behavior.
type ProcessOption func(*processOptions)

// WithPrecomputedFullHash supplies an already-computed BLAKE3 digest (e.g.
// hashed while streaming an upload to disk) so ProcessFile does not re-read
// the entire file to recompute it.
func WithPrecomputedFullHash(hash string) ProcessOption {
	return func(o *processOptions) {
		o.precomputedFullHash = hash
	}
}

func withSkipFullHash(skip bool) ProcessOption {
	return func(o *processOptions) {
		o.skipFullHash = skip
	}
}

func processFile(ctx context.Context, deps ScanDeps, location storage.Location, rec indexer.Record, skipFullHash bool) (*Result, error) {
	return ProcessFile(ctx, deps, location, rec, withSkipFullHash(skipFullHash))
}

// ProcessFile does all the slow, off-transaction work for one file: opens it
// through storage.Guard, computes fast_hash (and full_hash unless precomputed
// or skipped by policy), and runs exiftool/ffprobe/pHash extraction.
func ProcessFile(ctx context.Context, deps ScanDeps, location storage.Location, rec indexer.Record, opts ...ProcessOption) (*Result, error) {
	var opt processOptions
	for _, o := range opts {
		if o != nil {
			o(&opt)
		}
	}
	result, err := hashFileWithOptions(ctx, deps, location, rec, opt)
	if err != nil {
		return nil, err
	}
	probeFile(ctx, deps, rec, result, opt.skipFullHash)
	return result, nil
}

// hashStage runs the hash half, honoring ScanDeps.hashFn's test override.
// runScan calls this -- never hashFile directly -- so a test observer runs in
// exactly the slot the real hash runs in.
func (d ScanDeps) hashStage(ctx context.Context, location storage.Location, rec indexer.Record, skipFullHash bool) (*Result, error) {
	if d.hashFn != nil {
		return d.hashFn(ctx, d, location, rec)
	}
	return hashFile(ctx, d, location, rec, skipFullHash)
}

// hashFile is the I/O-bound front half of processFile: open the file through
// storage.Guard, compute fast_hash, optionally escalate to a BLAKE3 full_hash,
// and reject a file that changed under the hash. It returns everything the
// probe half needs; the file handle is closed before it returns, so a slow
// probe never pins an open descriptor from the hash stage.
func hashFile(ctx context.Context, deps ScanDeps, location storage.Location, rec indexer.Record, skipFullHash bool) (*Result, error) {
	return hashFileWithOptions(ctx, deps, location, rec, processOptions{skipFullHash: skipFullHash})
}

func hashFileWithOptions(ctx context.Context, deps ScanDeps, location storage.Location, rec indexer.Record, opt processOptions) (*Result, error) {
	// Taken before the open: see rewriteTracker.
	rewriteMark := inPlaceRewrites.mark()
	f, err := deps.Guard.OpenRead(rec.Path)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()

	fastHash, err := hashing.FastHash(f, rec.Size)
	if err != nil {
		return nil, fmt.Errorf("fast hash: %w", err)
	}

	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(rec.Path)), ".")
	result := &Result{
		Path:             rec.Path,
		FileName:         filepath.Base(rec.Path),
		FileExt:          ext,
		Size:             rec.Size,
		ModTime:          rec.ModTime,
		FastHash:         fastHash,
		FullHashDisabled: deps.FullHashPolicy == "never",
		rewriteMark:      rewriteMark,
	}

	hasCollision := false
	if deps.DB != nil && !opt.skipFullHash {
		if nodes, err := deps.DB.Reader.ListLiveNodesByFastHash(ctx, &fastHash); err == nil {
			for _, n := range nodes {
				if n.FilePath != rec.Path {
					hasCollision = true
					break
				}
			}
		}
	}

	// A copy still in flight (stalled SMB/NFS write, preallocated file, queue
	// latency past the watcher's settle window) can change under us while we
	// hash. Re-stat the open handle: if it moved, the hashes above are for
	// stale bytes -- do not index them.
	if fi, statErr := f.Stat(); statErr == nil &&
		(fi.Size() != rec.Size || fi.ModTime().Unix() != rec.ModTime.Unix()) {
		return nil, fmt.Errorf("%w: %s", ErrFileChangedDuringHash, rec.Path)
	}

	// fullHashStillValid costs one extra reader query per file, but only on
	// the Tier-3/collision/always path; keep it out of the cheap touch branch.
	if opt.precomputedFullHash != "" {
		result.FullHash = opt.precomputedFullHash
	} else if !opt.skipFullHash && needsFullHash(deps.FullHashPolicy, location.Tier, hasCollision) &&
		(deps.FullHashPolicy == "always" || !fullHashStillValid(ctx, deps, rec)) {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, fmt.Errorf("seek for full hash: %w", err)
		}
		fullHash := deps.fullHash
		if fullHash == nil {
			fullHash = hashing.FullHash
		}
		if fh, err := fullHash(f); err != nil {
			deps.logOrDiscard().Warn("pipeline: full hash failed", "path", rec.Path, "err", err)
		} else {
			// The BLAKE3 pass streamed the whole file, and the file may have
			// been rewritten while it did. The pre-hash re-stat above only
			// proves the bytes were stable up to that point; re-stat the same
			// open handle now so the digest is known to describe one coherent
			// byte sequence. A digest over bytes that are already stale must
			// not be recorded as server-verified -- commitOne treats a
			// full_hash that contradicts the stored one as a content change,
			// and a stale digest would otherwise trigger a spurious version
			// collision.
			if fi, statErr := f.Stat(); statErr == nil &&
				(fi.Size() != rec.Size || fi.ModTime().Unix() != rec.ModTime.Unix()) {
				return nil, fmt.Errorf("%w: %s", ErrFileChangedDuringHash, rec.Path)
			}
			result.FullHash = fh
		}
	}

	return result, nil
}

// probeFile is the CPU- and subprocess-bound second half of processFile:
// exiftool metadata, the image or video perceptual hash, and ffprobe for
// video and audio, each under its own probeTimeout budget. Its failures are logged and
// degrade gracefully (spec directive 9.4) -- it returns nothing, so a single
// unreadable tag or a missing ffmpeg never fails the file. It runs on the
// probe pool's worker, outside any database transaction.
func probeFile(ctx context.Context, deps ScanDeps, rec indexer.Record, result *Result, skipFullHash bool) {
	if fp := deps.probeFingerprint(); fp != "" {
		result.ProbeFingerprint = fp
	}
	ext := result.FileExt

	var phashOrientation int
	if deps.Prober != nil && deps.Prober.HasExiftool() {
		// spec directive 9.4: fall back gracefully to fast_hash indexing if
		// metadata parsing fails -- an Exif error here is logged, never
		// returned, so one unreadable tag never fails the whole file.
		exifCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		exif, err := deps.Prober.Exif(exifCtx, rec.Path)
		cancel()
		if err != nil {
			deps.logOrDiscard().Debug("pipeline: exif probe failed, indexing without it", "path", rec.Path, "err", err)
		} else {
			result.OriginalDocumentID = exif.OriginalDocumentID
			result.DocumentID = exif.DocumentID
			result.DerivedFromID = exif.DerivedFromID
			result.CapturedAt = exif.CapturedAt
			result.CapturedAtSource = exif.CapturedAtSource
			result.CaptureFileOffsetMin = exif.CapturedAtOffsetMin
			result.Make = exif.Make
			result.SetCameraModel(deps.cameraNames(), exif.Model)
			result.LensModel = exif.LensModel
			result.SerialNumber = exif.SerialNumber
			result.GPSLatitude = exif.GPSLatitude
			result.GPSLongitude = exif.GPSLongitude
			result.GPSAltitude = exif.GPSAltitude
			result.RelativeAltitude = exif.RelativeAltitude
			result.AbsoluteAltitude = exif.AbsoluteAltitude
			result.ImageWidth, result.ImageHeight = exif.Width, exif.Height
			result.ExifRaw = selectExifRaw(exif.Raw)
			result.MetadataConflicts = exif.MetadataConflicts
			result.ExifProbed = true
			result.ContainerOrientation = exif.ContainerOrientation
			result.EditSettingsAt = exif.EditSettingsAt
			result.ContainerOrientationUnknown = exif.ContainerOrientationUnknown
			// At most one of the two is set.
			phashOrientation = max(1, exif.Orientation, exif.ContainerOrientation)
			if exif.ContainerOrientationUnknown {
				// 0 makes the pHash step ask for the container's rotation.
				phashOrientation = 0
			}
			deps.resolveCaptureZone(ctx, result)
		}
	}

	if deps.Prober != nil && mediatype.IsImage(ext) && !deps.DisablePerceptualHash && (!skipFullHash || !phashStillValid(ctx, deps, rec)) {
		phCtx, cancel := decodebudget.WithTimeout(ctx, probeTimeout)
		ph, err := deps.Prober.ExtractPHashWithOrientation(phCtx, rec.Path, phashOrientation)
		cancel()
		if err != nil {
			deps.logOrDiscard().Debug("pipeline: phash extraction failed", "path", rec.Path, "err", err)
		} else if ph != nil {
			result.PHash = ph
		}
	}

	if deps.Prober != nil && deps.Prober.HasFFProbe() && (mediatype.IsVideo(ext) || mediatype.IsAudio(ext)) {
		// spec directive 9.4: ffprobe failure is logged and the file still
		// indexes -- same graceful-degradation rule as the Exif call.
		ffCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		ff, err := deps.Prober.FFProbe(ffCtx, rec.Path)
		cancel()
		if err != nil {
			deps.logOrDiscard().Debug("pipeline: ffprobe probe failed, indexing without it", "path", rec.Path, "err", err)
		} else {
			if ff.DJIExposureErr != nil {
				// Avoid logging rec.Path or the raw error (which includes
				// rec.Path and exiftool stderr): ProcessFile runs on HTTP
				// uploads too, where rec.Path is derived from request
				// headers/metadata.
				reason := "exiftool failed"
				switch {
				case errors.Is(ff.DJIExposureErr, context.DeadlineExceeded):
					reason = "timed out"
				case errors.Is(ff.DJIExposureErr, context.Canceled):
					reason = "canceled"
				}
				deps.logOrDiscard().Debug("pipeline: dji exposure read failed, indexing without it", "fast_hash", result.FastHash, "reason", reason)
			}
			result.FFProbe = ff
		}
	}

	if deps.Prober != nil && !deps.DisablePerceptualHash && mediatype.IsVideo(ext) && !phashStillValid(ctx, deps, rec) {
		var durationSec *float64
		if result.FFProbe != nil {
			durationSec = result.FFProbe.DurationSeconds
		}
		phCtx, cancel := decodebudget.WithTimeout(ctx, probeTimeout)
		ph, phSource, err := deps.Prober.ExtractVideoPHash(phCtx, rec.Path, durationSec)
		cancel()
		if err != nil {
			deps.logOrDiscard().Debug("pipeline: video phash extraction failed", "path", rec.Path, "err", err)
		} else if ph != nil {
			result.PHash = ph
			result.PHashSource = phSource
		} else if deps.Prober.HasFFmpeg() {
			// Extraction ran with ffmpeg available and yielded no usable frame
			// (e.g. unsupported camera-raw video or uniform-only frames). Mark
			// the attempt so subsequent scans with unchanged size and mtime do
			// not re-spawn ffmpeg on every pass.
			result.PHashSource = probe.PHashSourceUnavailable
		}
	}
}

// phashStillValid reports whether the live node already indexed at rec's path
// has a settled perceptual hash state (either a computed phash or a recorded
// unavailable marker from a prior attempt) and its size and mtime are
// unchanged. Used to avoid re-decoding video frames via ffmpeg on every full
// scan pass when the file has not changed.
func phashStillValid(ctx context.Context, deps ScanDeps, rec indexer.Record) bool {
	if deps.DB == nil {
		return false
	}
	node, err := deps.DB.Reader.GetLiveNodeByPath(ctx, rec.Path)
	if err != nil {
		return false
	}
	if node.SizeBytes != rec.Size || node.MtimeUnix != rec.ModTime.Unix() {
		return false
	}
	if node.Phash.Valid {
		return true
	}
	src, err := deps.DB.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
		NodeID: node.ID,
		Source: "internal",
		Key:    probe.PHashSourceMetadataKey,
	})
	return err == nil && src == probe.PHashSourceUnavailable
}

// fullHashStillValid reports whether the live node already indexed at rec's
// path holds a full_hash and its size and mtime are unchanged -- i.e. the
// stored BLAKE3 is still the file's. Without this every FULL_SCAN re-read
// every byte of every Tier-3 file (archive-sized I/O) only for the touched
// branch to discard the result. A moved mtime or size recomputes it, and the
// explicit "always" policy still re-reads every time.
func fullHashStillValid(ctx context.Context, deps ScanDeps, rec indexer.Record) bool {
	if deps.DB == nil {
		return false
	}
	node, err := deps.DB.Reader.GetLiveNodeByPath(ctx, rec.Path)
	if err != nil {
		return false
	}
	return node.FullHash != nil && *node.FullHash != "" &&
		node.SizeBytes == rec.Size && node.MtimeUnix == rec.ModTime.Unix()
}

func (d ScanDeps) logOrDiscard() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.New(slog.DiscardHandler)
}

func (d ScanDeps) probeFingerprint() string {
	if d.Prober == nil {
		return ""
	}
	return d.Prober.Fingerprint()
}

// resolveCaptureZone reads a zone-less capture time in its zone (see
// ResolveCaptureZone). The node's own GPS is its EXIF position, or for a DJI
// clip the position in its own .srt sidecar (read here, outside any
// transaction, through the Guard). Nothing inherited or suggested is used.
func (d ScanDeps) resolveCaptureZone(ctx context.Context, result *Result) {
	if result.CapturedAtSource != probe.CaptureSourceExifLocal {
		return
	}
	var zs ZoneSettings
	if d.CaptureZones != nil {
		zs = d.CaptureZones()
	}
	var in ZoneInput
	if result.GPSLatitude == nil || result.GPSLongitude == nil {
		if lat, lon, ok := SidecarGPS(d.Guard, result.Path); ok {
			in.Lat, in.Lon = &lat, &lon
		}
	}
	// Neighbours are only worth a read when the zone is not already settled
	// by the file's own position; a failed read leaves the step out (the
	// default zone, as before).
	if d.DB != nil && in.Lat == nil && !(result.GPSLatitude != nil && result.GPSLongitude != nil && geo.Valid(*result.GPSLatitude, *result.GPSLongitude)) && result.CapturedAt != nil && !result.CapturedAt.IsZero() {
		in.Wall = result.CapturedAt.UTC()
		in.Uploader = d.StartedByUserID
		// A re-probe of an already indexed file must not count that file's own
		// row as one of its neighbours.
		var selfID int64
		if n, err := d.DB.Reader.GetLiveNodeByPath(ctx, result.Path); err == nil {
			selfID = n.ID
		}
		if ns, err := LoadZoneNeighbours(ctx, d.DB.Reader, in.Wall, selfID); err == nil {
			in.Neighbours = ns
		}
	}
	ResolveCaptureZone(result, zs, in)
}

// cameraNames is the live camera name table, or the defaults when none is wired.
func (d ScanDeps) cameraNames() *cameramodel.Names {
	if d.CameraNames == nil {
		return nil
	}
	return d.CameraNames()
}

// stemReresolveBatchSize is how many nodes ResolveStemChangedNodes resolves
// between context checks and progress logs.
const stemReresolveBatchSize = 100

// ResolveStemChangedNodes resolves lineage edges again for nodes whose stored
// filename stem was rewritten (db.BackfillFilenameStemsChanged): a node may now
// share a stem with a file it never matched. Each node goes through the same
// path as a scan (ResolveNodeEdges), so reads run off the writer and only each
// edge commit takes it, and a human CONFIRMED/REJECTED edge still wins. A node no
// longer live is skipped by resolveNodeEdges. Stops early when ctx is done. Returns how many
// edges were newly created.
func ResolveStemChangedNodes(ctx context.Context, deps ScanDeps, ids []int64) int {
	log := deps.logOrDiscard()
	revisited := make(map[int64]struct{})
	created := 0
	for i, id := range ids {
		if ctx.Err() != nil {
			break
		}
		node, err := deps.DB.Reader.GetMediaNodeByID(ctx, id)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				log.Warn("pipeline: re-resolve stem-changed node: fetch", "node_id", id, "err", err)
			}
			continue
		}
		created += resolveNodeEdges(ctx, deps, node.FilePath, log, revisited)
		if (i+1)%stemReresolveBatchSize == 0 {
			log.Info("re-resolving nodes with changed filename stems", "done", i+1, "total", len(ids))
		}
	}
	return created
}
