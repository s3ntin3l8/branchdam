package thumbs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// DefaultInterval is how often Start polls media_nodes for newly PENDING
// thumbnails between passes, when the caller doesn't override it. An idle
// tick costs one indexed query (ListPendingThumbnails, backed by 00007's
// partial index), the same shape as agent.Drainer's DefaultDrainInterval.
const DefaultInterval = 5 * time.Second

// DefaultMaxAttempts includes the initial generation attempt. The four
// scheduled retries wait 30 seconds, 1 minute, 2 minutes and 4 minutes.
// A fifth failure marks a PENDING thumbnail FAILED until it is requeued. A
// stale READY one keeps its old JPEG and is left until the generation version
// changes.
const DefaultMaxAttempts = 5

// StillDecodeVersion identifies what Cache.Frame can decode. Bump it when a
// still format becomes decodable, so the faces, smart search and OCR workers
// rescan the files they skipped as undecodable (db.SyncStillDecoder).
const StillDecodeVersion = "2"

// CapabilityVersion must change whenever thumbnail decoders or generation
// rules change, so the worker can retry earlier terminal failures.
const CapabilityVersion = "2"

// GenerationVersion must change whenever a change alters the output of an
// existing successful thumbnail (orientation, size, colour handling, frame
// choice). Bumping it causes the worker to regenerate stale READY thumbnails
// in the background while keeping the existing JPEG servable until replaced.
// CapabilityVersion keeps its separate meaning: retrying earlier terminal
// failures after a decoder or tool change. A changed max edge needs no bump:
// Cache.generationVersion adds it to the stored version.
const GenerationVersion = "3"

const (
	initialRetryDelay = 30 * time.Second
	maxRetryDelay     = 6 * time.Hour
	requeueBatchSize  = 100
)

// generateTimeout bounds a single node's thumbnail generation.
const generateTimeout = 2 * time.Minute

// DefaultBatchSize is how many PENDING nodes ListPendingThumbnails claims
// per pass.
const DefaultBatchSize = 20

// Worker generates and persists thumbnails for PENDING media_nodes rows,
// polling on an interval. Modeled directly on internal/agent.Drainer.
type Worker struct {
	db    *db.DB
	cache *Cache
	log   *slog.Logger

	maxAttempts       int
	batchSize         int
	concurrency       int
	capability        string
	generationVersion string
	staleAfterID      int64
	staleUnaccounted  int
	staleReconciled   bool
	beforeStampReady  func(int64)
	nudge             func()

	// pass and newTicker are seams for tests driving Start/run: pass is
	// one ProcessPending pass, newTicker returns the channel run waits on
	// between drains plus its stop func. NewWorker sets the real ones.
	pass      func(context.Context) (Stats, error)
	newTicker func(time.Duration) (<-chan time.Time, func())

	wg        sync.WaitGroup
	startOnce sync.Once
}

// WorkerOption configures optional Worker behavior not every caller needs.
type WorkerOption func(*Worker)

// WithNudge sets the callback ProcessPending calls after a pass changes at
// least one node's thumb_state. Typically hub.Broadcast (internal/sse).
func WithNudge(nudge func()) WorkerOption {
	return func(w *Worker) { w.nudge = nudge }
}

// WithMaxAttempts overrides DefaultMaxAttempts.
func WithMaxAttempts(n int) WorkerOption {
	return func(w *Worker) {
		if n > 0 {
			w.maxAttempts = n
		}
	}
}

// WithBatchSize overrides DefaultBatchSize.
func WithBatchSize(n int) WorkerOption {
	return func(w *Worker) {
		if n > 0 {
			w.batchSize = n
		}
	}
}

// WithConcurrency overrides the goroutine count ProcessPending fans a batch
// out across. Generate is CPU/exiftool-subprocess-bound, so this is a real
// speedup; the DB write each node ends with still serializes through the
// writer pool's single connection (docs/schema.md fix #7) regardless, via
// database/sql's own connection-checkout blocking -- no additional locking
// needed here. n <= 0 is ignored (keeps the constructor's default).
func WithConcurrency(n int) WorkerOption {
	return func(w *Worker) {
		if n > 0 {
			w.concurrency = n
		}
	}
}

