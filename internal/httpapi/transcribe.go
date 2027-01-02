package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
)

// isTranscriptReadAPI reports the asset transcript GET an MCP read token may
// use, next to the faces and fields read sub-resources.
func isTranscriptReadAPI(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	parts := strings.Split(rest, "/")
	return ok && len(parts) == 2 && parts[0] != "" && parts[1] == "transcript"
}

// Spoken-word transcription routes (docs/transcription.md). Reads are open
// to any signed-in person and to MCP read tokens; nothing here changes
// state. The worker writes transcripts; these routes only read them.

type transcriptSegmentDTO struct {
	StartMs int64  `json:"startMs"`
	EndMs   int64  `json:"endMs"`
	Text    string `json:"text"`
	// Words is set only when the request asked for words=true and the
	// transcript has word timestamps; absent otherwise, so the default
	// output is unchanged.
	Words []transcriptWordDTO `json:"words,omitempty"`
}

// transcriptWordDTO is one spoken word with its own time span.
type transcriptWordDTO struct {
	StartMs int64  `json:"startMs"`
	EndMs   int64  `json:"endMs"`
	Word    string `json:"word"`
}

// AssetTranscriptInput is GET /assets/{id}/transcript. FromMs and ToMs
// limit the segments to those overlapping the window; Words adds each
// segment's words.
type AssetTranscriptInput struct {
	ID     int64  `path:"id"`
	FromMs string `query:"fromMs" maxLength:"20" doc:"Only segments ending after this many milliseconds (whole number >= 0)"`
	ToMs   string `query:"toMs" maxLength:"20" doc:"Only segments starting before this many milliseconds (whole number >= 0)"`
	Words  bool   `query:"words" doc:"Include each segment's word timestamps (when the transcript has them)"`
}

// transcriptMatchDTO is a list result's first matching spoken segment.
type transcriptMatchDTO struct {
	StartMs int64  `json:"startMs"`
	Text    string `json:"text"`
}

type AssetTranscriptOutput struct {
	Body struct {
		NodeID       int64                  `json:"nodeId"`
		SourceNodeID int64                  `json:"sourceNodeId,omitempty"`
		Language     string                 `json:"language,omitempty"`
		Model        string                 `json:"model"`
		State        string                 `json:"state"`
		Error        string                 `json:"error,omitempty"`
		Segments     []transcriptSegmentDTO `json:"segments"`
		// Summary is the generated summary of the current transcript
		// (docs/llm.md); absent when there is none.
		Summary *transcriptSummaryDTO `json:"summary,omitempty"`
	}
}

// transcriptSource resolves the transcript shown for id. A missing row on
// the resolved source is a 404.
func (s *Server) transcriptSource(ctx context.Context, id int64) (int64, sqlcgen.Transcript, error) {
	sourceID, tr, _, err := s.resolveTranscript(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, tr, huma.Error404NotFound("transcript not found")
	}
	return sourceID, tr, err
}

// resolveTranscript keeps the source id and reason even when its transcript
// is pending, so enrichment can report the same source as the transcript route.
func (s *Server) resolveTranscript(ctx context.Context, id int64) (int64, sqlcgen.Transcript, string, error) {
	tr, err := s.db.Reader.GetTranscript(ctx, id)
	hasOwn := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return id, tr, "", huma.Error500InternalServerError("get transcript", err)
	}
	// The worker writes a SKIPPED row after checking a silent MP4.
	noAudio := tr.State == "SKIPPED" && tr.Error == "no audio stream"
	if hasOwn && !noAudio {
		return id, tr, "", nil
	}

	master, lookupErr := s.db.Reader.GetProxyMasterNodeID(ctx, id)
	switch {
	case lookupErr == nil:
		if hasOwn {
			return id, tr, "", nil
		}
		return s.readTranscriptSource(ctx, master, "from the master")
	case !errors.Is(lookupErr, sql.ErrNoRows):
		return id, tr, "", huma.Error500InternalServerError("get proxy master", lookupErr)
	}

	audio, lookupErr := s.db.Reader.GetAudioCompanionNodeID(ctx, id)
	switch {
	case lookupErr == nil:
		return s.readTranscriptSource(ctx, audio, "from the audio companion")
	case !errors.Is(lookupErr, sql.ErrNoRows):
		return id, tr, "", huma.Error500InternalServerError("get audio companion", lookupErr)
	}
	return id, tr, "", err
}

