package publish

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	defaultInterval  = 10 * time.Second
	defaultFullEvery = 24 * time.Hour
	// A commit wakes the worker, which waits for settle without another one,
	// and at most settleMax, so a burst of writes is one pass. Both allow for
	// the batches of a bulk edit on a loaded server.
	settle    = time.Second
	settleMax = 30 * time.Second
	// defaultExportPath matches internal/sync's default for immich.exportPath.
	defaultExportPath = "/storage/exports/immich"
)

// Scanner triggers one scan of the Immich library (sync.Supervisor).
type Scanner interface {
	TriggerScan(ctx context.Context) error
}

// Worker makes the exports folder match the publish decisions
// (docs/curation.md 4). While publishing is off it touches no file and only
// keeps publish_dirty empty, see Pass. No filesystem call runs inside a
// transaction, the archive file is only read, and every write goes through
// storage.Guard into a writable Tier-2 export location.
type Worker struct {
	db         *db.DB
	guard      *storage.Guard
	log        *slog.Logger
	enabled    func() bool
	exportPath func() string
	scanner    Scanner
	notify     func()
	rules      RuleFilter
	prober     *probe.Prober
	minEdge    func() int
	afterPass  func(context.Context) (bool, error)
	immich     func() (Immich, bool)
	// handoverDelay replaces the backoff of a waiting hand-over (tests only).
	handoverDelay func(retries int64) time.Duration

	interval  time.Duration
	fullEvery time.Duration

	// link is the hardlink call, and step a point a test can interrupt the
	// worker at, as a crash would.
	link func(oldname, newname string) error
	step func(name string) error

	mu       sync.Mutex // one pass at a time
	changed  bool       // the current pass wrote or removed a file
	lastFull time.Time
	dropped  bool // marks were dropped since the last full pass
	// seen holds the marks the last pass left behind, by generation, so only
	// a new mark starts a pass before the next tick.
	seen     map[int64]int64
	wake     chan struct{}
	lastEdge int // the minimum preview edge of the last full pass
	wg       sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithScanner triggers an Immich scan after a pass that changed exports.
func WithScanner(s Scanner) Option { return func(w *Worker) { w.scanner = s } }

// WithNotify is called after a pass that changed exports.
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

// WithRules sets how publish rules are run. Without it every rule fails, so
// nothing a rule decides changes.
func WithRules(f RuleFilter) Option { return func(w *Worker) { w.rules = f } }

// WithPreviews lets the worker publish a RAW from its embedded preview.
// minEdge is the shortest long edge a preview may have, read on every pass.
func WithPreviews(p *probe.Prober, minEdge func() int) Option {
	return func(w *Worker) { w.prober, w.minEdge = p, minEdge }
}

// WithAfterPass runs fn at the end of every pass while publishing is on, so
// at least once per tick and after the writes that mark a group dirty. fn
// reports whether it changed something, which calls the notify hook.
func WithAfterPass(fn func(context.Context) (bool, error)) Option {
	return func(w *Worker) { w.afterPass = fn }
}

// NewWorker builds a Worker. enabled and exportPath are read on every pass.
func NewWorker(database *db.DB, guard *storage.Guard, log *slog.Logger, enabled func() bool, exportPath func() string, opts ...Option) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Worker{
		db: database, guard: guard, log: log, enabled: enabled, exportPath: exportPath,
		interval: defaultInterval, fullEvery: defaultFullEvery,
		link: guard.Link,
		step: func(string) error { return nil },
		wake: make(chan struct{}, 1),
	}
	for _, o := range opts {
		o(w)
	}
	return w
}

// Start runs the worker until ctx is cancelled. The first pass is a full one,
// which also finishes what an earlier process left behind.
func (w *Worker) Start(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	w.db.OnCommit(func() {
		select {
		case w.wake <- struct{}{}:
		default:
		}
	})
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()
		for {
			full := w.lastFull.IsZero() || clock.Real().Sub(w.lastFull) >= w.fullEvery
			if err := w.Pass(ctx, full); err != nil && ctx.Err() == nil {
				w.log.Warn("publish: pass failed", "err", err)
			}
			if !w.waitForWork(ctx, ticker.C) {
				return
			}
		}
	}()
}

