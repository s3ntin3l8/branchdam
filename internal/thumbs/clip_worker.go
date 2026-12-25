package thumbs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// DefaultClipInterval is how long ClipWorker idles once nothing is left.
const DefaultClipInterval = 30 * time.Second

const (
	clipBatchSize  = 4
	clipQueueBatch = 500
	clipScanPoll   = 30 * time.Second
)

// Preview clip states (media_nodes.preview_clip_state, migration 00090).
const (
	ClipPending     = "PENDING"
	ClipReady       = "READY"
	ClipUnsupported = "UNSUPPORTED"
	ClipFailed      = "FAILED"
)

// ClipWorker generates preview clips. Which nodes qualify is the SQL view
// preview_clip_candidates; each pass queues new ones, drops queued ones that
// stopped qualifying, then generates PENDING clips and, when none are left,
// READY ones of another PreviewClipVersion. It hands out no new file while a
// scan runs.
type ClipWorker struct {
	db          *db.DB
	cache       *Cache
	log         *slog.Logger
	nudge       func()
	version     string
	maxAttempts int

	pool   *workers.Pool[int64]
	pooled bool

	wg        sync.WaitGroup
	startOnce sync.Once
}

// NewClipWorker creates a preview clip worker reading concurrency files at
// once (below 1 means 1). log and nudge may be nil.
func NewClipWorker(database *db.DB, cache *Cache, concurrency int, log *slog.Logger, nudge func()) *ClipWorker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	concurrency = max(1, concurrency)
	return &ClipWorker{
		db: database, cache: cache, log: log, nudge: nudge,
		version: PreviewClipVersion, maxAttempts: DefaultMaxAttempts,
		pool: workers.New[int64](concurrency, concurrency),
	}
}

// Start begins the background loop and returns immediately. A second call,
// or one with ctx already cancelled, starts nothing.
func (w *ClipWorker) Start(ctx context.Context) {
	w.startOnce.Do(func() {
		if ctx.Err() != nil {
			return
		}
		w.pool.Run(ctx)
		w.pooled = true
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.run(ctx)
		}()
	})
}

// Wait joins the loop and drains the pool: after ctx is cancelled and before
// the database closes. A no-op if Start never ran.
func (w *ClipWorker) Wait() {
	w.wg.Wait()
	if w.pooled {
		w.pool.Drain()
	}
}

func (w *ClipWorker) run(ctx context.Context) {
	reconciled := false
	for ctx.Err() == nil {
		if !reconciled {
			err := w.requeueTerminal(ctx)
			reconciled = err == nil
			if err != nil && ctx.Err() == nil {
				w.log.Warn("thumbs: reconcile preview clips at startup", "err", err)
			}
		}
		stats, err := w.ProcessPending(ctx)
		if err != nil && ctx.Err() == nil {
			w.log.Warn("thumbs: preview clip pass failed", "err", err)
		}
		wait := DefaultClipInterval
		switch {
		case err != nil:
		case stats.Paused:
			wait = clipScanPoll
		case stats.More:
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// requeueTerminal retries FAILED and UNSUPPORTED clips recorded under other
// tools or another clip version.
func (w *ClipWorker) requeueTerminal(ctx context.Context) error {
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.RequeueStaleTerminalPreviewClips(ctx, w.cache.clipCapability())
		return err
	})
}

// ClipStats summarizes one ProcessPending pass.
type ClipStats struct {
	Generated   int
	Unsupported int
	// Failed counts every failed attempt, retried or not.
	Failed int
	// Paused reports that a running scan stopped the pass.
	Paused bool
	// More reports a full batch that made progress.
	More bool
}

type clipJob struct {
	id                 int64
	nodeUUID, filePath string
	colorProfile, hdr  string
	cameraModel        string
	attempts           int64
	fromState          string
	// fromVersion is a stale READY row\'s version, kept while it retries.
	fromVersion string
}

func (w *ClipWorker) scanRunning(ctx context.Context) (bool, error) {
	n, err := w.db.Reader.CountRunningScanJobs(ctx)
	if err != nil {
		return false, fmt.Errorf("count running scans: %w", err)
	}
	return n > 0, nil
}

// reconcileQueue moves rows between NONE and PENDING, taking the writer only
// when there is something to move.
func (w *ClipWorker) reconcileQueue(ctx context.Context) error {
	stopped, err := w.db.Reader.CountUnqualifiedPendingPreviewClips(ctx)
	if err != nil {
		return err
	}
	unqueued, err := w.db.Reader.HasUnqueuedPreviewClips(ctx)
	if err != nil {
		return err
	}
	if stopped == 0 && unqueued == 0 {
		return nil
	}
	err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.UnqueuePreviewClips(ctx); err != nil {
			return err
		}
		_, err := q.QueuePreviewClips(ctx, clipQueueBatch)
		return err
	})
	if err == nil && w.nudge != nil {
		w.nudge()
	}
	return err
}

