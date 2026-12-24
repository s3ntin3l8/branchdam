package smartsearch

import (
	"bufio"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Tag-rule suggestions (docs/smart-search.md "Tag rule suggestions"): an
// admin-triggered job scores a built-in vocabulary of short concepts
// against the index and proposes the prompts that match a useful share of
// the library, so an admin need not guess which concepts occur. Prompts are
// encoded with no transaction open (each once per model, kept for the next
// run); the result replaces tag_rule_suggestions in one short transaction.
// The job is a scan_jobs row of kind SuggestJobKind, so it shows in the
// jobs list.

// SuggestJobKind is the scan_jobs.kind of a suggestion job.
const SuggestJobKind = "TAG_SUGGESTIONS"

// DefaultRuleThreshold is the threshold a suggestion is counted at and an
// accepted suggestion's rule starts with (the web editor's default too).
const DefaultRuleThreshold = 0.24

// The band of the library a suggestion must match, as a fraction of the
// indexed nodes: SuggestMinPerMille/1000 to SuggestMaxPercent/100.
const (
	SuggestMinPerMille = 5  // 0.5%
	SuggestMaxPercent  = 30 // 30%
)

// SuggestSamples is how many best-scoring node ids a suggestion carries.
const SuggestSamples = 5

var (
	// ErrSuggestRunning is returned when a suggestion job is already running.
	ErrSuggestRunning = errors.New("smartsearch: a tag suggestion job is already running")
	// ErrSuggestOff is returned when smart search is off or the worker is
	// not running (not started, or shutting down).
	ErrSuggestOff = errors.New("smartsearch: smart search is not running")
)

//go:embed vocabulary.txt
var vocabularyFile string

// VocabEntry is one built-in concept: an English CLIP prompt and the German
// tag name an accepted rule assigns.
type VocabEntry struct {
	Prompt string
	Tag    string
}

// Vocabulary parses the embedded vocabulary ("prompt | tag" per line).
func Vocabulary() []VocabEntry {
	var out []VocabEntry
	sc := bufio.NewScanner(strings.NewReader(vocabularyFile))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		prompt, tag, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		out = append(out, VocabEntry{Prompt: strings.TrimSpace(prompt), Tag: strings.TrimSpace(tag)})
	}
	return out
}

// Suggestion is one proposed rule.
type Suggestion struct {
	Prompt     string
	Tag        string
	MatchCount int
	// SampleNodeIDs are up to SuggestSamples matches, best score first.
	SampleNodeIDs []int64
}

// SuggestResult is a suggestion run's outcome.
type SuggestResult struct {
	Suggestions []Suggestion
	// Scored counts the prompts scored; Failed those the service refused to
	// encode (skipped); Skipped those that already have a rule.
	Scored, Failed, Skipped int
	// Indexed is the library size the band was measured against.
	Indexed int
}

// TextEncodeFunc encodes one prompt.
type TextEncodeFunc func(ctx context.Context, text string) ([]float32, error)

// InSuggestBand reports whether count matches of indexed nodes fall in the
// suggestion band (integer arithmetic, so a tiny library needs at least one
// match).
func InSuggestBand(count, indexed int) bool {
	return count > 0 && indexed > 0 &&
		count*1000 >= SuggestMinPerMille*indexed &&
		count*100 <= SuggestMaxPercent*indexed
}

