// Package reprobe re-reads files after a probe change, in the background.
//
// A node records the probe_fingerprint it was read under (probe.Version plus
// exiftool/ffprobe availability). After a probe.Version bump or a tool
// install, the differential sweep re-reads an unchanged file whose
// fingerprint is stale -- but only when someone starts a scan or the
// location has sweep on. A Tier-3 archive with sweep and watch off never
// gets re-read. Worker closes that gap: it walks the live nodes whose
// fingerprint differs from the prober's current one, on every active,
// non-virtual location, whatever its sweep/watch settings, and runs
// pipeline.RefreshMetadata on each -- the same stages the sweep runs for a
// stale fingerprint (hash stage with skipFullHash=true, probe, the normal
// Commit that writes the new fingerprint).
//
// It only ever refreshes metadata. A node's full_hash, fast_hash and
// identity never change here: a file whose size or mtime (or fast hash)
// no longer match its node is skipped -- a changed file is the scan's job.
// Every file access goes through storage.Guard (a read-only tier is never
// written to; nothing is written to media at all).
//
// Pacing (modelled on internal/hashbackfill): one file at a time, and no
// file is handed out while a FULL_SCAN or INCREMENTAL scan job runs. A pass
// walks the candidates in id order (keyset by id, batch-limited). A file
// that fails (unreadable, commit error) is recorded in reprobe_attempts and
// not read again until its backoff (1 h, doubling up to 7 days) expires,
// unless its size, mtime or the fingerprint changes. It is listed on the
// Processing page, where it can be retried sooner. A pass that refreshed nothing sleeps for the interval before the
// next; one that made progress continues after a short pause.
//
// Shutdown: the loop stops on ctx cancellation, an in-flight file is
// abandoned without a partial write (the commit is one writer transaction),
// and Wait joins the loop before the database closes.
package reprobe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

// DefaultInterval is how long the worker sleeps after a pass that
// refreshed nothing. An idle pass is cheap but not free: it checks for a
// running scan, deletes stale reprobe_attempts rows (a writer transaction that
// reads every row against its node) and lists candidates.
const DefaultInterval = 10 * time.Minute

// DefaultBatchSize bounds how many candidates one query hands the worker.
const DefaultBatchSize = 16

// DefaultBatchPause is the pause between back-to-back batches while
// candidates remain, so a large backlog doesn't monopolise the archive.
const DefaultBatchPause = time.Second

// DefaultScanPoll is how often a worker paused by a running scan checks
// whether the scan has finished.
const DefaultScanPoll = 30 * time.Second

// Worker re-reads files whose probe fingerprint is stale. See the package
// doc.
type Worker struct {
	deps pipeline.ScanDeps
	log  *slog.Logger

	batchSize  int
	batchPause time.Duration
	scanPoll   time.Duration

	// notify is called once after a batch that refreshed at least one
	// file, so the UI re-fetches the new metadata.
	notify func()

	// cursor is the last node id handed out; pass accumulates the current
	// pass's counters. Only the Start goroutine (or a test calling
	// ProcessBatch directly) touches them.
	cursor int64
	pass   Stats
	// lastPassProgressed is whether the previous pass refreshed anything:
	// then the next pass follows after a short pause, not the interval.
	lastPassProgressed bool

	wg        sync.WaitGroup
	startOnce sync.Once
}

// Option configures optional Worker behavior.
type Option func(*Worker)

// WithBatchSize overrides DefaultBatchSize.
func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batchSize = n
		}
	}
}

// WithBatchPause overrides DefaultBatchPause.
func WithBatchPause(d time.Duration) Option {
	return func(w *Worker) {
		if d >= 0 {
			w.batchPause = d
		}
	}
}

// WithScanPoll overrides DefaultScanPoll.
func WithScanPoll(d time.Duration) Option {
	return func(w *Worker) {
		if d > 0 {
			w.scanPoll = d
		}
	}
}

// WithNotify sets the "something changed" callback (sse.Hub.Broadcast)
// called once after a batch that refreshed at least one file.
func WithNotify(fn func()) Option {
	return func(w *Worker) { w.notify = fn }
}

