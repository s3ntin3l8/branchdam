// Package hashbackfill computes full_hash values a differential scan never
// will (#740). The scan computes a BLAKE3 full_hash only while it reads a
// file anyway, so a live node that was indexed without one -- a failed
// BLAKE3 pass, an older build, a policy change -- keeps a NULL full_hash
// for good. On a Tier-3 master that silently blocks Tier-1 pruning of every
// proxy and cache hanging off it: pruning needs a server-verified
// full_hash on the master (AGENTS.md invariant 7, skill section 6).
//
// Worker claims live nodes with a NULL full_hash that the full hash policy
// says should have one (every Tier-3 master, or every node under policy
// "always"; none under "never"), reads each through
// storage.Guard.OpenRead, and stores the hash with full_hash_provenance
// source SERVER in one short writer transaction -- the server read the
// bytes itself, which is exactly what SERVER means.
//
// TOCTOU: the open handle's size and mtime must equal the node's recorded
// size_bytes/mtime_unix before the read and again after it, and the path
// must still name the file that was read (os.SameFile on a fresh os.Stat
// of the path, which follows a symlink the way Guard.OpenRead does).
// Any difference means the digest describes no stable bytes, or bytes the
// row does not describe: nothing is stored, the attempt is recorded as
// CHANGED and retried after RetryAfter -- or at once, when a scan records
// a new size or mtime for the node. Repeated CHANGED outcomes on
// unchanged bytes back off: the wait doubles with every further attempt,
// up to MaxRetryAfter. The store itself is conditional on the
// row still having no hash, still being live and still recording the size
// and mtime that were read against.
//
// A file that cannot be read is recorded as ERROR and retried after
// RetryAfter, every time: an unmounted share is read again on the first
// pass after it is back. A computed hash another live node already holds cannot be
// stored (ux_media_nodes_live_full_hash), so it is recorded as DUPLICATE
// and read again only after DuplicateRetryAfter -- also should the unique
// index itself refuse the update.
//
// Rate limited: one file at a time by default (ingest.hashBackfillConcurrency),
// and it pauses -- submits no new file -- while a FULL_SCAN or INCREMENTAL
// scan job is running. The pause is checked before each file is handed
// out, so a scan that starts mid-batch still finds up to concurrency files
// being read plus concurrency queued; beyond those it never competes with
// a running scan for the archive's I/O. Shuts down cleanly: an in-flight
// read is abandoned on ctx cancellation without recording anything, and
// Wait joins the loop and drains the pool before the database closes.
package hashbackfill

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// DefaultInterval is how long the worker idles between passes once no
// candidate is left. An idle pass is one query over a partial index.
const DefaultInterval = 5 * time.Minute

// DefaultBatchSize bounds how many files one claim query hands the worker.
const DefaultBatchSize = 16

// DefaultBatchPause is the pause between back-to-back batches while a
// backlog remains, so a large backlog doesn't monopolise the archive.
const DefaultBatchPause = 2 * time.Second

// DefaultScanPoll is how often a worker paused by a running scan checks
// whether the scan has finished.
const DefaultScanPoll = 30 * time.Second

// DefaultRetryAfter is how long a file that could not be read, or changed
// while it was read, waits before it is read again (unless a scan records
// new size/mtime values for it first).
const DefaultRetryAfter = time.Hour

// DefaultDuplicateRetryAfter is how long a file whose bytes another live
// node already holds waits before it is read again. Re-reading unchanged
// bytes only repeats the outcome; the re-read exists for the case where
// the other copy has since been trashed.
const DefaultDuplicateRetryAfter = 7 * 24 * time.Hour

// MaxRetryAfter caps the backoff of a node whose unchanged bytes keep
// coming back CHANGED or DUPLICATE (attempts counted in
// hash_backfill_attempts.attempts): each further attempt in the same
// state doubles the base wait up to this. ERROR does not back off.
const MaxRetryAfter = 7 * 24 * time.Hour

