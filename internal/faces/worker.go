package faces

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "image/png" // frames from ffmpeg are JPEG; stills may be PNG

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// DefaultInterval is the idle wait between passes (and the retry wait
// while the machine-learning service is down).
const DefaultInterval = 5 * time.Minute

// DefaultBatchSize is how many candidates one pass claims at a time.
const DefaultBatchSize = 32

// maxAttempts matches ListFaceScanCandidates' retry bound for FAILED scans.
const maxAttempts = 3

// maxRescanRetries bounds how many times commitDoneScan retries when a
// concurrent user edit bumps clusterGen between ReadTx matching and InTx.
const maxRescanRetries = 4

// sweepCropsBatchSize is how many crop appearance IDs sweepCrops checks per
// bulk SQLite query.
const sweepCropsBatchSize = 500

// ScanVersion identifies what a scan stores about a video. It is part of the
// sampling signature (face_scan_state.sampling), so bumping it after a change
// to what a scan stores (how frames are chosen, grouped into tracks or
// recorded) rescans every video once in the background.
const ScanVersion = 2

// Sampling is the signature recorded with a scan (face_scan_state.sampling):
// "<scan version>:<interval>:<cap>", for example "1:3:200". A video whose
// recorded signature differs from the current one is scanned again.
func Sampling(intervalSec, maxFrames int) string {
	return fmt.Sprintf("%d:%d:%d", ScanVersion, intervalSec, maxFrames)
}

// Sampling is c's frame-sampling signature.
func (c Config) Sampling() string { return Sampling(c.FrameIntervalSec, c.MaxFramesPerClip) }

// Config is the live configuration the worker reads before every pass.
type Config struct {
	Enabled          bool
	MLURL            string
	Model            string
	MinScore         float64 // 0..1
	AutoAssign       float64 // 0..1
	FrameIntervalSec int
	MaxFramesPerClip int
	FrameMaxPx       int
}

// Detector is the machine-learning service as the worker uses it.
type Detector interface {
	Ping(ctx context.Context) error
	Detect(ctx context.Context, jpeg []byte) ([]Detection, error)
}

// FrameSource extracts frames from media. The production implementation
// wraps probe (ffmpeg) and the thumbnail cache's still decoder.
type FrameSource interface {
	// Duration of a video in seconds; 0 when unknown.
	Duration(ctx context.Context, path string) float64
	// VideoFrame is the JPEG frame at sec, or nil when there is none. Its
	// longest edge is at most maxEdge pixels; 0 keeps the source size.
	VideoFrame(ctx context.Context, path string, sec float64, maxEdge int) ([]byte, error)
	// Still decodes an image file; thumbs.ErrUnsupported when it cannot.
	Still(ctx context.Context, path string, maxPx int) (thumbs.Still, error)
}

// Worker scans originals for faces in the background. Create with
// NewWorker, then Start; Wait joins it on shutdown.
type Worker struct {
	db        *db.DB
	guard     *storage.Guard
	frames    FrameSource
	timeouts  SourceTimeouts
	crops     *Crops
	cfg       func() Config
	detector  func(Config) Detector
	log       *slog.Logger
	notify    func()
	batchSize int
	pool      *workers.Pool[int64]
	pooled    bool // pool running (Start); otherwise Run processes inline

	kick      chan struct{}
	hold      *uploadhold.Tracker
	startOnce sync.Once
	wg        sync.WaitGroup

	snapMu sync.Mutex
	snap   *clusterSnapshot
	// Test-only seams (not set in production).
	clusterLoads     atomic.Int64
	commitRetries    atomic.Int64
	beforeCommitHook func(nodeID int64)
	afterRescanHook  func(nodeID int64) error
}

// Option configures a Worker.
type Option func(*Worker)

// WithNotify sets the callback run after a node's faces are committed
// (normally sse.Hub.Broadcast).
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

// WithDetector overrides how a Detector is built from the config (tests).
func WithDetector(fn func(Config) Detector) Option { return func(w *Worker) { w.detector = fn } }