func (w *ClipWorker) claim(ctx context.Context) ([]clipJob, error) {
	pending, err := w.db.Reader.ListPendingPreviewClips(ctx, sqlcgen.ListPendingPreviewClipsParams{
		MaxAttempts: int64(w.maxAttempts), NowUnix: clock.Unix(), BatchSize: clipBatchSize,
	})
	if err != nil {
		return nil, fmt.Errorf("list pending preview clips: %w", err)
	}
	var jobs []clipJob
	for _, r := range pending {
		jobs = append(jobs, clipJob{
			id: r.ID, nodeUUID: r.NodeUuid, filePath: r.FilePath,
			colorProfile: r.ColorProfile, hdr: r.Hdr, cameraModel: r.CameraModel,
			attempts: r.PreviewClipAttempts, fromState: ClipPending,
		})
	}
	// Without ffmpeg stale clips wait as they are, to be regenerated once it
	// is back.
	if len(jobs) > 0 || !w.cache.hasFFmpeg() {
		return jobs, nil
	}
	stale, err := w.db.Reader.ListStalePreviewClips(ctx, sqlcgen.ListStalePreviewClipsParams{
		Version: w.version, NowUnix: clock.Unix(), BatchSize: clipBatchSize,
	})
	if err != nil {
		return nil, fmt.Errorf("list stale preview clips: %w", err)
	}
	for _, r := range stale {
		jobs = append(jobs, clipJob{
			id: r.ID, nodeUUID: r.NodeUuid, filePath: r.FilePath,
			colorProfile: r.ColorProfile, hdr: r.Hdr, cameraModel: r.CameraModel,
			attempts: r.PreviewClipAttempts, fromState: ClipReady, fromVersion: r.PreviewClipVersion,
		})
	}
	return jobs, nil
}

// ProcessPending reconciles the queue and generates one batch of clips,
// checking for a running scan before each file.
func (w *ClipWorker) ProcessPending(ctx context.Context) (ClipStats, error) {
	var stats ClipStats
	running, err := w.scanRunning(ctx)
	if err != nil || running {
		stats.Paused = running
		return stats, err
	}
	if err := w.reconcileQueue(ctx); err != nil {
		return stats, fmt.Errorf("queue preview clips: %w", err)
	}
	jobs, err := w.claim(ctx)
	if err != nil {
		return stats, err
	}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
	)
	record := func(state string, err error) {
		mu.Lock()
		defer mu.Unlock()
		if err != nil && firstErr == nil {
			firstErr = err
		}
		switch state {
		case ClipReady:
			stats.Generated++
		case ClipUnsupported:
			stats.Unsupported++
		case ClipFailed:
			stats.Failed++
		}
	}
	for i, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		if i > 0 {
			running, err := w.scanRunning(ctx)
			if err != nil {
				record("", err)
				break
			}
			if running {
				stats.Paused = true
				break
			}
		}
		if !w.pooled {
			record(w.processOne(ctx, job))
			continue
		}
		wg.Add(1)
		ok := w.pool.SubmitWait(ctx, workers.Job[int64]{
			Key: job.id,
			Run: func(jctx context.Context) error {
				defer wg.Done()
				state, err := w.processOne(jctx, job)
				record(state, err)
				return err
			},
			OnAbandon: wg.Done,
		})
		if !ok {
			wg.Done()
			break
		}
	}
	wg.Wait()

	done := stats.Generated + stats.Unsupported + stats.Failed
	if done > 0 && w.nudge != nil {
		w.nudge()
	}
	if firstErr != nil {
		return stats, firstErr
	}
	stats.More = len(jobs) == clipBatchSize && done > 0
	return stats, ctx.Err()
}

// processOne generates one clip with no transaction open and records the
// outcome. It returns READY, UNSUPPORTED or FAILED (a failed attempt, which
// may be retried). A shutdown records nothing.
func (w *ClipWorker) processOne(ctx context.Context, job clipJob) (string, error) {
	genErr := w.cache.GenerateClipForColor(ctx, job.filePath, job.nodeUUID, job.colorProfile, job.hdr, job.cameraModel)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}

	params := sqlcgen.SetPreviewClipStateParams{
		ID: job.id, FromState: job.fromState, State: ClipReady, Version: w.version,
	}
	outcome := ClipReady
	if genErr != nil {
		attempts := job.attempts + 1
		unsupported := errors.Is(genErr, ErrUnsupported)
		retry := !unsupported && attempts < int64(w.maxAttempts)
		// Camera raw video (BRAW, R3D, ...) that ffmpeg keeps failing on is
		// one it cannot decode. It gets the retries first, as a timeout or a
		// read error looks the same.
		unsupported = unsupported || !retry && mediatype.IsCameraRawVideo(filepath.Ext(job.filePath))
		outcome = ClipFailed
		if unsupported {
			outcome = ClipUnsupported
		}
		w.log.Warn("thumbs: preview clip failed", "nodeID", job.id, "filePath", job.filePath,
			"attempts", attempts, "err", genErr)
		switch {
		case retry:
			// A stale READY row keeps its old version, so it is claimed again.
			params.State, params.Attempts = job.fromState, attempts
			params.NextAttemptUnix = clock.Now().Add(retryDelay(attempts)).Unix()
			params.Version = job.fromVersion
		case job.fromState == ClipReady:
			// Keep serving the old clip; stamp the version so it is left
			// alone until the next bump.
		default:
			params.State, params.Version = outcome, w.cache.clipCapability()
			params.Attempts = attempts
		}
	}

	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.SetPreviewClipState(ctx, params)
		return err
	}); err != nil {
		return "", fmt.Errorf("record preview clip: %w", err)
	}
	return outcome, nil
}
