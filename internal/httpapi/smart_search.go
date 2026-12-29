package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/quality"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// smartSearchMatches encodes text (through the Immich ML service, with no
// transaction open) and scores it against the index. ids restricts scoring
// to those assets; nil scores everything. A proxy scores as its master, a paired RAW as its JPEG.
func (s *Server) smartSearchMatches(ctx context.Context, text string, ids []int64) ([]smartsearch.Match, error) {
	cfg, vec, err := s.smartSearchVector(ctx, text)
	if err != nil {
		return nil, err
	}
	pairs, err := s.db.Reader.ListClipInheritance(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list proxies", err)
	}
	masters := make(map[int64][]int64, len(pairs))
	for _, p := range pairs {
		masters[p.NodeID] = append(masters[p.NodeID], p.MasterID)
	}
	matches, err := s.smartSearch.Index().Search(smartsearch.Query{
		Model: cfg.Model, Vec: vec, IDs: ids, Masters: masters,
		MinScore: cfg.MinScore, Max: cfg.MaxResults,
	})
	if errors.Is(err, smartsearch.ErrModel) {
		return nil, huma.Error503ServiceUnavailable("smart search is loading its index for model " + cfg.Model + "; try again shortly")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("smart search", err)
	}
	return matches, nil
}

// smartSearchVector encodes text (through the Immich ML service, with no
// transaction open, cached) under the current configuration.
func (s *Server) smartSearchVector(ctx context.Context, text string) (smartsearch.Config, []float32, error) {
	if s.smartSearch == nil {
		return smartsearch.Config{}, nil, huma.Error503ServiceUnavailable("smart search is not available on this server")
	}
	cfg := s.smartSearch.Config()
	if !cfg.Usable() {
		return cfg, nil, huma.Error503ServiceUnavailable("smart search is off: enable smartSearch.enabled and set faces.mlUrl (the Immich ML service)")
	}
	vec, err := s.smartSearch.EncodeText(ctx, cfg, text)
	if errors.Is(err, smartsearch.ErrUnavailable) {
		return cfg, nil, huma.Error503ServiceUnavailable("smart search: the Immich ML service at faces.mlUrl is unreachable")
	}
	if err != nil {
		return cfg, nil, huma.Error502BadGateway("smart search: the Immich ML service refused the query", err)
	}
	return cfg, vec, nil
}

// SmartSearchStatusOutput is GET /api/v1/smart-search/status.
type SmartSearchStatusOutput struct {
	Body struct {
		Enabled bool `json:"enabled"`
		// Configured is whether faces.mlUrl (the Immich ML service) is set.
		Configured bool `json:"configured"`
		// Reachable is whether the service answered /ping (only checked
		// when enabled and configured).
		Reachable bool   `json:"reachable"`
		Model     string `json:"model"`
		// Reindexing is true while the in-memory index does not yet hold
		// the configured model's vectors (after a model change or start).
		Reindexing bool `json:"reindexing"`
		// Indexed counts assets embedded with the configured model;
		// Backlog those still to embed (new, changed, other model, or a
		// FAILED scan with retries left); Failed and Skipped the scans that
		// last ended FAILED (retried up to 3 times) or SKIPPED for the
		// configured model.
		Indexed int64 `json:"indexed"`
		Backlog int64 `json:"backlog"`
		Failed  int64 `json:"failed"`
		Skipped int64 `json:"skipped"`
	}
}

func (s *Server) handleSmartSearchStatus(ctx context.Context, _ *struct{}) (*SmartSearchStatusOutput, error) {
	out := &SmartSearchStatusOutput{}
	if s.smartSearch == nil {
		return out, nil
	}
	cfg := s.smartSearch.Config()
	out.Body.Enabled = cfg.Enabled
	out.Body.Model = cfg.Model
	out.Body.Configured = cfg.MLURL != ""
	if cfg.Usable() {
		out.Body.Reachable = s.upstream.smartSearch.get(ctx, cfg.MLURL+"\x00"+cfg.Model, func(ctx context.Context) bool {
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return s.smartSearch.Ping(pctx) == nil
		})
		out.Body.Reindexing = s.smartSearch.Index().Model() != cfg.Model
	}
	if cfg.Model == "" {
		return out, nil
	}
	rows, err := s.db.Reader.CountClipScanStates(ctx, cfg.Model)
	if err != nil {
		return nil, huma.Error500InternalServerError("smart search status", err)
	}
	for _, r := range rows {
		switch r.State {
		case "DONE":
			out.Body.Indexed = r.Count
		case "FAILED":
			out.Body.Failed = r.Count
		case "SKIPPED":
			out.Body.Skipped = r.Count
		}
	}
	// The backlog includes nodes waiting only for a quality-score
	// recompute (a new quality.Version), as the worker lists them.
	if out.Body.Backlog, err = s.db.Reader.CountClipScanBacklog(ctx, sqlcgen.CountClipScanBacklogParams{
		Model: cfg.Model, Version: smartsearch.EmbedVersion, Sampling: cfg.Sampling(), QualityVersion: quality.Version,
	}); err != nil {
		return nil, huma.Error500InternalServerError("smart search status", err)
	}
	return out, nil
}
