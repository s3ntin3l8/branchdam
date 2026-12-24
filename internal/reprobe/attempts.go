package reprobe

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const (
	// backoffBase is the wait after a node's first failed re-read; it
	// doubles with each further one, up to backoffMax.
	backoffBase = time.Hour
	backoffMax  = 7 * 24 * time.Hour
)

func backoff(attempts int64) time.Duration {
	d := backoffBase
	for i := int64(1); i < attempts && d < backoffMax; i++ {
		d *= 2
	}
	return min(d, backoffMax)
}

// fail records a failed re-read in reprobe_attempts, so the node waits out a
// backoff, and logs it: the first failure at Warn, later ones at Debug. The
// writer transaction is opened after the file I/O is over.
func (w *Worker) fail(ctx context.Context, row sqlcgen.ListReprobeCandidatesRow, fp, msg string, cause error) outcome {
	if ctx.Err() != nil {
		return outcomeStopped
	}
	var attempts int64
	err := w.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		attempts = 1
		prev, err := q.GetReprobeAttempt(ctx, row.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case prev.SizeBytes == row.SizeBytes && prev.MtimeUnix == row.MtimeUnix && prev.Fingerprint == fp:
			attempts = prev.Attempts + 1
		}
		return q.UpsertReprobeAttempt(ctx, sqlcgen.UpsertReprobeAttemptParams{
			NodeID: row.ID, SizeBytes: row.SizeBytes, MtimeUnix: row.MtimeUnix, Fingerprint: fp,
			Attempts: attempts, RetryAt: clock.Now().Add(backoff(attempts)).Unix(), LastError: cause.Error(),
		})
	})
	level := slog.LevelWarn
	if err != nil {
		w.log.Warn("reprobe: record failed attempt", "nodeUuid", row.NodeUuid, "err", err)
	} else if attempts > 1 {
		level = slog.LevelDebug
	}
	w.log.Log(ctx, level, "reprobe: "+msg+"; will retry after a backoff",
		"nodeUuid", row.NodeUuid, "path", row.FilePath, "err", cause)
	return outcomeFailed
}

// clearAttempt drops the earlier failure of a node that was refreshed, or
// whose file turned out to have changed (the scan's job, not a failure). It takes the writer
// only when there is one.
func (w *Worker) clearAttempt(ctx context.Context, id int64) {
	_, err := w.deps.DB.Reader.GetReprobeAttempt(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err == nil {
		err = w.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error { return q.DeleteReprobeAttempt(ctx, id) })
	}
	if err != nil && ctx.Err() == nil {
		w.log.Warn("reprobe: clear failed attempt", "nodeId", id, "err", err)
	}
}