// DefaultPolicy is workers.fullHashPolicy when nothing sets it; it must
// match config.defaultConfig and pipeline.needsFullHash's default arm.
const DefaultPolicy = "tier3_and_collision"

// Attempt states recorded in hash_backfill_attempts (00064).
const (
	StateChanged   = "CHANGED"
	StateError     = "ERROR"
	StateDuplicate = "DUPLICATE"
)

// Full hash policies (config workers.fullHashPolicy).
const (
	policyAlways = "always"
	policyNever  = "never"
)

// errChanged marks a read whose bytes were not stable or not the ones the
// row describes.
var errChanged = errors.New("hashbackfill: file changed while being hashed")

// Worker backfills missing full hashes. See the package doc.
type Worker struct {
	db     *db.DB
	guard  *storage.Guard
	log    *slog.Logger
	policy string

	pool   *workers.Pool[int64]
	pooled bool

	batchSize           int
	batchPause          time.Duration
	scanPoll            time.Duration
	retryAfter          time.Duration
	duplicateRetryAfter time.Duration
	now                 func() time.Time

	// notify is called once after a batch that stored at least one hash,
	// so the UI re-fetches (full_hash and indexing_status are shown).
	notify func()

	// afterHash runs between the read and the post-read re-stat. Tests use
	// it to change the file mid-read; nil in production.
	afterHash func(path string)

	// cursor is the last node id handed out, so consecutive batches walk
	// the candidates in id order. Only the Start goroutine (or a test
	// calling ProcessBatch directly) touches it.
	cursor int64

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

// WithRetryAfter overrides DefaultRetryAfter.
func WithRetryAfter(d time.Duration) Option {
	return func(w *Worker) {
		if d >= 0 {
			w.retryAfter = d
		}
	}
}

// WithDuplicateRetryAfter overrides DefaultDuplicateRetryAfter.
func WithDuplicateRetryAfter(d time.Duration) Option {
	return func(w *Worker) {
		if d >= 0 {
			w.duplicateRetryAfter = d
		}
	}
}

// WithNotify sets the "something changed" callback (sse.Hub.Broadcast)
// called once after a batch that stored at least one hash.
func WithNotify(fn func()) Option {
	return func(w *Worker) { w.notify = fn }
}

// WithClock overrides clock.Now, for tests of the retry windows.
func WithClock(now func() time.Time) Option {
	return func(w *Worker) {
		if now != nil {
			w.now = now
		}
	}
}

// NewWorker creates a backfill worker. policy is workers.fullHashPolicy
// (applied at restart). concurrency is how many files are read at once
// (ingest.hashBackfillConcurrency); below 1 means 1. log may be nil.
func NewWorker(database *db.DB, guard *storage.Guard, policy string, concurrency int, log *slog.Logger, opts ...Option) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if concurrency < 1 {
		concurrency = 1
	}
	w := &Worker{
		db:     database,
		guard:  guard,
		log:    log,
		policy: policy,
		// Queue depth equals the worker count, so a scan that starts finds
		// at most concurrency files being read plus concurrency queued.
		pool:                workers.New[int64](concurrency, concurrency),
		batchSize:           DefaultBatchSize,
		batchPause:          DefaultBatchPause,
		scanPoll:            DefaultScanPoll,
		retryAfter:          DefaultRetryAfter,
		duplicateRetryAfter: DefaultDuplicateRetryAfter,
		now:                 clock.Now,
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// AllTiers reports whether policy wants a full hash on every tier (the
// all_tiers argument of the claim and backlog queries).
func AllTiers(policy string) int64 {
	if policy == policyAlways {
		return 1
	}
	return 0
}

// Disabled reports whether policy wants no full hash at all, so there is
// nothing to backfill and the backlog is zero.
func Disabled(policy string) bool { return policy == policyNever }

// Stats summarizes one ProcessBatch call.
type Stats struct {
	Hashed     int
	Changed    int
	Errored    int
	Duplicates int
	// Paused reports that a running scan stopped the batch before every
	// claimed file was handed out.
	Paused bool
	// More reports that the batch came back full, so more candidates may
	// be waiting right now.
	More bool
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
		w.pool.Run(ctx)
		w.pooled = true
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.run(ctx, interval)
		}()
	})
	if !started {
		w.log.Warn("hashbackfill: Worker.Start called again or after shutdown; ignoring")
	}
}

