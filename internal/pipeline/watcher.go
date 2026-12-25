package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// watchDebounce is how long indexer.Watch waits for a path to go quiet
// before firing an event -- editors flush in bursts, and one callback per
// real save is what we want, not one per write syscall.
const watchDebounce = 500 * time.Millisecond

// WatcherSupervisor runs one indexer.Watch per watched storage location on
// the server's signal context. Each watched location gets a long-lived
// scan_jobs row with kind='WATCH' that stays RUNNING until shutdown (->
// CANCELLED) or the watcher dies (-> FAILED). Tier 3 locations are never
// watched -- main.go filters before Start.
//
// A dead watcher is not the end of the location's watch: the supervisor
// restarts it with an exponential backoff (5s up to 10min) and keeps the
// location watched, so a watcher that died for a transient reason (an
// unmounted share, a dropped fsnotify handle) heals itself instead of
// leaving the location unwatched until the next server restart. The
// restart count and the last error are reported through Health(), so an
// operator sees a flapping watcher in the storage-health panel.
//
// A watcher that stays alive but loses events -- the kernel's inotify
// queue overflowed, or the supervisor's own bounded queue dropped events
// under sustained backpressure -- no longer knows what changed on disk.
// The supervisor answers both with the same pass the periodic sweeper
// runs: a differential sweep of that location (see runDifferentialSweep),
// queued at most once per location so a burst of overflows collapses into
// a single pass.
//
// Every location's events are processed by a single consumer goroutine
// reading a bounded, drop-oldest queue (watchWork -- see its own doc
// comment for why bounded and why drop-oldest), so hashing/Commit run one
// at a time per location instead of in unbounded parallel goroutines, and
// a debounce-timer goroutine handing off an event never blocks or parks
// waiting for the consumer. The consumer makes no ordering assumptions
// about events: the debouncer's per-path time.AfterFunc goroutines can
// deliver them in any order, and inotify on Linux actually delivers a
// rename's IN_MOVED_TO before its IN_MOVED_FROM, so rename move detection
// is deliberately order-independent (see rebaseIfMoved). A file-level
// rename IS move-detected; a recursive DIRECTORY rename is not (the
// fsnotify watch moves with the directory, so no per-file remove/create
// events fire) -- files under it land as fresh nodes on the next full scan
// and the old nodes sweep to MISSING, the same fidelity gap as the
// pure-scan path: self-healing, no data loss. Batching Commit calls the way
// a full scan does (see scan.go's batchSize/batchInterval) would be a
// reasonable follow-up; the per-location serialization itself is
// deliberate.
//
// Watch-path events run processFile, so videos on a watched location go
// through probe.FFProbe under the same probeTimeout budget as the scan path
// and degrade gracefully when ffprobe fails or is absent -- a deliberate
// consistency with the scan path, not an oversight. A video burst serialized
// behind one consumer can stall ingestion and re-probe content-identical
// touches; a shorter watch-path budget is a possible future refinement.
type WatcherSupervisor struct {
	deps      ScanDeps
	log       *slog.Logger
	nudge     func() // guest-side SSE hub.Broadcast, wired from main.go; may be nil
	wg        sync.WaitGroup
	startOnce sync.Once

	// watchFn is the filesystem watch the supervisor drives. It is a field
	// rather than a direct indexer.Watch call so a test can substitute a
	// watcher that dies (to exercise the restart) or that reports an
	// event-queue overflow (to exercise the self-heal sweep).
	watchFn indexer.WatchFunc

	// clock is the time source the restart backoff waits on. Tests
	// substitute a clock.FakeTimer so the backoff schedule is exercised
	// without waiting in real time.
	clock clock.Timer

	// beforeRebaseTx, when set, runs between rebaseIfMoved's reader lookup
	// and its writer transaction, so a test can change the node in between.
	beforeRebaseTx func(nodeID int64)

	mu sync.Mutex
	// states holds one entry per watched location, for the whole life of
	// that location's watch -- including the windows between restart
	// attempts, so a location waiting out its backoff is still reported
	// (with Running=false) instead of vanishing from the storage-health
	// panel exactly when an operator needs to see it.
	states map[int64]*watchState

	// restarts counts how many times each location's watcher has been
	// restarted, and lastErr holds the error of the most recent attempt.
	// Both are reported by Health().
	restarts map[int64]int
	lastErr  map[int64]string
}

// watchState is the per-location state the supervisor keeps for as long as
// it watches that location. The queue (work) belongs to a single watch
// attempt -- a restart replaces it -- while dropped accumulates across
// attempts, so the operator sees that the location lost events in total,
// not that only its latest attempt did.
type watchState struct {
	location string

	mu   sync.Mutex
	work *watchWork
	// dropped is the number of events this location's queue dropped,
	// summed over every attempt so far.
	dropped int64
	// unwatched is how many directories the current attempt's watch could
	// not watch. Like the queue it describes one attempt.
	unwatched int
}

func (s *watchState) addUnwatched(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unwatched += n
}

// setWork installs (or, with work == nil, retires) the attempt's queue.
// Retiring folds the attempt's dropped count into the location's running
// total, so a restart never loses the evidence that events were lost.
func (s *watchState) setWork(work *watchWork) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if work != nil {
		s.work = work
		return
	}
	s.unwatched = 0
	if s.work != nil {
		s.dropped += s.work.droppedCount()
		s.work = nil
	}
}

func (w *WatcherSupervisor) registerState(locID int64, st *watchState) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.states == nil {
		w.states = make(map[int64]*watchState)
	}
	w.states[locID] = st
}

