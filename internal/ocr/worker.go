package ocr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// DefaultInterval is the idle wait between passes (and the retry wait
// while the engine is down).
const DefaultInterval = 5 * time.Minute

// DefaultBatchSize is how many candidates one pass claims at a time.
const DefaultBatchSize = 8

// MaxAttempts is the retry bound for FAILED scans of the same stamp. The
// candidate queries take it as a parameter so the status backlog and the
// worker cannot drift.
const MaxAttempts = 3

// Defaults for the live settings; config.yaml may set its own values.
const (
	DefaultMinConfidencePercent = 60
	DefaultMaxFramesPerClip     = 20
)

// Video sampling: the first five seconds densely (a slate is usually at
// the head), then a frame every thirty seconds.
const (
	denseSampleSeconds  = 5
	steadySampleSeconds = 30
	frameMaxPx          = 1920
	recognizeTimeout    = 90 * time.Second
	ocrEvidenceSource   = "ocr_evidence"
	sceneMetadataKey    = "XMP:Scene"
	takeMetadataKey     = "XMP:TakeNumber"
)

// CandidateExtensionsJSON is the JSON array of file extensions the worker
// accepts, from the shared mediatype registry. The candidate queries take it
// as a parameter so the extension list lives in exactly one place.
func CandidateExtensionsJSON() string {
	// json.Marshal cannot fail for a []string.
	raw, _ := json.Marshal(mediatype.OcrExtensions())
	return string(raw)
}

// Config is the live configuration, re-read before every pass and asset.
type Config struct {
	Enabled bool
	URL     string
	// MinConfidencePercent drops lines below this confidence (1-99).
	MinConfidencePercent int
	// MaxFramesPerClip caps the frames sampled from one video.
	MaxFramesPerClip int
}

// Usable reports whether OCR is on and has an engine URL.
func (c Config) Usable() bool {
	return c.Enabled && strings.TrimSpace(c.URL) != ""
}

// MinConfidencePercentValue is the effective threshold in percent,
// falling back to the default for an out-of-range config.yaml value.
func (c Config) MinConfidencePercentValue() int {
	p := c.MinConfidencePercent
	if p < 1 || p > 99 {
		return DefaultMinConfidencePercent
	}
	return p
}

// MinConfidence is the effective threshold in 0..1.
func (c Config) MinConfidence() float64 {
	return float64(c.MinConfidencePercentValue()) / 100
}

// MaxFrames is the effective per-clip frame cap, falling back to the
// default (and the registry's 200 ceiling) for an out-of-range value.
func (c Config) MaxFrames() int {
	n := c.MaxFramesPerClip
	if n < 1 {
		return DefaultMaxFramesPerClip
	}
	if n > 200 {
		return 200
	}
	return n
}

// Recognizer is the engine as the worker uses it.
type Recognizer interface {
	Ping(ctx context.Context) error
	Recognize(ctx context.Context, jpeg []byte) ([]Line, error)
}

// Worker recognises on-screen text in the background. Create with
// NewWorker, then Start; Wait joins it on shutdown.
type Worker struct {
	db        *db.DB
	guard     *storage.Guard
	frames    faces.FrameSource
	timeouts  faces.SourceTimeouts
	cfg       func() Config
	engine    func(Config) Recognizer
	log       *slog.Logger
	notify    func()
	batchSize int
	pool      *workers.Pool[int64]
	pooled    bool // pool running (Start); otherwise Run processes inline

	kick      chan struct{}
	hold      *uploadhold.Tracker
	startOnce sync.Once
	wg        sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithNotify sets the callback run after a node's OCR text changed
// (normally sse.Hub.Broadcast).
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

// WithRecognizer overrides how a Recognizer is built from the config
// (tests).
func WithRecognizer(fn func(Config) Recognizer) Option {
	return func(w *Worker) { w.engine = fn }
}

// WithFrameSource overrides frame extraction (tests).
func WithFrameSource(fs faces.FrameSource) Option { return func(w *Worker) { w.frames = fs } }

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

// NewWorker creates the worker. concurrency is how many assets are sampled
// and recognised at once.
func NewWorker(database *db.DB, guard *storage.Guard, frames faces.FrameSource,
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
		frames:    frames,
		cfg:       cfg,
		engine:    func(c Config) Recognizer { return New(c.URL) },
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

// Kick asks for a pass soon (a setting changed). Never blocks; safe on a
// nil Worker.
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
				w.log.Debug("ocr: engine unavailable", "err", err)
			} else {
				w.log.Warn("ocr: pass failed", "err", err)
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
		strings.TrimSpace(cfg.URL),
		strconv.FormatBool(w.hasFFmpeg()),
	)
}

