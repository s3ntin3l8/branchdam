// Package cameranames re-applies the camera name table (internal/cameramodel:
// built-in defaults plus config cameraNames) to existing assets, so a camera's
// stills and videos carry one name and every edit of the table is reversible.
package cameranames

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const batchSize = 200

// Worker runs the re-apply once at startup and after every Requeue. Its queue
// is the single pending_camera_name_reapply row, so a settings save can queue
// it in its own transaction and a crash resumes at the cursor.
type Worker struct {
	db     *db.DB
	names  func() *cameramodel.Names
	log    *slog.Logger
	notify func()
	kick   chan struct{}
	wg     sync.WaitGroup
}

// Start queues a full pass (so the built-in defaults reach existing libraries)
// and runs the worker until ctx ends. names returns the live table. notify is
// called after a drain that changed something.
func Start(ctx context.Context, database *db.DB, names func() *cameramodel.Names, log *slog.Logger, notify func()) *Worker {
	w := &Worker{db: database, names: names, log: log, notify: notify, kick: make(chan struct{}, 1)}
	if ctx.Err() != nil {
		return w
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.QueueCameraNameReapply(ctx) }); err != nil {
		log.Warn("camera names: could not queue the startup pass", "err", err)
	}
	w.wg.Go(func() { w.run(ctx) })
	return w
}

// Requeue restarts the pass from the first node and wakes the worker. Call it
// after a cameraNames save is applied to the live configuration: a batch that
// ran between the save's commit and that reload used the old table.
func (w *Worker) Requeue(ctx context.Context) {
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.QueueCameraNameReapply(ctx) }); err != nil && ctx.Err() == nil {
		w.log.Warn("camera names: could not queue a pass", "err", err)
	}
	w.Kick()
}

// Kick wakes the worker without changing the queue.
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
		if err := Process(ctx, w.db, w.names, w.notify); err != nil && ctx.Err() == nil {
			w.log.Warn("camera names: re-apply failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.kick:
		case <-retry.C:
		}
	}
}

// Process drains the queue: one short writer transaction per keyset batch.
// notify is called once if any node changed.
func Process(ctx context.Context, database *db.DB, names func() *cameramodel.Names, notify func()) error {
	changed := false
	defer func() {
		if changed && notify != nil {
			notify()
		}
	}()
	for ctx.Err() == nil {
		if _, err := database.Reader.GetCameraNameReapplyCursor(ctx); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		var n int
		if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			n, err = applyBatch(ctx, q, names())
			return err
		}); err != nil {
			return fmt.Errorf("apply camera names: %w", err)
		}
		changed = changed || n > 0
	}
	return ctx.Err()
}

// applyBatch re-applies the table to the next batch of live nodes and returns
// how many it changed. The cursor is re-read on the writer: a newer save may
// have reset it since the reader looked.
func applyBatch(ctx context.Context, q *sqlcgen.Queries, names *cameramodel.Names) (int, error) {
	after, err := q.GetCameraNameReapplyCursor(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	rows, err := q.ListCameraNameBatch(ctx, sqlcgen.ListCameraNameBatchParams{AfterID: after, BatchSize: batchSize})
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, row := range rows {
		did, err := applyNode(ctx, q, names, row)
		if err != nil {
			return 0, fmt.Errorf("node %d: %w", row.ID, err)
		}
		if did {
			changed++
		}
	}
	if len(rows) < batchSize {
		return changed, q.FinishCameraNameReapply(ctx)
	}
	return changed, q.AdvanceCameraNameReapply(ctx, rows[len(rows)-1].ID)
}

// applyNode brings one node in line with the table. raw is the file's own
// model (internal:camera_model_raw, else camera_model); the raw row exists
// exactly when the stored name differs from it. Capture times are not touched:
// a clock offset keyed by either name keeps matching (v_node_clock_offsets).
func applyNode(ctx context.Context, q *sqlcgen.Queries, names *cameramodel.Names, row sqlcgen.ListCameraNameBatchRow) (bool, error) {
	stored := row.CameraModel.String
	raw := row.CameraModelRaw
	haveRaw := raw != ""
	if !haveRaw {
		raw = strings.TrimSpace(stored)
	}
	target := names.Name(row.CameraMake.String, raw)
	if target == "" {
		return false, nil
	}
	wantRaw := target != raw
	if target == stored && wantRaw == haveRaw {
		return false, nil
	}
	if target != stored {
		upload := row.UploadCameraModel
		if upload.Valid && (upload.String == stored || upload.String == raw) {
			upload.String = target
		}
		if err := q.SetNodeCameraModel(ctx, sqlcgen.SetNodeCameraModelParams{
			ID: row.ID, CameraModel: sql.NullString{String: target, Valid: true}, UploadCameraModel: upload,
		}); err != nil {
			return false, err
		}
	}
	switch {
	case wantRaw && !haveRaw:
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: row.ID, Source: "internal", Key: cameramodel.RawKey, Value: raw,
		}); err != nil {
			return false, err
		}
	case !wantRaw && haveRaw:
		if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{
			NodeID: row.ID, Source: "internal", Key: cameramodel.RawKey,
		}); err != nil {
			return false, err
		}
	}
	return true, nil
}