func (w *WatcherSupervisor) unregisterState(locID int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.states, locID)
}

// noteWatchFailure records the error that killed a location's watch, so
// an operator can see why the location is not being watched right now --
// including during the backoff window before the restart.
func (w *WatcherSupervisor) noteWatchFailure(locID int64, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastErr == nil {
		w.lastErr = make(map[int64]string)
	}
	if err != nil {
		w.lastErr[locID] = err.Error()
	}
}

// noteRestart records that a location's watcher was actually restarted.
func (w *WatcherSupervisor) noteRestart(locID int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.restarts == nil {
		w.restarts = make(map[int64]int)
	}
	w.restarts[locID]++
}

type WatcherLocationHealth struct {
	LocationID    int64  `json:"locationId"`
	RootPath      string `json:"rootPath"`
	BacklogLen    int    `json:"backlogLen"`
	DroppedEvents int64  `json:"droppedEvents"`
	Running       bool   `json:"running"`
	// RestartCount is how many times this location's watcher has been
	// restarted after dying. Zero for a watcher that has never died.
	RestartCount int `json:"restartCount"`
	// LastError is the error of the most recent failed attempt, empty when
	// the watcher has never failed.
	LastError string `json:"lastError,omitempty"`
	// UnwatchedDirectories is how many directories the running watch could
	// not watch; changes under them wait for a scan.
	UnwatchedDirectories int `json:"unwatchedDirectories"`
}

// Health reports current telemetry for every watched location.
func (w *WatcherSupervisor) Health() []WatcherLocationHealth {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]WatcherLocationHealth, 0, len(w.states))
	for locID, st := range w.states {
		st.mu.Lock()
		work := st.work
		dropped := st.dropped
		unwatched := st.unwatched
		st.mu.Unlock()
		backlog := 0
		if work != nil {
			backlog = work.backlogLen()
			dropped += work.droppedCount()
		}
		out = append(out, WatcherLocationHealth{
			UnwatchedDirectories: unwatched,

			LocationID:    locID,
			RootPath:      st.location,
			BacklogLen:    backlog,
			DroppedEvents: dropped,
			Running:       work != nil,
			RestartCount:  w.restarts[locID],
			LastError:     w.lastErr[locID],
		})
	}
	return out
}

func NewWatcherSupervisor(deps ScanDeps, nudge func()) *WatcherSupervisor {
	log := deps.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &WatcherSupervisor{
		deps:    deps,
		log:     log,
		nudge:   nudge,
		watchFn: indexer.Watch,
		clock:   clock.SystemTimer{},
	}
}

// Start begins one watch goroutine per location and returns immediately.
// Goroutines block until ctx is cancelled (-> CANCELLED) or their watcher
// dies (-> FAILED). A second call is a no-op and logs a warning.
func (w *WatcherSupervisor) Start(ctx context.Context, locations []storage.Location, debounce time.Duration) {
	if debounce <= 0 {
		debounce = watchDebounce
	}
	started := false
	w.startOnce.Do(func() {
		started = true
		for _, loc := range locations {
			w.wg.Add(1)
			go func(l storage.Location) {
				defer w.wg.Done()
				w.watchLocation(ctx, l, debounce)
			}(loc)
		}
	})
	if !started {
		w.log.Warn("pipeline: WatcherSupervisor.Start called after the first start; ignoring", "locations", len(locations))
	}
}

// Wait blocks until every watch goroutine has returned. Called during
// shutdown, after the fsnotify context is cancelled and before pool.Drain
// and db.Close (see main.go).
func (w *WatcherSupervisor) Wait() { w.wg.Wait() }

// watchItem is one thing that happened under a watched location: either a
// file event (rec) or a removal (remove=true, only path is meaningful).
type watchItem struct {
	remove bool
	path   string
	rec    indexer.Record
}

// watchQueueCapacity bounds watchWork's backlog. Matches workers.Pool's
// queueDepth default (cmd/branchdam/main.go) for consistency -- both are
// "how much backlog can pile up behind a slower consumer" bounds. Once this
// many items are queued and not yet drained, enqueue evicts the OLDEST
// queued item (see watchWork's doc comment) rather than growing without
// bound or blocking the caller.
const watchQueueCapacity = 1024

