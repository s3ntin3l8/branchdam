package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/llm"
	"github.com/s3ntin3l8/branchdam/internal/summarize"
)

// Opt-in server-side LLM routes (docs/llm.md): the transcript summary's
// remove and regenerate actions, the status card and Test connection.

type transcriptChapterDTO struct {
	StartMs int64  `json:"startMs"`
	Title   string `json:"title"`
}

// transcriptSummaryDTO is a generated summary, always attributed to the
// model that wrote it and when.
type transcriptSummaryDTO struct {
	Text      string                 `json:"text"`
	Chapters  []transcriptChapterDTO `json:"chapters"`
	Model     string                 `json:"model"`
	CreatedAt string                 `json:"createdAt"`
}

// summaryStamp is the transcript version a summary must have been made from
// to be current (see migration 00074).
func summaryStamp(tr sqlcgen.Transcript) string {
	return tr.Stamp + "|" + tr.Model + "|" + strconv.FormatInt(tr.UpdatedAt, 10)
}

// transcriptSummary returns the current DONE summary of sourceID's
// transcript, or nil: a skipped, removed, failed or stale (made from an older
// transcript) summary is not shown.
func (s *Server) transcriptSummary(ctx context.Context, sourceID int64, tr sqlcgen.Transcript) (*transcriptSummaryDTO, error) {
	row, err := s.db.Reader.GetTranscriptSummary(ctx, sourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get transcript summary", err)
	}
	if row.State != "DONE" || tr.State != "DONE" || row.Stamp != summaryStamp(tr) {
		return nil, nil
	}
	out := &transcriptSummaryDTO{
		Text:      row.Summary,
		Chapters:  []transcriptChapterDTO{},
		Model:     row.Model,
		CreatedAt: time.Unix(row.CreatedAt, 0).UTC().Format(time.RFC3339),
	}
	if err := json.Unmarshal([]byte(row.Chapters), &out.Chapters); err != nil {
		return nil, huma.Error500InternalServerError("decode transcript chapters", err)
	}
	return out, nil
}

// summaryTarget resolves the transcript a summary action applies to (a
// proxy resolves to its master) for an admin caller.
func (s *Server) summaryTarget(ctx context.Context, id int64) (int64, sqlcgen.Transcript, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return 0, sqlcgen.Transcript{}, err
	}
	if err := s.enrichmentNode(ctx, id); err != nil {
		return 0, sqlcgen.Transcript{}, err
	}
	return s.transcriptSource(ctx, id)
}

