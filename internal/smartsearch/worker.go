package smartsearch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "image/png" // frames from ffmpeg are JPEG; stills may be PNG

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/immichml"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/quality"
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

// loadPageNodes is how many nodes' vectors LoadIndex reads at a time, so
// the float32 BLOBs held at once stay small next to the int8 index.
const loadPageNodes = 64

// FrameMaxPx is the longest edge frames are scaled to before encoding.
// CLIP ViT-B-32 looks at 224 px; 448 keeps detail for its own resize.
const FrameMaxPx = 448

// extractMaxPx is the longest edge video frames are extracted at: large
// enough for both the encoder and the quality metrics, which compare video
// with stills at quality.MaxEdgePx.
const extractMaxPx = max(FrameMaxPx, quality.MaxEdgePx)

// EmbedVersion identifies the frame-sampling and preprocessing pipeline used
// to produce CLIP vectors. Bump it when a change alters which frames are
// sampled or how a frame is prepared before encoding, so vectors made by
// older code are replaced.
const EmbedVersion = "1"

// Sampling is the frame-sampling signature recorded with a scan
// (clip_scan_state.sampling): the interval and the cap a video was embedded
// with. A video whose recorded signature differs from the current settings is
// re-embedded; a still image ignores it.
func Sampling(intervalSec, maxFrames int) string {
	return strconv.Itoa(intervalSec) + ":" + strconv.Itoa(maxFrames)
}

// Sampling is c's frame-sampling signature.
func (c Config) Sampling() string { return Sampling(c.FrameIntervalSec, c.MaxFramesPerClip) }

// ErrUnavailable is immichml.ErrUnavailable: the service is down.
var ErrUnavailable = immichml.ErrUnavailable

// Config is the live configuration, re-read before every pass and asset.
type Config struct {
	Enabled          bool
	MLURL            string
	Model            string
	MinScore         float64
	MaxResults       int
	FrameIntervalSec int
	MaxFramesPerClip int
}

// Usable reports whether smart search is on and has an engine URL.
func (c Config) Usable() bool { return c.Enabled && strings.TrimSpace(c.MLURL) != "" && c.Model != "" }

// Encoder is the CLIP side of the machine-learning service.
type Encoder interface {
	Ping(ctx context.Context) error
	EncodeImage(ctx context.Context, jpeg []byte) ([]float32, error)
	EncodeText(ctx context.Context, text string) ([]float32, error)
}

// NewEncoder is the production Encoder for c.
func NewEncoder(c Config) Encoder { return immichml.NewCLIP(c.MLURL, c.Model) }

// Worker embeds frames of masters and exports in the background and keeps
// the Index current. Create with NewWorker, then Start; Wait joins it.
type Worker struct {
	db        *db.DB
	guard     *storage.Guard
	frames    faces.FrameSource
	timeouts  faces.SourceTimeouts
	idx       *Index
	cfg       func() Config
	encoder   func(Config) Encoder
	log       *slog.Logger
	batchSize int
	loadNodes int
	loadedPg  func(frames []sqlcgen.ListClipFramesPageRow)
	pool      *workers.Pool[int64]
	pooled    bool
	notify    func()
	indexed   func(ctx context.Context, nodeID int64)

	// Tag rules (rules.go): ruleGen counts sweep requests; sweptGen and
	// sweptModel record the last successful sweep (sweptFailing: the rules
	// whose prompt it could not encode), prunedGen the last removal-only prune (touched only
	// by Run).
	ruleGen      atomic.Int64
	sweptGen     int64
	sweptModel   string
	sweptFailing map[int64]bool
	prunedGen    int64
	ruleMu       sync.Mutex
	ruleVecs     map[cacheKey][]float32

	// Tag-rule suggestion jobs (suggest.go).
	suggest suggestState

	kick      chan struct{}
	hold      *uploadhold.Tracker
	startOnce sync.Once
	wg        sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithEncoder overrides how an Encoder is built from the config (tests).
func WithEncoder(fn func(Config) Encoder) Option { return func(w *Worker) { w.encoder = fn } }

// WithFrameSource overrides frame extraction (tests).
func WithFrameSource(fs faces.FrameSource) Option { return func(w *Worker) { w.frames = fs } }

// WithNotify sets the callback run after tag rules changed asset tags
// (normally sse.Hub.Broadcast).
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

// WithIndexed sets a callback run after a node's fresh vectors are in the
// index, outside any transaction (normally CLIP-assisted lineage
// proposals, graph.Engine.ProposeClipLineage).
func WithIndexed(fn func(ctx context.Context, nodeID int64)) Option {
	return func(w *Worker) { w.indexed = fn }
}

// WithSourceTimeouts overrides the per-call media budgets (tests).
func WithSourceTimeouts(t faces.SourceTimeouts) Option { return func(w *Worker) { w.timeouts = t } }

// WithBatchSize overrides DefaultBatchSize.
func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batchSize = n
		}
	}
}