// watchWork is the bounded handoff between indexer.Watch's debounce
// callbacks and a location's consumer goroutine. The callbacks only ever
// enqueue; the consumer is the sole reader and the only code that touches
// the database.
//
// enqueue never blocks and never spawns/parks a goroutine: it either
// appends to the backlog (a plain slice under a mutex, not a channel), or,
// once the backlog reaches watchQueueCapacity, evicts the single oldest
// queued item to make room. That was the actual bug this replaces -- the
// prior design held q.mu for the entire duration of a blocking channel
// send, so under sustained backpressure (a burst of, say, 5000 files from
// an rsync, each costing up to three sequential 30s probe budgets to
// drain) every fired debounce timer's goroutine parked on that mutex, one
// per event, unboundedly. Drop-oldest is the deliberate backpressure
// policy, not block-with-a-cap or drop-newest: a full scan is this
// package's existing self-healing catch-up path for anything a watch event
// misses (the same fallback already relied on for un-watched directory
// renames, per this file's package doc), so losing the STALEST queued
// event under sustained overload -- keeping the most recent activity
// flowing -- is preferable to either blocking new fsnotify delivery
// (risking the kernel's own event queue overflowing, see
// indexer.ErrEventOverflow) or discarding the newest event a caller just
// asked to enqueue. Every eviction is counted in dropped (readable via
// droppedCount for tests and any future surfacing) and rate-limited-logged
// -- see enqueue's logDropThreshold/logDropSummaryEvery comment -- not
// silent, but not one WARN line per eviction either. An eviction also
// notifies the supervisor (onDrop), which schedules the location's
// differential self-heal sweep: the evicted event will never be
// processed, so the location's on-disk state has to be reconciled some
// other way.
//
// The order items land in the backlog carries no semantic weight -- the
// debouncer fires one time.AfterFunc goroutine per path and Go does not
// guarantee their order, so consumers must not assume any event ordering
// (rename move detection is deliberately order-independent, see
// rebaseIfMoved).
//
// close() records the intent to stop and closes notify, both under the
// same mutex enqueue's own append-and-signal uses -- so a concurrent
// enqueue's non-blocking send on notify can never race close()'s close of
// that same channel (a send racing a close panics: "send on closed
// channel"). Serializing both through q.mu is what rules that out: either
// enqueue's whole critical section (closed-check, append, notify send)
// completes before close() ever acquires the lock, or close() runs first
// and enqueue's closed-check (also inside the lock) sees it and bails
// before ever touching notify -- there is no third interleaving. dequeue's
// own receive from notify is unaffected either way: a receive from an
// already-closed channel is always safe in Go, unlike a send. The caller
// must join the consumer (consumerWG.Wait) after close() and before any
// finalization.
type watchWork struct {
	mu     sync.Mutex
	closed bool
	// items' pop-front (both here and in dequeue) via items[1:] shrinks the
	// slice's capacity by one each time without reusing that space, so
	// sustained enqueue/dequeue cycling forces a full backing-array
	// reallocation roughly every watchQueueCapacity operations. Bounded and
	// GC'd -- not a leak, not correctness-affecting -- just not truly O(1)
	// amortized the way a ring buffer would be; a possible future
	// refinement if this ever shows up in profiling.
	items    []watchItem
	notify   chan struct{} // buffered 1: coalescing wakeup, not one-signal-per-item
	dropped  atomic.Int64
	log      *slog.Logger
	location string // loc.RootPath, for attributing eviction logs in a multi-location deployment
	// onDrop, when set, is called after an event was evicted to make room
	// in the backlog. The supervisor uses it to schedule the location's
	// self-heal sweep: an evicted event is an event the watcher will never
	// process, so the location's on-disk state has to be reconciled some
	// other way. Optional: nil means no notification.
	onDrop func()
}

func newWatchWork(log *slog.Logger, location string, onDrop func()) *watchWork {
	return &watchWork{notify: make(chan struct{}, 1), log: log, location: location, onDrop: onDrop}
}

// logDropThreshold caps how many individual eviction warnings enqueue logs
// before switching to a periodic summary: a burst large enough to evict
// thousands of items (the PR's own 5000-file example, against a 1024
// capacity, evicts ~4000) would otherwise emit one WARN line per eviction --
// itself a form of the log-spam problem this PR's drop-oldest policy exists
// to avoid causing elsewhere. The first few individual lines still show an
// operator concrete dropped paths; beyond that, a running total every
// logDropSummaryEvery evictions stays visible without flooding.
const (
	logDropThreshold    = 10
	logDropSummaryEvery = 100
)

func (q *watchWork) enqueue(item watchItem) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	dropped := false
	if len(q.items) >= watchQueueCapacity {
		oldest := q.items[0]
		q.items = q.items[1:]
		n := q.dropped.Add(1)
		dropped = true
		if q.log != nil {
			switch {
			case n <= logDropThreshold:
				q.log.Warn("pipeline: watch queue full, dropping oldest queued event -- scheduling a differential sweep of this location to catch up",
					"location", q.location, "dropped_path", oldest.path, "dropped_rec_path", oldest.rec.Path, "capacity", watchQueueCapacity)
			case n%logDropSummaryEvery == 0:
				q.log.Warn("pipeline: watch queue still under sustained pressure, dropping oldest events -- scheduling a differential sweep of this location to catch up",
					"location", q.location, "dropped_total_this_run", n, "capacity", watchQueueCapacity)
			}
		}
	}
	q.items = append(q.items, item)
	// Send while still holding q.mu -- see the type doc comment for why
	// this, not a send after unlocking, is what makes close() race-free.
	select {
	case q.notify <- struct{}{}:
	default:
	}
	q.mu.Unlock()
	// Outside the lock: the notification tells the supervisor to reconcile
	// the location, and it must not run while this queue's mutex is held.
	if dropped && q.onDrop != nil {
		q.onDrop()
	}
}

// backlogLen reports how many items are currently queued -- for tests and
// any future observability; not used in enqueue/dequeue's own logic.
func (q *watchWork) backlogLen() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// dequeue blocks until an item is available, returning ok=false only once
// the queue is both closed and drained.
func (q *watchWork) dequeue() (watchItem, bool) {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			item := q.items[0]
			q.items = q.items[1:]
			q.mu.Unlock()
			return item, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return watchItem{}, false
		}
		<-q.notify
	}
}

func (q *watchWork) droppedCount() int64 { return q.dropped.Load() }

func (q *watchWork) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	// Closing notify while still holding q.mu, not after unlocking, is what
	// serializes this against enqueue's own notify send -- see the type
	// doc comment.
	close(q.notify)
}

