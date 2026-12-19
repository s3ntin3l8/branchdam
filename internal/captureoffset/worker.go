package captureoffset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const batchSize = 100

// Worker fills and refreshes media_nodes.capture_utc_offset_min for the nodes
// in pending_capture_offset: new nodes, nodes whose inputs changed (a location
// added, a clock offset changed, the zone backfill ran) and nodes around a
// geotagged one that arrived. It reads the database only (no file I/O) and
// writes in small writer transactions.
//
// It cannot loop: a node's queue row is deleted before the node is resolved,
// whether it ends with a value or NULL, and the pass writes no queue row. Only
// ingest, the geotagger, the clock projection and the zone backfill enqueue.
type Worker struct {
	db     *db.DB
	log    *slog.Logger
	notify func()
	kick   chan struct{}
	wg     sync.WaitGroup
}

// Start queues the dated nodes that still have no offset (the seed of the
// migration, and a pass a crash cut short) and runs the worker until ctx
// ends. notify is called after a drain that changed an offset.
func Start(ctx context.Context, database *db.DB, log *slog.Logger, notify func()) *Worker {
	w := &Worker{db: database, log: log, notify: notify, kick: make(chan struct{}, 1)}
	if ctx.Err() != nil {
		return w
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.QueueUnresolvedCaptureOffsets(ctx) }); err != nil {
		log.Warn("capture offset: could not queue the startup pass", "err", err)
	}
	w.wg.Go(func() { w.run(ctx) })
	return w
}

// Kick wakes the worker. Call it after anything that queued nodes.
func (w *Worker) Kick() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// Wait blocks until the worker has stopped.
func (w *Worker) Wait() { w.wg.Wait() }

func (w *Worker) run(ctx context.Context) {
	retry := time.NewTicker(time.Minute)
	defer retry.Stop()
	for ctx.Err() == nil {
		if err := Process(ctx, w.db, w.notify); err != nil && ctx.Err() == nil {
			w.log.Warn("capture offset: pass failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.kick:
		case <-retry.C:
		}
	}
}

// Process drains the queue in batches. notify is called once if any offset
// changed.
func Process(ctx context.Context, database *db.DB, notify func()) error {
	changed := false
	defer func() {
		if changed && notify != nil {
			notify()
		}
	}()
	for ctx.Err() == nil {
		ids, err := database.Reader.ListPendingCaptureOffsets(ctx, batchSize)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		n, err := processBatch(ctx, database, ids)
		changed = changed || n > 0
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

type resolved struct {
	id   int64
	want sql.NullInt64
	have sql.NullInt64
}

// processBatch dequeues the ids, resolves each outside any transaction (the
// zone lookups, the neighbour reads) and writes the changes in one short
// transaction. Dequeuing first means a change that arrives while a node is
// being resolved queues it again instead of being lost.
func processBatch(ctx context.Context, database *db.DB, ids []int64) (n int, err error) {
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range ids {
			if err := q.FinishCaptureOffset(ctx, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, fmt.Errorf("dequeue: %w", err)
	}
	// A batch that fails after the dequeue (a read error, a failed write, a
	// shutdown) must not lose its nodes: queue them again. Detached from ctx,
	// so a shutdown still writes it.
	defer func() {
		if err == nil {
			return
		}
		rctx := context.WithoutCancel(ctx)
		if rerr := database.InTx(rctx, func(q *sqlcgen.Queries) error {
			for _, id := range ids {
				if err := q.QueueCaptureOffset(rctx, id); err != nil {
					return err
				}
			}
			return nil
		}); rerr != nil {
			err = fmt.Errorf("%w (and queueing the batch again failed: %v)", err, rerr)
		}
	}()
	var todo []resolved
	for _, id := range ids {
		in, row, err := Load(ctx, database.Reader, id, true)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("load node %d: %w", id, err)
		}
		var want sql.NullInt64
		if row.CapturedAtCorrectedUnix.Valid {
			if off, ok := Resolve(in); ok {
				want = sql.NullInt64{Int64: int64(off), Valid: true}
			}
		}
		if want != row.CaptureUtcOffsetMin {
			todo = append(todo, resolved{id: id, want: want, have: row.CaptureUtcOffsetMin})
		}
	}
	if len(todo) == 0 {
		return 0, nil
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, r := range todo {
			if err := q.SetNodeCaptureUTCOffset(ctx, sqlcgen.SetNodeCaptureUTCOffsetParams{ID: r.id, CaptureUtcOffsetMin: r.want}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, fmt.Errorf("write offsets: %w", err)
	}
	return len(todo), nil
}