// WithLoadPages sets how many nodes LoadIndex reads per page and a callback
// run after each page is read (tests).
func WithLoadPages(nodes int, onPage func([]sqlcgen.ListClipFramesPageRow)) Option {
	return func(w *Worker) {
		if nodes > 0 {
			w.loadNodes = nodes
		}
		if onPage != nil {
			w.loadedPg = onPage
		}
	}
}

// NewWorker creates the worker. concurrency is how many assets are sampled
// and encoded at once (smartSearch.concurrency, applied at restart).
func NewWorker(database *db.DB, guard *storage.Guard, prober *probe.Prober, cache *thumbs.Cache, idx *Index,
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
		frames:    faces.NewMediaFrames(prober, cache),
		idx:       idx,
		cfg:       cfg,
		encoder:   NewEncoder,
		log:       log,
		batchSize: DefaultBatchSize,
		loadNodes: loadPageNodes,
		loadedPg:  func([]sqlcgen.ListClipFramesPageRow) {},
		pool:      workers.New[int64](concurrency, 2*concurrency),
		kick:      make(chan struct{}, 1),
		notify:    func() {},
		ruleVecs:  map[cacheKey][]float32{},
	}
	w.suggest.vecs = map[cacheKey][]float32{}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Index is the index the worker maintains.
func (w *Worker) Index() *Index { return w.idx }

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
		w.suggest.mu.Lock()
		w.suggest.ctx = ctx
		w.suggest.mu.Unlock()
		w.pool.Run(ctx)
		w.pooled = true
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.loop(ctx, interval)
		}()
	})
}

// Wait joins the pass loop and drains the pool. Call after cancelling the
// Start context, before the database closes.
func (w *Worker) Wait() {
	w.suggest.mu.Lock()
	w.suggest.closed = true
	w.suggest.mu.Unlock()
	w.suggest.wg.Wait()
	w.wg.Wait()
	w.pool.Drain()
}

// Kick asks for a pass soon. Never blocks; safe on a nil Worker.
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
				w.log.Debug("smartsearch: machine-learning service unavailable", "err", err)
			} else {
				w.log.Warn("smartsearch: pass failed", "err", err)
			}
		}
		if !w.hold.Sleep(ctx, mark, interval, w.kick) {
			return
		}
	}
}

// LoadIndex makes the index hold model's stored vectors of live nodes. A
// no-op when it already holds that model (syncLiveIndex keeps it current).
// A model change drops the old vectors first, and the vectors are read and
// quantised a page of nodes at a time. Index().Model() stays "" until every
// page is in, so no query is answered from a partial index (and a failed
// load is retried by the next call).
func (w *Worker) LoadIndex(ctx context.Context, model string) error {
	if w.idx == nil || w.idx.Model() == model {
		return nil
	}
	w.idx.Reset("")
	staged := NewIndex()
	staged.Reset(model)
	var after int64
	for {
		rows, err := w.db.Reader.ListClipFramesPage(ctx, sqlcgen.ListClipFramesPageParams{
			Model: model, AfterNodeID: after, Lim: int64(w.loadNodes),
		})
		if err != nil {
			return fmt.Errorf("load smart search index: %w", err)
		}
		if len(rows) == 0 {
			break
		}
		w.loadedPg(rows)
		w.stage(staged, model, rows)
		after = rows[len(rows)-1].NodeID
	}
	w.idx.adopt(staged)
	return nil
}