// WithFrameSource overrides frame extraction (tests).
func WithFrameSource(fs FrameSource) Option { return func(w *Worker) { w.frames = fs } }

// WithSourceTimeouts overrides the per-call media budgets (tests).
func WithSourceTimeouts(t SourceTimeouts) Option { return func(w *Worker) { w.timeouts = t } }

// WithBatchSize overrides DefaultBatchSize.
func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batchSize = n
		}
	}
}

// NewWorker creates a face worker. concurrency is how many assets are
// sampled and detected at once (faces.concurrency, applied at restart).
func NewWorker(database *db.DB, guard *storage.Guard, prober *probe.Prober, cache *thumbs.Cache, crops *Crops,
	cfg func() Config, concurrency int, log *slog.Logger, opts ...Option,
) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if concurrency < 1 {
		concurrency = 1
	}
	w := &Worker{
		db:        database,
		guard:     guard,
		frames:    mediaFrames{prober: prober, cache: cache},
		crops:     crops,
		cfg:       cfg,
		detector:  func(c Config) Detector { return NewClient(c.MLURL, c.Model, c.MinScore) },
		log:       log,
		notify:    func() {},
		batchSize: DefaultBatchSize,
		pool:      workers.New[int64](concurrency, 2*concurrency),
		kick:      make(chan struct{}, 1),
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Start runs the pool and the pass loop; a second call is a no-op. A ctx
// already cancelled (shutdown under way) starts nothing.
func (w *Worker) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	w.startOnce.Do(func() {
		if ctx.Err() != nil {
			return
		}
		w.pool.Run(ctx)
		w.pooled = true
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.sweepCrops(ctx)
			w.loop(ctx, interval)
		}()
	})
}

// Wait joins the pass loop and drains the pool. Call after cancelling the
// Start context, before the database closes.
func (w *Worker) Wait() {
	w.wg.Wait()
	w.pool.Drain()
}