// handleDeleteTranscriptSummary serves DELETE
// /api/v1/assets/{id}/transcript/summary: the summary is removed and is not
// regenerated until the transcript changes. POST brings it back.
func (s *Server) handleDeleteTranscriptSummary(ctx context.Context, in *AssetPathInput) (*OKOutput, error) {
	sourceID, tr, err := s.summaryTarget(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkTranscriptSummaryDeleted(ctx, sqlcgen.MarkTranscriptSummaryDeletedParams{
			NodeID: sourceID, Stamp: summaryStamp(tr),
		})
	}); err != nil {
		return nil, huma.Error500InternalServerError("remove transcript summary", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return okOutput(), nil
}

// handleRequeueTranscriptSummary serves POST
// /api/v1/assets/{id}/transcript/summary: the summary (current, failed or
// removed) is dropped and queued for the worker again. It is only written
// when llm.enabled and llm.summaries.enabled are both on.
func (s *Server) handleRequeueTranscriptSummary(ctx context.Context, in *AssetPathInput) (*OKOutput, error) {
	sourceID, _, err := s.summaryTarget(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.DeleteTranscriptSummary(ctx, sourceID)
	}); err != nil {
		return nil, huma.Error500InternalServerError("requeue transcript summary", err)
	}
	if s.summaries != nil {
		s.summaries.Kick()
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return okOutput(), nil
}

type LLMStatusOutput struct {
	Body struct {
		Enabled          bool `json:"enabled"`
		SummariesEnabled bool `json:"summariesEnabled"`
		// Configured is whether llm.baseUrl and llm.model are set.
		Configured bool `json:"configured"`
		// Reachable is whether the endpoint answered GET /v1/models (only
		// checked when enabled and configured).
		Reachable bool   `json:"reachable"`
		Model     string `json:"model"`
		// Host is the host[:port] data is sent to; PrivateEndpoint is
		// whether it is on a private network (loopback, RFC 1918, ULA, a
		// single-label, .local or .internal name). Settings warns when not.
		Host            string `json:"host"`
		PrivateEndpoint bool   `json:"privateEndpoint"`
		// Summarized counts DONE summaries by the configured model; Backlog
		// the transcripts still to summarise; Failed the runs that last
		// ended FAILED for this model (up to 3 attempts each).
		Summarized int64 `json:"summarized"`
		Backlog    int64 `json:"backlog"`
		Failed     int64 `json:"failed"`
	}
}

// handleLLMStatus serves GET /api/v1/llm/status. Admin only, like the
// settings it reports on: it names the endpoint host and its health check
// sends the stored key.
func (s *Server) handleLLMStatus(ctx context.Context, _ *struct{}) (*LLMStatusOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	out := &LLMStatusOutput{}
	cfg := llm.FromConfig(s.cfg())
	out.Body.Enabled = cfg.Enabled
	out.Body.SummariesEnabled = cfg.SummariesEnabled
	out.Body.Model = cfg.Model
	out.Body.Configured = strings.TrimSpace(cfg.BaseURL) != "" && strings.TrimSpace(cfg.Model) != ""
	out.Body.Host = llm.Host(cfg.BaseURL)
	out.Body.PrivateEndpoint = llm.IsPrivateURL(cfg.BaseURL)
	// The health check carries the bearer key, so it only runs while the
	// owner has switched the integration on.
	if cfg.Usable() {
		out.Body.Reachable = s.llmPing.reachable(ctx, cfg)
	}
	if cfg.Model == "" {
		return out, nil
	}
	rows, err := s.db.Reader.ListTranscriptSummaryStates(ctx, cfg.Model)
	if err != nil {
		return nil, huma.Error500InternalServerError("llm status", err)
	}
	for _, r := range rows {
		switch r.State {
		case "DONE":
			out.Body.Summarized = r.Count
		case "FAILED":
			out.Body.Failed = r.Count
		}
	}
	if cfg.SummariesUsable() {
		if out.Body.Backlog, err = s.db.Reader.CountSummaryBacklog(ctx, sqlcgen.CountSummaryBacklogParams{
			Model: cfg.Model, MaxAttempts: summarize.MaxAttempts,
		}); err != nil {
			return nil, huma.Error500InternalServerError("llm status", err)
		}
	}
	return out, nil
}

type LLMTestOutput struct {
	Body struct {
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}
}

// handleLLMTest serves POST /api/v1/llm/test ("Test connection"): the
// client's health check with the current saved values. Admin only; it
// sends the stored key, so it refuses while llm.enabled is off.
func (s *Server) handleLLMTest(ctx context.Context, _ *struct{}) (*LLMTestOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	out := &LLMTestOutput{}
	cfg := llm.FromConfig(s.cfg())
	switch {
	case !cfg.Enabled:
		out.Body.Error = "Enable the LLM first."
	case strings.TrimSpace(cfg.BaseURL) == "":
		out.Body.Error = "No endpoint URL is set."
	default:
		pctx, cancel := context.WithTimeout(ctx, llm.HandlerPingTimeout)
		err := llm.New(cfg.BaseURL, cfg.APIKey).Ping(pctx)
		cancel()
		// A ping cut short by the caller (aborted fetch) says nothing about
		// the endpoint, so it must not poison the status card's cache.
		if ctx.Err() == nil {
			s.llmPing.store(cfg, err == nil)
		}
		if err != nil {
			out.Body.Error = err.Error()
		} else {
			out.Body.OK = true
		}
	}
	return out, nil
}

type LLMModelsOutput struct {
	Body struct {
		Models []string `json:"models"`
		Error  string   `json:"error,omitempty"`
	}
}

// handleLLMModels serves GET /api/v1/llm/models: the model ids the saved
// endpoint offers (GET /v1/models), for Settings' model dropdown. Admin
// only; like Test connection it uses the saved URL and key, sends the key
// only while llm.enabled is on, and answers 200 with an error message and
// no models when it cannot list them.
func (s *Server) handleLLMModels(ctx context.Context, _ *struct{}) (*LLMModelsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	out := &LLMModelsOutput{}
	out.Body.Models = []string{}
	cfg := llm.FromConfig(s.cfg())
	switch {
	case !cfg.Enabled:
		out.Body.Error = "Enable the LLM first."
	case strings.TrimSpace(cfg.BaseURL) == "":
		out.Body.Error = "No endpoint URL is set."
	default:
		pctx, cancel := context.WithTimeout(ctx, llm.HandlerPingTimeout)
		models, err := llm.New(cfg.BaseURL, cfg.APIKey).ListModels(pctx)
		cancel()
		if err != nil {
			out.Body.Error = err.Error()
		} else {
			out.Body.Models = models
		}
	}
	return out, nil
}

// llmPingTTL is how long the status card reuses a health check. The card
// polls every few seconds; without the cache an open Settings tab would hit
// the endpoint's /v1/models a dozen times a minute and every status request
// would block for the ping timeout while the host is down.
const llmPingTTL = 30 * time.Second

// llmPingCache remembers the last health check per endpoint and key, so a
// settings change (new URL or key) is checked at once.
type llmPingCache struct {
	mu  sync.Mutex
	key string
	at  time.Time
	ok  bool
}

func llmPingKey(cfg llm.Config) string { return cfg.BaseURL + "\x00" + cfg.APIKey }

func (c *llmPingCache) reachable(ctx context.Context, cfg llm.Config) bool {
	key := llmPingKey(cfg)
	c.mu.Lock()
	if c.key == key && !c.at.IsZero() && clock.Real().Sub(c.at) < llmPingTTL {
		ok := c.ok
		c.mu.Unlock()
		return ok
	}
	c.mu.Unlock()
	pctx, cancel := context.WithTimeout(ctx, llm.HandlerPingTimeout)
	ok := llm.New(cfg.BaseURL, cfg.APIKey).Ping(pctx) == nil
	cancel()
	if ctx.Err() == nil {
		c.store(cfg, ok)
	}
	return ok
}

func (c *llmPingCache) store(cfg llm.Config, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.at, c.ok = llmPingKey(cfg), clock.Real(), ok
}