// Run recognises every current candidate once. It returns ErrUnavailable
// (and records nothing for the affected node) when the engine is down.
func (w *Worker) Run(ctx context.Context) (Stats, error) {
	var stats Stats
	cfg := w.cfg()
	if !cfg.Usable() || w.db == nil || w.frames == nil {
		return stats, nil
	}
	// Database only, so an engine outage does not delay it.
	if err := w.removeFrameSetText(ctx); err != nil {
		return stats, fmt.Errorf("remove frame set text: %w", err)
	}
	if err := w.removePairedRawText(ctx); err != nil {
		return stats, fmt.Errorf("remove paired RAW text: %w", err)
	}
	requeued, err := db.SyncWorkerFingerprint(ctx, w.db, db.WorkerOCR, w.fingerprint(cfg), db.FailedScope{
		OCRExts: CandidateExtensionsJSON(),
	})
	if err != nil {
		return stats, err
	}
	heic, err := db.SyncStillDecoder(ctx, w.db, db.WorkerOCR, w.stillDecoderFingerprint())
	if err != nil {
		return stats, err
	}
	requeued += heic
	if requeued > 0 {
		w.log.Info("ocr: re-queued items after config or decoder change", "count", requeued)
		w.notify()
	}
	eng := w.engine(cfg)
	if err := eng.Ping(ctx); err != nil {
		return stats, err
	}
	var after int64
	for {
		rows, err := w.db.Reader.ListOcrScanCandidates(ctx, sqlcgen.ListOcrScanCandidatesParams{
			AfterID: after, Lim: int64(w.batchSize), Exts: CandidateExtensionsJSON(),
			MaxAttempts: MaxAttempts, MaxFrames: int64(cfg.MaxFrames()),
			MinConfidence: cfg.MinConfidence(),
		})
		if err != nil {
			return stats, fmt.Errorf("list ocr candidates: %w", err)
		}
		if len(rows) == 0 {
			return stats, w.removePairedRawText(ctx)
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
			if now := w.cfg(); !now.Usable() || now.URL != cfg.URL {
				break
			}
			if w.hold.Held() {
				held.Store(true)
				break
			}
			if !w.pooled {
				record(w.process(ctx, eng, cfg, row))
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
					outcome, err := w.process(jctx, eng, cfg, row)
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
		if now := w.cfg(); !now.Usable() || now.URL != cfg.URL {
			return stats, nil
		}
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		after = rows[len(rows)-1].ID
		if len(rows) < w.batchSize {
			return stats, w.removePairedRawText(ctx)
		}
	}
}

type resultLine struct {
	frameMs int64
	text    string
	conf    float64
}

type scanResult struct {
	state         string
	reason        string
	lines         []resultLine
	maxFrames     int64
	minConfidence float64
}

// process recognises one node: sampling and the HTTP call run with no
// transaction open (both can block for a long time), then one short writer
// transaction records the outcome. An unavailable engine returns
// ErrUnavailable and records nothing, so the node is retried once the
// engine is back.
func (w *Worker) process(ctx context.Context, eng Recognizer, cfg Config, row sqlcgen.ListOcrScanCandidatesRow) (string, error) {
	res, err := w.scan(ctx, eng, cfg, row)
	if err != nil {
		return "", err
	}
	attempts := int64(0)
	if res.state == "FAILED" {
		attempts = row.Attempts + 1
	}
	err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Only a completed scan replaces the node's lines: a FAILED or
		// SKIPPED one (unreadable file, ffmpeg missing, engine refusing the
		// frame) must not erase what an earlier scan found.
		if res.state == "DONE" {
			if err := q.DeleteOcrLines(ctx, row.ID); err != nil {
				return err
			}
			for _, line := range res.lines {
				if err := q.InsertOcrLine(ctx, sqlcgen.InsertOcrLineParams{
					NodeID: row.ID, FrameMs: line.frameMs, Text: line.text, Confidence: line.conf,
				}); err != nil {
					return err
				}
			}
		}
		// The ocr_scans triggers rebuild the node's on-screen-text FTS row
		// from its lines, so this upsert must follow the line writes.
		if err := q.UpsertOcrScan(ctx, sqlcgen.UpsertOcrScanParams{
			NodeID: row.ID, Stamp: row.Stamp, State: res.state, Error: res.reason,
			Attempts: attempts, MaxFrames: res.maxFrames, MinConfidence: res.minConfidence,
		}); err != nil {
			return err
		}
		// Only a completed scan replaces the slate proposal. A failed or
		// skipped scan keeps what an earlier scan found, like the lines.
		if res.state != "DONE" {
			return nil
		}
		return w.proposeSlate(ctx, q, row.ID, res.lines)
	})
	if err != nil {
		return "", fmt.Errorf("node %d: save ocr scan: %w", row.ID, err)
	}
	if res.state == "DONE" {
		w.notify()
	}
	return res.state, nil
}