// Kick asks for a pass soon (a setting changed, a rescan was requested).
// Never blocks; safe on a nil Worker.
func (w *Worker) Kick() {
	if w == nil {
		return
	}
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

func (w *Worker) loop(ctx context.Context, interval time.Duration) {
	for {
		mark := w.hold.Mark()
		if _, err := w.Run(ctx); err != nil && ctx.Err() == nil {
			if errors.Is(err, ErrUnavailable) {
				w.log.Debug("faces: machine-learning service unavailable", "err", err)
			} else {
				w.log.Warn("faces: pass failed", "err", err)
			}
		}
		if !w.hold.Sleep(ctx, mark, interval, w.kick) {
			return
		}
	}
}

// Stats summarises a Run.
type Stats struct {
	Done, Skipped, Failed int
}

func (w *Worker) stillDecoderFingerprint() string {
	return db.DigestFingerprint(thumbs.StillDecodeVersion, strconv.FormatBool(w.hasFFmpeg()))
}

func (w *Worker) hasFFmpeg() bool {
	if t, ok := w.frames.(interface{ HasFFmpeg() bool }); ok {
		return t.HasFFmpeg()
	}
	return true
}

func (w *Worker) fingerprint(cfg Config) string {
	return db.DigestFingerprint(
		strings.TrimSpace(cfg.MLURL),
		strings.TrimSpace(cfg.Model),
		strconv.FormatBool(w.hasFFmpeg()),
	)
}

// Run scans every current candidate once. It returns ErrUnavailable (and
// records nothing for the affected node) when the service is down.
func (w *Worker) Run(ctx context.Context) (Stats, error) {
	var stats Stats
	cfg := w.cfg()
	if !cfg.Enabled || strings.TrimSpace(cfg.MLURL) == "" || w.db == nil {
		return stats, nil
	}
	// Database only, so neither the service nor a model mismatch delays it.
	if err := w.removeFrameSetFaces(ctx); err != nil {
		return stats, fmt.Errorf("remove frame set faces: %w", err)
	}
	if err := w.retirePairedRawFaces(ctx, cfg.Model); err != nil {
		return stats, fmt.Errorf("retire paired RAW faces: %w", err)
	}
	if n, err := w.db.Reader.CountFaceAppearancesOtherModel(ctx, cfg.Model); err != nil {
		return stats, err
	} else if n > 0 {
		return stats, ErrModelMismatch
	}
	requeued, err := db.SyncWorkerFingerprint(ctx, w.db, db.WorkerFaces, w.fingerprint(cfg), db.FailedScope{
		FaceModel: cfg.Model,
	})
	if err != nil {
		return stats, err
	}
	heic, err := db.SyncStillDecoder(ctx, w.db, db.WorkerFaces, w.stillDecoderFingerprint())
	if err != nil {
		return stats, err
	}
	requeued += heic
	if requeued > 0 {
		w.log.Info("faces: re-queued items after config or decoder change", "count", requeued)
		w.notify()
	}
	det := w.detector(cfg)
	if err := det.Ping(ctx); err != nil {
		return stats, err
	}
	defer func() {
		w.snapMu.Lock()
		w.snap = nil
		w.snapMu.Unlock()
	}()
	// Proxy edges accepted since the last pass, and names removed by hand,
	// are picked up by one library-wide refresh per pass.
	defer func() {
		if ctx.Err() != nil {
			return
		}
		// Stills scanned in this pass now cover their RAWs.
		if err := w.retirePairedRawFaces(ctx, cfg.Model); err != nil {
			w.log.Warn("faces: retire paired RAW faces", "err", err)
		}
		var changed bool
		err := w.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) { changed, err = RefreshPeopleTx(ctx, q); return err })
		if err != nil {
			w.log.Warn("faces: refresh people", "err", err)
		} else if changed {
			w.notify()
		}
	}()
	var after int64
	for {
		rows, err := w.db.Reader.ListFaceScanCandidates(ctx, sqlcgen.ListFaceScanCandidatesParams{
			AfterID: after, Model: cfg.Model, Sampling: cfg.Sampling(), Lim: int64(w.batchSize),
		})
		if err != nil {
			return stats, fmt.Errorf("list face candidates: %w", err)
		}
		if len(rows) == 0 {
			return stats, nil
		}
		var (
			mu       sync.Mutex
			wg       sync.WaitGroup
			firstErr error
			held     atomic.Bool // an upload arrived: leave the rest
		)
		record := func(outcome string, err error) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				if firstErr == nil {
					firstErr = err
				}
			case outcome == "DONE":
				stats.Done++
			case outcome == "SKIPPED":
				stats.Skipped++
			case outcome == "FAILED":
				stats.Failed++
			}
		}
		for _, row := range rows {
			row := row
			// faces.enabled, mlUrl and model are live: a change stops the
			// pass before the next asset (a wipe after turning faces off
			// is not undone by a pass still running).
			if now := w.cfg(); !now.Enabled || now.MLURL != cfg.MLURL || now.Model != cfg.Model {
				break
			}
			if w.hold.Held() {
				held.Store(true)
				break
			}
			if !w.pooled {
				record(w.process(ctx, det, cfg, row))
				continue
			}
			wg.Add(1)
			ok := w.pool.SubmitWait(ctx, workers.Job[int64]{
				Key: row.ID,
				Run: func(jctx context.Context) error {
					defer wg.Done()
					// Queued before the upload arrived: not started.
					if w.hold.Held() {
						held.Store(true)
						return nil
					}
					outcome, err := w.process(jctx, det, cfg, row)
					record(outcome, err)
					return err
				},
				OnAbandon: wg.Done,
			})
			if !ok {
				wg.Done()
			}
		}
		wg.Wait()
		if firstErr != nil {
			return stats, firstErr
		}
		if held.Load() {
			return stats, nil
		}
		if now := w.cfg(); !now.Enabled || now.MLURL != cfg.MLURL || now.Model != cfg.Model {
			return stats, nil
		}
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		after = rows[len(rows)-1].ID
		if len(rows) < w.batchSize {
			return stats, nil
		}
	}
}

type scanResult struct {
	state  string
	reason string
	frames []Frame
	tracks []Track
	crops  [][]byte // index-aligned with tracks: the best face's crop, or nil
}

