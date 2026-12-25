// Package captureclock projects per-camera clock settings onto existing assets.
package captureclock

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
)

const batchSize = 100

type Worker struct {
	db     *db.DB
	engine *graph.Engine
	log    *slog.Logger
	notify func()
	kick   chan struct{}
	wg     sync.WaitGroup
}

func Start(ctx context.Context, database *db.DB, engine *graph.Engine, log *slog.Logger, notify func()) *Worker {
	w := &Worker{db: database, engine: engine, log: log, notify: notify, kick: make(chan struct{}, 1)}
	if ctx.Err() == nil {
		w.wg.Go(func() { w.run(ctx) })
	}
	return w
}

func (w *Worker) Kick() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

func (w *Worker) Wait() { w.wg.Wait() }

func (w *Worker) run(ctx context.Context) {
	retry := time.NewTicker(time.Minute)
	defer retry.Stop()
	for ctx.Err() == nil {
		if err := Process(ctx, w.db, w.engine, w.notify); err != nil && ctx.Err() == nil {
			w.log.Warn("capture clock: refresh failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.kick:
		case <-retry.C:
		}
	}
}

// Process drains pending batches. Their cursor and edge work survive crashes,
// so a failed batch can be retried without replaying the entire camera.
// Notify once per drain, including when a later batch fails after a commit.
func Process(ctx context.Context, database *db.DB, engine *graph.Engine, notify func()) error {
	progressed := false
	defer func() {
		if progressed {
			notify()
		}
	}()
	for {
		camera, err := database.Reader.NextPendingCameraClockOffset(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			return applyBatch(ctx, q, camera.Camera)
		}); err != nil {
			return fmt.Errorf("project clock offset: %w", err)
		}
		progressed = true
	}

	for {
		ids, err := database.Reader.ListPendingCaptureTimeResolutions(ctx, batchSize)
		if err != nil || len(ids) == 0 {
			return err
		}
		for _, id := range ids {
			if engine != nil {
				if err := engine.ResolveCaptureTimeChange(ctx, id); err != nil {
					return fmt.Errorf("resolve capture-time change for node %d: %w", id, err)
				}
			}
			if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				return q.FinishCaptureTimeResolution(ctx, id)
			}); err != nil {
				return err
			}
			progressed = true
		}
	}
}

func applyBatch(ctx context.Context, q *sqlcgen.Queries, camera string) error {
	// Re-read the cursor on the writer. A newer settings write may have
	// reset it since the reader selected this camera.
	work, err := q.GetPendingCameraClockOffset(ctx, camera)
	if err != nil {
		return err
	}
	rows, err := q.ListClockOffsetBatch(ctx, sqlcgen.ListClockOffsetBatchParams{
		Camera: sql.NullString{String: camera, Valid: true}, AfterID: work, BatchSize: batchSize,
	})
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.CaptureClockOffsetSeconds != row.OffsetSeconds {
			if err := q.ApplyNodeClockOffset(ctx, sqlcgen.ApplyNodeClockOffsetParams{
				ID: row.ID, CaptureClockOffsetSeconds: row.OffsetSeconds,
			}); err != nil {
				return err
			}
		}
		if !row.CapturedAtUnix.Valid {
			continue
		}
		// The corrected instant moved, and a file-stated offset is skipped when
		// a clock offset applies: the local capture offset follows.
		if err := captureoffset.Enqueue(ctx, q, row.ID); err != nil {
			return err
		}
		// Ingestion may have projected the offset ahead of this batch.
		// Revisit dated rows so a changed master can still find its peers.
		if err := q.QueueCaptureTimeResolution(ctx, row.ID); err != nil {
			return err
		}
		if err := q.ExpirePendingSuggestionsForClockOffset(ctx, sqlcgen.ExpirePendingSuggestionsForClockOffsetParams{
			AffectedNodeID: row.ID, AppliedOffset: row.OffsetSeconds,
		}); err != nil {
			return err
		}
		targets, err := q.ExpireMisalignedCaptureEdges(ctx, row.ID)
		if err != nil {
			return err
		}
		for _, e := range targets {
			if err := dirty.MarkTx(ctx, q, e.SourceNodeID, e.TargetNodeID); err != nil {
				return err
			}
			if err := graph.RecomputeStatusFromPersistedEdges(ctx, q, e.TargetNodeID); err != nil {
				return err
			}
		}
	}
	if len(rows) < batchSize {
		return q.FinishCameraClockOffset(ctx, camera)
	}
	return q.AdvanceCameraClockOffset(ctx, sqlcgen.AdvanceCameraClockOffsetParams{
		Camera: camera, AfterID: rows[len(rows)-1].ID,
	})
}