// proposeSlate writes a Scene/Take proposal parsed from the recognised
// slate under the low-precedence ocr_evidence source, with the same
// node_metadata keys as the video production fields. The file's own
// XMP:Scene / XMP:TakeNumber rows (exiftool) are listed first by
// ListNodeMetadata and therefore outrank the proposal in the asset detail
// summary, so a value the user recorded always wins. A scan that finds no
// slate removes an earlier proposal.
func (w *Worker) proposeSlate(ctx context.Context, q *sqlcgen.Queries, nodeID int64, lines []resultLine) error {
	if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{
		NodeID: nodeID, Source: ocrEvidenceSource, Key: sceneMetadataKey,
	}); err != nil {
		return err
	}
	if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{
		NodeID: nodeID, Source: ocrEvidenceSource, Key: takeMetadataKey,
	}); err != nil {
		return err
	}
	texts := make([]string, 0, len(lines))
	for _, line := range lines {
		texts = append(texts, line.text)
	}
	scene, take, ok := SlateSceneTake(texts)
	if !ok {
		return nil
	}
	for key, value := range map[string]string{sceneMetadataKey: scene, takeMetadataKey: take} {
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: nodeID, Source: ocrEvidenceSource, Key: key, Value: value,
		}); err != nil {
			return err
		}
	}
	return nil
}

