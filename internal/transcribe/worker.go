package transcribe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// DefaultInterval is the idle wait between passes (and the retry wait
// while the engine is down).
const DefaultInterval = 5 * time.Minute

// DefaultBatchSize is how many candidates one pass claims at a time.
const DefaultBatchSize = 8

// DefaultMaxDurationMin is the longest clip transcribed unless
// transcribe.maxDurationMin says otherwise.
const DefaultMaxDurationMin = 120

// MaxAttempts is the retry bound for FAILED scans of the same stamp and
// model. The candidate queries take it as a parameter so the status backlog
// and the worker cannot drift.
const MaxAttempts = 3

// transcribeTimeout bounds one HTTP call from upload through the answer. A
// CPU-only engine can run at roughly real time or slower, so the deadline
// scales with the clip instead of being a fixed wall-clock timeout that a
// long-but-allowed clip could never meet.
const (
	transcribeUploadSlack    = 15 * time.Minute
	transcribeDurationFactor = 3
)

// transcribeTimeout returns the deadline for a clip of duration d.
func transcribeTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		// ffprobe could not tell: allow a generous default rather than
		// failing every call against an unknown-length file.
		d = 30 * time.Minute
	}
	return transcribeDurationFactor*d + transcribeUploadSlack
}

// audioExtractFloor is the least time ffmpeg gets to extract a clip's audio;
// the clip's own length is added on top.
const audioExtractFloor = 5 * time.Minute

// audioExtractTimeout returns the deadline for extracting the audio of a clip
// of duration d, assuming a long one when ffprobe could not tell.
func audioExtractTimeout(floor, d time.Duration) time.Duration {
	if d <= 0 {
		d = 30 * time.Minute
	}
	return floor + d
}

// CandidateExtensionsJSON is the JSON array of file extensions the worker
// accepts, from the shared mediatype registry. The candidate queries take it
// as a parameter so the extension list lives in exactly one place.
func CandidateExtensionsJSON() string {
	// json.Marshal cannot fail for a []string.
	raw, _ := json.Marshal(mediatype.TranscribableExtensions())
	return string(raw)
}

// Config is the live configuration, re-read before every pass and asset.
type Config struct {
	Enabled bool
	URL     string
	Model   string
	// Language hints the engine ("de", "en", ...); empty or "auto" lets it
	// detect the language of each clip.
	Language string
	// Languages restricts transcription to these ISO 639-1 codes (e.g.
	// ["de", "en"]). Empty allows any language. Has no effect when
	// Language is a fixed code instead of "auto". The first entry is the
	// main language used when re-asking the engine.
	Languages []string
	// MaxDurationMin skips longer clips; 0 means DefaultMaxDurationMin.
	MaxDurationMin int
	// WordTimestamps asks the engine for word-level timestamps and stores
	// them (transcribe.wordTimestamps). Turning it on re-runs DONE
	// transcripts that never asked, once; turning it off keeps stored words.
	WordTimestamps bool
	// SpeechFilter asks the engine to skip non-speech using voice activity detection.
	SpeechFilter bool
}

// Usable reports whether transcription is on and has an engine URL.
func (c Config) Usable() bool {
	return c.Enabled && strings.TrimSpace(c.URL) != "" && strings.TrimSpace(c.Model) != ""
}

func (c Config) languageHint() string {
	if l := strings.TrimSpace(c.Language); l != "" && !strings.EqualFold(l, "auto") {
		return l
	}
	return ""
}

// allowedLanguages returns the normalized, deduplicated list of allowed
// ISO 639-1 codes when languageHint() is empty (auto), or nil when
// unrestricted or when a fixed Language hint is set.
func (c Config) allowedLanguages() []string {
	if c.languageHint() != "" {
		return nil
	}
	return normalizeLanguages(c.Languages)
}

