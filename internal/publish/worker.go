package publish

import (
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
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	defaultInterval  = 10 * time.Second
	defaultFullEvery = 24 * time.Hour
	// defaultExportPath matches internal/sync's default for immich.exportPath.
	defaultExportPath = "/storage/exports/immich"
)

// Scanner triggers one scan of the Immich library (sync.Supervisor).
type Scanner interface {
	TriggerScan(ctx context.Context) error
}

// Worker makes the exports folder match the publish decisions
// (docs/curation.md 4). It does nothing while publishing is off. No
// filesystem call runs inside a transaction, the archive file is only read,
// and every write goes through storage.Guard into a writable Tier-2 export
// location.
type Worker struct {
	db         *db.DB
	guard      *storage.Guard
	log        *slog.Logger
	enabled    func() bool
	exportPath func() string
	scanner    Scanner
	notify     func()

	interval  time.Duration
	fullEvery time.Duration

	// link is the hardlink call, and step a point a test can interrupt the
	// worker at, as a crash would.
	link func(oldname, newname string) error
	step func(name string) error

	mu       sync.Mutex // one pass at a time
	changed  bool       // the current pass wrote or removed a file
	lastFull time.Time
	wg       sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithScanner triggers an Immich scan after a pass that changed exports.
func WithScanner(s Scanner) Option { return func(w *Worker) { w.scanner = s } }

// WithNotify is called after a pass that changed exports.
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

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
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// Wait blocks until the loop started by Start has returned.
func (w *Worker) Wait() { w.wg.Wait() }

// Pass evaluates the dirty groups and unfinished copies, or with full every
// file that has a copy or a manual choice. One Immich scan follows a pass
// that changed exports.
func (w *Worker) Pass(ctx context.Context, full bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.enabled() {
		return nil
	}
	w.changed = false
	err := w.pass(ctx, full)
	if w.changed {
		if w.scanner != nil {
			if scanErr := w.scanner.TriggerScan(ctx); scanErr != nil {
				w.log.Warn("publish: trigger immich scan", "err", scanErr)
			}
		}
		if w.notify != nil {
			w.notify()
		}
	}
	if err == nil && full {
		w.lastFull = clock.Real().UTC()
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
	for _, d := range dirty {
		seeds = append(seeds, d.NodeID)
	}
	if full {
		all, err := w.db.Reader.ListPublishCandidateNodeIDs(ctx)
		if err != nil {
			return fmt.Errorf("list publish candidates: %w", err)
		}
		seeds = append(seeds, all...)
	}
	slices.Sort(seeds)
	seeds = slices.Compact(seeds)

	published := map[int64]bool{}
	failed := map[int64]bool{}
	related := map[int64][]int64{}
	for _, seed := range seeds {
		if err := ctx.Err(); err != nil {
			return err
		}
		ids, err := w.evaluate(ctx, seed, published)
		related[seed] = ids
		if err != nil {
			if errors.Is(err, ErrNodeNotFound) || errors.Is(err, ErrGroupTooLarge) {
				w.log.Warn("publish: skipping group", "nodeID", seed, "err", err)
				continue
			}
			// The group stays dirty and its files stay as they are.
			w.log.Warn("publish: evaluate group", "nodeID", seed, "err", err)
			failed[seed] = true
		}
	}

	ids := make([]int64, 0, len(published))
	for id := range published {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	// Removals first: an edit and its original swap places in one pass.
	for _, want := range []bool{false, true} {
		for _, id := range ids {
			if published[id] != want {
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

	// A group with a failure that no row records keeps its mark.
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, d := range dirty {
			if failed[d.NodeID] || slices.ContainsFunc(related[d.NodeID], func(id int64) bool { return failed[id] }) {
				continue
			}
			if err := q.ClearPublishDirty(ctx, sqlcgen.ClearPublishDirtyParams(d)); err != nil {
				return fmt.Errorf("clear dirty group: %w", err)
			}
		}
		return nil
	})
}

// evaluate adds the decision for every file related to seed and returns
// their ids. The group is read with its trashed and missing files first, so a
// seed that left the group still brings the files it left behind.
func (w *Worker) evaluate(ctx context.Context, seed int64, published map[int64]bool) ([]int64, error) {
	ids := []int64{seed}
	err := w.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		wide, err := LoadGroup(ctx, q, seed, true)
		if err != nil {
			return err
		}
		for _, m := range wide.Members {
			ids = append(ids, m.ID)
		}
		for _, id := range ids {
			if _, done := published[id]; done {
				continue
			}
			group, err := LoadGroup(ctx, q, id, false)
			if err != nil {
				return err
			}
			// Rules arrive with publishing collections (#878), which also
			// widen the full pass; none match yet.
			for _, d := range Decide(group.Members, nil).Files {
				published[d.NodeID] = d.Published
			}
		}
		return nil
	})
	return ids, err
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