// process scans one node: sampling and detection with no transaction open
// (ffmpeg and HTTP can block for a long time), cluster snapshot loading and
// matching on the reader pool outside InTx, then one short writer transaction.
// An unavailable service returns ErrUnavailable and records nothing, so the
// node is retried once the service is back.
func (w *Worker) process(ctx context.Context, det Detector, cfg Config, row sqlcgen.ListFaceScanCandidatesRow) (string, error) {
	res, err := w.scan(ctx, det, cfg, row)
	if err != nil {
		return "", err
	}
	crops := res.crops
	attempts := int64(0)
	if res.state == "FAILED" {
		attempts = row.Attempts + 1
	}
	var newIDs, oldIDs []int64
	if res.state != "DONE" {
		// Only a completed scan replaces the node's faces: a FAILED or
		// SKIPPED one (unreadable file, ffmpeg missing, engine refusing the
		// frame) must not erase what an earlier scan found.
		err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			if err := q.UpsertFaceScanState(ctx, sqlcgen.UpsertFaceScanStateParams{
				NodeID: row.ID, State: res.state, Reason: res.reason, Attempts: attempts,
				Model: cfg.Model, Stamp: row.Stamp, Sampling: cfg.Sampling(), Frames: int64(len(res.frames)), SampleStepMs: SampleStepMs(res.frames),
			}); err != nil {
				return err
			}
			return RefreshNodePeopleTx(ctx, q, row.ID)
		})
	} else {
		oldIDs, newIDs, err = w.commitDoneScan(ctx, row, res, cfg)
	}
	if err != nil {
		return "", fmt.Errorf("node %d: save faces: %w", row.ID, err)
	}
	if w.crops != nil {
		if err := w.crops.Delete(oldIDs...); err != nil {
			w.log.Warn("faces: delete crops", "err", err)
		}
		for i, id := range newIDs {
			if id != 0 && crops[i] != nil {
				if err := w.crops.Write(id, crops[i]); err != nil {
					w.log.Warn("faces: write crop", "appearance", id, "err", err)
				}
			}
		}
	}
	if len(oldIDs)+len(newIDs) > 0 {
		w.notify()
	}
	return res.state, nil
}