// AllowedLanguagesJSON returns the effective allowed-language list as a JSON
// array string for the candidate queries ("[]" when unrestricted or when a
// fixed Language hint is set).
func (c Config) AllowedLanguagesJSON() string {
	allowed := c.allowedLanguages()
	if len(allowed) == 0 {
		return "[]"
	}
	raw, _ := json.Marshal(allowed)
	return string(raw)
}

func normalizeLanguages(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		code := strings.ToLower(strings.TrimSpace(raw))
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func containsLanguage(allowed []string, lang string) bool {
	code := strings.ToLower(strings.TrimSpace(lang))
	for _, a := range allowed {
		if a == code {
			return true
		}
	}
	return false
}

// MaxDurationMinutes is the effective clip cap in minutes:
// DefaultMaxDurationMin when MaxDurationMin is unset.
func (c Config) MaxDurationMinutes() int {
	if c.MaxDurationMin <= 0 {
		return DefaultMaxDurationMin
	}
	return c.MaxDurationMin
}

func (c Config) maxDuration() time.Duration {
	return time.Duration(c.MaxDurationMinutes()) * time.Minute
}

// Transcriber is the engine as the worker uses it.
type Transcriber interface {
	Ping(ctx context.Context) error
	Transcribe(ctx context.Context, audio io.Reader, filename, model, language string, words, speechFilter bool) (Result, error)
}

// MediaInfo is what a probe learns about one file before transcription.
type MediaInfo struct {
	// DurationSeconds is the clip's length; 0 when ffprobe could not tell.
	DurationSeconds float64
	// HasAudio is whether the file carries an audio stream.
	HasAudio bool
}

// MediaProbe reads duration and audio-stream presence (ffprobe in
// production). It runs outside any transaction.
type MediaProbe interface {
	Probe(ctx context.Context, path string) (MediaInfo, error)
}

// AudioExtractor decodes one media file to a mono 16 kHz WAV and returns
// the temporary file's path. The caller removes it.
type AudioExtractor interface {
	ExtractAudio(ctx context.Context, path string) (string, error)
}

// Worker transcribes masters and exports in the background. Create with
// NewWorker, then Start; Wait joins it on shutdown.
type Worker struct {
	db        *db.DB
	guard     *storage.Guard
	media     MediaProbe
	audio     AudioExtractor
	cfg       func() Config
	engine    func(Config) Transcriber
	log       *slog.Logger
	notify    func()
	batchSize int
	// probeTimeout and audioFloor bound the ffprobe and ffmpeg calls.
	probeTimeout time.Duration
	audioFloor   time.Duration
	pool         *workers.Pool[int64]
	pooled       bool // pool running (Start); otherwise Run processes inline

	kick      chan struct{}
	startOnce sync.Once
	wg        sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithNotify sets the callback run after a node's transcript changed
// (normally sse.Hub.Broadcast).
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

// WithTranscriber overrides how a Transcriber is built from the config
// (tests).
func WithTranscriber(fn func(Config) Transcriber) Option {
	return func(w *Worker) { w.engine = fn }
}

// WithMediaProbe overrides duration/audio-stream probing (tests).
func WithMediaProbe(p MediaProbe) Option { return func(w *Worker) { w.media = p } }

// WithAudioExtractor overrides audio extraction (tests).
func WithAudioExtractor(a AudioExtractor) Option { return func(w *Worker) { w.audio = a } }

// WithMediaTimeouts overrides the ffprobe budget and the audio extraction
// floor (tests).
func WithMediaTimeouts(probeTimeout, audioFloor time.Duration) Option {
	return func(w *Worker) { w.probeTimeout, w.audioFloor = probeTimeout, audioFloor }
}

// WithBatchSize overrides DefaultBatchSize.
func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batchSize = n
		}
	}
}

