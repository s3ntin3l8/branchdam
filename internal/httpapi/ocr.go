package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
)

// isOcrReadAPI reports the asset OCR GET an MCP read token may use, next to
// the transcript, faces and fields read sub-resources.
func isOcrReadAPI(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	parts := strings.Split(rest, "/")
	return ok && len(parts) == 2 && parts[0] != "" && parts[1] == "ocr"
}

// On-screen text routes (docs/ocr.md). Reads are open to any signed-in
// person and to MCP read tokens; nothing here changes state. The worker
// writes the lines; these routes only read them.

// ocrLineDTO is one recognised line at a moment in the asset.
type ocrLineDTO struct {
	FrameMs    int64   `json:"frameMs"`
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence"`
}

// ocrMatchDTO is a list result's first matching on-screen line.
type ocrMatchDTO struct {
	FrameMs int64  `json:"frameMs"`
	Text    string `json:"text"`
}

type AssetOcrOutput struct {
	Body struct {
		NodeID       int64        `json:"nodeId"`
		SourceNodeID int64        `json:"sourceNodeId,omitempty"`
		State        string       `json:"state"`
		Error        string       `json:"error,omitempty"`
		Lines        []ocrLineDTO `json:"lines"`
	}
}

// handleAssetOcr serves GET /api/v1/assets/{id}/ocr. A proxy or a paired
// RAW has no lines of its own: it returns its master's or JPEG's, with
// sourceNodeId naming it, the same way the transcript and CLIP routes resolve
// a proxy.
func (s *Server) handleAssetOcr(ctx context.Context, in *AssetPathInput) (*AssetOcrOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	sourceID := in.ID
	scan, err := s.db.Reader.GetOcrScan(ctx, sourceID)
	if errors.Is(err, sql.ErrNoRows) {
		source, merr := s.db.Reader.GetOcrSource(ctx, in.ID)
		switch {
		case merr == nil:
			sourceID = source.MasterID
			scan, err = s.db.Reader.GetOcrScan(ctx, sourceID)
		case !errors.Is(merr, sql.ErrNoRows):
			return nil, huma.Error500InternalServerError("get text source", merr)
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("ocr not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get ocr scan", err)
	}
	rows, err := s.db.Reader.ListOcrLines(ctx, sourceID)
	if err != nil {
		return nil, huma.Error500InternalServerError("get ocr lines", err)
	}
	out := &AssetOcrOutput{}
	out.Body.NodeID = in.ID
	out.Body.State = scan.State
	out.Body.Error = scan.Error
	if sourceID != in.ID {
		out.Body.SourceNodeID = sourceID
	}
	out.Body.Lines = make([]ocrLineDTO, len(rows))
	for i, r := range rows {
		out.Body.Lines[i] = ocrLineDTO{FrameMs: r.FrameMs, Text: r.Text, Confidence: r.Confidence}
	}
	return out, nil
}

type OcrStatusOutput struct {
	Body struct {
		Enabled bool `json:"enabled"`
		// Configured is whether ocr.url is set.
		Configured bool `json:"configured"`
		// Reachable is whether the engine answered GET /health (only checked
		// when enabled and configured).
		Reachable bool `json:"reachable"`
		// MinConfidencePercent is the live threshold; MaxFramesPerClip the
		// live per-video frame cap.
		MinConfidencePercent int `json:"minConfidence"`
		MaxFramesPerClip     int `json:"maxFramesPerClip"`
		// Scanned counts assets with a DONE scan; Backlog those still to
		// scan (new, changed, or a FAILED scan with retries left); Failed
		// and Skipped the scans that last ended FAILED (retried up to 3
		// times) or SKIPPED.
		Scanned int64 `json:"scanned"`
		Backlog int64 `json:"backlog"`
		Failed  int64 `json:"failed"`
		Skipped int64 `json:"skipped"`
	}
}

func (s *Server) handleOcrStatus(ctx context.Context, _ *struct{}) (*OcrStatusOutput, error) {
	out := &OcrStatusOutput{}
	c := s.cfg()
	if c == nil {
		return out, nil
	}
	cfg := ocr.Config{
		Enabled: c.OCR.Enabled, URL: c.OCR.URL,
		MinConfidencePercent: c.OCR.MinConfidencePercent, MaxFramesPerClip: c.OCR.MaxFramesPerClip,
	}
	out.Body.Enabled = cfg.Enabled
	out.Body.MinConfidencePercent = cfg.MinConfidencePercentValue()
	out.Body.MaxFramesPerClip = cfg.MaxFrames()
	out.Body.Configured = strings.TrimSpace(cfg.URL) != ""
	if cfg.Usable() {
		out.Body.Reachable = s.upstream.ocr.get(ctx, cfg.URL, func(ctx context.Context) bool {
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return ocr.New(cfg.URL).Ping(pctx) == nil
		})
	}
	rows, err := s.db.Reader.ListOcrStates(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("ocr status", err)
	}
	for _, r := range rows {
		switch r.State {
		case "DONE":
			out.Body.Scanned = r.Count
		case "FAILED":
			out.Body.Failed = r.Count
		case "SKIPPED":
			out.Body.Skipped = r.Count
		}
	}
	if out.Body.Backlog, err = s.db.Reader.CountOcrScanBacklog(ctx, sqlcgen.CountOcrScanBacklogParams{
		Exts: ocr.CandidateExtensionsJSON(), MaxAttempts: ocr.MaxAttempts,
		MaxFrames: int64(cfg.MaxFrames()), MinConfidence: cfg.MinConfidence(),
	}); err != nil {
		return nil, huma.Error500InternalServerError("ocr status", err)
	}
	return out, nil
}

// ocrHits returns every asset whose on-screen text matches ftsQuery, with
// the node -> OCR owner map the list annotation needs. A proxy is resolved
// to its master's hit, like CLIP and spoken-word search.
func (s *Server) ocrHits(ctx context.Context, ftsQuery string) ([]searchHit, map[int64]int64, error) {
	if ftsQuery == "" || ftsQuery == `""` {
		return nil, nil, nil
	}
	rows, err := s.db.Reader.ListOcrFTSHits(ctx, ftsQuery)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("search ocr", err)
	}
	if len(rows) == 0 {
		return nil, nil, nil
	}
	pairs, err := s.db.Reader.ListOcrInheritance(ctx)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("list proxies", err)
	}
	proxies := make(map[int64][]int64, len(pairs))
	for _, p := range pairs {
		proxies[p.MasterID] = append(proxies[p.MasterID], p.NodeID)
	}
	best := make(map[int64]searchHit, len(rows))
	sources := make(map[int64]int64, len(rows))
	add := func(h searchHit) {
		if cur, ok := best[h.NodeID]; !ok || h.Score < cur.Score {
			best[h.NodeID] = h
		}
	}
	for _, r := range rows {
		add(searchHit{NodeID: r.NodeID, SourceID: r.NodeID, Score: r.Score})
		sources[r.NodeID] = r.NodeID
		for _, proxyID := range proxies[r.NodeID] {
			add(searchHit{NodeID: proxyID, SourceID: r.NodeID, Score: r.Score})
			sources[proxyID] = r.NodeID
		}
	}
	hits := make([]searchHit, 0, len(best))
	for _, h := range best {
		hits = append(hits, h)
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].NodeID < hits[j].NodeID })
	return hits, sources, nil
}