// commitDoneScan loads/reuses the cluster snapshot and runs decideTracks on
// the reader pool (outside InTx), then persists the resulting appearances in a
// short InTx after verifying clusterGen has not changed. If a concurrent user
// edit bumped clusterGen between planning and commit, it reloads and retries
// up to maxRescanRetries times.
func (w *Worker) commitDoneScan(ctx context.Context, row sqlcgen.ListFaceScanCandidatesRow, res scanResult, cfg Config) (oldIDs, newIDs []int64, err error) {
	tracks := res.tracks
	w.snapMu.Lock()
	defer w.snapMu.Unlock()

	for attempt := 0; attempt < maxRescanRetries; attempt++ {
		var (
			snapGen     int64
			decisions   []trackDecision
			rejected    []map[int64]bool
			readerHist  int64
			plannedSnap bool
		)
		if len(tracks) > 0 {
			seqBefore := w.db.CommitSeq()
			genBefore := clusterGen.Load()
			if err := w.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
				var err error
				readerHist, err = q.HasFrameSetHistory(ctx, row.ID)
				if err != nil || readerHist == 1 {
					return err
				}
				if w.snap == nil || w.snap.gen != genBefore {
					snap, err := loadClusterSnapshot(ctx, q, genBefore, seqBefore)
					if err != nil {
						return err
					}
					w.snap = snap
					w.clusterLoads.Add(1)
				}
				var ownSums map[int64]Vec
				var ownCounts map[int64]int64
				if len(w.snap.nodeClusters[row.ID]) > 0 {
					ownSums, ownCounts, err = ownAutoMembers(ctx, q, row.ID)
					if err != nil {
						return err
					}
				}
				clusters := w.snap.viewForRescan(row.ID, ownSums, ownCounts)
				rejected, err = carriedRejections(ctx, q, row.ID, tracks)
				if err != nil {
					return err
				}
				assigned, err := carriedAssignments(ctx, q, row.ID, tracks)
				if err != nil {
					return err
				}
				decisions, err = decideTracks(ctx, q, row.ID, tracks, cfg.AutoAssign, clusters, rejected, assigned, false)
				return err
			}); err != nil {
				w.snap = nil
				return nil, nil, err
			}
			snapGen = genBefore
			plannedSnap = readerHist == 0
		}
		if w.beforeCommitHook != nil {
			w.beforeCommitHook(row.ID)
		}

		var (
			removedMembers []removedMember
			additions      []addedMember
			usedFrameSet   bool
		)
		oldIDs, newIDs = nil, nil
		txErr := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			history, err := q.HasFrameSetHistory(ctx, row.ID)
			if err != nil {
				return err
			}
			if history == 1 {
				usedFrameSet = true
				oldIDs, newIDs, err = rescanKeepingDecidedTx(ctx, q, row.ID, tracks, cfg.Model, cfg.AutoAssign)
				if err != nil {
					return err
				}
			} else {
				if len(tracks) > 0 {
					// If reader saw frame-set history but it cleared before InTx,
					// or if a concurrent user edit bumped clusterGen (or an
					// uncommitted writer committed after a fresh ReadTx load),
					// abort the tx immediately and replan outside InTx.
					if !plannedSnap || clusterGen.Load() != snapGen || (w.snap != nil && !w.snap.verified && w.db.CommitSeq() != w.snap.loadedAtSeq) {
						return errClusterGenChanged
					}
				}
				oldIDs, removedMembers, err = removeNodeAppearancesTx(ctx, q, row.ID)
				if err != nil {
					return err
				}
				if len(tracks) > 0 {
					newIDs, additions, err = persistTrackDecisionsTx(ctx, q, row.ID, tracks, cfg.Model, decisions, rejected)
					if err != nil {
						return err
					}
				}
			}
			if w.afterRescanHook != nil {
				if err := w.afterRescanHook(row.ID); err != nil {
					return err
				}
			}
			if err := q.UpsertFaceScanState(ctx, sqlcgen.UpsertFaceScanStateParams{
				NodeID: row.ID, State: res.state, Reason: res.reason, Attempts: 0,
				Model: cfg.Model, Stamp: row.Stamp, Sampling: cfg.Sampling(), Frames: int64(len(res.frames)), SampleStepMs: SampleStepMs(res.frames),
			}); err != nil {
				return err
			}
			return RefreshNodePeopleTx(ctx, q, row.ID)
		})
		if errors.Is(txErr, errClusterGenChanged) {
			w.snap = nil
			w.commitRetries.Add(1)
			continue
		}
		if txErr != nil {
			w.snap = nil
			return nil, nil, txErr
		}
		if usedFrameSet {
			w.snap = nil
		} else if w.snap != nil {
			if len(tracks) == 0 && w.snap.gen != clusterGen.Load() {
				w.snap = nil
			} else {
				w.snap.verified = true
				w.snap.applyRescan(row.ID, removedMembers, additions)
			}
		}
		return oldIDs, newIDs, nil
	}
	return nil, nil, fmt.Errorf("%w after %d attempts", errClusterGenChanged, maxRescanRetries)
}

// sweepCrops deletes crop files whose appearance no longer exists: a crop
// written just after a forget or wipe committed, or one left by a crash
// between commit and cleanup. Runs once per start, outside any
// transaction; the crop route also refuses unknown ids.
func (w *Worker) sweepCrops(ctx context.Context) {
	if w.crops == nil || w.db == nil {
		return
	}
	ids, err := w.crops.List()
	if err != nil || len(ids) == 0 {
		return
	}
	var orphans []int64
	for start := 0; start < len(ids); start += sweepCropsBatchSize {
		if ctx.Err() != nil {
			return
		}
		end := min(start+sweepCropsBatchSize, len(ids))
		batch := ids[start:end]
		raw, err := json.Marshal(batch)
		if err != nil {
			w.log.Warn("faces: marshal crop sweep batch", "err", err)
			return
		}
		existing, err := w.db.Reader.ListExistingFaceAppearanceIDs(ctx, string(raw))
		if err != nil {
			w.log.Warn("faces: list existing appearances for crop sweep", "err", err)
			return
		}
		alive := make(map[int64]struct{}, len(existing))
		for _, id := range existing {
			alive[id] = struct{}{}
		}
		for _, id := range batch {
			if _, ok := alive[id]; !ok {
				orphans = append(orphans, id)
			}
		}
	}
	if err := w.crops.Delete(orphans...); err != nil {
		w.log.Warn("faces: delete orphaned crops", "err", err)
	}
	if len(orphans) > 0 {
		w.log.Info("faces: removed orphaned crops", "count", len(orphans))
	}
}