// NewWorker creates a re-read worker. deps needs DB, Guard and Prober; the
// hash and probe pools are not used (files are read one at a time, inline).
// Engine, Dedup, ReadLimiter, CaptureZones, StartedByUserID and the like
// are used as the sweep uses them. log may be nil.
func NewWorker(deps pipeline.ScanDeps, log *slog.Logger, opts ...Option) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	deps.Log = log
	w := &Worker{
		deps:       deps,
		log:        log,
		batchSize:  DefaultBatchSize,
		batchPause: DefaultBatchPause,
		scanPoll:   DefaultScanPoll,
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Stats summarizes a batch (ProcessBatch) or a whole pass (the log line).
type Stats struct {
	// Refreshed is files re-read and committed with the current fingerprint.
	Refreshed int
	// SkippedChanged is files whose size, mtime or content no longer match
	// their node: left to the scan.
	SkippedChanged int
	// Failed is files that could not be read or committed.
	Failed int
	// Remaining is the nodes still carrying a stale fingerprint when the
	// pass ended (filled in at the end of a pass only).
	Remaining int64
	// Paused reports that a running scan stopped the batch.
	Paused bool
	// More reports that the batch came back full, so more candidates may
	// be waiting right now.
	More bool
	// PassDone reports that the batch ended the pass.
	PassDone bool
}

// Start begins the background loop and returns immediately. A second call,
// or a call with ctx already cancelled, starts nothing.
func (w *Worker) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	started := false
	w.startOnce.Do(func() {
		if ctx.Err() != nil {
			return
		}
		started = true
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.run(ctx, interval)
		}()
	})
	if !started {
		w.log.Warn("reprobe: Worker.Start called again or after shutdown; ignoring")
	}
}

// Wait joins the loop started by Start. Called during shutdown, after ctx is
// cancelled and before the database closes. A no-op if Start never ran.
func (w *Worker) Wait() { w.wg.Wait() }