// mergeSearchHits combines the spoken-word and on-screen-text hits into the
// one match list the asset list query joins. A node found through both
// indexes appears once, at its best (most negative) rank.
func mergeSearchHits(sets ...[]searchHit) []searchHit {
	best := make(map[int64]searchHit)
	for _, hits := range sets {
		for _, h := range hits {
			if cur, ok := best[h.NodeID]; !ok || h.Score < cur.Score {
				best[h.NodeID] = h
			}
		}
	}
	out := make([]searchHit, 0, len(best))
	for _, h := range best {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

// annotateOcrMatches fills ocrMatch on the page's assets that match q
// through their on-screen text, using the earliest line that carries a
// query term (falling back to the first line).
func (s *Server) annotateOcrMatches(ctx context.Context, queries *sqlcgen.Queries, rows []sqlcgen.MediaNode, sources map[int64]int64, q string) (map[int64]ocrMatchDTO, error) {
	if len(sources) == 0 || len(rows) == 0 {
		return nil, nil
	}
	out := make(map[int64]ocrMatchDTO)
	ownerOf := make(map[int64]int64)
	ids := make([]int64, 0, len(rows))
	seen := map[int64]bool{}
	for _, r := range rows {
		source, ok := sources[r.ID]
		if !ok {
			continue
		}
		ownerOf[r.ID] = source
		if !seen[source] {
			seen[source] = true
			ids = append(ids, source)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	lineRows, err := queries.ListOcrLinesForNodes(ctx, string(raw))
	if err != nil {
		return nil, huma.Error500InternalServerError("get ocr lines", err)
	}
	bySource := make(map[int64][]sqlcgen.ListOcrLinesForNodesRow, len(ids))
	for _, r := range lineRows {
		bySource[r.NodeID] = append(bySource[r.NodeID], r)
	}
	terms := transcriptTerms(q)
	for nodeID, source := range ownerOf {
		lines := bySource[source]
		if len(lines) == 0 {
			continue
		}
		match := lines[0]
		for _, line := range lines {
			if segmentHasTerm(line.Text, terms) {
				match = line
				break
			}
		}
		out[nodeID] = ocrMatchDTO{FrameMs: match.FrameMs, Text: match.Text}
	}
	return out, nil
}