// watchRestartBaseDelay is the backoff before the first restart of a
// location's watcher; every consecutive failure doubles it, up to
// watchRestartMaxDelay. The watcher usually dies for a transient reason
// (an unmounted share, a dropped fsnotify handle), so the first retry is
// quick -- but a location whose watcher dies immediately, over and over,
// must not be restarted in a tight loop.
const (
	watchRestartBaseDelay = 5 * time.Second
	watchRestartMaxDelay  = 10 * time.Minute
)

// watchRestartDelay returns the backoff before restart number attempt
// (1-based): 5s, 10s, 20s, ... capped at watchRestartMaxDelay.
func watchRestartDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := watchRestartBaseDelay
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= watchRestartMaxDelay {
			return watchRestartMaxDelay
		}
	}
	return delay
}

// requestHeal queues a self-heal sweep for a location. The queue holds one
// request at a time: a burst of overflows (or a storm of dropped events)
// collapses into a single differential sweep, because the sweep reconciles
// the location against the disk as it is at that moment -- a second sweep
// queued right behind it would find the same state and cost a full pass
// over the location for nothing.
func requestHeal(healCh chan struct{}) {
	if healCh == nil {
		return
	}
	select {
	case healCh <- struct{}{}:
	default: // a sweep is already queued: it will reconcile this too
	}
}

// watchLocation owns one location's watch lifecycle for as long as the
// server watches it: it runs the watch, and when the watch dies it
// restarts it after an exponential backoff until the server shuts down.
//
// It also owns the location's self-heal queue: a watcher that stays alive
// but loses events (a kernel inotify overflow, or the supervisor's own
// bounded queue dropping events) hands the location to healLoop, which
// reconciles it with a differential sweep. Every restarted watch queues
// the same sweep once it is installed, for the window in which the
// location had no watcher at all.
func (w *WatcherSupervisor) watchLocation(ctx context.Context, loc storage.Location, debounce time.Duration) {
	st := &watchState{location: loc.RootPath}
	w.registerState(loc.ID, st)
	defer w.unregisterState(loc.ID)

	// healCh carries "this location lost events, reconcile it" requests.
	// Its capacity of 1 is the debounce (see requestHeal).
	healCh := make(chan struct{}, 1)
	var healWG sync.WaitGroup
	healWG.Add(1)
	go func() {
		defer healWG.Done()
		w.healLoop(ctx, loc, healCh)
	}()
	// Joined before watchLocation returns -- and therefore before
	// WatcherSupervisor.Wait() returns -- so a heal sweep in flight can
	// never outlive the watcher goroutine and can never still hold the
	// writer connection when main.go closes the database (skill §10).
	defer healWG.Wait()

	attempt := 0
	for {
		// A restart must reconcile the window in which the location had no
		// watcher: a fresh watch reports only what changes after it is
		// installed, so a file written in that gap would never produce an
		// event. The heal is queued from onReady -- once every directory is
		// watched -- not before the watch starts: a sweep racing the install
		// could walk a directory before its watch is added and miss a file
		// created in between. Queued after the install, the sweep sees
		// everything older than the watch and the watch everything newer.
		// A failed install queues nothing; the next one that succeeds heals
		// the whole dead window at once.
		restart := attempt > 0
		var readyAt atomic.Int64 // clock.Real() at install, in UnixNano; 0 = never installed
		onReady := func() {
			readyAt.Store(clock.Real().UnixNano())
			if restart {
				requestHeal(healCh)
			}
		}
		watchErr := w.runWatchAttempt(ctx, loc, debounce, st, healCh, onReady)
		if ctx.Err() != nil {
			// Shutdown has begun: no restart (skill §10).
			return
		}
		if watchErr == nil {
			// The watch ended without an error and without a shutdown --
			// nothing to recover from.
			return
		}
		w.noteWatchFailure(loc.ID, watchErr)
		// Measured on the real clock, not clock.Now: the run length only
		// decides the backoff, and a frozen server clock (skill §4) must
		// not make every run look zero-length.
		var healthyFor time.Duration
		if at := readyAt.Load(); at != 0 {
			healthyFor = clock.Real().Sub(time.Unix(0, at))
		}
		attempt = nextRestartAttempt(attempt, readyAt.Load() != 0, healthyFor)
		delay := watchRestartDelay(attempt)
		w.log.Error("pipeline: watcher died; restarting after backoff",
			"location", loc.RootPath, "attempt", attempt, "backoff", delay, "err", watchErr)
		select {
		case <-ctx.Done():
			// Shutdown began while the backoff was running: stop here.
			return
		case <-w.clock.After(delay):
		}
		w.noteRestart(loc.ID)
	}
}

// nextRestartAttempt returns the restart number that follows a failed
// watch attempt, given the number of the restart that preceded it (0 for
// the first watch). The backoff exists to stop a tight restart loop, so
// the streak only grows while the watch keeps failing: a watch that was
// installed (onReady fired) and then stayed up for at least the delay that
// preceded it was healthy, not looping, and its death starts a fresh streak
// at the base delay instead of inheriting the delay of failures long past.
// A watch that never got installed always extends the streak.
func nextRestartAttempt(attempt int, installed bool, healthyFor time.Duration) int {
	if attempt > 0 && installed && healthyFor >= watchRestartDelay(attempt) {
		return 1
	}
	return attempt + 1
}

