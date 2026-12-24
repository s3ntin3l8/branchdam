// Package tzbackfill is the one-off job that re-reads every zone-less capture
// time in the zone it was taken in. A scan applies that rule (pipeline
// ResolveCaptureZone) to files it indexes from then on; this job brings the
// nodes indexed before it, and the nodes whose settings changed since, in
// line. An admin starts it from Settings; it is a scan_jobs row of kind
// JobKind, so it shows in the jobs list.
//
// Shape (AGENTS.md skill §1, §4): candidates are read through the reader pool
// in keyset pages; a page's evidence (a DJI .srt sidecar) is read from disk
// with no transaction open; the page's writes then land in ONE short writer
// transaction (at most BatchSize rows, no file I/O inside), each row re-read
// there so a change a scan made in between wins. Edge re-resolution for the
// nodes whose time moved runs after that transaction, through the graph engine
// that scans use, so a human CONFIRMED/REJECTED edge is never overwritten
// (UpsertMediaEdge returns no row for it). The job row's timestamps come from
// the connection's clock-backed unixepoch() (skill §4); the job reads no
// wall clock of its own.
package tzbackfill

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/tz"
)

// JobKind is the scan_jobs.kind of a backfill job.
const JobKind = "CAPTURE_TZ_BACKFILL"

// BatchSize bounds the rows one writer transaction touches.
const BatchSize = 50

var (
	// ErrRunning is returned when a backfill job is already running.
	ErrRunning = errors.New("tzbackfill: a capture-time backfill job is already running")
	// ErrOff is returned when the worker is not accepting jobs (not started,
	// or shutting down).
	ErrOff = errors.New("tzbackfill: the backfill worker is not running")
)

// Worker runs backfill jobs. Create with New, Start it once, join with Wait.
type Worker struct {
	db    *db.DB
	guard *storage.Guard
	log   *slog.Logger
	zones func() pipeline.ZoneSettings
	// reresolve re-runs edge resolution for the live node at path and returns
	// how many edges it created; nil skips it.
	reresolve func(ctx context.Context, path string) int
	onMoved   func(moved []string)
	notify    func()
	batch     int

	mu     sync.Mutex
	ctx    context.Context
	closed bool
	wg     sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithReresolve sets the edge re-resolution hook (see Worker).
func WithReresolve(fn func(ctx context.Context, path string) int) Option {
	return func(w *Worker) { w.reresolve = fn }
}

// WithOnMoved sets a callback fired after a batch commits nodes whose capture
// time moved (for example, to rewind the location-suggestion sweep).
func WithOnMoved(fn func(moved []string)) Option {
	return func(w *Worker) { w.onMoved = fn }
}

// WithNotify sets a callback fired when job state changes.
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

// WithBatchSize overrides BatchSize (tests).
func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batch = n
		}
	}
}

// New creates a worker. guard reads DJI .srt sidecars; zones is the live zone
// configuration.
func New(database *db.DB, guard *storage.Guard, zones func() pipeline.ZoneSettings, log *slog.Logger, opts ...Option) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Worker{db: database, guard: guard, zones: zones, log: log, notify: func() {}, batch: BatchSize}
	for _, o := range opts {
		o(w)
	}
	return w
}

// Start lets the worker accept jobs; ctx cancels a running job (shutdown).
func (w *Worker) Start(ctx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ctx = ctx
	// The dataset version goes to the log so a zone resolved before a
	// boundary update can be told apart from one resolved after it.
	w.log.Info("tzbackfill: ready", "tzDatasetVersion", tz.Version)
}

// Wait refuses new jobs and blocks until a running one has finished. Call it
// before the database closes.
func (w *Worker) Wait() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.wg.Wait()
}

// StartBackfill records a job (started by userID) and runs it in the
// background, returning the job id. ErrRunning when one is already running.
//
//nolint:contextcheck // the job runs on the worker context and outlives the request
func (w *Worker) StartBackfill(ctx context.Context, userID int64) (int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ctx == nil || w.ctx.Err() != nil || w.closed {
		return 0, ErrOff
	}
	var job sqlcgen.ScanJob
	err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.CountRunningJobsByKind(ctx, JobKind)
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrRunning
		}
		job, err = q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			Kind: JobKind, StartedByUserID: sql.NullInt64{Int64: userID, Valid: userID != 0},
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	runCtx := w.ctx
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		w.run(runCtx, job.ID)
	}()
	w.notify()
	return job.ID, nil
}