// NewWorker creates a thumbnail generation worker. log may be nil (defaults
// to discarding); opts are typically WithNudge and WithConcurrency in
// production, omitted in tests that only need ProcessPending's own return
// value. Concurrency defaults to min(4, NumCPU), mirroring
// config.Workers.HashWorkers' "0 = auto" convention.
func NewWorker(database *db.DB, cache *Cache, log *slog.Logger, opts ...WorkerOption) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Worker{
		db:                database,
		cache:             cache,
		log:               log,
		maxAttempts:       DefaultMaxAttempts,
		batchSize:         DefaultBatchSize,
		concurrency:       min(4, runtime.NumCPU()),
		capability:        cache.capabilityFingerprint(CapabilityVersion),
		generationVersion: cache.generationVersion(),
	}
	w.pass = w.ProcessPending
	w.newTicker = func(d time.Duration) (<-chan time.Time, func()) {
		t := time.NewTicker(d)
		return t.C, t.Stop
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Start begins the background generation loop and returns immediately: a
// ticker fires a drain every interval (DefaultInterval if <= 0) until ctx
// is cancelled; a drain runs ProcessPending back to back while it keeps
// claiming full batches. A second call is a no-op and logs a warning,
// mirroring agent.Drainer.Start/pipeline.WatcherSupervisor.Start.
func (w *Worker) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	started := false
	w.startOnce.Do(func() {
		started = true
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.run(ctx, interval)
		}()
	})
	if !started {
		w.log.Warn("thumbs: Worker.Start called after the first start; ignoring")
	}
}

// Wait blocks until the background loop started by Start has returned --
// called during shutdown, after ctx is cancelled, before pool.Drain and
// db.Close, mirroring agent.Drainer.Wait. A no-op if Start was never
// called.
func (w *Worker) Wait() { w.wg.Wait() }

func (w *Worker) run(ctx context.Context, interval time.Duration) {
	tick, stop := w.newTicker(interval)
	defer stop()
	reconciled := false
	for ctx.Err() == nil {
		if !reconciled {
			err := errors.Join(w.requeueStaleTerminal(ctx), w.resetOutdatedRetries(ctx))
			reconciled = err == nil
			if err != nil && ctx.Err() == nil {
				w.log.Warn("thumbs: reconcile thumbnail state at startup", "err", err)
			}
		}

		// Drain immediately on startup, then again at each tick.
		w.drain(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
	}
}

// resetOutdatedRetries drops regeneration retry state left over from another
// generation version.
func (w *Worker) resetOutdatedRetries(ctx context.Context) error {
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ResetOutdatedThumbRegenerationRetries(ctx, w.generationVersion)
	})
}

// requeueStaleTerminal releases the writer between batches. The partial
// terminal index and id cursor skip rows this startup has already checked.
func (w *Worker) requeueStaleTerminal(ctx context.Context) error {
	var afterID int64
	for {
		var ids []int64
		err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			ids, err = q.RequeueStaleTerminalThumbnails(ctx, sqlcgen.RequeueStaleTerminalThumbnailsParams{
				AfterID: afterID, Capability: w.capability, BatchSize: requeueBatchSize,
			})
			return err
		})
		if err != nil {
			return err
		}
		if len(ids) > 0 && w.nudge != nil {
			w.nudge()
		}
		if len(ids) < requeueBatchSize {
			return nil
		}
		// UPDATE RETURNING does not guarantee id order.
		for _, id := range ids {
			afterID = max(afterID, id)
		}
	}
}

// drain runs passes back to back while they claim full batches and make
// progress. Delayed retries are ineligible for the next pass, so a failed
// file doesn't hold up other pending work.
func (w *Worker) drain(ctx context.Context) {
	for ctx.Err() == nil {
		stats, err := w.pass(ctx)
		if err != nil {
			if ctx.Err() == nil {
				w.log.Warn("thumbs: generation pass failed", "err", err)
			}
			return
		}
		// If every state write failed, wait for the next tick to avoid
		// claiming the same unchanged batch in a tight loop.
		if stats.Claimed < w.batchSize || stats.Generated+stats.Unsupported+stats.Failed == 0 {
			return
		}
	}
}

// Stats summarizes one ProcessPending pass.
type Stats struct {
	// Claimed is how many nodes the pass listed (PENDING, or stale READY when
	// PENDING is empty); a full batch (Claimed == batch size) tells drain more
	// may be waiting.
	Claimed     int
	Generated   int
	Unsupported int
	// Failed counts every failed attempt; Retrying is the subset that
	// stayed below the retry bound and will be tried again.
	Failed   int
	Retrying int
}