// healLoop reconciles a location that lost events by running one
// differential sweep over it -- the same pass the periodic sweeper runs
// (see runDifferentialSweep). A kernel inotify overflow and a dropped
// watch event both mean the watcher no longer knows what changed on disk.
//
// The sweep runs under ctx, so a shutdown stops it, and a request that
// arrives after the shutdown began starts nothing at all (skill §10).
//
// A sweep that cannot start -- because the periodic sweeper currently
// holds the location's single INCREMENTAL slot -- is logged and skipped:
// that pass is a differential pass over the same location, so the
// location is reconciled either way, just a little later than the heal
// asked for.
func (w *WatcherSupervisor) healLoop(ctx context.Context, loc storage.Location, healCh <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-healCh:
			if ctx.Err() != nil {
				return
			}
			w.log.Info("pipeline: watcher lost events; reconciling the location with a differential sweep",
				"location", loc.RootPath)
			runDifferentialSweep(ctx, ctx, w.deps, loc, w.log)
		}
	}
}

// runWatchAttempt runs one watch attempt for loc: it creates the WATCH
// scan_jobs row, feeds a serialized consumer from the filesystem watch,
// and finalizes the row when the watch ends. It returns the watch's error
// (or the error that kept the row from being created) -- nil when the
// watch ended cleanly. onReady is handed to the watch, which calls it once
// its watches are installed.
func (w *WatcherSupervisor) runWatchAttempt(ctx context.Context, loc storage.Location, debounce time.Duration, st *watchState, healCh chan struct{}, onReady func()) error {
	var job sqlcgen.ScanJob
	if err := w.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		j, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: loc.ID, Valid: true},
			Kind:              "WATCH",
		})
		if err != nil {
			return err
		}
		job = j
		return nil
	}); err != nil {
		w.log.Error("pipeline: create watch job", "location", loc.RootPath, "err", err)
		// Returned, not swallowed: a failed row insert (a busy or briefly
		// unavailable database) is as transient as a dead watch, so the
		// location is retried on the same backoff instead of being left
		// unwatched until the next server restart.
		return fmt.Errorf("create watch job: %w", err)
	}

	work := newWatchWork(w.log, loc.RootPath, func() { requestHeal(healCh) })
	st.setWork(work)
	defer st.setWork(nil)
	var consumerWG sync.WaitGroup
	consumerWG.Add(1)
	go func() {
		defer consumerWG.Done()
		var seen, hashed, failed, edgesCreated atomic.Int32
		for {
			item, ok := work.dequeue()
			if !ok {
				// Persist the final counts, including any items abandoned
				// during a fast shutdown drain -- their bookkeeping wasn't
				// written per-item (see consumeOne).
				w.updateJob(ctx, job.ID, &seen, &hashed, &failed, &edgesCreated)
				return
			}
			mark := inPlaceRewrites.mark()
			bumped, abandoned := w.consumeOne(ctx, loc, item, &seen, &hashed, &failed, &edgesCreated)
			if abandoned {
				// No per-item updateJob call here -- that would reintroduce
				// the same shutdown-drain delay via DB round-trips instead
				// of file I/O. The final counts land in one updateJob call
				// once the backlog is fully drained, above.
				continue
			}
			if !item.remove {
				requeueIfRewriteFails(work, item.rec.Path, mark)
			}
			// Every item updates the job's counters -- a failure must still
			// be persisted (files_failed), not dropped with the callback.
			// bump only when handleWatchItem reports the item was handled: a
			// nudge means "something changed" (a failed event or a removal
			// with nothing to mark is not a change).
			w.updateJob(ctx, job.ID, &seen, &hashed, &failed, &edgesCreated)
			if bumped {
				w.bump()
				w.enqueueSidecarOwners(ctx, work, item)
			}
		}
	}()

	watchErr := w.watchFn(ctx, loc.RootPath, debounce, w.log,
		func(rec indexer.Record) error {
			if rec.IsSymlink {
				return nil
			}
			work.enqueue(watchItem{rec: rec})
			return nil
		},
		func(path string) error {
			work.enqueue(watchItem{remove: true, path: path})
			return nil
		},
		func(overflowErr error) {
			// The kernel dropped events: the watcher no longer knows what
			// changed on disk, so the location is reconciled with a
			// differential sweep.
			w.log.Error("pipeline: watch queue overflowed; scheduling a differential sweep of this location",
				"location", loc.RootPath, "err", overflowErr)
			requestHeal(healCh)
		},
		func(unwatched int) {
			w.noteUnwatched(st, unwatched)
			onReady()
		},
		func(n int) { w.noteUnwatched(st, n) },
	)

	// Drain the queue and join the consumer before touching the job row: the
	// consumer must never run after finalize. Enqueues past close() are
	// dropped -- the fsnotify context is done by now, there is nothing left
	// to process.
	work.close()
	consumerWG.Wait()
	if n := work.droppedCount(); n > 0 {
		w.log.Warn("pipeline: watch queue dropped events under sustained backpressure this run", "location", loc.RootPath, "dropped", n)
	}

	state, reason := "CANCELLED", "shutting down"
	if watchErr != nil && !errors.Is(watchErr, context.Canceled) && ctx.Err() == nil {
		state, reason = "FAILED", watchErr.Error()
		w.log.Error("pipeline: watcher died", "location", loc.RootPath, "err", watchErr)
	}
	// WithoutCancel so a cancelled event ctx can't orphan the row.
	fctx := context.WithoutCancel(ctx)
	if ferr := w.deps.DB.InTx(fctx, func(q *sqlcgen.Queries) error {
		if state == "FAILED" {
			return q.FailScanJob(fctx, sqlcgen.FailScanJobParams{
				ID: job.ID, LastError: sql.NullString{String: reason, Valid: true},
			})
		}
		return q.CancelScanJob(fctx, job.ID)
	}); ferr != nil {
		w.log.Warn("pipeline: finalize watch job", "jobID", job.ID, "err", ferr)
	}
	return watchErr
}