func (w *Worker) run(ctx context.Context, interval time.Duration) {
	for {
		stats, err := w.ProcessBatch(ctx)
		if err != nil && ctx.Err() == nil {
			w.log.Warn("reprobe: batch failed", "err", err)
		}
		wait := interval
		switch {
		case err != nil:
		case stats.Paused:
			wait = w.scanPoll
		case stats.More || (stats.PassDone && w.lastPassProgressed):
			wait = w.batchPause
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

// fingerprint is the current prober's, or "" without one (nothing to do).
func (w *Worker) fingerprint() string {
	if w.deps.Prober == nil {
		return ""
	}
	return w.deps.Prober.Fingerprint()
}

// scanRunning reports whether a FULL_SCAN or INCREMENTAL scan job is
// running; the worker hands out no new file while one is.
func (w *Worker) scanRunning(ctx context.Context) (bool, error) {
	n, err := w.deps.DB.Reader.CountRunningScanJobs(ctx)
	if err != nil {
		return false, fmt.Errorf("count running scans: %w", err)
	}
	return n > 0, nil
}

// ProcessBatch refreshes up to one batch of candidates after the cursor,
// one file at a time, checking for a running scan before each. A batch that
// comes back short ends the pass: the cursor wraps to the start and, when
// the pass did work, one Info line reports it.
func (w *Worker) ProcessBatch(ctx context.Context) (Stats, error) {
	var stats Stats
	if w.deps.DB == nil || w.deps.Guard == nil {
		return stats, errors.New("reprobe: database or storage guard not configured")
	}
	fp := w.fingerprint()
	if fp == "" {
		return stats, nil
	}
	running, err := w.scanRunning(ctx)
	if err != nil {
		return stats, err
	}
	if running {
		stats.Paused = true
		return stats, nil
	}
	if w.cursor == 0 {
		// Once per pass: forget failures that no longer apply.
		if err := w.deps.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
			return q.DeleteStaleReprobeAttempts(ctx, fp)
		}); err != nil {
			return stats, fmt.Errorf("delete stale reprobe attempts: %w", err)
		}
	}
	rows, err := w.deps.DB.Reader.ListReprobeCandidates(ctx, sqlcgen.ListReprobeCandidatesParams{
		AfterID:     w.cursor,
		Fingerprint: fp,
		BatchLimit:  int64(w.batchSize),
	})
	if err != nil {
		return stats, fmt.Errorf("list reprobe candidates: %w", err)
	}

	var firstErr error
	for i, row := range rows {
		if ctx.Err() != nil {
			break
		}
		if i > 0 {
			running, err := w.scanRunning(ctx)
			if err != nil {
				firstErr = err
				break
			}
			if running {
				stats.Paused = true
				break
			}
		}
		switch outcome := w.refreshOne(ctx, row, fp); outcome {
		case outcomeRefreshed:
			stats.Refreshed++
		case outcomeChanged:
			stats.SkippedChanged++
		case outcomeFailed:
			stats.Failed++
		case outcomeStopped:
		}
		if ctx.Err() != nil {
			break
		}
		w.cursor = row.ID
	}
	w.pass.Refreshed += stats.Refreshed
	w.pass.SkippedChanged += stats.SkippedChanged
	w.pass.Failed += stats.Failed
	if stats.Refreshed > 0 && w.notify != nil {
		w.notify()
	}
	if firstErr != nil {
		return stats, firstErr
	}
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	stats.More = len(rows) == w.batchSize
	if !stats.More && !stats.Paused {
		w.endPass(ctx, fp, &stats)
	}
	return stats, nil
}

// endPass logs the finished pass (when it did work) and wraps the cursor so
// the next pass starts over, failures whose backoff has expired included.
func (w *Worker) endPass(ctx context.Context, fp string, stats *Stats) {
	stats.PassDone = true
	pass := w.pass
	w.pass = Stats{}
	w.cursor = 0
	w.lastPassProgressed = pass.Refreshed > 0
	if pass.Refreshed+pass.SkippedChanged+pass.Failed == 0 {
		return
	}
	remaining, err := w.deps.DB.Reader.CountReprobeBacklog(ctx, fp)
	if err != nil {
		w.log.Warn("reprobe: count remaining", "err", err)
	}
	stats.Remaining = remaining
	w.log.Info("reprobe: pass finished",
		"refreshed", pass.Refreshed, "skippedChanged", pass.SkippedChanged,
		"failed", pass.Failed, "remaining", remaining)
}

type outcome int

const (
	outcomeRefreshed outcome = iota
	outcomeChanged
	outcomeFailed
	outcomeStopped // shutdown mid-file: nothing recorded
)

// refreshOne re-reads one node's file. It stats the file through the Guard
// with no transaction open and leaves a file whose size or mtime differ
// from the node's to the scan.
func (w *Worker) refreshOne(ctx context.Context, row sqlcgen.ListReprobeCandidatesRow, fp string) outcome {
	f, err := w.deps.Guard.OpenRead(row.FilePath)
	if err != nil {
		return w.fail(ctx, row, fp, "could not open file", err)
	}
	fi, err := f.Stat()
	_ = f.Close() // read-only handle
	if err != nil {
		return w.fail(ctx, row, fp, "could not stat file", err)
	}
	if !fi.Mode().IsRegular() || fi.Size() != row.SizeBytes || fi.ModTime().Unix() != row.MtimeUnix {
		w.log.Debug("reprobe: file changed since it was indexed; leaving it to the scan",
			"nodeUuid", row.NodeUuid, "path", row.FilePath)
		// Readable again: an earlier failure no longer describes it.
		w.clearAttempt(ctx, row.ID)
		return outcomeChanged
	}
	// Never trust the stored location id: derive it from the path.
	location, err := w.deps.Guard.Resolve(row.FilePath)
	if err != nil || location.IsVirtual {
		if err == nil {
			err = errors.New("storage location is virtual")
		}
		return w.fail(ctx, row, fp, "path is not on a readable storage location", err)
	}
	rec := indexer.Record{Path: row.FilePath, Size: fi.Size(), ModTime: fi.ModTime()}
	err = pipeline.RefreshMetadata(decodebudget.Background(ctx), w.deps, location, rec)
	switch {
	case err == nil:
		w.clearAttempt(ctx, row.ID)
		return outcomeRefreshed
	case ctx.Err() != nil:
		return outcomeStopped
	case errors.Is(err, pipeline.ErrRefreshSkipped), errors.Is(err, pipeline.ErrFileChangedDuringHash):
		w.log.Debug("reprobe: file changed since it was indexed; leaving it to the scan",
			"nodeUuid", row.NodeUuid, "path", row.FilePath, "err", err)
		w.clearAttempt(ctx, row.ID)
		return outcomeChanged
	default:
		return w.fail(ctx, row, fp, "refresh failed", err)
	}
}