func (w *Worker) scan(ctx context.Context, det Detector, cfg Config, row sqlcgen.ListFaceScanCandidatesRow) (scanResult, error) {
	ctx = decodebudget.Background(ctx)
	// The source must resolve inside a configured storage location; ffmpeg
	// and the still decoder only ever read it.
	if w.guard != nil {
		f, err := w.guard.OpenRead(row.FilePath)
		if err != nil {
			return scanResult{state: "FAILED", reason: "open: " + err.Error()}, nil //nolint:nilerr // recorded as a FAILED scan result
		}
		_ = f.Close()
	}
	var scan clipScan
	if mediatype.IsVideo(row.FileExt) {
		dur, err := w.timeouts.Duration(ctx, w.frames, row.FilePath)
		if err != nil {
			return failedUnlessShutdown(ctx, err)
		}
		decoded := 0
		for _, sec := range PlanTimestamps(dur, cfg.FrameIntervalSec, cfg.MaxFramesPerClip) {
			data, err := w.timeouts.VideoFrame(ctx, w.frames, row.FilePath, sec, cfg.FrameMaxPx)
			if err != nil {
				return failedUnlessShutdown(ctx, err)
			}
			if len(data) == 0 {
				continue
			}
			img, _, share, err := probe.DecodeBounded(ctx, bytes.NewReader(data), decodebudget.Use{})
			if err != nil {
				if cerr := ctx.Err(); cerr != nil {
					return scanResult{}, cerr
				}
				continue
			}
			// ffmpeg already scaled the frame, so it is small enough to
			// keep through detection without a share.
			share.Release()
			decoded++
			if reason, err := w.detectFrame(ctx, det, cfg, row.ID, &scan, img, int64(sec*1000)); err != nil {
				return scanResult{}, err
			} else if reason != "" {
				return scanResult{state: "FAILED", reason: reason}, nil
			}
		}
		if decoded == 0 {
			// A missing tool is fixable: fail (retried) and say which one,
			// rather than a terminal SKIPPED that outlives the install.
			if t, ok := w.frames.(interface{ HasFFmpeg() bool }); ok && !t.HasFFmpeg() {
				return scanResult{state: "FAILED", reason: "ffmpeg is not installed"}, nil
			}
			return scanResult{state: "SKIPPED", reason: "no usable video frames (unsupported codec, or frames over the decode limit)"}, nil
		}
	} else {
		still, err := w.timeouts.Still(ctx, w.frames, row.FilePath, cfg.FrameMaxPx)
		if errors.Is(err, thumbs.ErrUnsupported) {
			return scanResult{state: "SKIPPED", reason: "image format not decodable (RAW needs exiftool for its embedded preview, HEIC needs ffmpeg)"}, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return scanResult{}, ctx.Err()
			}
			return scanResult{state: "FAILED", reason: err.Error()}, nil
		}
		upright := still.Oriented(cfg.FrameMaxPx)
		// Detection can take minutes: hold only the small copy.
		still.Release()
		if reason, err := w.detectFrame(ctx, det, cfg, row.ID, &scan, upright, 0); err != nil {
			return scanResult{}, err
		} else if reason != "" {
			return scanResult{state: "FAILED", reason: reason}, nil
		}
	}
	return scanResult{state: "DONE", frames: scan.frames, tracks: scan.grouper.tracks, crops: scan.crops}, nil
}