// waitForWork blocks until the next tick or a new dirty mark. It returns
// false once ctx is cancelled.
func (w *Worker) waitForWork(ctx context.Context, tick <-chan time.Time) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case <-tick:
			return true
		case <-w.wake:
		}
		deadline := time.After(settleMax)
		for quiet := false; !quiet; {
			select {
			case <-ctx.Done():
				return false
			case <-w.wake:
			case <-time.After(settle):
				quiet = true
			case <-deadline:
				quiet = true
			}
		}
		if w.hasNewMarks(ctx) {
			return true
		}
	}
}

func (w *Worker) hasNewMarks(ctx context.Context) bool {
	dirty, err := w.db.Reader.ListPublishDirty(ctx)
	if err != nil {
		return false // the next tick retries
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(dirty, func(d sqlcgen.ListPublishDirtyRow) bool {
		generation, ok := w.seen[d.NodeID]
		return !ok || generation != d.Generation
	})
}

// dropMarks empties publish_dirty while publishing is off, so it does not
// pile up. The next pass with publishing on is a full one.
func (w *Worker) dropMarks(ctx context.Context) error {
	w.dropped, w.seen = true, nil
	n, err := w.db.Reader.CountPublishDirty(ctx)
	if err != nil || n == 0 {
		return err
	}
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.ClearAllPublishDirty(ctx) })
}

// Wait blocks until the loop started by Start has returned.
func (w *Worker) Wait() { w.wg.Wait() }

// Pass evaluates the dirty groups and unfinished copies, or with full every
// file that has a copy or a manual choice (and every live file while a rule
// publishes). One Immich scan follows a pass
// that changed exports.
//
// While publishing is off a pass only drops the dirty marks, in a writer
// transaction if there are any, and the first pass after it is turned on is a
// full one.
func (w *Worker) Pass(ctx context.Context, full bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.enabled() {
		return w.dropMarks(ctx)
	}
	// What was dropped is only found again by looking at everything.
	full = full || w.dropped
	w.changed = false
	// A changed minimum re-checks every preview, published or not.
	edge := w.minPreviewEdge()
	full = full || edge != w.lastEdge
	err := w.pass(ctx, full)
	if w.changed {
		if w.scanner != nil {
			if scanErr := w.scanner.TriggerScan(ctx); scanErr != nil {
				w.log.Warn("publish: trigger immich scan", "err", scanErr)
			}
		}
	}
	changed := w.changed
	if w.afterPass != nil && ctx.Err() == nil {
		more, hookErr := w.afterPass(ctx)
		if hookErr != nil {
			w.log.Warn("publish: after pass", "err", hookErr)
		}
		changed = changed || more
	}
	if changed && w.notify != nil {
		w.notify()
	}
	if err == nil && full {
		w.lastFull, w.dropped = clock.Real().UTC(), false
		w.lastEdge = edge
	}
	return err
}