// scan samples frames, recognises their text and filters by confidence with
// no transaction open.
func (w *Worker) scan(ctx context.Context, eng Recognizer, cfg Config, row sqlcgen.ListOcrScanCandidatesRow) (scanResult, error) {
	res := scanResult{maxFrames: int64(cfg.MaxFrames()), minConfidence: cfg.MinConfidence()}
	// skipped keeps the live sampling settings on a decode-level skip, so a
	// later maxFramesPerClip or minConfidence change re-queues it like any
	// other skip.
	skipped := func(reason string) scanResult {
		res.state, res.reason = "SKIPPED", reason
		return res
	}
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

	var frames []frame
	if mediatype.IsVideo(row.FileExt) {
		dur, err := w.timeouts.Duration(ctx, w.frames, row.FilePath)
		if err != nil {
			if ctx.Err() != nil {
				return scanResult{}, ctx.Err()
			}
			return scanResult{state: "FAILED", reason: err.Error()}, nil
		}
		for _, sec := range PlanTimestamps(dur, cfg.MaxFrames()) {
			data, err := w.timeouts.VideoFrame(ctx, w.frames, row.FilePath, sec, 0)
			if err != nil {
				if ctx.Err() != nil {
					return scanResult{}, ctx.Err()
				}
				return scanResult{state: "FAILED", reason: err.Error()}, nil
			}
			if len(data) == 0 {
				continue
			}
			jpg, err := normalizeFrame(ctx, data)
			if err != nil {
				if cerr := ctx.Err(); cerr != nil {
					return scanResult{}, cerr
				}
				continue
			}
			frames = append(frames, frame{ms: int64(sec * 1000), jpeg: jpg})
		}
		if len(frames) == 0 {
			// A missing tool is fixable: fail (retried) and say which one,
			// rather than a terminal SKIPPED that outlives the install.
			if t, ok := w.frames.(interface{ HasFFmpeg() bool }); ok && !t.HasFFmpeg() {
				return scanResult{state: "FAILED", reason: "ffmpeg is not installed"}, nil
			}
			return skipped("no usable video frames (unsupported codec, or frames over the decode limit)"), nil
		}
	} else {
		still, err := w.timeouts.Still(ctx, w.frames, row.FilePath, frameMaxPx)
		if errors.Is(err, thumbs.ErrUnsupported) {
			return skipped("image format not decodable (RAW needs exiftool for its embedded preview, HEIC needs ffmpeg)"), nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return scanResult{}, ctx.Err()
			}
			return scanResult{state: "FAILED", reason: err.Error()}, nil
		}
		jpg, err := encodeFrame(still.Oriented(frameMaxPx))
		// Recognition can take minutes: hold only the encoded copy.
		still.Release()
		if err != nil {
			return scanResult{state: "FAILED", reason: "encode frame: " + err.Error()}, nil //nolint:nilerr // recorded as a FAILED scan result
		}
		// Frame 0: the still is the asset itself, not a moment in a clip.
		frames = append(frames, frame{ms: 0, jpeg: jpg})
	}

	threshold := cfg.MinConfidence()
	var seen int
	for _, f := range frames {
		rctx, cancel := context.WithTimeout(ctx, recognizeTimeout)
		lines, err := eng.Recognize(rctx, f.jpeg)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return scanResult{}, err
			}
			reason := "recognize: " + err.Error()
			// A timeout or 5xx from an engine that still answers its health
			// check belongs to this file: record it, so MaxAttempts applies.
			// The stored reason is fixed text, because the error names the
			// engine URL and non-admins can read reasons; the log keeps it.
			if errors.Is(err, ErrUnavailable) {
				if eng.Ping(ctx) != nil {
					return scanResult{}, err
				}
				w.log.Warn("ocr: engine failed on this file", "node", row.ID, "err", err)
				reason = "recognize: engine timed out or returned a server error"
			}
			return scanResult{state: "FAILED", reason: reason}, nil
		}
		for _, line := range lines {
			text := strings.TrimSpace(line.Text)
			if text == "" {
				continue
			}
			seen++
			if line.Confidence < threshold {
				continue
			}
			res.lines = append(res.lines, resultLine{frameMs: f.ms, text: text, conf: line.Confidence})
		}
	}
	switch {
	case len(res.lines) > 0:
		res.state = "DONE"
	case seen > 0:
		res.state = "SKIPPED"
		res.reason = "no text above the confidence threshold"
	default:
		res.state = "SKIPPED"
		res.reason = "no text detected"
	}
	return res, nil
}

type frame struct {
	ms   int64
	jpeg []byte
}

// normalizeFrame decodes a video frame and re-encodes it scaled to
// frameMaxPx, so the engine receives a bounded JPEG.
func normalizeFrame(ctx context.Context, data []byte) ([]byte, error) {
	img, _, share, err := probe.DecodeBounded(ctx, bytes.NewReader(data), decodebudget.Use{MaxEdge: frameMaxPx})
	if err != nil {
		return nil, err
	}
	defer share.Release()
	return encodeFrame(img)
}

func encodeFrame(img image.Image) ([]byte, error) {
	scaled := thumbs.ScaleToMaxEdge(img, frameMaxPx)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