// stage quantises one page of whole nodes into idx.
func (w *Worker) stage(idx *Index, model string, rows []sqlcgen.ListClipFramesPageRow) {
	var frames []Frame
	for i, r := range rows {
		if v, err := DecodeVec(r.Embedding); err == nil {
			frames = append(frames, Frame{Ms: r.FrameMs, Vec: v})
		}
		if i+1 < len(rows) && rows[i+1].NodeID == r.NodeID {
			continue
		}
		if len(frames) > 0 {
			if err := idx.Set(model, r.NodeID, frames); err != nil {
				w.log.Warn("smartsearch: skip stored vectors", "node", r.NodeID, "err", err)
			}
		}
		frames = nil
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

// Run embeds every current candidate once. It returns ErrUnavailable (and
// records nothing for the affected node) when the service is down.
func (w *Worker) Run(ctx context.Context) (Stats, error) {
	var stats Stats
	// A deleted or disabled rule's tags go first, with no service needed.
	if err := w.maybePrune(ctx); err != nil {
		return stats, err
	}
	cfg := w.cfg()
	if !cfg.Usable() || w.db == nil {
		return stats, nil
	}
	requeued, err := db.SyncWorkerFingerprint(ctx, w.db, db.WorkerSmartSearch, w.fingerprint(cfg), db.FailedScope{
		ClipModel:   cfg.Model,
		ClipVersion: EmbedVersion,
	})
	if err != nil {
		return stats, err
	}
	heic, err := db.SyncStillDecoder(ctx, w.db, db.WorkerSmartSearch, w.stillDecoderFingerprint())
	if err != nil {
		return stats, err
	}
	requeued += heic
	if requeued > 0 {
		w.log.Info("smartsearch: re-queued items after config or decoder change", "count", requeued)
		w.notify()
	}
	// The index follows the configured model before anything else, so a
	// model switch stops serving the old vectors even with the engine down.
	if err := w.LoadIndex(ctx, cfg.Model); err != nil {
		return stats, err
	}
	if err := w.removeFrameSetVectors(ctx, cfg.Model); err != nil {
		return stats, err
	}
	if err := w.syncCameraPairs(ctx, cfg.Model); err != nil {
		return stats, err
	}
	// Before the tag sweep, so it sees the restored nodes and not the
	// trashed ones.
	if err := w.syncLiveIndex(ctx, cfg.Model); err != nil {
		return stats, err
	}
	enc := w.encoder(cfg)
	if err := enc.Ping(ctx); err != nil {
		return stats, err
	}
	// Tag rules first: a rule change waits for no embedding backlog.
	if err := w.maybeSweep(ctx, enc, cfg.Model); err != nil {
		return stats, err
	}
	// Face scores that changed since the quality scan need no decode.
	if err := w.refreshFaceScores(ctx); err != nil {
		return stats, err
	}
	changed := func(now Config) bool {
		return !now.Usable() || now.MLURL != cfg.MLURL || now.Model != cfg.Model
	}
	var after int64
	for {
		rows, err := w.db.Reader.ListClipScanCandidates(ctx, sqlcgen.ListClipScanCandidatesParams{
			AfterID: after, Model: cfg.Model, Version: EmbedVersion, Sampling: cfg.Sampling(), QualityVersion: quality.Version, Lim: int64(w.batchSize),
		})
		if err != nil {
			return stats, fmt.Errorf("list smart search candidates: %w", err)
		}
		if len(rows) == 0 {
			return stats, w.finishPass(ctx, enc, cfg.Model)
		}
		rules, _, err := w.loadRules(ctx, enc, cfg.Model)
		if err != nil {
			return stats, err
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
			// Config is live: a change stops the pass before the next asset.
			now := w.cfg()
			if changed(now) {
				break
			}
			if w.hold.Held() {
				held.Store(true)
				break
			}
			if !w.pooled {
				record(w.process(ctx, enc, now, cfg.Model, rules, row))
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
					outcome, err := w.process(jctx, enc, now, cfg.Model, rules, row)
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
		if changed(w.cfg()) {
			return stats, nil
		}
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if err := w.maybeSweep(ctx, enc, cfg.Model); err != nil {
			return stats, err
		}
		after = rows[len(rows)-1].ID
		if len(rows) < w.batchSize {
			return stats, w.finishPass(ctx, enc, cfg.Model)
		}
	}
}

type scanResult struct {
	state  string
	reason string
	frames []Frame
	// quality is the node's aggregate over the decoded frames (hasQuality
	// false when none decoded).
	quality    quality.Node
	hasQuality bool
}

// process embeds one node: sampling and encoding with no transaction open
// (ffmpeg and HTTP can block for a long time), then one short writer
// transaction for its frames and state, then the index, then (another
// short transaction) the node's auto tags from rules. An unavailable
// service returns ErrUnavailable and records nothing.
func (w *Worker) process(ctx context.Context, enc Encoder, cfg Config, model string, rules []rule, row sqlcgen.ListClipScanCandidatesRow) (string, error) {
	// CLIP scan already settled for this stamp and model: only the
	// quality scores are stale (a new quality.Version). Sample and
	// measure, encode nothing, and leave the frames, scan state and index
	// alone.
	qualityOnly := row.ClipCurrent > 0
	res, err := w.scan(ctx, enc, cfg, row, qualityOnly)
	if err != nil {
		return "", err
	}
	if qualityOnly {
		// A node that scanned fine before and yields no frame now (a
		// storage blip, an ffmpeg timeout) is not stamped, so the next
		// pass retries it rather than leaving it unscored or with a stale
		// formula's score; after maxQualityAttempts it is stamped anyway
		// (keeping its old scores), like a FAILED CLIP scan, so a file
		// that never decodes again is not re-listed forever.
		if !res.hasQuality && row.ClipCurrent == 1 {
			if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				return retryQuality(ctx, q, row.ID, res)
			}); err != nil {
				return "", fmt.Errorf("node %d: record quality retry: %w", row.ID, err)
			}
			return "FAILED", nil
		}
		if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			return writeQuality(ctx, q, row.ID, res)
		}); err != nil {
			return "", fmt.Errorf("node %d: save quality scores: %w", row.ID, err)
		}
		return "QUALITY", nil
	}
	attempts := int64(0)
	if res.state == "FAILED" {
		attempts = row.Attempts + 1
	}
	err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Only a completed scan replaces the node's vectors (of any model):
		// a FAILED or SKIPPED one must not erase what an earlier scan found.
		if res.state == "DONE" {
			if err := q.DeleteClipFramesForNode(ctx, row.ID); err != nil {
				return err
			}
			for _, f := range res.frames {
				if err := q.InsertClipFrame(ctx, sqlcgen.InsertClipFrameParams{
					NodeID: row.ID, FrameMs: f.Ms, Embedding: EncodeVec(f.Vec), Model: model,
				}); err != nil {
					return err
				}
			}
		}
		if err := writeQuality(ctx, q, row.ID, res); err != nil {
			return err
		}
		return q.UpsertClipScanState(ctx, sqlcgen.UpsertClipScanStateParams{
			NodeID: row.ID, State: res.state, Reason: res.reason, Attempts: attempts,
			Model: model, Stamp: row.Stamp, Version: EmbedVersion, Sampling: cfg.Sampling(), Frames: int64(len(res.frames)),
		})
	})
	if err != nil {
		return "", fmt.Errorf("node %d: save smart search frames: %w", row.ID, err)
	}
	if res.state == "DONE" && w.idx != nil {
		if err := w.idx.Set(model, row.ID, res.frames); err != nil {
			w.log.Warn("smartsearch: index node", "node", row.ID, "err", err)
		} else {
			w.applyNode(ctx, model, rules, row.ID)
			if w.indexed != nil {
				w.indexed(ctx, row.ID)
			}
		}
	}
	return res.state, nil
}