// Wait joins the loop started by Start and drains the pool. Called during
// shutdown, after ctx is cancelled and before the database closes. A no-op
// if Start never ran.
func (w *Worker) Wait() {
	w.wg.Wait()
	if w.pooled {
		w.pool.Drain()
	}
}

func (w *Worker) run(ctx context.Context, interval time.Duration) {
	for {
		stats, err := w.ProcessBatch(ctx)
		if err != nil && ctx.Err() == nil {
			w.log.Warn("hashbackfill: pass failed", "err", err)
		}
		wait := interval
		switch {
		case err != nil:
		case stats.Paused:
			wait = w.scanPoll
		case stats.More:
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

// scanRunning reports whether a FULL_SCAN or INCREMENTAL scan job is
// running; the worker hands out no new file while one is.
func (w *Worker) scanRunning(ctx context.Context) (bool, error) {
	n, err := w.db.Reader.CountRunningScanJobs(ctx)
	if err != nil {
		return false, fmt.Errorf("count running scans: %w", err)
	}
	return n > 0, nil
}

// ProcessBatch claims up to the batch size of candidates after the cursor
// and hashes each one, pausing before the next file whenever a scan is
// running. When fewer than a full batch come back (and no scan paused
// it), the cursor wraps to the start so the next pass sees candidates
// behind it and attempts whose retry time has come.
func (w *Worker) ProcessBatch(ctx context.Context) (Stats, error) {
	var stats Stats
	if w.db == nil || w.guard == nil {
		return stats, errors.New("hashbackfill: database or storage guard not configured")
	}
	if Disabled(w.policy) {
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
	rows, err := w.db.Reader.ListHashBackfillCandidates(ctx, sqlcgen.ListHashBackfillCandidatesParams{
		AfterID:    w.cursor,
		AllTiers:   AllTiers(w.policy),
		NowUnix:    w.now().Unix(),
		BatchLimit: int64(w.batchSize),
	})
	if err != nil {
		return stats, fmt.Errorf("list hash backfill candidates: %w", err)
	}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
	)
	record := func(state string, err error) {
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return
		}
		switch state {
		case "":
			stats.Hashed++
		case StateChanged:
			stats.Changed++
		case StateError:
			stats.Errored++
		case StateDuplicate:
			stats.Duplicates++
		}
	}
	for i, row := range rows {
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
			record(w.processOne(ctx, row))
			w.cursor = row.ID
			continue
		}
		wg.Add(1)
		ok := w.pool.SubmitWait(ctx, workers.Job[int64]{
			Key: row.ID,
			Run: func(jctx context.Context) error {
				defer wg.Done()
				state, err := w.processOne(jctx, row)
				record(state, err)
				return err
			},
			OnAbandon: wg.Done,
		})
		if !ok {
			wg.Done()
			break
		}
		w.cursor = row.ID
	}
	wg.Wait()
	if stats.Hashed > 0 && w.notify != nil {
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
		w.cursor = 0
	}
	return stats, nil
}

// processOne hashes one node's file with no transaction open, then records
// the outcome in one short writer transaction. It returns the attempt
// state recorded ("" when the hash was stored) or an error that ends the
// batch (shutdown, a failed transaction).
func (w *Worker) processOne(ctx context.Context, row sqlcgen.ListHashBackfillCandidatesRow) (string, error) {
	hash, readErr := w.hashFile(ctx, row)
	if ctx.Err() != nil {
		// Shutdown mid-read: record nothing, the node stays a candidate.
		return "", ctx.Err()
	}
	switch {
	case errors.Is(readErr, errChanged):
		wait, err := w.recordAttempt(ctx, row, StateChanged, w.retryAfter)
		if err != nil {
			return "", err
		}
		w.log.Info("hashbackfill: file changed while being hashed; will retry",
			"nodeUuid", row.NodeUuid, "path", row.FilePath, "retryAfter", wait)
		return StateChanged, nil
	case readErr != nil:
		wait, err := w.recordAttempt(ctx, row, StateError, w.retryAfter)
		if err != nil {
			return "", err
		}
		w.log.Warn("hashbackfill: could not read file; will retry",
			"nodeUuid", row.NodeUuid, "path", row.FilePath, "retryAfter", wait, "err", readErr)
		return StateError, nil
	}

	state := ""
	err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// ByFullHash: who holds these bytes on disk now, never an ingest hash.
		holder, err := q.GetMediaNodeByFullHash(ctx, &hash)
		switch {
		case err == nil && holder.ID != row.ID:
			state = StateDuplicate
			wait, err := w.recordAttemptTx(ctx, q, row, StateDuplicate, w.duplicateRetryAfter)
			if err != nil {
				return err
			}
			w.log.Info("hashbackfill: another live node already holds this content; not storing the hash",
				"nodeUuid", row.NodeUuid, "path", row.FilePath, "existingNodeId", holder.ID,
				"retryAfter", wait)
			return nil
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("check duplicate full_hash: %w", err)
		}
		n, err := q.SetBackfilledFullHash(ctx, sqlcgen.SetBackfilledFullHashParams{
			ID: row.ID, FullHash: &hash, FilePath: row.FilePath, SizeBytes: row.SizeBytes, MtimeUnix: row.MtimeUnix,
		})
		if isLiveFullHashConflict(err) {
			// The unique index refused a digest the check above did not
			// find. The single writer connection runs the check and the
			// update in one transaction, so today this needs the check
			// and the index to disagree; should they ever, it is the same
			// outcome as the check finding a holder, not a failed batch.
			// SQLite rolls back only the failed statement, so the
			// transaction can still record the attempt.
			state = StateDuplicate
			wait, err := w.recordAttemptTx(ctx, q, row, StateDuplicate, w.duplicateRetryAfter)
			if err != nil {
				return err
			}
			w.log.Info("hashbackfill: the live full_hash index refused this content; not storing the hash",
				"nodeUuid", row.NodeUuid, "path", row.FilePath, "retryAfter", wait)
			return nil
		}
		if err != nil {
			return fmt.Errorf("store full_hash: %w", err)
		}
		if n == 0 {
			// The node changed while the file was read (a scan stored a
			// hash or new size/mtime, the node was trashed): the newer
			// state stands, and the next pass re-evaluates it.
			state = StateChanged
			return nil
		}
		// The server read these bytes itself: SERVER, and nothing else.
		if err := db.RecordFullHashSource(ctx, q, row.ID, &hash, db.HashSourceServer); err != nil {
			return fmt.Errorf("record full_hash provenance: %w", err)
		}
		return q.DeleteHashBackfillAttempt(ctx, row.ID)
	})
	if err != nil {
		return "", fmt.Errorf("record hash backfill outcome: %w", err)
	}
	if state == "" {
		w.log.Info("hashbackfill: full_hash computed", "nodeUuid", row.NodeUuid, "path", row.FilePath)
	}
	return state, nil
}