// requeueIfRewriteFails queues path again if a server rewrite that overlapped
// its handling since mark fails. Commit discarded that read, and a change by
// another program during the write raises no second event.
func requeueIfRewriteFails(work *watchWork, path string, mark uint64) {
	inPlaceRewrites.afterFailure(path, mark, func() {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return // gone or replaced: its own event covers that
		}
		work.enqueue(watchItem{rec: indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()}})
	})
}

// noteUnwatched records directories the running watch could not watch and
// nudges the frontend, which shows the count on storage health.
func (w *WatcherSupervisor) noteUnwatched(st *watchState, n int) {
	if n == 0 {
		return
	}
	st.addUnwatched(n)
	w.bump()
}

// consumeOne dispatches one dequeued item: if ctx is already done, it's
// abandoned rather than run through handleWatchItem, returning
// abandoned=true; otherwise handleWatchItem runs normally and its bumped
// result is returned as-is.
//
// The abandon path exists because dequeue can still return up to
// watchQueueCapacity backlogged items after indexer.Watch has already
// returned due to ctx.Done() -- items that were queued before shutdown
// began but not yet processed. Running the full handleWatchItem pipeline
// (real file I/O, hashing that isn't ctx-aware, exiftool/ffprobe
// subprocesses, a DB write) against an already-cancelled context for
// potentially hundreds of items would delay finalization for no benefit.
// Mirrors workers.Pool's OnAbandon (#92) for the same reason: the next
// full scan is this package's existing self-healing catch-up path for
// anything a watch event misses.
func (w *WatcherSupervisor) consumeOne(ctx context.Context, loc storage.Location, item watchItem, seen, hashed, failed, edgesCreated *atomic.Int32) (bumped, abandoned bool) {
	if ctx.Err() != nil {
		// Only seen, not failed: this item was never attempted, so counting
		// it as a failure would make files_failed>0 on every ordinary
		// shutdown that happens to catch a backlog, indistinguishable from
		// a real processing failure to an operator or an alert watching
		// that column. The job's own CANCELLED state already says "this
		// didn't run to completion" -- files_failed should stay meaningful
		// as "things that were actually attempted and broke."
		seen.Add(1)
		return false, true
	}
	return w.handleWatchItem(ctx, loc, item, seen, hashed, failed, edgesCreated), false
}

// handleWatchItem processes one watchItem to completion, returning whether
// the frontend should be nudged. Events and removals each count against
// files_seen; a handled item bumps, a failure does not (and a removal with
// nothing to mark is not a nudge -- nothing changed).
func (w *WatcherSupervisor) handleWatchItem(ctx context.Context, loc storage.Location, item watchItem, seen, hashed, failed, edgesCreated *atomic.Int32) bool {
	if item.remove {
		return w.handleRemoval(ctx, item.path, seen, failed)
	}
	seen.Add(1)
	result, err := processFile(ctx, w.deps, loc, item.rec, false)
	if errors.Is(err, ErrFileChangedDuringHash) {
		// Still being written: the writer's next fsnotify event re-triggers
		// the path once it settles, so this is not a failure.
		w.log.Debug("pipeline: watch file changed while hashing; waiting for it to settle", "path", item.rec.Path)
		return false
	}
	if err != nil {
		failed.Add(1)
		w.log.Warn("pipeline: watch process file", "path", item.rec.Path, "err", err)
		return false
	}
	// A rename's create event can arrive before its removal event (inotify
	// emits IN_MOVED_TO before IN_MOVED_FROM on Linux); when the old file is
	// already gone from disk this rebases the old node instead of inserting a
	// duplicate. See rebaseIfMoved.
	moved, err := w.rebaseIfMoved(ctx, loc, result)
	if err != nil {
		failed.Add(1)
		return false
	}
	if moved {
		hashed.Add(1)
	} else {
		stats, err := Commit(ctx, w.deps.DB, loc.ID, []Result{*result}, 0, w.log)
		if err != nil {
			failed.Add(1)
			w.log.Warn("pipeline: watch commit", "path", item.rec.Path, "err", err)
			return false
		}
		hashed.Add(int32(stats.Inserted + stats.Touched + stats.VersionCollisions + stats.Moved))
	}
	if w.deps.Engine != nil {
		// The second return (sidecar paths worth an end-of-scan retry, #169)
		// is scan-only -- runScan's post-walk retry pass is what actually
		// consumes it. A watch event resolves one file against whatever is
		// already committed at the moment it arrives; there is no later
		// "batch" here to retry against, so it's intentionally discarded.
		created, _ := resolveEdgesForBatch(ctx, w.deps, []Result{*result}, w.log)
		edgesCreated.Add(int32(created))
	}
	return true
}

// enqueueSidecarOwners queues the media files a just-handled XMP sidecar
// describes. A sidecar's tags are merged into its media file's probe
// (probe.SidecarPath), so a sidecar edit alone must re-probe that media
// file too -- its own bytes didn't change, so no event of its own will ever
// arrive (#733). The owners go through the same bounded queue as every
// other event rather than being processed inline: a bulk rating edit
// (hundreds of sidecars at once) then costs queue slots under the usual
// drop-oldest backpressure instead of serialising full media re-probes
// ahead of every unrelated event. An evicted refresh is caught up by the
// next sweep or full scan, like any other dropped event. Only settled,
// already-indexed owners qualify (see sidecarOwnerFinder.owners); the
// sidecar's own node is handled exactly as before.
func (w *WatcherSupervisor) enqueueSidecarOwners(ctx context.Context, work *watchWork, item watchItem) {
	if item.remove || !probe.IsSidecarPath(item.rec.Path) {
		return
	}
	for _, owner := range newSidecarOwnerFinder().owners(ctx, w.deps, item.rec.Path) {
		work.enqueue(watchItem{rec: owner})
	}
}