// ProcessPending claims up to the worker's batch size PENDING nodes
// oldest-first and generates a thumbnail for each. When no PENDING nodes are
// claimable, it claims up to batch size stale READY nodes (thumb_version <>
// the cache's generation version) in keyset id order and regenerates them in place without
// leaving READY. A failed regeneration is retried after a delay, up to the
// retry bound.
func (w *Worker) ProcessPending(ctx context.Context) (Stats, error) {
	var stats Stats

	var nodes []sqlcgen.ListPendingThumbnailsRow
	err := w.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		nodes, err = q.ListPendingThumbnails(ctx, sqlcgen.ListPendingThumbnailsParams{
			ThumbAttempts: int64(w.maxAttempts),
			NowUnix:       clock.Unix(),
			BatchSize:     int64(w.batchSize),
		})
		return err
	})
	if err != nil {
		return stats, fmt.Errorf("list pending thumbnails: %w", err)
	}
	if len(nodes) > 0 {
		stats.Claimed = len(nodes)
		return w.runPendingBatch(ctx, stats, nodes)
	}

	if w.staleReconciled {
		return stats, nil
	}
	if w.staleAfterID == 0 {
		w.staleUnaccounted = 0
	}

	var stale []sqlcgen.ListStaleReadyThumbnailsRow
	err = w.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		stale, err = q.ListStaleReadyThumbnails(ctx, sqlcgen.ListStaleReadyThumbnailsParams{
			AfterID:   w.staleAfterID,
			Version:   w.generationVersion,
			NowUnix:   clock.Unix(),
			BatchSize: int64(w.batchSize),
		})
		return err
	})
	if err != nil {
		return stats, fmt.Errorf("list stale ready thumbnails: %w", err)
	}
	stats.Claimed = len(stale)
	if len(stale) == 0 {
		w.staleAfterID = 0
		if w.staleUnaccounted == 0 {
			return stats, w.reconcileStale(ctx)
		}
		return stats, nil
	}
	stats, err = w.runStaleReadyBatch(ctx, stats, stale)
	if err != nil {
		return stats, err
	}
	if len(stale) < w.batchSize {
		w.staleAfterID = 0
	} else {
		w.staleAfterID = stale[len(stale)-1].ID
	}
	w.staleUnaccounted += len(stale) - (stats.Generated + stats.Failed)
	if len(stale) < w.batchSize && w.staleUnaccounted == 0 {
		return stats, w.reconcileStale(ctx)
	}
	return stats, nil
}

// reconcileStale marks the stale pass finished unless a stale READY row is
// still left, including one waiting for a delayed retry. It asks the database
// because such rows may come from before a restart.
func (w *Worker) reconcileStale(ctx context.Context) error {
	var left []sqlcgen.ListStaleReadyThumbnailsRow
	err := w.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		left, err = q.ListStaleReadyThumbnails(ctx, sqlcgen.ListStaleReadyThumbnailsParams{
			Version:   w.generationVersion,
			NowUnix:   math.MaxInt64, // ignore retry deadlines
			BatchSize: 1,
		})
		return err
	})
	if err != nil {
		return fmt.Errorf("check for remaining stale thumbnails: %w", err)
	}
	w.staleReconciled = len(left) == 0
	return nil
}

func (w *Worker) runPendingBatch(ctx context.Context, stats Stats, nodes []sqlcgen.ListPendingThumbnailsRow) (Stats, error) {
	// Generate/encode is CPU- and exiftool-subprocess-bound, so a batch fans
	// out across w.concurrency goroutines; each node's own DB write still
	// serializes through the writer pool's single connection regardless
	// (database/sql's connection-checkout blocking handles that without any
	// extra locking here). ctx cancellation is checked before dispatching
	// each node, not just once up front, so a shutdown mid-batch stops
	// starting new work promptly rather than draining the whole batch.
	var (
		mu        sync.Mutex
		wg        sync.WaitGroup
		sem       = make(chan struct{}, w.concurrency)
		changed   int
		cancelErr error
	)
	for _, node := range nodes {
		if err := ctx.Err(); err != nil {
			cancelErr = err
			break
		}

		sem <- struct{}{}
		wg.Add(1)
		go func(node sqlcgen.ListPendingThumbnailsRow) {
			defer wg.Done()
			defer func() { <-sem }()

			result := w.processOne(ctx, node)

			mu.Lock()
			defer mu.Unlock()
			switch result {
			case "READY":
				stats.Generated++
				changed++
			case "UNSUPPORTED":
				stats.Unsupported++
				changed++
			case "FAILED":
				stats.Failed++
				changed++
			case "RETRY":
				stats.Failed++
				stats.Retrying++
				changed++
			}
		}(node)
	}
	wg.Wait()

	// Nudge once per batch, not per node -- sse.Hub.Broadcast is already a
	// coalescing signal (internal/sse's own doc comment), so per-node calls
	// would be harmless but wasteful. Only fires when the batch actually
	// changed visible state -- including a partial batch cut short by
	// cancellation below, so a shutdown mid-pass doesn't strand whatever
	// progress it did make unreflected in the SPA until the next pass.
	if w.nudge != nil && changed > 0 {
		w.nudge()
	}

	if cancelErr != nil {
		return stats, cancelErr
	}
	return stats, nil
}