func (w *Worker) recordAttempt(ctx context.Context, row sqlcgen.ListHashBackfillCandidatesRow, state string, base time.Duration) (time.Duration, error) {
	var wait time.Duration
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		wait, err = w.recordAttemptTx(ctx, q, row, state, base)
		return err
	}); err != nil {
		return 0, fmt.Errorf("record hash backfill attempt: %w", err)
	}
	return wait, nil
}

// recordAttemptTx records a read that stored nothing and returns the wait
// it recorded. base is the wait after a first failure. For CHANGED and
// DUPLICATE it doubles for every earlier attempt in the same state on the
// same size and mtime (a scan that records new bytes starts the count over), capped at
// MaxRetryAfter. ERROR always waits base: an unreadable file is usually
// an unmounted share, and a growing wait would leave the master unread
// long after the share is back (internal/rehash retries ERROR the same
// way).
func (w *Worker) recordAttemptTx(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.ListHashBackfillCandidatesRow, state string, base time.Duration) (time.Duration, error) {
	var prior int64
	if state != StateError {
		prev, err := q.GetHashBackfillAttempt(ctx, row.ID)
		switch {
		case err == nil:
			if prev.State == state && prev.SizeBytes == row.SizeBytes && prev.MtimeUnix == row.MtimeUnix {
				prior = prev.Attempts
			}
		case !errors.Is(err, sql.ErrNoRows):
			return 0, fmt.Errorf("read hash backfill attempt: %w", err)
		}
	}
	wait := retryBackoff(base, prior)
	return wait, q.RecordHashBackfillAttempt(ctx, sqlcgen.RecordHashBackfillAttemptParams{
		NodeID:    row.ID,
		State:     state,
		SizeBytes: row.SizeBytes,
		MtimeUnix: row.MtimeUnix,
		RetryAt:   w.now().Add(wait).Unix(),
	})
}