// NewWorker creates the worker. concurrency is how many assets are decoded
// and transcribed at once (transcribe.concurrency, applied at restart).
func NewWorker(database *db.DB, guard *storage.Guard, prober *probe.Prober,
	cfg func() Config, concurrency int, log *slog.Logger, opts ...Option,
) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if concurrency < 1 {
		concurrency = 1
	}
	w := &Worker{
		db:           database,
		guard:        guard,
		media:        probeMedia{prober: prober},
		audio:        probeAudio{prober: prober, dir: probe.DefaultAudioTempDir},
		cfg:          cfg,
		engine:       func(c Config) Transcriber { return New(c.URL) },
		log:          log,
		notify:       func() {},
		batchSize:    DefaultBatchSize,
		probeTimeout: probe.ProbeTimeout,
		audioFloor:   audioExtractFloor,
		pool:         workers.New[int64](concurrency, 2*concurrency),
		kick:         make(chan struct{}, 1),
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
		w.removeStaleScratch()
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
		if _, err := w.Run(ctx); err != nil && ctx.Err() == nil {
			if errors.Is(err, ErrUnavailable) {
				w.log.Debug("transcribe: engine unavailable", "err", err)
			} else {
				w.log.Warn("transcribe: pass failed", "err", err)
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.kick:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// Stats summarises a Run.
type Stats struct {
	Done, Skipped, Failed int
}

func (w *Worker) fingerprint(cfg Config) string {
	hasFFProbe := true
	if t, ok := w.media.(interface{ HasFFProbe() bool }); ok {
		hasFFProbe = t.HasFFProbe()
	}
	hasFFmpeg := true
	if t, ok := w.audio.(interface{ HasFFmpeg() bool }); ok {
		hasFFmpeg = t.HasFFmpeg()
	}
	return db.DigestFingerprint(
		strings.TrimSpace(cfg.URL),
		strings.TrimSpace(cfg.Model),
		strconv.FormatBool(hasFFProbe),
		strconv.FormatBool(hasFFmpeg),
	)
}

// Run transcribes every current candidate once. It returns ErrUnavailable
// (and records nothing for the affected node) when the engine is down.
func (w *Worker) Run(ctx context.Context) (Stats, error) {
	var stats Stats
	cfg := w.cfg()
	if !cfg.Usable() || w.db == nil {
		return stats, nil
	}
	requeued, err := db.SyncWorkerFingerprint(ctx, w.db, db.WorkerTranscription, w.fingerprint(cfg), db.FailedScope{
		TranscribeModel: cfg.Model,
		TranscribeExts:  CandidateExtensionsJSON(),
	})
	if err != nil {
		return stats, err
	}
	if requeued > 0 {
		w.log.Info("transcribe: re-queued failed items after config change", "count", requeued)
		w.notify()
	}
	eng := w.engine(cfg)
	if err := eng.Ping(ctx); err != nil {
		return stats, err
	}
	var after int64
	for {
		rows, err := w.db.Reader.ListTranscribeScanCandidates(ctx, sqlcgen.ListTranscribeScanCandidatesParams{
			AfterID: after, Model: cfg.Model, Lim: int64(w.batchSize),
			Exts: CandidateExtensionsJSON(), MaxAttempts: MaxAttempts,
			MaxDuration: int64(cfg.MaxDurationMinutes()), Words: boolInt(cfg.WordTimestamps),
			FilterVersion: FilterVersion, AllowedLangs: cfg.AllowedLanguagesJSON(),
		})
		if err != nil {
			return stats, fmt.Errorf("list transcription candidates: %w", err)
		}
		if len(rows) == 0 {
			return stats, nil
		}
		var (
			mu       sync.Mutex
			wg       sync.WaitGroup
			firstErr error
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
			if now := w.cfg(); !now.Usable() || now.URL != cfg.URL || now.Model != cfg.Model || now.SpeechFilter != cfg.SpeechFilter ||
				now.Language != cfg.Language || now.AllowedLanguagesJSON() != cfg.AllowedLanguagesJSON() {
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
		if now := w.cfg(); !now.Usable() || now.URL != cfg.URL || now.Model != cfg.Model || now.SpeechFilter != cfg.SpeechFilter ||
			now.Language != cfg.Language || now.AllowedLanguagesJSON() != cfg.AllowedLanguagesJSON() {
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

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

type scanResult struct {
	state    string
	reason   string
	language string
	segments []Segment
	words    []Word
	// wordsRequested is whether the engine was asked for words in this run
	// (recorded even when none came back, so the run is not repeated).
	wordsRequested bool
	// maxDurationMin is the cap that skipped the clip for length (0 when the
	// outcome was not a length skip), so raising the live setting can
	// re-queue it.
	maxDurationMin int64
}

// process transcribes one node: probing, ffmpeg and the HTTP call run with
// no transaction open (all three can block for a long time), then one short
// writer transaction records the outcome. An unavailable engine returns
// ErrUnavailable and records nothing, so the node is retried once the
// engine is back.
func (w *Worker) process(ctx context.Context, eng Transcriber, cfg Config, row sqlcgen.ListTranscribeScanCandidatesRow) (string, error) {
	res, err := w.scan(ctx, eng, cfg, row)
	if err != nil {
		return "", err
	}
	attempts := int64(0)
	if res.state == "FAILED" {
		attempts = row.Attempts + 1
	}
	replaced := res.state == "DONE" || res.state == "SKIPPED"
	err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Completed and skipped scans replace the old transcript.
		// A failure preserves the previous segments and words.
		if replaced {
			if err := q.DeleteTranscriptSegments(ctx, row.ID); err != nil {
				return err
			}
			// Words belong to the segments of the same run: replace them in
			// this transaction (an older run's words never outlive its
			// segments), and write none unless this run asked.
			if err := q.DeleteTranscriptWords(ctx, row.ID); err != nil {
				return err
			}
			for _, wd := range res.words {
				if err := q.InsertTranscriptWord(ctx, sqlcgen.InsertTranscriptWordParams{
					NodeID: row.ID, StartMs: wd.StartMs, EndMs: wd.EndMs, Word: wd.Word,
				}); err != nil {
					return err
				}
			}
			for _, seg := range res.segments {
				if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
					NodeID: row.ID, StartMs: seg.StartMs, EndMs: seg.EndMs, Text: seg.Text,
				}); err != nil {
					return err
				}
			}
		}
		// The transcripts triggers rebuild the node's spoken-word FTS row
		// from its segments, so this upsert must follow the segment writes.
		if err := q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: row.ID, Language: res.language, Model: cfg.Model, Stamp: row.Stamp,
			State: res.state, Error: res.reason, Attempts: attempts,
			MaxDurationMin: res.maxDurationMin,
			WordsRequested: boolInt(res.state == "DONE" && res.wordsRequested),
			WordsReturned:  boolInt(res.state == "DONE" && len(res.words) > 0),
			FilterVersion:  FilterVersion,
		}); err != nil {
			return err
		}
		if res.state == "SKIPPED" {
			// The upsert trigger creates an empty FTS row. A skipped
			// transcript has nothing to index.
			return q.DeleteTranscriptFTS(ctx, row.ID)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("node %d: save transcript: %w", row.ID, err)
	}
	if replaced {
		w.notify()
	}
	return res.state, nil
}

// scan probes, extracts and transcribes one node with no transaction open.
func (w *Worker) scan(ctx context.Context, eng Transcriber, cfg Config, row sqlcgen.ListTranscribeScanCandidatesRow) (scanResult, error) {
	// The source must resolve inside a configured storage location; ffmpeg
	// only ever reads it.
	if w.guard != nil {
		f, err := w.guard.OpenRead(row.FilePath)
		if err != nil {
			return scanResult{state: "FAILED", reason: "open: " + err.Error()}, nil
		}
		_ = f.Close()
	}
	pctx, pcancel := context.WithTimeout(ctx, w.probeTimeout)
	info, err := w.media.Probe(pctx, row.FilePath)
	probeTimedOut := errors.Is(pctx.Err(), context.DeadlineExceeded)
	pcancel()
	if err != nil {
		if ctx.Err() != nil {
			return scanResult{}, ctx.Err()
		}
		if probeTimedOut {
			return scanResult{state: "FAILED", reason: fmt.Sprintf("probe: timed out after %s", w.probeTimeout)}, nil
		}
		if errors.Is(err, probe.ErrToolUnavailable) {
			return scanResult{state: "FAILED", reason: "ffprobe is not installed"}, nil
		}
		return scanResult{state: "FAILED", reason: "probe: " + err.Error()}, nil
	}
	if !info.HasAudio {
		return scanResult{state: "SKIPPED", reason: "no audio stream"}, nil
	}
	if d := cfg.maxDuration(); info.DurationSeconds > d.Seconds() {
		return scanResult{
			state:          "SKIPPED",
			reason:         fmt.Sprintf("longer than %d minutes", int(d.Minutes())),
			maxDurationMin: int64(cfg.MaxDurationMinutes()),
		}, nil
	}
	clip := time.Duration(info.DurationSeconds * float64(time.Second))
	limit := audioExtractTimeout(w.audioFloor, clip)
	actx, acancel := context.WithTimeout(ctx, limit)
	audioPath, err := w.audio.ExtractAudio(actx, row.FilePath)
	extractTimedOut := errors.Is(actx.Err(), context.DeadlineExceeded)
	acancel()
	if err != nil {
		if ctx.Err() != nil {
			return scanResult{}, ctx.Err()
		}
		if extractTimedOut {
			return scanResult{state: "FAILED", reason: fmt.Sprintf("extract audio: timed out after %s", limit)}, nil
		}
		if errors.Is(err, probe.ErrToolUnavailable) {
			return scanResult{state: "FAILED", reason: "ffmpeg is not installed"}, nil
		}
		return scanResult{state: "FAILED", reason: "extract audio: " + err.Error()}, nil
	}
	defer func() {
		if err := os.Remove(audioPath); err != nil && !os.IsNotExist(err) {
			w.log.Warn("transcribe: remove temporary audio", "path", audioPath, "err", err)
		}
	}()

	f, err := os.Open(audioPath)
	if err != nil {
		return scanResult{state: "FAILED", reason: "open audio: " + err.Error()}, nil
	}
	defer func() { _ = f.Close() }()
	// Bound the HTTP call relative to the clip (upload, decode and CPU
	// transcription), not with a fixed timeout that a long-but-allowed clip
	// could never meet.
	tctx, cancel := context.WithTimeout(ctx, transcribeTimeout(clip))
	res, err := transcribeWithFallback(tctx, eng, f, audioPath, cfg, cfg.languageHint())
	cancel()
	if ctx.Err() != nil {
		return scanResult{}, ctx.Err()
	}
	if err != nil {
		return w.transcribeFailed(ctx, eng, row.ID, err)
	}
	language := strings.ToLower(strings.TrimSpace(res.Language))
	if allowed := cfg.allowedLanguages(); len(allowed) > 0 && language != "" && !containsLanguage(allowed, language) {
		mainLang := allowed[0]
		f2, openErr := os.Open(audioPath)
		if openErr != nil {
			return scanResult{state: "FAILED", reason: "open audio: " + openErr.Error()}, nil
		}
		// Give the second transcription its own full HTTP deadline so a slow
		// first call cannot starve it.
		tctx2, cancel2 := context.WithTimeout(ctx, transcribeTimeout(clip))
		res2, err2 := transcribeWithFallback(tctx2, eng, f2, audioPath, cfg, mainLang)
		cancel2()
		_ = f2.Close()
		if ctx.Err() != nil {
			return scanResult{}, ctx.Err()
		}
		if err2 != nil {
			return w.transcribeFailed(ctx, eng, row.ID, err2)
		}
		res = res2
		language = strings.ToLower(strings.TrimSpace(res.Language))
		if language == "" || !containsLanguage(allowed, language) {
			language = mainLang
		}
	}
	if language == "" {
		language = strings.ToLower(strings.TrimSpace(cfg.languageHint()))
	}
	var words []Word
	if cfg.WordTimestamps {
		words = res.Words
	}
	segments, words := filterSpeech(res.Segments, words)
	if len(segments) == 0 {
		return scanResult{state: "SKIPPED", reason: "no speech detected", language: language}, nil
	}
	return scanResult{
		state: "DONE", language: language, segments: segments,
		words: words, wordsRequested: cfg.WordTimestamps,
	}, nil
}

// transcribeFailed decides what a failed engine call means. A timeout or 5xx
// (ErrUnavailable) from an engine that fails its health check too is an
// outage: the error is returned and nothing is recorded. From an engine that
// still answers, the failure belongs to this file and is recorded as FAILED,
// so MaxAttempts applies. That reason is fixed text, because the error names
// the engine URL and non-admins can read reasons; the log keeps it.
func (w *Worker) transcribeFailed(ctx context.Context, eng Transcriber, nodeID int64, err error) (scanResult, error) {
	reason := "transcribe: " + err.Error()
	if errors.Is(err, ErrUnavailable) {
		if eng.Ping(ctx) != nil {
			return scanResult{}, err
		}
		w.log.Warn("transcribe: engine failed on this file", "node", nodeID, "err", err)
		reason = "transcribe: engine timed out or returned a server error"
	}
	return scanResult{state: "FAILED", reason: reason}, nil
}

// transcribeWithFallback removes optional request fields in order when an
// engine refuses them. The run still counts as having asked for word times.
func transcribeWithFallback(ctx context.Context, eng Transcriber, audio io.Reader, path string, cfg Config, language string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	filename := filepath.Base(path)
	res, err := eng.Transcribe(ctx, audio, filename, cfg.Model, language, cfg.WordTimestamps, cfg.SpeechFilter)
	retry := func(words bool) {
		if err == nil || errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
			return
		}
		// The previous request may still be streaming its body. A fresh
		// descriptor lets the retry read all the audio independently.
		f, openErr := os.Open(path)
		if openErr != nil {
			return
		}
		defer func() { _ = f.Close() }()
		if ctx.Err() == nil {
			res, err = eng.Transcribe(ctx, f, filename, cfg.Model, language, words, false)
		}
	}
	if cfg.SpeechFilter {
		retry(cfg.WordTimestamps)
	}
	if cfg.WordTimestamps {
		retry(false)
	}
	return res, err
}

// probeMedia is the production MediaProbe.
type probeMedia struct {
	prober *probe.Prober
}

func (p probeMedia) HasFFProbe() bool {
	return p.prober != nil && p.prober.HasFFProbe()
}

func (p probeMedia) Probe(ctx context.Context, path string) (MediaInfo, error) {
	if p.prober == nil {
		return MediaInfo{}, fmt.Errorf("%w: ffprobe", probe.ErrToolUnavailable)
	}
	res, err := p.prober.FFProbe(ctx, path)
	if err != nil {
		return MediaInfo{}, err
	}
	info := MediaInfo{HasAudio: res.AudioCodec != ""}
	if res.DurationSeconds != nil {
		info.DurationSeconds = *res.DurationSeconds
	}
	return info, nil
}

// probeAudio is the production AudioExtractor: ffmpeg through probe, into
// the /data volume's temp directory.
type probeAudio struct {
	prober *probe.Prober
	dir    string
}

func (p probeAudio) HasFFmpeg() bool {
	return p.prober != nil && p.prober.HasFFmpeg()
}

func (p probeAudio) ExtractAudio(ctx context.Context, path string) (string, error) {
	if p.prober == nil {
		return "", fmt.Errorf("%w: ffmpeg", probe.ErrToolUnavailable)
	}
	return p.prober.ExtractAudio(ctx, path, p.dir)
}