func (w *Worker) runStaleReadyBatch(ctx context.Context, stats Stats, nodes []sqlcgen.ListStaleReadyThumbnailsRow) (Stats, error) {
	var (
		mu        sync.Mutex
		wg        sync.WaitGroup
		sem       = make(chan struct{}, w.concurrency)
		changed   int
		cancelErr error
	)
	for _, node := range nodes {
		if err := ctx.Err(); err != nil {
			cancelErr = err
			break
		}

		sem <- struct{}{}
		wg.Add(1)
		go func(node sqlcgen.ListStaleReadyThumbnailsRow) {
			defer wg.Done()
			defer func() { <-sem }()

			result := w.processStaleReady(ctx, node)

			mu.Lock()
			defer mu.Unlock()
			switch result {
			case "READY":
				stats.Generated++
				changed++
			case "FAILED":
				stats.Failed++
			case "RETRY":
				stats.Failed++
				stats.Retrying++
			}
		}(node)
	}
	wg.Wait()

	if w.nudge != nil && changed > 0 {
		w.nudge()
	}

	if cancelErr != nil {
		return stats, cancelErr
	}
	return stats, nil
}

func (w *Worker) processStaleReady(ctx context.Context, node sqlcgen.ListStaleReadyThumbnailsRow) string {
	genCtx, cancel := decodebudget.WithTimeout(decodebudget.Background(ctx), generateTimeout)
	defer cancel()
	data, genErr := w.cache.GenerateForColor(genCtx, node.FilePath, node.ColorProfile, node.Hdr, node.CameraModel)
	if genErr == nil {
		if writeErr := w.cache.Write(node.NodeUuid, data); writeErr != nil {
			genErr = fmt.Errorf("write cached thumbnail: %w", writeErr)
		}
	}
	// Shutdown interrupted the pass: that is not a failed attempt, and InTx
	// would refuse the cancelled ctx anyway.
	if ctx.Err() != nil {
		return ""
	}
	// Attempts made for another version don't count against this one.
	var attempts int64
	if node.ThumbCapability == w.generationVersion {
		attempts = node.ThumbAttempts
	}
	retry := false
	if genErr != nil {
		attempts++
		retry = !errors.Is(genErr, ErrUnsupported) && attempts < int64(w.maxAttempts)
		w.log.Warn("thumbs: regenerate stale thumbnail failed", "nodeID", node.ID, "filePath", node.FilePath,
			"attempts", attempts, "maxAttempts", w.maxAttempts, "err", genErr)
	}

	if w.beforeStampReady != nil {
		w.beforeStampReady(node.ID)
	}

	var affected int64
	err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		if retry {
			affected, err = q.DelayReadyThumbRegeneration(ctx, sqlcgen.DelayReadyThumbRegenerationParams{
				ID:              node.ID,
				ThumbAttempts:   attempts,
				NextAttemptUnix: clock.Now().Add(retryDelay(attempts)).Unix(),
				Version:         w.generationVersion,
			})
			return err
		}
		affected, err = q.StampReadyThumbVersion(ctx, sqlcgen.StampReadyThumbVersionParams{
			ID:           node.ID,
			ThumbVersion: w.generationVersion,
		})
		return err
	})
	if err != nil {
		w.log.Error("thumbs: record thumbnail regeneration in db", "nodeID", node.ID, "err", err)
		return ""
	}
	if affected == 0 {
		return ""
	}
	if retry {
		return "RETRY"
	}
	if genErr != nil {
		w.log.Warn("thumbs: giving up on stale regeneration, keeping the old thumbnail", "nodeID", node.ID,
			"filePath", node.FilePath, "attempts", attempts, "err", genErr)
		return "FAILED"
	}
	return "READY"
}

