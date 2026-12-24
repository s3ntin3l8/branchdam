// Package summarize is the opt-in background worker that writes an LLM
// summary and chapters for DONE transcripts with enough speech (docs/llm.md).
// It follows the transcription worker: live config, bounded retries per
// transcript stamp and model, one short writer transaction per node, and
// nothing written to media files.
//
// Nothing is sent and nothing is written unless llm.enabled and
// llm.summaries.enabled are both on; the worker re-reads that before every
// chat call. The request carries only the transcript's segment text with
// their start times and the file name (never the path), per decision 3 of
// docs/llm.md. Chapter times are never trusted from the model: a chapter
// whose startMs is not a segment start of the transcript is dropped.
package summarize

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/llm"
	"github.com/s3ntin3l8/branchdam/internal/secrets"
)

// DefaultInterval is the idle wait between passes (and the retry wait
// while the endpoint is down).
const DefaultInterval = 5 * time.Minute

// DefaultBatchSize is how many candidates one pass reads at a time.
const DefaultBatchSize = 8

// MaxAttempts is the retry bound for FAILED runs of the same transcript
// stamp and model. The candidate queries take it as a parameter so the
// status backlog and the worker cannot drift.
const MaxAttempts = 3

// ChunkChars is the fixed character budget of one request's transcript
// lines. A longer transcript is summarised per chunk, then the chunk
// summaries are combined in one more call.
const ChunkChars = 12000

// Output caps: the model's reply is untrusted input.
const (
	maxSummaryChars = 4000
	maxTitleChars   = 120
	maxChapters     = 50
)

// MaxReplyTokens caps the length of every chunk and combine answer. A reply
// is one JSON object: a summary of at most maxSummaryChars (4000 chars, about
// 1000-1500 tokens, more for non-Latin text) plus maxChapters (50) chapters,
// each a startMs and a title of at most maxTitleChars (120 chars, about 40
// tokens) with JSON syntax, about 50 x 55 = 2750 tokens. 4096 covers both
// at once with margin; an answer beyond it is a model that failed to stop.
const MaxReplyTokens = 4096

// Chatter is the LLM endpoint as the worker uses it.
type Chatter interface {
	Ping(ctx context.Context) error
	Chat(ctx context.Context, model string, messages []llm.Message, maxTokens int) (string, error)
}

// Chapter is one chapter of a summary: a title at a segment start.
type Chapter struct {
	StartMs int64  `json:"startMs"`
	Title   string `json:"title"`
}

// Worker summarises transcripts in the background. Create with NewWorker,
// then Start; Wait joins it on shutdown.
type Worker struct {
	db        *db.DB
	cfg       func() llm.Config
	chatter   func(llm.Config) Chatter
	box       *secrets.Box
	log       *slog.Logger
	notify    func()
	batchSize int

	kick      chan struct{}
	startOnce sync.Once
	wg        sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithNotify sets the callback run after a node's summary changed
// (normally sse.Hub.Broadcast).
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

// WithChatter overrides how a Chatter is built from the config (tests).
func WithChatter(fn func(llm.Config) Chatter) Option {
	return func(w *Worker) { w.chatter = fn }
}

// WithBatchSize overrides DefaultBatchSize.
func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batchSize = n
		}
	}
}

// WithSecretBox sets the Box used to HMAC-fingerprint the API key without
// storing or logging it.
func WithSecretBox(box *secrets.Box) Option {
	return func(w *Worker) { w.box = box }
}

// NewWorker creates the worker. cfg is read live before every pass, node
// and chat call, so a settings change needs no restart.
func NewWorker(database *db.DB, cfg func() llm.Config, log *slog.Logger, opts ...Option) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Worker{
		db:        database,
		cfg:       cfg,
		chatter:   func(c llm.Config) Chatter { return llm.New(c.BaseURL, c.APIKey) },
		log:       log,
		notify:    func() {},
		batchSize: DefaultBatchSize,
		kick:      make(chan struct{}, 1),
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Start runs the pass loop; a second call is a no-op. A ctx already
// cancelled (shutdown under way) starts nothing.
func (w *Worker) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	w.startOnce.Do(func() {
		if ctx.Err() != nil {
			return
		}
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.loop(ctx, interval)
		}()
	})
}