// scan samples row's frames and, unless qualityOnly, encodes them. The
// quality metrics are measured on the same decoded frames: no extra decode.
func (w *Worker) scan(ctx context.Context, enc Encoder, cfg Config, row sqlcgen.ListClipScanCandidatesRow, qualityOnly bool) (scanResult, error) {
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
	scan := clipScan{qualityOnly: qualityOnly, log: w.log, node: row.ID}
	if mediatype.IsVideo(row.FileExt) {
		dur, err := w.timeouts.Duration(ctx, w.frames, row.FilePath)
		if err != nil {
			return failedUnlessShutdown(ctx, err)
		}
		for _, sec := range faces.PlanTimestamps(dur, cfg.FrameIntervalSec, cfg.MaxFramesPerClip) {
			data, err := w.timeouts.VideoFrame(ctx, w.frames, row.FilePath, sec, extractMaxPx)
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
			// keep through encoding without a share.
			share.Release()
			if err := scan.add(ctx, enc, &thumbs.Still{Image: img}, int64(sec*1000)); err != nil {
				return scanResult{}, err
			}
		}
		if len(scan.metrics) == 0 {
			if t, ok := w.frames.(interface{ HasFFmpeg() bool }); ok && !t.HasFFmpeg() {
				return scanResult{state: "FAILED", reason: "ffmpeg is not installed"}, nil
			}
			return scanResult{state: "SKIPPED", reason: "no usable video frames (unsupported codec, or frames over the decode limit)"}, nil
		}
	} else {
		still, err := w.timeouts.Still(ctx, w.frames, row.FilePath, FrameMaxPx)
		if errors.Is(err, thumbs.ErrUnsupported) {
			return scanResult{state: "SKIPPED", reason: "image format not decodable (RAW needs exiftool for its embedded preview, HEIC needs ffmpeg)"}, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return scanResult{}, ctx.Err()
			}
			return scanResult{state: "FAILED", reason: err.Error()}, nil
		}
		if err := scan.add(ctx, enc, &still, 0); err != nil {
			return scanResult{}, err
		}
	}

	res := scanResult{state: "DONE"}
	res.quality, res.hasQuality = quality.Aggregate(scan.metrics)
	switch {
	case qualityOnly:
	case scan.failed != "":
		res.state, res.reason = "FAILED", scan.failed
	case len(scan.frames) == 0:
		res.state, res.reason = "SKIPPED", "no frame could be encoded"
	default:
		res.frames = scan.frames
	}
	return res, nil
}