func (s *Server) readTranscriptSource(ctx context.Context, id int64, reason string) (int64, sqlcgen.Transcript, string, error) {
	tr, err := s.db.Reader.GetTranscript(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return id, tr, reason, huma.Error500InternalServerError("get transcript", err)
	}
	return id, tr, reason, err
}

// handleAssetTranscript serves GET /api/v1/assets/{id}/transcript.
// sourceNodeId names the proxy master or audio companion supplying the text.
func (s *Server) handleAssetTranscript(ctx context.Context, in *AssetTranscriptInput) (*AssetTranscriptOutput, error) {
	from, err := parseTranscriptMs("fromMs", in.FromMs)
	if err != nil {
		return nil, err
	}
	to, err := parseTranscriptMs("toMs", in.ToMs)
	if err != nil {
		return nil, err
	}
	return s.assetTranscript(ctx, in.ID, from, to, in.Words)
}

// parseTranscriptMs reads an optional millisecond bound; empty means unset.
func parseTranscriptMs(name, v string) (*int64, error) {
	if strings.TrimSpace(v) == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n < 0 {
		return nil, huma.Error422UnprocessableEntity(name + " must be a whole number of milliseconds, 0 or more")
	}
	return &n, nil
}

// assetTranscript is the transcript read behind the route and the MCP tool.
// from and to (nil = unbounded) keep the segments overlapping that window;
// words attaches each segment's word timestamps.
func (s *Server) assetTranscript(ctx context.Context, id int64, from, to *int64, withWords bool) (*AssetTranscriptOutput, error) {
	for name, v := range map[string]*int64{"fromMs": from, "toMs": to} {
		if v != nil && *v < 0 {
			return nil, huma.Error422UnprocessableEntity(name + " must be a whole number of milliseconds, 0 or more")
		}
	}
	if err := s.enrichmentNode(ctx, id); err != nil {
		return nil, err
	}
	sourceID, tr, err := s.transcriptSource(ctx, id)
	if err != nil {
		return nil, err
	}
	// Segments and words come from one read snapshot, so a re-transcription
	// committing in between cannot pair new segments with old words.
	var (
		rows  []sqlcgen.ListTranscriptSegmentsRow
		words []sqlcgen.ListTranscriptWordsRow
	)
	err = s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		if rows, err = q.ListTranscriptSegments(ctx, sourceID); err != nil {
			return err
		}
		if withWords {
			words, err = q.ListTranscriptWords(ctx, sourceID)
		}
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("get transcript segments", err)
	}
	out := &AssetTranscriptOutput{}
	out.Body.NodeID = id
	out.Body.Language = tr.Language
	out.Body.Model = tr.Model
	out.Body.State = tr.State
	out.Body.Error = tr.Error
	if sourceID != id {
		out.Body.SourceNodeID = sourceID
	}
	out.Body.Segments = make([]transcriptSegmentDTO, 0, len(rows))
	// wordFrom is the first word not yet placed: segments and words are both
	// ordered by start, and a word belongs to the last segment that starts
	// at or before it (the first segment for a word before every segment).
	wordFrom := 0
	for i, r := range rows {
		var segWords []transcriptWordDTO
		if withWords {
			next := int64(-1)
			if i+1 < len(rows) {
				next = rows[i+1].StartMs
			}
			for wordFrom < len(words) && (next < 0 || words[wordFrom].StartMs < next) {
				w := words[wordFrom]
				segWords = append(segWords, transcriptWordDTO{StartMs: w.StartMs, EndMs: w.EndMs, Word: w.Word})
				wordFrom++
			}
		}
		if from != nil && r.EndMs <= *from {
			continue
		}
		if to != nil && r.StartMs >= *to {
			continue
		}
		out.Body.Segments = append(out.Body.Segments, transcriptSegmentDTO{
			StartMs: r.StartMs, EndMs: r.EndMs, Text: r.Text, Words: segWords,
		})
	}
	if out.Body.Summary, err = s.transcriptSummary(ctx, sourceID, tr); err != nil {
		return nil, err
	}
	return out, nil
}

