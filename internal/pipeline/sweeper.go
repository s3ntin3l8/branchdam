package pipeline

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// defaultSweepInterval is #60's own default -- the spec's "polling mtime
// every 10 minutes" directive for SMB/NFS shares (docs/spec/original-spec.md).
const defaultSweepInterval = 10 * time.Minute

// SweptLocation pairs a storage.Location with its sweep interval.
// SweeperSupervisor.Start takes one per location -- unlike
// WatcherSupervisor's single shared debounce, #60's interval is configured
// per location (config.StorageLocation.SweepIntervalSecs). Interval <= 0
// means "use defaultSweepInterval".
type SweptLocation struct {
	Location storage.Location
	Interval time.Duration
	// Edits runs the edit sweep (EditSweeper) instead of the differential
	// one: the archive's opt-in, config.StorageLocation.SweepEdits.
	Edits bool
}

// SweeperSupervisor runs one differential mtime sweep per opted-in storage
// location on a fixed interval, on the server's signal context -- the
// low-priority polling adjunct to fsnotify (WatcherSupervisor) for SMB/NFS
// shares where fsnotify does not fire reliably. Each pass gets a
// kind='INCREMENTAL' scan_jobs row and reuses runScan's own
// clean-completion-gated MISSING sweep and #89's node_metadata pruning
// (see runScan's differential parameter). Tier 3 locations are never swept
// -- main.go filters before Start, same as WatcherSupervisor does for
// watched locations. The one exception is an archive that opted into the edit
// sweep (SweptLocation.Edits), which shares this supervisor's ticker but not
// its pass.
//
// Each location's sweep runs on its own dedicated goroutine, one pass at a
// time: the ticker loop only re-enters its select once runOneSweep has
// returned, so a pass slower than its interval cannot overlap itself --
// Go's own time.Ticker drops any ticks that arrive while its single
// buffered slot is unread, so the next receive after a slow pass fires
// immediately rather than queuing a backlog.
type SweeperSupervisor struct {
	deps      ScanDeps
	log       *slog.Logger
	wg        sync.WaitGroup
	startOnce sync.Once
}

func NewSweeperSupervisor(deps ScanDeps) *SweeperSupervisor {
	log := deps.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &SweeperSupervisor{deps: deps, log: log}
}

// Start begins one sweep goroutine per location and returns immediately.
// Goroutines run until ctx is cancelled. A second call is a no-op and logs
// a warning, mirroring WatcherSupervisor.Start.
func (s *SweeperSupervisor) Start(ctx context.Context, locations []SweptLocation) {
	started := false
	s.startOnce.Do(func() {
		started = true
		for _, sl := range locations {
			interval := sl.Interval
			if interval <= 0 {
				interval = defaultSweepInterval
			}
			s.wg.Add(1)
			pass := func(ctx context.Context) { s.runOneSweep(ctx, sl.Location) }
			if sl.Edits {
				pass = NewEditSweeper(s.deps, sl.Location).Pass
			}
			go func() {
				defer s.wg.Done()
				sweepLocation(ctx, interval, pass)
			}()
		}
	})
	if !started {
		s.log.Warn("pipeline: SweeperSupervisor.Start called after the first start; ignoring", "locations", len(locations))
	}
}

// Wait blocks until every sweep goroutine has returned -- called during
// shutdown, after the sweeper's ctx is cancelled and before pool.Drain and
// db.Close (see main.go), mirroring WatcherSupervisor.Wait.
func (s *SweeperSupervisor) Wait() { s.wg.Wait() }

func sweepLocation(ctx context.Context, interval time.Duration, pass func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pass(ctx)
		}
	}
}

// runDifferentialSweep creates an INCREMENTAL scan job for loc and runs
// one differential pass over it to completion.
//
// It is the single implementation of "sweep this location now", shared by
// the periodic SweeperSupervisor and by the watcher's self-heal path: a
// kernel event-queue overflow, or a dropped watch event, means the watcher
// lost track of what changed on disk (see the WatcherSupervisor), and the
// answer is the same pass a scheduled sweep would run -- same job kind,
// same mtime-only fast path, same clean-completion-gated MISSING sweep
// and node_metadata pruning.
//
// The two contexts differ on purpose. ctx creates the job row; scanCtx is
// the context the pass itself runs under. The periodic sweeper passes
// context.WithoutCancel(ctx) for the pass, so a pass already under way
// survives the shutdown and reaches its own terminal state (see
// runOneSweep's note), while the watcher's self-heal passes the watch
// context itself, so a shutdown stops the heal sweep instead of running a
// full pass over the location during teardown.
func runDifferentialSweep(ctx, scanCtx context.Context, deps ScanDeps, loc storage.Location, log *slog.Logger) {
	job, err := createScanJob(ctx, deps, loc, "INCREMENTAL")
	if err != nil {
		log.Error("pipeline: create sweep job", "location", loc.RootPath, "err", err)
		return
	}
	runScan(scanCtx, deps, loc, job.ID, job.StartedAt, true)
}

// runOneSweep creates the pass's scan_jobs row and runs it to completion
// before returning -- deliberately synchronous, not RunSweep's
// fire-and-forget async wrapper, since sweepLocation's own select loop
// (only re-entering select once this call returns) is what guarantees
// passes never overlap.
//
// context.WithoutCancel mirrors startScanAsync's own reasoning: the scan
// work must survive to its own terminal state even once shutdown begins.
// deps.Shutdown -- wired by the caller (main.go) to the same ctx.Done()
// this loop itself observes -- is the separate signal runScan's own
// CANCELLED-vs-FAILED terminalization logic uses to tell a deliberate
// shutdown apart from a genuine walk failure; without WithoutCancel here,
// a shutdown mid-walk would surface as a walk error (FAILED) instead of the
// CANCELLED state watchLocation's own convention (watcher.go) uses for a
// clean shutdown.
//
// Accepted, inherited tradeoff: because the walk runs under a
// non-cancellable context, indexer.Walk's own per-entry ctx.Done() check
// never fires here -- a pass already in progress runs to completion rather
// than aborting early, exactly like a FULL_SCAN via RunScan. That's a
// rare, operator-triggered event for a FULL_SCAN; for a recurring sweep it
// means the odds of shutdown landing mid-pass over the process's lifetime
// are roughly walk-duration/interval rather than incidental. main.go's
// joinCtx bounds how long shutdown waits for it (waitBounded); a timeout
// there falls back to dbUnsafeToClose, the same safety net every other
// slow-to-join background component already relies on. Not fixed here:
// doing so would mean giving runScan's proven shutdown semantics a
// per-file early-exit path, which is a change to the shared core this PR
// deliberately leaves untouched, not a sweep-specific tweak.
func (s *SweeperSupervisor) runOneSweep(ctx context.Context, loc storage.Location) {
	runDifferentialSweep(ctx, context.WithoutCancel(ctx), s.deps, loc, s.log)
}