// Suggest scores every vocab prompt hasRule does not exclude against idx
// (model's vectors) at threshold and returns the ones in the band, most
// matches first. A prompt the service refuses is skipped; ErrUnavailable,
// a cancelled ctx, ErrModel and ErrDimension abort.
func Suggest(ctx context.Context, encode TextEncodeFunc, idx *Index, model string, vocab []VocabEntry,
	hasRule func(prompt string) bool, threshold float64,
) (SuggestResult, error) {
	var res SuggestResult
	if got := idx.Model(); got != model {
		return res, fmt.Errorf("%w: index %q, query %q", ErrModel, got, model)
	}
	res.Indexed = idx.Len()
	for _, e := range vocab {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if hasRule != nil && hasRule(e.Prompt) {
			res.Skipped++
			continue
		}
		vec, err := encode(ctx, e.Prompt)
		if err != nil {
			if errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
				return res, err
			}
			res.Failed++
			continue
		}
		matches, err := idx.Search(Query{Model: model, Vec: vec, MinScore: threshold})
		if err != nil {
			return res, err
		}
		res.Scored++
		if !InSuggestBand(len(matches), res.Indexed) {
			continue
		}
		s := Suggestion{Prompt: e.Prompt, Tag: e.Tag, MatchCount: len(matches)}
		for _, m := range matches[:min(SuggestSamples, len(matches))] {
			s.SampleNodeIDs = append(s.SampleNodeIDs, m.NodeID)
		}
		res.Suggestions = append(res.Suggestions, s)
	}
	sort.SliceStable(res.Suggestions, func(i, j int) bool {
		a, b := res.Suggestions[i], res.Suggestions[j]
		if a.MatchCount != b.MatchCount {
			return a.MatchCount > b.MatchCount
		}
		return a.Prompt < b.Prompt
	})
	return res, nil
}

// suggestState is the Worker's suggestion-job bookkeeping.
type suggestState struct {
	mu     sync.Mutex
	ctx    context.Context // the Start context; nil before Start
	closed bool            // Wait has begun: no new job
	wg     sync.WaitGroup

	vecMu sync.Mutex
	vecs  map[cacheKey][]float32
}

// StartSuggestions records a suggestion job (started by userID) and runs
// it in the background; it returns the job id. ErrSuggestOff when smart
// search is off or the worker is not running, ErrModel while the index
// still loads the configured model, ErrSuggestRunning when a job runs.
//
//nolint:contextcheck // the job runs on the worker context and outlives the request
func (w *Worker) StartSuggestions(ctx context.Context, userID int64) (int64, error) {
	cfg := w.cfg()
	if !cfg.Usable() {
		return 0, ErrSuggestOff
	}
	if got := w.idx.Model(); got != cfg.Model {
		return 0, fmt.Errorf("%w: index %q, configured %q", ErrModel, got, cfg.Model)
	}
	w.suggest.mu.Lock()
	defer w.suggest.mu.Unlock()
	runCtx := w.suggest.ctx
	if runCtx == nil || runCtx.Err() != nil || w.suggest.closed {
		return 0, ErrSuggestOff
	}
	var job sqlcgen.ScanJob
	err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.CountRunningJobsByKind(ctx, SuggestJobKind)
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrSuggestRunning
		}
		job, err = q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			Kind: SuggestJobKind, StartedByUserID: nullInt64(userID),
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	w.suggest.wg.Add(1)
	go func() {
		defer w.suggest.wg.Done()
		w.runSuggestions(runCtx, cfg, job.ID)
	}()
	w.notify()
	return job.ID, nil
}

// runSuggestions runs job id to a terminal state.
func (w *Worker) runSuggestions(ctx context.Context, cfg Config, id int64) {
	res, err := w.suggestRun(ctx, cfg, id)
	if err != nil && ctx.Err() == nil {
		w.log.Warn("smartsearch: tag suggestion job failed", "job", id, "err", err)
	}
	// The terminal write must land even when shutdown cancelled the run, and
	// a job left RUNNING would refuse every later run until a restart: try
	// it a few times.
	wctx := context.WithoutCancel(ctx)
	var werr error
	for attempt := range suggestTerminalAttempts {
		if attempt > 0 {
			time.Sleep(suggestTerminalBackoff)
		}
		if werr = w.finishSuggestJob(wctx, id, res, err, ctx.Err() != nil); werr == nil {
			break
		}
	}
	if werr != nil {
		w.log.Warn("smartsearch: record tag suggestion job", "job", id, "err", werr)
	}
	w.notify()
}