// progress is a job's running counters.
type progress struct {
	seen, changed, edges int64
}

func (w *Worker) run(ctx context.Context, jobID int64) {
	var p progress
	err := w.process(ctx, jobID, &p)
	if err != nil && ctx.Err() == nil {
		w.log.Warn("tzbackfill: job failed", "job", jobID, "err", err)
	}
	// The terminal write must land even when shutdown cancelled the run: a
	// job left RUNNING would refuse every later run until a restart.
	wctx := context.WithoutCancel(ctx)
	var werr error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Second)
		}
		if werr = w.finish(wctx, jobID, p, err, ctx.Err() != nil); werr == nil {
			break
		}
	}
	if werr != nil {
		w.log.Warn("tzbackfill: record job", "job", jobID, "err", werr)
	}
	w.notify()
}

func (w *Worker) finish(ctx context.Context, id int64, p progress, runErr error, cancelled bool) error {
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.UpdateScanJobProgress(ctx, sqlcgen.UpdateScanJobProgressParams{
			ID: id, FilesSeen: p.seen, FilesHashed: p.changed, EdgesCreated: p.edges,
		}); err != nil {
			return err
		}
		switch {
		case runErr == nil:
			return q.CompleteScanJob(ctx, id)
		case cancelled:
			return q.CancelScanJob(ctx, id)
		default:
			return q.FailScanJob(ctx, sqlcgen.FailScanJobParams{
				ID: id, LastError: sql.NullString{String: runErr.Error(), Valid: true},
			})
		}
	})
}

// change is one planned node update, decided with no transaction open. keep
// marks a row left exactly as it is.
type change struct {
	row     sqlcgen.ListCaptureTZBackfillCandidatesRow
	newUnix int64
	zone    string
	source  string
	keep    bool
}