// clipScan is what a scan keeps between frames: detections, tracks and one
// encoded crop per track, never the decoded frames themselves.
type clipScan struct {
	frames  []Frame
	grouper grouper
	crops   [][]byte
}

// detectFrame detects the faces in one frame of node and adds them to scan. A
// non-empty reason fails the whole scan; an error records nothing.
func (w *Worker) detectFrame(ctx context.Context, det Detector, cfg Config, node int64, scan *clipScan, img image.Image, ms int64) (reason string, err error) {
	scaled := thumbs.ScaleToMaxEdge(img, cfg.FrameMaxPx)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: 90}); err != nil {
		return "", nil //nolint:nilerr // a frame that cannot be encoded is left out
	}
	faces, err := det.Detect(ctx, buf.Bytes())
	if err != nil {
		if ctx.Err() != nil {
			return "", err
		}
		// A timeout or 5xx from an engine that still answers its health
		// check belongs to this file: record it, so MaxAttempts applies.
		// The stored reason is fixed text, because the error names the
		// engine URL and non-admins can read reasons; the log keeps it.
		if errors.Is(err, ErrUnavailable) {
			if det.Ping(ctx) != nil {
				return "", err
			}
			w.log.Warn("faces: engine failed on this file", "node", node, "err", err)
			return "detect: engine timed out or returned a server error", nil
		}
		return "detect: " + err.Error(), nil
	}
	b := scaled.Bounds()
	frame := Frame{Ms: ms, Width: b.Dx(), Height: b.Dy(), Faces: faces}
	fi := len(scan.frames)
	scan.frames = append(scan.frames, frame)
	scan.grouper.add(frame)
	// Crop a track's best face now, while its frame is still at hand.
	for i, t := range scan.grouper.tracks {
		if i == len(scan.crops) {
			scan.crops = append(scan.crops, nil)
		}
		if t.BestFrame == fi {
			scan.crops[i], _ = Crop(scaled, t.BestBox)
		}
	}
	return "", nil
}

// failedUnlessShutdown turns a media call's error into a FAILED result, or
// into the ctx error (nothing recorded) when the worker is shutting down.
func failedUnlessShutdown(ctx context.Context, err error) (scanResult, error) {
	if cerr := ctx.Err(); cerr != nil {
		return scanResult{}, cerr
	}
	return scanResult{state: "FAILED", reason: err.Error()}, nil
}

// NewMediaFrames is the production FrameSource: ffmpeg for video frames,
// the thumbnail cache's decoder for stills. Smart search samples with it too.
func NewMediaFrames(prober *probe.Prober, cache *thumbs.Cache) FrameSource {
	return mediaFrames{prober: prober, cache: cache}
}

// mediaFrames is the production FrameSource.
type mediaFrames struct {
	prober *probe.Prober
	cache  *thumbs.Cache
}

// HasFFmpeg reports whether video frames can be extracted at all.
func (m mediaFrames) HasFFmpeg() bool { return m.prober != nil && m.prober.HasFFmpeg() }

func (m mediaFrames) Duration(ctx context.Context, path string) float64 {
	if m.prober == nil {
		return 0
	}
	r, err := m.prober.FFProbe(ctx, path)
	if err != nil || r == nil || r.DurationSeconds == nil {
		return 0
	}
	return *r.DurationSeconds
}

func (m mediaFrames) VideoFrame(ctx context.Context, path string, sec float64, maxEdge int) ([]byte, error) {
	if m.prober == nil {
		return nil, nil
	}
	return m.prober.ExtractScaledVideoFrame(ctx, path, sec, maxEdge)
}

func (m mediaFrames) Still(ctx context.Context, path string, maxPx int) (thumbs.Still, error) {
	if m.cache == nil {
		return thumbs.Still{}, thumbs.ErrUnsupported
	}
	return m.cache.Frame(ctx, path, maxPx)
}

// CropDir is the conventional crop directory under a thumbnail cache root.
func CropDir(thumbCacheDir string) string { return filepath.Join(thumbCacheDir, "faces") }