// The terminal job-state write is tried this many times, this far apart.
const (
	suggestTerminalAttempts = 3
	suggestTerminalBackoff  = time.Second
)

// finishSuggestJob records job id's terminal state: COMPLETED (with a
// warning when prompts were skipped), CANCELLED, or FAILED with runErr.
func (w *Worker) finishSuggestJob(ctx context.Context, id int64, res SuggestResult, runErr error, cancelled bool) error {
	return w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		switch {
		case runErr == nil:
			if err := q.UpdateScanJobProgress(ctx, sqlcgen.UpdateScanJobProgressParams{
				ID: id, FilesSeen: int64(res.Scored), FilesFailed: int64(res.Failed),
			}); err != nil {
				return err
			}
			if res.Failed > 0 {
				return q.CompleteScanJobWithWarning(ctx, sqlcgen.CompleteScanJobWithWarningParams{
					ID: id, LastError: nullString(fmt.Sprintf("%d prompts could not be encoded and were skipped", res.Failed)),
				})
			}
			return q.CompleteScanJob(ctx, id)
		case cancelled:
			return q.CancelScanJob(ctx, id)
		default:
			return q.FailScanJob(ctx, sqlcgen.FailScanJobParams{ID: id, LastError: nullString(runErr.Error())})
		}
	})
}

// promptKey folds a prompt the way the SQL side compares it,
// lower(trim(prompt)): SQLite's lower() folds ASCII letters only and its
// one-argument trim() strips spaces only, so strings.ToLower/TrimSpace would
// disagree with ListTagRuleSuggestions and CountTagRulesWithPrompt on a
// non-ASCII prompt.
func promptKey(p string) string {
	b := []byte(strings.Trim(p, " "))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// suggestRun scores the vocabulary and, on success, replaces the stored
// suggestions with the result.
func (w *Worker) suggestRun(ctx context.Context, cfg Config, id int64) (SuggestResult, error) {
	rules, err := w.db.Reader.ListTagRules(ctx)
	if err != nil {
		return SuggestResult{}, fmt.Errorf("list tag rules: %w", err)
	}
	have := make(map[string]bool, len(rules))
	for _, r := range rules {
		have[promptKey(r.Prompt)] = true
	}
	enc := w.encoder(cfg)
	encode := func(ctx context.Context, text string) ([]float32, error) {
		key := cacheKey{model: cfg.Model, text: text}
		w.suggest.vecMu.Lock()
		vec, ok := w.suggest.vecs[key]
		w.suggest.vecMu.Unlock()
		if ok {
			return vec, nil
		}
		vec, err := enc.EncodeText(ctx, text)
		if err != nil {
			return nil, err
		}
		w.suggest.vecMu.Lock()
		w.suggest.vecs[key] = vec
		w.suggest.vecMu.Unlock()
		return vec, nil
	}
	res, err := Suggest(ctx, encode, w.idx, cfg.Model, Vocabulary(), func(p string) bool { return have[promptKey(p)] }, DefaultRuleThreshold)
	if err != nil {
		return res, err
	}
	err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.DeleteAllTagRuleSuggestions(ctx); err != nil {
			return err
		}
		for _, s := range res.Suggestions {
			ids := s.SampleNodeIDs
			if ids == nil {
				ids = []int64{}
			}
			raw, err := json.Marshal(ids)
			if err != nil {
				return err
			}
			if err := q.InsertTagRuleSuggestion(ctx, sqlcgen.InsertTagRuleSuggestionParams{
				Prompt: s.Prompt, Tag: s.Tag, Threshold: DefaultRuleThreshold,
				MatchCount: int64(s.MatchCount), SampleNodeIds: string(raw), Model: cfg.Model,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("store tag suggestions (job %d): %w", id, err)
	}
	return res, nil
}

func nullInt64(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: v != 0} }

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