// failedUnlessShutdown turns a media call's error into a FAILED result, or
// into the ctx error (nothing recorded) when the worker is shutting down.
func failedUnlessShutdown(ctx context.Context, err error) (scanResult, error) {
	if cerr := ctx.Err(); cerr != nil {
		return scanResult{}, cerr
	}
	return scanResult{state: "FAILED", reason: err.Error()}, nil
}

// clipScan is what a scan keeps between frames: each frame's metrics and
// vector, never the decoded frames themselves.
type clipScan struct {
	qualityOnly bool
	log         *slog.Logger
	node        int64
	metrics     []quality.Metrics
	frames      []Frame
	// failed is why encoding gave up; later frames are still measured.
	failed string
}

// add measures and encodes one frame. The metrics do not meaningfully depend
// on rotation, so they are measured on the frame as decoded; only the encoded copy is
// turned upright. It releases still before calling the engine. An error
// records nothing.
func (s *clipScan) add(ctx context.Context, enc Encoder, still *thumbs.Still, ms int64) error {
	defer still.Release()
	s.metrics = append(s.metrics, quality.Measure(still.Image))
	if s.qualityOnly || s.failed != "" {
		return nil
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, still.Oriented(FrameMaxPx), &jpeg.Options{Quality: 90}); err != nil {
		return nil //nolint:nilerr // a frame that cannot be encoded is left out
	}
	still.Release()
	vec, err := enc.EncodeImage(ctx, buf.Bytes())
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		reason := "encode: " + err.Error()
		// A timeout or 5xx from an engine that still answers its health
		// check belongs to this file: record it, so MaxAttempts applies.
		// The stored reason is fixed text, because the error names the
		// engine URL and non-admins can read reasons; the log keeps it.
		if errors.Is(err, ErrUnavailable) {
			if enc.Ping(ctx) != nil {
				return err
			}
			s.log.Warn("smartsearch: engine failed on this file", "node", s.node, "err", err)
			reason = "encode: engine timed out or returned a server error"
		}
		s.failed = reason
		return nil
	}
	s.frames = append(s.frames, Frame{Ms: ms, Vec: vec})
	return nil
}

// Quality metadata keys (node_metadata, source internal).
const (
	qualitySource     = "internal"
	keyQualityVersion = "quality:version"
	keySharpness      = "quality:sharpness"
	keyExposureMean   = "quality:exposure_mean"
	keyClippedPct     = "quality:clipped_pct"
	keyFaceScore      = "quality:face_score"
	keyQualityScore   = "quality:score"
	// keyQualityAttempts counts quality-only recomputes in a row that
	// decoded no frame; cleared whenever the node is stamped.
	keyQualityAttempts = "quality:attempts"
	maxQualityAttempts = 3
	faceRefreshBatch   = 256
)

// retryQuality records one more failed quality-only recompute of node and,
// at maxQualityAttempts, gives up: it stamps the node (writeQuality, which
// keeps its earlier scores) so it is no longer a candidate.
func retryQuality(ctx context.Context, q *sqlcgen.Queries, node int64, res scanResult) error {
	rows, err := q.ListNodeMetadata(ctx, node)
	if err != nil {
		return err
	}
	attempts := 0
	for _, r := range rows {
		if r.Source == qualitySource && r.Key == keyQualityAttempts {
			attempts, _ = strconv.Atoi(r.Value)
		}
	}
	attempts++
	if attempts >= maxQualityAttempts {
		return writeQuality(ctx, q, node, res)
	}
	return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
		NodeID: node, Source: qualitySource, Key: keyQualityAttempts, Value: strconv.Itoa(attempts),
	})
}