var (
	errNodePathChanged  = errors.New("node path changed since it was read")
	errNodeNotRebasable = errors.New("node can no longer be rebased")
)

// rebaseIfMoved recognizes a rename when the create event reaches the
// consumer before the removal event does. Commit's own move detection only
// matches nodes already marked MISSING, but here the old node is still
// ACTIVE because its removal hasn't been processed yet. The distinguishing
// fact is the filesystem: a live node at a DIFFERENT path with the same
// fast_hash whose file no longer exists on disk is the moved-from node, so
// it is rebased onto the new path in place (id and node_uuid never change,
// every edge survives -- same semantics as Pillar 5 move detection). A node
// whose file is still present is a genuine same-content duplicate or a T1
// fast_hash collision and is deliberately left alone.
func (w *WatcherSupervisor) rebaseIfMoved(ctx context.Context, loc storage.Location, result *Result) (bool, error) {
	// A live node at this exact path means Commit will touch it or version-
	// collide it, never move -- skip.
	if _, err := w.deps.DB.Reader.GetLiveNodeByPath(ctx, result.Path); err == nil {
		return false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("get live node by path: %w", err)
	}
	nodes, err := w.deps.DB.Reader.ListLiveNodesByFastHash(ctx, &result.FastHash)
	if err != nil {
		return false, fmt.Errorf("list live nodes by fast hash: %w", err)
	}
	for _, n := range nodes {
		if n.FilePath == result.Path {
			continue
		}
		if _, err := os.Lstat(n.FilePath); !errors.Is(err, fs.ErrNotExist) {
			continue // still on disk: duplicate or collision, not a move
		}
		if !movePlausible(n.StorageLocationID, n.FullHash, loc.ID, result.FullHash) {
			// Different content sharing a fast_hash (T1), or no full-hash
			// evidence and a different location (e.g. a copy dropped into
			// scratch while the NAS holding the original is unmounted).
			continue
		}
		// TOCTOU: the GetLiveNodeByPath pre-check above read on the reader
		// pool, this rebase writes later on the single writer connection. A
		// concurrent full scan committing a node at result.Path in between
		// trips the partial unique index on file_path, RebaseMissingNodePath
		// fails, and the event is counted failed and picked up by the next
		// scan. Fail-safe, never corrupting: the worst case is a deferred
		// (re-)index, not a wrong row.
		if w.beforeRebaseTx != nil {
			w.beforeRebaseTx(n.ID)
		}
		if err := w.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
			// The old name may be gone because the server itself moved the
			// node (an archive re-path commits the new path before removing
			// the old name): re-read before calling it a move.
			current, err := q.GetMediaNodeByID(ctx, n.ID)
			if err != nil {
				return err
			}
			if current.FilePath != n.FilePath {
				return errNodePathChanged
			}
			// Trashed or archived since the reader lookup (a logical trash
			// keeps the path): not the moved-from node any more.
			switch current.LifecycleState {
			case "ACTIVE", "HIDDEN", "MISSING":
			default:
				return errNodeNotRebasable
			}
			rows, err := q.RebaseMissingNodePath(ctx, sqlcgen.RebaseMissingNodePathParams{
				ID:                n.ID,
				FilePath:          result.Path,
				FileName:          result.FileName,
				StorageLocationID: loc.ID,
				MtimeUnix:         result.ModTime.Unix(),
			})
			if err != nil {
				return err
			}
			if rows != 1 {
				return errNodeNotRebasable
			}
			if err := db.RecordNodePathHistory(ctx, q, n.ID, current.FilePath, result.Path, db.PathOriginWatcher, fullHashMatched(current.FullHash, result.FullHash)); err != nil {
				return fmt.Errorf("record node path history: %w", err)
			}
			if result.FullHash != "" {
				if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
					ID:       n.ID,
					FullHash: &result.FullHash,
				}); err != nil {
					return err
				}
				if err := db.RecordFullHashSource(ctx, q, n.ID, &result.FullHash, db.HashSourceServer); err != nil {
					return fmt.Errorf("record full_hash provenance: %w", err)
				}
			} else {
				// No full hash this pass: only the sampled fast hash matched, so
				// the server has not verified the stored one against this file.
				if err := q.MarkFullHashUnverified(ctx, n.ID); err != nil {
					return fmt.Errorf("mark full_hash unverified: %w", err)
				}
				if n.FullHash != nil && *n.FullHash != "" && n.IndexingStatus != "INDEXED_FULL" {
					if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
						ID:       n.ID,
						FullHash: n.FullHash,
					}); err != nil {
						return err
					}
				}
			}
			if err := dirty.MarkTx(ctx, q, n.ID); err != nil {
				return err
			}
			// Same backfill as Commit's own touched/rebase branches -- see
			// commit.go's reconcileAllMetadata doc comment, #86, and #105.
			// No *Stats in scope here (inside an InTx closure returning bare
			// error) -- reconcileAllMetadata logs the written count instead.
			return reconcileAllMetadata(ctx, q, n, *result, nil, w.log)
		}); errors.Is(err, errNodePathChanged) || errors.Is(err, errNodeNotRebasable) {
			continue
		} else if err != nil {
			return false, fmt.Errorf("rebase moved node %d: %w", n.ID, err)
		}
		return true, nil
	}
	return false, nil
}