type TranscribeStatusOutput struct {
	Body struct {
		Enabled bool `json:"enabled"`
		// Configured is whether transcribe.url is set.
		Configured bool `json:"configured"`
		// Reachable is whether the engine answered GET /v1/models (only
		// checked when enabled and configured).
		Reachable bool   `json:"reachable"`
		Model     string `json:"model"`
		Language  string `json:"language,omitempty"`
		// Transcribed counts assets with a DONE transcript for the
		// configured model; Backlog those still to transcribe (new,
		// changed, another model, or a FAILED scan with retries left);
		// Failed and Skipped the scans that last ended FAILED (retried up
		// to 3 times) or SKIPPED for this model.
		Transcribed int64 `json:"transcribed"`
		Backlog     int64 `json:"backlog"`
		Failed      int64 `json:"failed"`
		Skipped     int64 `json:"skipped"`
	}
}

func boolInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (s *Server) handleTranscribeStatus(ctx context.Context, _ *struct{}) (*TranscribeStatusOutput, error) {
	out := &TranscribeStatusOutput{}
	c := s.cfg()
	if c == nil {
		return out, nil
	}
	cfg := transcribe.Config{
		Enabled: c.Transcribe.Enabled, URL: c.Transcribe.URL, Model: c.Transcribe.Model,
		Language: c.Transcribe.Language, Languages: c.Transcribe.Languages,
		MaxDurationMin: c.Transcribe.MaxDurationMin,
		WordTimestamps: c.Transcribe.WordTimestamps,
	}
	out.Body.Enabled = cfg.Enabled
	out.Body.Model = cfg.Model
	out.Body.Language = cfg.Language
	out.Body.Configured = strings.TrimSpace(cfg.URL) != ""
	if cfg.Usable() {
		out.Body.Reachable = s.upstream.transcribe.get(ctx, cfg.URL, func(ctx context.Context) bool {
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return transcribe.New(cfg.URL).Ping(pctx) == nil
		})
	}
	if cfg.Model == "" {
		return out, nil
	}
	rows, err := s.db.Reader.ListTranscriptStates(ctx, cfg.Model)
	if err != nil {
		return nil, huma.Error500InternalServerError("transcribe status", err)
	}
	for _, r := range rows {
		switch r.State {
		case "DONE":
			out.Body.Transcribed = r.Count
		case "FAILED":
			out.Body.Failed = r.Count
		case "SKIPPED":
			out.Body.Skipped = r.Count
		}
	}
	if out.Body.Backlog, err = s.db.Reader.CountTranscribeScanBacklog(ctx, sqlcgen.CountTranscribeScanBacklogParams{
		Model: cfg.Model, Exts: transcribe.CandidateExtensionsJSON(),
		MaxAttempts: transcribe.MaxAttempts, MaxDuration: int64(cfg.MaxDurationMinutes()),
		Words: boolInt64(cfg.WordTimestamps), FilterVersion: transcribe.FilterVersion,
		AllowedLangs: cfg.AllowedLanguagesJSON(),
	}); err != nil {
		return nil, huma.Error500InternalServerError("transcribe status", err)
	}
	return out, nil
}

// searchHit is one asset found through an auxiliary text index (spoken
// words or on-screen text). SourceID is the node whose text matched.
type searchHit struct {
	NodeID   int64
	SourceID int64
	Score    float64
}