func formatFloat(v float64, prec int) string { return strconv.FormatFloat(v, 'f', prec, 64) }

// writeQuality stores res's quality scores for node and stamps it with
// quality.Version, inside the caller's transaction. A scan that decoded
// no frame keeps any earlier scores (like the CLIP vectors) but is still
// stamped, so an undecodable file is not re-listed on every pass.
func writeQuality(ctx context.Context, q *sqlcgen.Queries, node int64, res scanResult) error {
	if res.hasQuality {
		boxes, err := q.ListQualityFaceBoxes(ctx, node)
		if err != nil {
			return err
		}
		fb := make([]quality.Box, len(boxes))
		for i, b := range boxes {
			fb[i] = quality.Box{Score: b.BestScore, X1: b.X1, Y1: b.Y1, X2: b.X2, Y2: b.Y2}
		}
		face := quality.FaceScore(fb)
		set := map[string]string{
			keySharpness:    formatFloat(res.quality.Sharpness, 2),
			keyExposureMean: formatFloat(res.quality.ExposureMean, 4),
			keyClippedPct:   formatFloat(res.quality.ClippedPct, 2),
			keyQualityScore: formatFloat(quality.Score(res.quality, face, len(fb) > 0), 1),
		}
		if len(fb) > 0 {
			set[keyFaceScore] = formatFloat(face, 6)
		} else if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{
			NodeID: node, Source: qualitySource, Key: keyFaceScore,
		}); err != nil {
			return err
		}
		for _, k := range []string{keySharpness, keyExposureMean, keyClippedPct, keyFaceScore, keyQualityScore} {
			v, ok := set[k]
			if !ok {
				continue
			}
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: node, Source: qualitySource, Key: k, Value: v,
			}); err != nil {
				return err
			}
		}
	}
	if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{
		NodeID: node, Source: qualitySource, Key: keyQualityAttempts,
	}); err != nil {
		return err
	}
	return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
		NodeID: node, Source: qualitySource, Key: keyQualityVersion, Value: quality.Version,
	})
}

// refreshFaceScores brings quality:face_score and quality:score up to
// date for nodes whose face appearances changed after their quality scan
// (the face worker runs on its own schedule). Database only: the stored
// sharpness and exposure are reused, no frame is decoded.
func (w *Worker) refreshFaceScores(ctx context.Context) error {
	var after int64
	for {
		rows, err := w.db.Reader.ListQualityFaceRefresh(ctx, sqlcgen.ListQualityFaceRefreshParams{AfterID: after, Lim: faceRefreshBatch})
		if err != nil {
			return fmt.Errorf("list quality face refresh: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			for _, r := range rows {
				if err := refreshFaceScore(ctx, q, r.NodeID, r.FaceScore); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("refresh quality face scores: %w", err)
		}
		if len(rows) < faceRefreshBatch {
			return nil
		}
		after = rows[len(rows)-1].NodeID
	}
}

// refreshFaceScore rewrites node's face score and recomputes its combined
// score from the stored metrics. Only nodes with face appearances reach
// it (ListQualityFaceRefresh), so face is always a real score.
func refreshFaceScore(ctx context.Context, q *sqlcgen.Queries, node int64, face float64) error {
	rows, err := q.ListNodeMetadata(ctx, node)
	if err != nil {
		return err
	}
	var n quality.Node
	for _, r := range rows {
		if r.Source != qualitySource {
			continue
		}
		v, perr := strconv.ParseFloat(r.Value, 64)
		if perr != nil {
			continue
		}
		switch r.Key {
		case keySharpness:
			n.Sharpness = v
		case keyExposureMean:
			n.ExposureMean = v
		case keyClippedPct:
			n.ClippedPct = v
		}
	}
	if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
		NodeID: node, Source: qualitySource, Key: keyFaceScore, Value: formatFloat(face, 6),
	}); err != nil {
		return err
	}
	return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
		NodeID: node, Source: qualitySource, Key: keyQualityScore,
		Value: formatFloat(quality.Score(n, face, true), 1),
	})
}