// handleRemoval marks the live node at path MISSING, returning whether the
// frontend should be nudged. It is a no-op when there is nothing to mark
// (never indexed, or already MISSING -- e.g. a rename whose node was already
// rebound by rebaseIfMoved); only a real ACTIVE -> MISSING transition bumps.
func (w *WatcherSupervisor) handleRemoval(ctx context.Context, path string, seen, failed *atomic.Int32) bool {
	seen.Add(1)
	node, err := w.deps.DB.Reader.GetLiveNodeByPath(ctx, path)
	if errors.Is(err, sql.ErrNoRows) {
		// Not a file we track. It may be a DIRECTORY that was removed or moved
		// out of the watched tree: that produces a single event for the
		// directory path, with no per-file events for what was inside. Mark
		// everything that lived under it MISSING.
		return w.handleDirectoryRemoval(ctx, path, failed)
	}
	if err != nil {
		failed.Add(1)
		w.log.Warn("pipeline: watch removal lookup", "path", path, "err", err)
		return false
	}
	if node.LifecycleState == "MISSING" {
		return false // already missing -- nothing to transition
	}
	if err := w.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		return markMissingTx(ctx, q, node.ID)
	}); err != nil {
		failed.Add(1)
		w.log.Warn("pipeline: watch removal", "path", path, "err", err)
		return false
	}
	return true
}

// markMissingTx marks a live node MISSING, and its publish group dirty when
// that changed anything.
func markMissingTx(ctx context.Context, q *sqlcgen.Queries, id int64) error {
	node, err := q.GetMediaNodeByID(ctx, id)
	if err != nil {
		return err
	}
	if node.LifecycleState != "ACTIVE" && node.LifecycleState != "HIDDEN" {
		return nil
	}
	if err := q.MarkNodeMissing(ctx, id); err != nil {
		return err
	}
	return dirty.MarkTx(ctx, q, id)
}

// prefixRangeEnd returns the exclusive upper bound of the range of paths
// that start with prefix: the prefix with its final byte incremented
// (carrying into the previous byte when the final one is 0xFF).
//
// It returns "" when every byte of the prefix is 0xFF -- there is no
// greater prefix, so the range is empty by definition.
func prefixRangeEnd(prefix string) string {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == 0xFF {
			continue
		}
		b[i]++
		return string(b[:i+1])
	}
	return ""
}

// handleDirectoryRemoval marks every live node under dir MISSING and reports
// whether any changed. It is a no-op for a path nothing lives under.
func (w *WatcherSupervisor) handleDirectoryRemoval(ctx context.Context, dir string, failed *atomic.Int32) bool {
	prefix := strings.TrimRight(dir, string(filepath.Separator)) + string(filepath.Separator)
	// Half-open range [prefix, prefixRangeEnd(prefix)).
	//
	// The upper bound is the prefix with its final byte INCREMENTED, not
	// the prefix plus '0'. The old form only happened to work on POSIX,
	// where the separator '/' (0x2F) sorts immediately before '0' (0x30).
	// On Windows the separator is '\' (0x5C), so '0' sorted BEFORE it and
	// the range came out EMPTY -- no node under a removed directory was ever
	// marked MISSING, and the directory's assets stayed listed as live.
	end := prefixRangeEnd(prefix)
	ids, err := w.deps.DB.Reader.ListLiveNodeIDsUnderPrefix(ctx, sqlcgen.ListLiveNodeIDsUnderPrefixParams{FilePath: prefix, FilePath_2: end})
	if err != nil {
		failed.Add(1)
		w.log.Warn("pipeline: watch directory removal lookup", "dir", dir, "err", err)
		return false
	}
	if len(ids) == 0 {
		return false
	}
	if err := w.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range ids {
			if err := markMissingTx(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		failed.Add(1)
		w.log.Warn("pipeline: watch directory removal", "dir", dir, "err", err)
		return false
	}
	w.log.Info("pipeline: directory left the watched tree; marked its files MISSING", "dir", dir, "files", len(ids))
	return true
}

func (w *WatcherSupervisor) updateJob(ctx context.Context, jobID int64, seen, hashed, failed, edgesCreated *atomic.Int32) {
	// edgesCreated must already be the running total across every item this
	// consumer has handled, not just this call's item -- see
	// handleWatchItem, which feeds resolveEdgesForBatch's return value into
	// it on every item, the same quantity runScan's drainAndCommit sums
	// into its own Stats.EdgesCreated field (scan.go). UpdateScanJobProgress
	// SETs an absolute value, not an increment, so passing anything less
	// than the running total here would silently regress edges_created on
	// this call.
	// The counts must land even when shutdown has cancelled ctx.
	ctx = context.WithoutCancel(ctx)
	if err := w.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateScanJobProgress(ctx, sqlcgen.UpdateScanJobProgressParams{
			ID: jobID, FilesSeen: int64(seen.Load()), FilesHashed: int64(hashed.Load()), FilesFailed: int64(failed.Load()),
			EdgesCreated: int64(edgesCreated.Load()),
		})
	}); err != nil {
		w.log.Warn("pipeline: update watch job progress", "jobID", jobID, "err", err)
	}
}

func (w *WatcherSupervisor) bump() {
	if w.nudge != nil {
		w.nudge()
	}
}