// Wait joins the pass loop. Call after cancelling the Start context, before
// the database closes.
func (w *Worker) Wait() { w.wg.Wait() }

// Kick asks for a pass soon (a setting changed, a summary was re-queued).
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
		if _, err := w.Run(ctx); err != nil && ctx.Err() == nil {
			if errors.Is(err, llm.ErrUnavailable) {
				w.log.Debug("summarize: llm endpoint unavailable", "err", err)
			} else {
				w.log.Warn("summarize: pass failed", "err", err)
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
	Done, Failed int
}

// errConfigChanged stops a pass when the live config no longer matches the
// one the pass started with (switched off, or another endpoint or model).
var errConfigChanged = errors.New("llm config changed")

func (w *Worker) fingerprint(cfg llm.Config) string {
	keyState := "none"
	if cfg.APIKey != "" {
		if w.box != nil {
			keyState = "hmac:" + w.box.HMAC(cfg.APIKey)
		} else {
			keyState = "set"
		}
	}
	return db.DigestFingerprint(
		strings.TrimSpace(cfg.BaseURL),
		strings.TrimSpace(cfg.Model),
		keyState,
	)
}

// Run summarises every current candidate once. It returns ErrUnavailable
// (and records nothing for the affected node) when the endpoint is down.
func (w *Worker) Run(ctx context.Context) (Stats, error) {
	var stats Stats
	cfg := w.cfg()
	if !cfg.SummariesUsable() || w.db == nil {
		return stats, nil
	}
	requeued, err := db.SyncWorkerFingerprint(ctx, w.db, db.WorkerSummaries, w.fingerprint(cfg), db.FailedScope{
		SummaryModel: cfg.Model,
	})
	if err != nil {
		return stats, err
	}
	if requeued > 0 {
		w.log.Info("summarize: re-queued failed items after config change", "count", requeued)
		w.notify()
	}
	chat := w.chatter(cfg)
	// Legacy checks and skipped transcripts can be processed without the LLM.
	ping := sync.OnceValue(func() error {
		if !sameEndpoint(cfg, w.cfg()) {
			return errConfigChanged
		}
		return chat.Ping(ctx)
	})
	var after int64
	for {
		rows, err := w.db.Reader.ListSummaryCandidates(ctx, sqlcgen.ListSummaryCandidatesParams{
			AfterID: after, Model: cfg.Model, MaxAttempts: MaxAttempts, Lim: int64(w.batchSize),
		})
		if err != nil {
			return stats, fmt.Errorf("list summary candidates: %w", err)
		}
		if len(rows) == 0 {
			return stats, nil
		}
		configStop, err := w.runBatch(ctx, chat, ping, cfg, rows, &stats)
		if err != nil {
			return stats, err
		}
		if configStop {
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

// runBatch processes one batch of candidates, up to cfg.SummaryConcurrency
// transcripts at once (the chunks of one transcript stay sequential inside
// process). The first stop reason ends the batch: no new candidate starts and
// the ones in flight are cancelled. errConfigChanged stops the pass quietly:
// configStop is true and Run returns without listing another batch; any other
// error is returned. With concurrency 1 the candidates run
// one after another, exactly as before.
func (w *Worker) runBatch(ctx context.Context, chat Chatter, ping func() error, cfg llm.Config, rows []sqlcgen.ListSummaryCandidatesRow, stats *Stats) (configStop bool, err error) {
	conc := cfg.SummaryConcurrency
	if conc < 1 {
		conc = 1
	}
	if conc > 8 {
		conc = 8
	}
	bctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu       sync.Mutex
		stopped  bool
		cfgStop  bool
		firstErr error
		wg       sync.WaitGroup
	)
	sem := make(chan struct{}, conc)
dispatch:
	for _, row := range rows {
		select {
		case sem <- struct{}{}:
		case <-bctx.Done():
			break dispatch
		}
		mu.Lock()
		halt := stopped
		mu.Unlock()
		if halt {
			<-sem
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			outcome, err := w.process(bctx, chat, ping, cfg, row)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if !stopped {
					stopped = true
					if errors.Is(err, errConfigChanged) {
						cfgStop = true
					} else {
						firstErr = err
					}
					cancel()
				}
				return
			}
			switch outcome {
			case "DONE":
				stats.Done++
			case "FAILED":
				stats.Failed++
			}
		}()
	}
	wg.Wait()
	return cfgStop, firstErr
}

// sameEndpoint reports whether the live config still allows summaries and
// still names the endpoint, key and model the pass started with.
func sameEndpoint(a, b llm.Config) bool {
	return b.SummariesUsable() && a.BaseURL == b.BaseURL && a.Model == b.Model && a.APIKey == b.APIKey
}

type result struct {
	state    string
	reason   string
	summary  string
	chapters []Chapter
}

// process summarises one node: the LLM calls run with no transaction open,
// then one short writer transaction records the outcome. An unavailable
// endpoint returns ErrUnavailable and records nothing.
func (w *Worker) process(ctx context.Context, chat Chatter, ping func() error, cfg llm.Config, row sqlcgen.ListSummaryCandidatesRow) (string, error) {
	segs, err := w.db.Reader.ListTranscriptSegments(ctx, row.ID)
	if err != nil {
		return "", fmt.Errorf("node %d: read segments: %w", row.ID, err)
	}
	short := tooLittleSpeech(segs)
	checkOnly := !short && row.CheckOnly != 0
	var res result
	switch {
	case short:
		res = result{state: "SKIPPED", reason: "too little speech"}
	case !checkOnly:
		if err := ping(); err != nil {
			return "", err
		}
		res, err = w.summarize(ctx, chat, cfg, row, segs)
		if err != nil {
			return "", err
		}
	}
	attempts := int64(0)
	if res.state == "FAILED" {
		attempts = row.Attempts + 1
	}
	chapters := res.chapters
	if chapters == nil {
		chapters = []Chapter{}
	}
	chaptersJSON, err := json.Marshal(chapters)
	if err != nil {
		return "", err
	}
	// Nothing is written once either switch went off (or the endpoint
	// changed) during the call.
	if !sameEndpoint(cfg, w.cfg()) {
		return "", errConfigChanged
	}
	saved := false
	err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// The transcript may have changed during the LLM call: a summary of
		// the old words must not be stored under the new transcript.
		cur, err := q.GetTranscriptStamp(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if cur.Stamp != row.Stamp || cur.State != "DONE" {
			return nil
		}
		if checkOnly {
			return q.MarkTranscriptSummarySpeechChecked(ctx, sqlcgen.MarkTranscriptSummarySpeechCheckedParams{
				NodeID: row.ID, Stamp: row.Stamp, Model: cfg.Model,
			})
		}
		// The upsert itself refuses to replace a DELETED tombstone of
		// this stamp: a removal during the call wins.
		n, err := q.UpsertTranscriptSummary(ctx, sqlcgen.UpsertTranscriptSummaryParams{
			NodeID: row.ID, Summary: res.summary, Chapters: string(chaptersJSON),
			Model: cfg.Model, Stamp: row.Stamp, State: res.state, Error: res.reason, Attempts: attempts, SpeechChecked: 1,
		})
		saved = n > 0
		return err
	})
	if err != nil {
		return "", fmt.Errorf("node %d: save summary: %w", row.ID, err)
	}
	if saved && (res.state == "DONE" || res.state == "SKIPPED") {
		w.notify()
	}
	return res.state, nil
}

// chat makes one call after re-checking the live config, so nothing is sent
// once either switch is off or the endpoint changed.
func (w *Worker) chat(ctx context.Context, chat Chatter, cfg llm.Config, messages []llm.Message) (string, error) {
	if !sameEndpoint(cfg, w.cfg()) {
		return "", errConfigChanged
	}
	return chat.Chat(ctx, cfg.Model, messages, MaxReplyTokens)
}

// classify decides what a failed chat call means. A switched-off config, a
// cancelled context, an endpoint that is busy (llm.ErrBusy: a 503 with
// Retry-After, a model being swapped) or one that rejects this server
// (redirect, 401, 403, 404, 429: llm.ErrRejected) aborts the pass and records nothing, so a
// bad key or a rate limit never burns a transcript's retries. Any other
// unavailable answer (transport error, timeout, 5xx) aborts it too, but only
// while the endpoint also fails its health check: when the health check
// passes, the failure belongs to this transcript (a timeout on a long
// prompt, a 500 on context overflow) and is recorded as FAILED, so one bad
// transcript cannot stall every node after it. A truncated answer
// (llm.ErrTruncated) is this node's FAILED without a health check. A plain error is always this
// node's FAILED.
func (w *Worker) classify(ctx context.Context, chat Chatter, err error) (result, error) {
	if errors.Is(err, llm.ErrBusy) && ctx.Err() == nil {
		// "Failed to load model" can be permanent (a model that never
		// fits); the pass then stops at its first candidate every time, so
		// say so once per pass where an operator sees it.
		w.log.Warn("summarize: endpoint busy or model not loaded; nothing recorded, retrying next pass", "err", err)
	}
	if errors.Is(err, errConfigChanged) || errors.Is(err, llm.ErrRejected) || errors.Is(err, llm.ErrBusy) || ctx.Err() != nil {
		return result{}, err
	}
	if errors.Is(err, llm.ErrTruncated) {
		// The endpoint answered, so no health check: this transcript's
		// answer ran past the cap.
		return result{state: "FAILED", reason: fmt.Sprintf("answer exceeded %d tokens", MaxReplyTokens)}, nil
	}
	if errors.Is(err, llm.ErrUnavailable) {
		if perr := chat.Ping(ctx); perr != nil {
			return result{}, err
		}
	}
	return result{state: "FAILED", reason: "chat: " + err.Error()}, nil
}

type chunkReply struct {
	Summary  string `json:"summary"`
	Chapters []struct {
		StartMs json.RawMessage `json:"startMs"`
		Title   string          `json:"title"`
	} `json:"chapters"`
}

func (w *Worker) summarize(ctx context.Context, chat Chatter, cfg llm.Config, row sqlcgen.ListSummaryCandidatesRow, segs []sqlcgen.ListTranscriptSegmentsRow) (result, error) {
	lang := languageName(row.Language)
	chunks := Chunks(segs, ChunkChars)
	starts := make(map[int64]bool, len(segs))
	for _, s := range segs {
		starts[s.StartMs] = true
	}
	var (
		summaries []string
		raw       []Chapter
	)
	for i, chunk := range chunks {
		content, err := w.chat(ctx, chat, cfg, ChunkMessages(row.FileName, lang, chunk, i, len(chunks)))
		if err != nil {
			return w.classify(ctx, chat, err)
		}
		var reply chunkReply
		if err := llm.DecodeJSON(content, &reply); err != nil {
			return result{state: "FAILED", reason: err.Error()}, nil //nolint:nilerr // recorded as a FAILED result
		}
		s := strings.TrimSpace(reply.Summary)
		if s == "" {
			// A chunk without a summary would leave the combined summary
			// covering only part of the recording; fail the whole run.
			if len(chunks) == 1 {
				return result{state: "FAILED", reason: "reply has no summary"}, nil
			}
			return result{state: "FAILED", reason: fmt.Sprintf("chunk %d/%d has no summary", i+1, len(chunks))}, nil
		}
		summaries = append(summaries, s)
		for _, c := range reply.Chapters {
			ms, ok := integerMs(c.StartMs)
			if !ok {
				continue
			}
			raw = append(raw, Chapter{StartMs: ms, Title: c.Title})
		}
	}
	summary := summaries[0]
	if len(summaries) > 1 {
		content, err := w.chat(ctx, chat, cfg, CombineMessages(row.FileName, lang, summaries))
		if err != nil {
			return w.classify(ctx, chat, err)
		}
		var reply chunkReply
		if err := llm.DecodeJSON(content, &reply); err != nil {
			return result{state: "FAILED", reason: err.Error()}, nil //nolint:nilerr // recorded as a FAILED result
		}
		summary = strings.TrimSpace(reply.Summary)
		if summary == "" {
			return result{state: "FAILED", reason: "reply has no summary"}, nil
		}
	}
	return result{state: "DONE", summary: clip(summary, maxSummaryChars), chapters: ValidChapters(raw, starts)}, nil
}

// ValidChapters keeps the chapters whose startMs equals a segment start of
// the transcript and whose title is not empty, one per start, in time
// order, capped in number and title length.
func ValidChapters(in []Chapter, starts map[int64]bool) []Chapter {
	seen := map[int64]bool{}
	out := make([]Chapter, 0, len(in))
	for _, c := range in {
		title := strings.Join(strings.Fields(c.Title), " ")
		if !starts[c.StartMs] || seen[c.StartMs] || title == "" {
			continue
		}
		seen[c.StartMs] = true
		out = append(out, Chapter{StartMs: c.StartMs, Title: clip(title, maxTitleChars)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartMs < out[j].StartMs })
	if len(out) > maxChapters {
		out = out[:maxChapters]
	}
	return out
}

// Chunks splits the transcript into "[startMs] text" lines grouped under
// budget characters per chunk. A single line longer than the budget is a
// chunk of its own.
func Chunks(segs []sqlcgen.ListTranscriptSegmentsRow, budget int) []string {
	var (
		out []string
		b   strings.Builder
	)
	for _, s := range segs {
		line := "[" + strconv.FormatInt(s.StartMs, 10) + "] " + strings.Join(strings.Fields(s.Text), " ") + "\n"
		if b.Len() > 0 && b.Len()+len(line) > budget {
			out = append(out, b.String())
			b.Reset()
		}
		b.WriteString(line)
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// integerMs reads a chapter startMs: only a plain JSON integer counts;
// strings, fractions and anything else drop the chapter.
func integerMs(raw json.RawMessage) (int64, bool) {
	ms, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return ms, err == nil && ms >= 0
}

// languageName picks the summary language from the transcript's: German for
// a German transcript, English otherwise.
func languageName(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if l == "de" || strings.HasPrefix(l, "de-") || l == "german" || l == "deutsch" {
		return "German"
	}
	return "English"
}

// ChunkMessages is the request for one chunk. It carries only the file
// name, the summary language and the chunk's "[startMs] text" lines.
func ChunkMessages(fileName, language, chunk string, index, total int) []llm.Message {
	system := "You summarise spoken-word transcripts of a person's own video and audio recordings. " +
		"Reply with exactly one JSON object and nothing else, in this shape: " +
		`{"summary": "<a few sentences>", "chapters": [{"startMs": <integer>, "title": "<short title>"}]}. ` +
		"Write the summary and the chapter titles in " + language + ". " +
		"Each transcript line starts with its start time in milliseconds in square brackets. " +
		"Every chapter startMs must be copied exactly from the start of one of those lines. " +
		"Use few chapters, only where the topic changes. Do not invent facts that are not in the transcript."
	var user strings.Builder
	fmt.Fprintf(&user, "File name: %s\n", fileName)
	if total > 1 {
		fmt.Fprintf(&user, "This is part %d of %d of the transcript; summarise this part only.\n", index+1, total)
	}
	user.WriteString("Transcript:\n")
	user.WriteString(chunk)
	return []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: user.String()}}
}

// CombineMessages is the request that merges the chunk summaries into one.
func CombineMessages(fileName, language string, summaries []string) []llm.Message {
	system := "You combine partial summaries of one recording's transcript into a single summary of a few sentences. " +
		`Reply with exactly one JSON object and nothing else: {"summary": "<the combined summary>"}. ` +
		"Write it in " + language + ". Do not invent facts that are not in the partial summaries."
	var user strings.Builder
	fmt.Fprintf(&user, "File name: %s\n", fileName)
	for i, s := range summaries {
		fmt.Fprintf(&user, "Part %d: %s\n", i+1, s)
	}
	return []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: user.String()}}
}

// clip shortens s to at most n runes.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n])) + "…"
}