func (w *Worker) process(ctx context.Context, jobID int64, p *progress) error {
	var cursor int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := w.db.Reader.ListCaptureTZBackfillCandidates(ctx, sqlcgen.ListCaptureTZBackfillCandidatesParams{
			AfterID: cursor, PageSize: int64(w.batch),
		})
		if err != nil {
			return fmt.Errorf("list candidates: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		cursor = rows[len(rows)-1].ID
		zs := w.zones()
		plan := make([]change, 0, len(rows))
		for _, row := range rows {
			plan = append(plan, w.plan(ctx, zs, row))
		}
		moved, skipped, err := w.apply(ctx, plan)
		if err != nil {
			return err
		}
		if skipped > 0 {
			// Not failures: a scan re-read those rows in between, and the
			// scan resolves the zone itself.
			w.log.Debug("tzbackfill: rows changed by a scan, skipped", "job", jobID, "rows", skipped)
		}
		p.seen += int64(len(rows))
		p.changed += int64(len(moved))
		if w.onMoved != nil && len(moved) > 0 {
			w.onMoved(moved)
		}
		// Edge re-resolution after the transaction: a changed capture time
		// can move a Tier-3 spatio-temporal match. It goes through the same
		// engine a scan uses, which leaves human-reviewed edges alone.
		if w.reresolve != nil {
			for _, path := range moved {
				p.edges += int64(w.reresolve(ctx, path))
			}
		}
		if err := w.reportProgress(ctx, jobID, *p); err != nil {
			w.log.Debug("tzbackfill: progress", "job", jobID, "err", err)
		}
		w.notify()
	}
}

// plan decides one node's zone and corrected time. No transaction is open, so
// reading the DJI .srt sidecar is fine here.
func (w *Worker) plan(ctx context.Context, zs pipeline.ZoneSettings, row sqlcgen.ListCaptureTZBackfillCandidatesRow) change {
	stored := time.Unix(row.CapturedAtUnix.Int64, 0).UTC()
	// The stored value is the raw wall time read as UTC until a zone was
	// applied; once internal:capture_tz exists it is the true instant, so go
	// back to the wall time through that zone before resolving again, or a
	// second run would shift it twice.
	wall := stored
	if row.AppliedTz != "" {
		wall = pipeline.InstantToWall(stored, row.AppliedTz)
	}
	in := pipeline.ZoneInput{CameraSerial: row.CameraSerial.String, CameraModel: row.CameraModel.String, CameraModelRaw: row.CameraModelRaw}
	lat, latErr := strconv.ParseFloat(row.OwnLat, 64)
	lon, lonErr := strconv.ParseFloat(row.OwnLon, 64)
	hasOwn := row.OwnLat != "" && row.OwnLon != "" && latErr == nil && lonErr == nil
	if hasOwn && geo.Valid(lat, lon) {
		in.Lat, in.Lon = &lat, &lon
	} else if sl, so, st := pipeline.SidecarGPSStatus(w.guard, row.FilePath); st == pipeline.SidecarValid {
		in.Lat, in.Lon = &sl, &so
	} else if !hasOwn && st != pipeline.SidecarInvalidFix && row.AppliedTz != "" && row.AppliedTzSource == pipeline.CaptureTZGPS {
		// A previous run placed this node by its own position, and that
		// evidence is unreadable now (a .srt on an offline drive, a MISSING
		// file). The recorded zone is still the best answer: falling through
		// to camera/default would rewrite a correct instant with a wrong one.
		// A stored or sidecar (0, 0) position is not evidence of unreadability:
		// it is a read "no fix", so it falls through to camera/default.
		return change{row: row, keep: true}
	}
	// Geotagged neighbours only matter when no own position settles the zone.
	// A failed read keeps the row as it is: falling through to the default
	// would overwrite a good zone with a worse one.
	in.Wall = wall
	in.Uploader = row.UploadedByUserID.Int64
	if in.Lat == nil {
		ns, err := pipeline.LoadZoneNeighbours(ctx, w.db.Reader, wall, row.ID)
		if err != nil {
			w.log.Warn("tzbackfill: neighbours", "node", row.ID, "err", err)
			return change{row: row, keep: true}
		}
		in.Neighbours = ns
	}
	zone, source := pipeline.ChooseCaptureZone(zs, in)
	return change{row: row, newUnix: pipeline.WallToInstant(wall, zone).Unix(), zone: zone, source: source}
}

// apply writes a planned page in one short writer transaction and returns the
// paths whose capture time moved, plus how many rows were skipped because a
// scan changed them since they were read.
func (w *Worker) apply(ctx context.Context, plan []change) (moved []string, skipped int64, err error) {
	err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		moved, skipped = moved[:0], 0
		for _, c := range plan {
			cur, err := q.GetNodeCapturedAt(ctx, c.row.ID)
			if err != nil {
				return fmt.Errorf("re-read node %d: %w", c.row.ID, err)
			}
			if !cur.Valid || cur.Int64 != c.row.CapturedAtUnix.Int64 {
				skipped++
				continue
			}
			if c.keep {
				continue
			}
			if c.newUnix != cur.Int64 {
				if err := q.SetNodeCapturedAt(ctx, sqlcgen.SetNodeCapturedAtParams{ID: c.row.ID, CapturedAtUnix: sql.NullInt64{Int64: c.newUnix, Valid: true}}); err != nil {
					return fmt.Errorf("set capture time of node %d: %w", c.row.ID, err)
				}
				if err := q.ExpirePendingSuggestionForNode(ctx, c.row.ID); err != nil {
					return fmt.Errorf("expire pending suggestion of node %d: %w", c.row.ID, err)
				}
				moved = append(moved, c.row.FilePath)
			}
			for key, val := range map[string]string{
				pipeline.CaptureTZMetadataKey:       c.zone,
				pipeline.CaptureTZSourceMetadataKey: c.source,
			} {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: c.row.ID, Source: "internal", Key: key, Value: val}); err != nil {
					return fmt.Errorf("record zone of node %d: %w", c.row.ID, err)
				}
			}
			// The recorded zone (and maybe the instant) is what the local
			// capture offset reads.
			if err := captureoffset.Enqueue(ctx, q, c.row.ID); err != nil {
				return fmt.Errorf("queue capture offset of node %d: %w", c.row.ID, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return moved, skipped, nil
}

func (w *Worker) reportProgress(ctx context.Context, jobID int64, p progress) error {
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateScanJobProgress(ctx, sqlcgen.UpdateScanJobProgressParams{
			ID: jobID, FilesSeen: p.seen, FilesHashed: p.changed, EdgesCreated: p.edges,
		})
	})
}