// retryBackoff is how long a node waits after a failed attempt that
// follows prior failed attempts on the same bytes: base, doubled per
// prior attempt, capped at MaxRetryAfter. A base above the cap (a test or
// an override) is returned as is, never shortened.
func retryBackoff(base time.Duration, prior int64) time.Duration {
	if base >= MaxRetryAfter {
		return base
	}
	wait := base
	for i := int64(0); i < prior && wait < MaxRetryAfter; i++ {
		wait *= 2
	}
	if wait > MaxRetryAfter {
		wait = MaxRetryAfter
	}
	return wait
}

// isLiveFullHashConflict reports whether err is ux_media_nodes_live_full_hash
// refusing a full_hash another live node already holds (the same check as
// httpapi's helper of that name).
func isLiveFullHashConflict(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: media_nodes.full_hash")
}

// hashFile opens the node's path through the Guard's read path and hashes
// it, abandoning the read as soon as ctx is cancelled. It returns
// errChanged when the handle's size or mtime differ from the row's before
// or after the read, or when the path no longer names the file read.
func (w *Worker) hashFile(ctx context.Context, row sqlcgen.ListHashBackfillCandidatesRow) (string, error) {
	f, err := w.guard.OpenRead(row.FilePath)
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read-only handle

	before, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat: %w", err)
	}
	if !matchesRow(before, row) {
		return "", errChanged
	}
	hash, err := hashing.FullHash(&ctxReader{ctx: ctx, r: f})
	if err != nil {
		return "", err
	}
	if w.afterHash != nil {
		w.afterHash(row.FilePath)
	}
	after, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat: %w", err)
	}
	if !matchesRow(after, row) {
		return "", errChanged
	}
	// The handle may still describe a file that was replaced at the path
	// (rename over it, a symlink re-pointed) while it was read; the hash
	// would then describe bytes no longer at the node's path. os.Stat
	// follows a symlink the way Guard.OpenRead did, so a node whose path
	// is a link to a file inside a registered location compares the
	// target it read against the target the path names now.
	current, err := os.Stat(row.FilePath)
	if err != nil || !os.SameFile(after, current) {
		return "", errChanged
	}
	return hash, nil
}

// matchesRow reports whether fi has the size and whole-second mtime the
// node records (the same comparison the scan's processFile makes).
func matchesRow(fi os.FileInfo, row sqlcgen.ListHashBackfillCandidatesRow) bool {
	return fi.Mode().IsRegular() && fi.Size() == row.SizeBytes && fi.ModTime().Unix() == row.MtimeUnix
}

// ctxReader fails the next Read once ctx is cancelled, so shutdown never
// waits for a multi-gigabyte master to finish hashing.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