// processOne generates and persists a thumbnail for one node, returning the
// thumb_state it landed in ("READY"/"UNSUPPORTED"/"FAILED"), "RETRY" for a
// failed attempt below the retry bound (back to PENDING), or "" if ctx was
// cancelled or the DB write itself failed (logged). "" is not counted in
// Stats, since the node's thumb_state may not have actually changed.
func (w *Worker) processOne(ctx context.Context, node sqlcgen.ListPendingThumbnailsRow) string {
	// Bound one node's generation: a hung exiftool/ffmpeg on a stale NFS
	// mount must not park the whole batch (and Wait() at shutdown) forever.
	genCtx, cancel := decodebudget.WithTimeout(decodebudget.Background(ctx), generateTimeout)
	defer cancel()
	data, genErr := w.cache.GenerateForColor(genCtx, node.FilePath, node.ColorProfile, node.Hdr, node.CameraModel)
	if genErr == nil {
		if writeErr := w.cache.Write(node.NodeUuid, data); writeErr != nil {
			genErr = fmt.Errorf("write cached thumbnail: %w", writeErr)
		}
	}
	// Shutdown interrupted the pass: that is not a failed attempt, and InTx
	// would refuse the cancelled ctx anyway.
	if ctx.Err() != nil {
		return ""
	}

	switch {
	case genErr == nil:
		if err := w.setState(ctx, node.ID, "READY", 0, 0); err != nil {
			w.log.Error("thumbs: mark READY in db", "nodeID", node.ID, "err", err)
			return ""
		}
		return "READY"

	case errors.Is(genErr, ErrUnsupported):
		if errors.Is(genErr, probe.ErrPreviewOverLimit) {
			w.log.Warn("thumbs: preview refused, over the decode or size limit", "nodeID", node.ID)
		}
		// Attempts reset to 0 -- UNSUPPORTED is terminal (excluded from
		// ListPendingThumbnails by thumb_state alone), not a candidate for
		// the retry-bound FAILED path below, so the count carries no
		// further meaning once here.
		if err := w.setState(ctx, node.ID, "UNSUPPORTED", 0, 0); err != nil {
			w.log.Error("thumbs: mark UNSUPPORTED in db", "nodeID", node.ID, "err", err)
			return ""
		}
		return "UNSUPPORTED"

	default:
		attempts := node.ThumbAttempts + 1
		w.log.Warn("thumbs: generate failed", "nodeID", node.ID, "filePath", node.FilePath,
			"attempts", attempts, "maxAttempts", w.maxAttempts, "err", genErr)
		// ListPendingThumbnails only claims PENDING rows, so a failure below
		// the retry bound must go back to PENDING (with the count) to be tried
		// again; parking it in FAILED made one transient I/O error terminal
		// and the attempt bound unreachable. Only the failure that reaches the
		// bound is terminal FAILED.
		state := "FAILED"
		var nextAttempt int64
		if attempts < int64(w.maxAttempts) {
			state = "PENDING"
			nextAttempt = clock.Now().Add(retryDelay(attempts)).Unix()
		}
		if err := w.setState(ctx, node.ID, state, attempts, nextAttempt); err != nil {
			w.log.Error("thumbs: record failed attempt in db", "nodeID", node.ID, "err", err)
			return ""
		}
		if state == "PENDING" {
			return "RETRY"
		}
		return "FAILED"
	}
}

func retryDelay(attempts int64) time.Duration {
	delay := initialRetryDelay
	for attempt := int64(1); attempt < attempts && delay < maxRetryDelay; attempt++ {
		delay = min(2*delay, maxRetryDelay)
	}
	return delay
}

func (w *Worker) setState(ctx context.Context, nodeID int64, state string, attempts, nextAttempt int64) error {
	var capability, version string
	if state == "FAILED" || state == "UNSUPPORTED" {
		capability = w.capability
	}
	if state == "READY" {
		version = w.generationVersion
	}
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetThumbState(ctx, sqlcgen.SetThumbStateParams{
			ID: nodeID, ThumbState: state, ThumbAttempts: attempts,
			ThumbNextAttemptUnix: nextAttempt, ThumbCapability: capability,
			ThumbVersion: version,
		})
	})
}