// transcriptHits returns every asset whose spoken words match ftsQuery, with
// the node -> transcript owner map the list annotation needs. Hits also
// propagate from a master to its proxies and from audio to its video.
func (s *Server) transcriptHits(ctx context.Context, ftsQuery string) ([]searchHit, map[int64]int64, error) {
	if ftsQuery == "" || ftsQuery == `""` {
		return nil, nil, nil
	}
	rows, err := s.db.Reader.ListTranscriptFTSHits(ctx, ftsQuery)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("search transcripts", err)
	}
	if len(rows) == 0 {
		return nil, nil, nil
	}
	pairs, err := s.db.Reader.ListProxyMasters(ctx)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("list proxies", err)
	}
	audioPairs, err := s.db.Reader.ListAudioCompanionVideos(ctx)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("list audio companion videos", err)
	}
	related := make(map[int64][]int64, len(pairs)+len(audioPairs))
	for _, p := range pairs {
		related[p.MasterID] = append(related[p.MasterID], p.ProxyID)
	}
	for _, p := range audioPairs {
		related[p.AudioID] = append(related[p.AudioID], p.VideoID)
	}
	// Best (most negative) rank per node: the query joins these rows, so a
	// duplicate would duplicate an asset in the page.
	best := make(map[int64]searchHit, len(rows))
	add := func(h searchHit) {
		if cur, ok := best[h.NodeID]; !ok || h.Score < cur.Score {
			best[h.NodeID] = h
		}
	}
	for _, r := range rows {
		add(searchHit{NodeID: r.NodeID, SourceID: r.NodeID, Score: r.Score})
		for _, nodeID := range related[r.NodeID] {
			add(searchHit{NodeID: nodeID, SourceID: r.NodeID, Score: r.Score})
		}
	}
	hits := make([]searchHit, 0, len(best))
	sources := make(map[int64]int64, len(best))
	for _, h := range best {
		hits = append(hits, h)
		sources[h.NodeID] = h.SourceID
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].NodeID < hits[j].NodeID })
	return hits, sources, nil
}

// encodeTranscriptMatches turns the hits into the JSON array of [id, score]
// pairs the asset list query joins, or SQL NULL when there are none.
func encodeTranscriptMatches(hits []searchHit) (sql.NullString, error) {
	if len(hits) == 0 {
		return sql.NullString{}, nil
	}
	pairs := make([][2]float64, len(hits))
	for i, h := range hits {
		pairs[i] = [2]float64{float64(h.NodeID), h.Score}
	}
	raw, err := json.Marshal(pairs)
	if err != nil {
		return sql.NullString{}, err
	}
	return sql.NullString{String: string(raw), Valid: true}, nil
}

// annotateTranscriptMatches fills transcriptMatch on the page's assets that
// match q through their spoken words, using the earliest segment that
// carries a query term (falling back to the first segment).
func (s *Server) annotateTranscriptMatches(ctx context.Context, queries *sqlcgen.Queries, rows []sqlcgen.MediaNode, sources map[int64]int64, q string) (map[int64]transcriptMatchDTO, error) {
	if len(sources) == 0 || len(rows) == 0 {
		return nil, nil
	}
	out := make(map[int64]transcriptMatchDTO)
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
	segRows, err := queries.ListTranscriptSegmentsForNodes(ctx, string(raw))
	if err != nil {
		return nil, huma.Error500InternalServerError("get transcript segments", err)
	}
	bySource := make(map[int64][]sqlcgen.ListTranscriptSegmentsForNodesRow, len(ids))
	for _, r := range segRows {
		bySource[r.NodeID] = append(bySource[r.NodeID], r)
	}
	terms := transcriptTerms(q)
	for nodeID, source := range ownerOf {
		segs := bySource[source]
		if len(segs) == 0 {
			continue
		}
		match := segs[0]
		for _, seg := range segs {
			if segmentHasTerm(seg.Text, terms) {
				match = seg
				break
			}
		}
		out[nodeID] = transcriptMatchDTO{StartMs: match.StartMs, Text: match.Text}
	}
	return out, nil
}

// transcriptTerms splits a q= value the same way assetFTSQuery does, for
// locating the matching segment inside a transcript.
func transcriptTerms(q string) []string {
	fields := strings.FieldsFunc(q, func(r rune) bool {
		return r != '%' && !unicode.IsLetter(r) && !unicode.IsNumber(r) &&
			!unicode.IsMark(r) && !unicode.Is(unicode.Co, r)
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		out = append(out, strings.ToLower(f))
	}
	return out
}

// segmentHasTerm reports whether text carries any term as a word prefix,
// mirroring the FTS prefix query.
func segmentHasTerm(text string, terms []string) bool {
	if len(terms) == 0 {
		return false
	}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
	for _, w := range words {
		for _, t := range terms {
			if strings.HasPrefix(w, t) {
				return true
			}
		}
	}
	return false
}