func (w *Worker) pass(ctx context.Context, full bool) error {
	if err := w.rebindSuperseded(ctx); err != nil {
		return err
	}
	dirty, err := w.db.Reader.ListPublishDirty(ctx)
	if err != nil {
		return fmt.Errorf("list dirty groups: %w", err)
	}
	seeds, err := w.db.Reader.ListUnfinishedPublishNodeIDs(ctx, clock.Unix())
	if err != nil {
		return fmt.Errorf("list unfinished copies: %w", err)
	}
	w.seen = make(map[int64]int64, len(dirty))
	for _, d := range dirty {
		seeds = append(seeds, d.NodeID)
		w.seen[d.NodeID] = d.Generation
	}
	if full {
		all, err := w.fullSeeds(ctx)
		if err != nil {
			return err
		}
		seeds = append(seeds, all...)
	}
	slices.Sort(seeds)
	seeds = slices.Compact(seeds)

	// Read after the dirty marks: a rule changed in between marks them again,
	// so no mark is cleared by a pass that used the old rules.
	rules, err := w.loadRules(ctx)
	if err != nil {
		return err
	}
	set, err := LoadSet(ctx, w.db, seeds)
	if err != nil {
		return err
	}
	failed := map[int64]bool{}
	for seed, err := range set.Failed {
		if errors.Is(err, ErrNodeNotFound) || errors.Is(err, ErrGroupTooLarge) {
			w.log.Warn("publish: skipping group", "nodeID", seed, "err", err)
			continue
		}
		// The group stays dirty and its files stay as they are.
		w.log.Warn("publish: evaluate group", "nodeID", seed, "err", err)
		failed[seed] = true
	}
	outcome := set.Decide(ctx, w.rules, rules)
	for id, err := range outcome.Errors {
		w.log.Warn("publish: rule query failed", "collectionID", id, "err", err)
	}
	published := map[int64]bool{}
	for id, d := range outcome.Decisions {
		if outcome.Held[id] {
			// Its group stays dirty until the rule runs.
			failed[id] = true
		} else {
			published[id] = d.Published
		}
	}

	ids := make([]int64, 0, len(published))
	for id := range published {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	// Removals first, then publishes. A file another one replaces is removed
	// last, once the other one is published and has taken over its albums.
	var replaced []int64
	for _, want := range []bool{false, true} {
		for _, id := range ids {
			if published[id] != want {
				continue
			}
			if _, ok := outcome.replaced[id]; ok && !want {
				replaced = append(replaced, id)
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := w.apply(ctx, id, want); err != nil {
				if errors.Is(err, errInterrupted) {
					return err
				}
				w.log.Warn("publish: apply decision", "nodeID", id, "publish", want, "err", err)
				failed[id] = true
			}
		}
	}
	// A motion video follows its still, so the stills go first.
	slices.SortStableFunc(replaced, func(a, b int64) int {
		return cmp.Compare(min(outcome.replaced[a].after, 1), min(outcome.replaced[b].after, 1))
	})
	for _, id := range replaced {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.handOver(ctx, id, outcome.replaced[id]); err != nil {
			if errors.Is(err, errInterrupted) {
				return err
			}
			w.log.Warn("publish: hand over to the edit", "nodeID", id, "err", err)
			failed[id] = true
		}
	}

	// Last, so a copy published just now counts.
	if err := w.finishMoves(ctx); err != nil {
		return err
	}

	// A group with a failure that no row records keeps its mark.
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, d := range dirty {
			if failed[d.NodeID] || slices.ContainsFunc(set.Related[d.NodeID], func(id int64) bool { return failed[id] }) {
				continue
			}
			if err := q.ClearPublishDirty(ctx, sqlcgen.ClearPublishDirtyParams(d)); err != nil {
				return fmt.Errorf("clear dirty group: %w", err)
			}
			delete(w.seen, d.NodeID)
		}
		return nil
	})
}

// fullSeeds is every file with a copy or a manual choice, and with a rule
// every live file, so signals that mark nothing dirty are still seen.
func (w *Worker) fullSeeds(ctx context.Context) ([]int64, error) {
	rules, err := w.db.Reader.ListPublishRules(ctx)
	if err != nil {
		return nil, fmt.Errorf("list publish rules: %w", err)
	}
	list := w.db.Reader.ListPublishCandidateNodeIDs
	if len(rules) > 0 {
		list = w.db.Reader.ListPublishLibraryNodeIDs
	}
	ids, err := list(ctx)
	if err != nil {
		return nil, fmt.Errorf("list publish candidates: %w", err)
	}
	return ids, nil
}

// loadRules reads the publishing collections in one snapshot.
func (w *Worker) loadRules(ctx context.Context) ([]RuleDef, error) {
	var rules []RuleDef
	err := w.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		rules, err = LoadRules(ctx, q)
		return err
	})
	return rules, err
}

// rebindSuperseded moves each copy of a replaced file to its successor, so
// the successor is published at the same path.
func (w *Worker) rebindSuperseded(ctx context.Context) error {
	for {
		rows, err := w.db.Reader.ListSupersededPublishSources(ctx)
		if err != nil {
			return fmt.Errorf("list superseded sources: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		var moved int64
		if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			moved = 0
			for _, r := range rows {
				n, err := q.RebindPublishedCopy(ctx, sqlcgen.RebindPublishedCopyParams{ID: r.ID, SuccessorID: r.SuccessorID})
				if err != nil {
					return err
				}
				// So this pass replaces the old bytes.
				if err := q.MarkPublishDirty(ctx, r.SuccessorID); err != nil {
					return err
				}
				moved += n
			}
			return nil
		}); err != nil {
			return fmt.Errorf("rebind published copies: %w", err)
		}
		// A successor that already has a copy keeps it; the old row is
		// then removed like any copy of a file that is not published.
		if moved == 0 {
			return nil
		}
	}
}
