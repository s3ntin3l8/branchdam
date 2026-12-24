package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/llm"
	"github.com/s3ntin3l8/branchdam/internal/summarize"
)

type summaryOut struct {
	NodeID       int64 `json:"nodeId"`
	SourceNodeID int64 `json:"sourceNodeId"`
	Summary      *struct {
		Text     string `json:"text"`
		Chapters []struct {
			StartMs int64  `json:"startMs"`
			Title   string `json:"title"`
		} `json:"chapters"`
		Model     string `json:"model"`
		CreatedAt string `json:"createdAt"`
	} `json:"summary"`
}

func TestTranscriptSummaryRoutes(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedTranscript(t, database)
	ctx := context.Background()
	tr, err := database.Reader.GetTranscript(ctx, seed.node.ID)
	require.NoError(t, err)
	seedTranscriptStamp := summaryStamp(tr)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertTranscriptSummary(ctx, sqlcgen.UpsertTranscriptSummaryParams{
			NodeID: seed.node.ID, Summary: "Ein Wetterbericht.", Chapters: `[{"startMs":3400,"title":"Hafen"}]`,
			Model: "qwen2.5:7b", Stamp: seedTranscriptStamp, State: "DONE",
		})
		return err
	}))
	reader, _ := mintSessionForUser(t, database, srv.localAuth.users, "sum-reader", false, "local")
	admin, _ := mintSessionForUser(t, database, srv.localAuth.users, "sum-admin", true, "local")
	handler := srv.Handler()
	path := func(id int64) string { return "/api/v1/assets/" + strconv.FormatInt(id, 10) + "/transcript" }
	call := func(method, p, cookie string) int {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(method, p, cookie, nil))
		return rr.Code
	}

	got := getJSON[summaryOut](t, handler, withSessionCookie(http.MethodGet, path(seed.node.ID), reader, nil))
	require.NotNil(t, got.Summary)
	assert.Equal(t, "Ein Wetterbericht.", got.Summary.Text)
	assert.Equal(t, "qwen2.5:7b", got.Summary.Model)
	assert.NotEmpty(t, got.Summary.CreatedAt)
	require.Len(t, got.Summary.Chapters, 1)
	assert.EqualValues(t, 3400, got.Summary.Chapters[0].StartMs)

	// A proxy shows its master's summary.
	proxy := getJSON[summaryOut](t, handler, withSessionCookie(http.MethodGet, path(seed.proxy.ID), reader, nil))
	assert.Equal(t, seed.node.ID, proxy.SourceNodeID)
	require.NotNil(t, proxy.Summary)
	assert.Equal(t, "Ein Wetterbericht.", proxy.Summary.Text)

	var row sqlcgen.TranscriptSummary
	// Removing and regenerating are admin actions.
	assert.Equal(t, http.StatusForbidden, call(http.MethodDelete, path(seed.proxy.ID)+"/summary", reader))
	assert.Equal(t, http.StatusForbidden, call(http.MethodPost, path(seed.proxy.ID)+"/summary", reader))

	// DELETE through the proxy removes the master's summary and leaves a
	// tombstone for the current transcript.
	require.Equal(t, http.StatusOK, call(http.MethodDelete, path(seed.proxy.ID)+"/summary", admin))
	after := getJSON[summaryOut](t, handler, withSessionCookie(http.MethodGet, path(seed.node.ID), reader, nil))
	assert.Nil(t, after.Summary)
	row, err = database.Reader.GetTranscriptSummary(ctx, seed.node.ID)
	require.NoError(t, err)
	assert.Equal(t, "DELETED", row.State)
	assert.Equal(t, seedTranscriptStamp, row.Stamp)
	assert.Empty(t, row.Summary)

	// POST re-queues it: the row is gone, so the worker's candidate query
	// picks the transcript up again.
	require.Equal(t, http.StatusOK, call(http.MethodPost, path(seed.node.ID)+"/summary", admin))
	_, err = database.Reader.GetTranscriptSummary(ctx, seed.node.ID)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	backlog, err := database.Reader.CountSummaryBacklog(ctx, sqlcgen.CountSummaryBacklogParams{Model: "qwen2.5:7b", MaxAttempts: 3})
	require.NoError(t, err)
	assert.EqualValues(t, 1, backlog)

	// A summary of an older transcript is stale and not shown.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertTranscriptSummary(ctx, sqlcgen.UpsertTranscriptSummaryParams{
			NodeID: seed.node.ID, Summary: "Alt.", Chapters: "[]", Model: "qwen2.5:7b",
			Stamp: "900:100|Systran/faster-whisper-large-v3-turbo|1", State: "DONE",
		})
		return err
	}))
	stale := getJSON[summaryOut](t, handler, withSessionCookie(http.MethodGet, path(seed.node.ID), reader, nil))
	assert.Nil(t, stale.Summary)

	// An asset without a transcript has no summary to act on.
	assert.Equal(t, http.StatusNotFound, call(http.MethodDelete, path(seed.none.ID)+"/summary", admin))
}

func TestSkippedTranscriptSummaryRoutes(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	seed := seedTranscript(t, database)
	ctx := context.Background()
	const model = "qwen2.5:7b"
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.DeleteTranscriptSegments(ctx, seed.node.ID); err != nil {
			return err
		}
		if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
			NodeID: seed.node.ID, StartMs: 0, EndMs: 3200, Text: "Guten Tag.",
		}); err != nil {
			return err
		}
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: seed.node.ID, Stamp: "2000:100", Language: "german", Model: "whisper", State: "DONE",
		})
	}))
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("short transcript caused an LLM request to %s", r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(endpoint.Close)
	worker := summarize.NewWorker(database, func() llm.Config {
		return llm.Config{Enabled: true, SummariesEnabled: true, BaseURL: endpoint.URL, Model: model}
	}, nil)
	_, err := worker.Run(ctx)
	require.NoError(t, err)
	row, err := database.Reader.GetTranscriptSummary(ctx, seed.node.ID)
	require.NoError(t, err)
	require.Equal(t, "SKIPPED", row.State)

	handler := srv.Handler()
	admin, adminID := mintSessionForUser(t, database, srv.localAuth.users, "skip-admin", true, "local")
	path := "/api/v1/assets/" + strconv.FormatInt(seed.node.ID, 10) + "/transcript"
	got := getJSON[map[string]any](t, handler, withSessionCookie(http.MethodGet, path, admin, nil))
	assert.NotContains(t, got, "summary")
	assert.Len(t, got["segments"], 1)
	enrichmentPath := "/api/v1/assets/" + strconv.FormatInt(seed.node.ID, 10) + "/enrichment"
	status := getJSON[struct{ Summary enrichmentEntryDTO }](t, handler, withSessionCookie(http.MethodGet, enrichmentPath, admin, nil))
	assert.Equal(t, entryOf(enrichNotApplicable, ""), status.Summary)

	token, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	session := dialMCP(t, handler, token)
	args := map[string]any{"id": seed.node.ID}
	for _, tool := range []string{"get_transcript", "get_asset"} {
		res := callMCP(t, session, tool, args)
		require.False(t, res.IsError, "%s: %s", tool, mcpText(res))
		body := structuredMap(t, res)
		if tool == "get_asset" {
			body, _ = body["transcript"].(map[string]any)
			require.NotNil(t, body)
		}
		assert.NotContains(t, body, "summary")
	}

	failed, err := database.Reader.CountFailedSummary(ctx, sqlcgen.CountFailedSummaryParams{Model: model})
	require.NoError(t, err)
	assert.Zero(t, failed)
	failures, err := database.Reader.ListFailedSummary(ctx, sqlcgen.ListFailedSummaryParams{Model: model, Lim: 10})
	require.NoError(t, err)
	assert.Empty(t, failures)
	backlogParams := sqlcgen.CountSummaryBacklogParams{Model: model, MaxAttempts: summarize.MaxAttempts}
	backlog, err := database.Reader.CountSummaryBacklog(ctx, backlogParams)
	require.NoError(t, err)
	assert.Zero(t, backlog)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, path+"/summary", admin, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	backlog, err = database.Reader.CountSummaryBacklog(ctx, backlogParams)
	require.NoError(t, err)
	assert.EqualValues(t, 1, backlog)
	_, err = worker.Run(ctx)
	require.NoError(t, err)
	row, err = database.Reader.GetTranscriptSummary(ctx, seed.node.ID)
	require.NoError(t, err)
	assert.Equal(t, "SKIPPED", row.State)
}

// The summary actions are not MCP read routes.
func TestTranscriptSummaryIsNotAnEnrichmentRead(t *testing.T) {
	t.Parallel()
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		assert.False(t, isTranscriptReadAPI(m, "/api/v1/assets/7/transcript/summary"), m)
	}
}

type llmStatusOut struct {
	Enabled          bool   `json:"enabled"`
	SummariesEnabled bool   `json:"summariesEnabled"`
	Configured       bool   `json:"configured"`
	Reachable        bool   `json:"reachable"`
	Model            string `json:"model"`
	Host             string `json:"host"`
	PrivateEndpoint  bool   `json:"privateEndpoint"`
	Backlog          int64  `json:"backlog"`
}

type llmTestOut struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// fakeLLMServer answers /v1/models only for the expected bearer key and
// records the keys it saw.
type fakeLLMServer struct {
	mu   sync.Mutex
	want string
	seen []string
}

func (f *fakeLLMServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := r.Header.Get("Authorization")
	f.seen = append(f.seen, auth)
	if auth != "Bearer "+f.want || r.URL.Path != "/v1/models" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_, _ = io.WriteString(w, `{"object":"list","data":[]}`)
}

func putSettings(t *testing.T, handler http.Handler, cookie string, set map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"set": set})
	require.NoError(t, err)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, "/api/v1/settings", cookie, body))
	return rr
}

// Every llm.* value set through the settings API is used by the very next
// client call, with no restart; the key is stored but never echoed back.
func TestLLMSettingsAreLiveAndKeyIsNotEchoed(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	admin, _ := mintSessionForUser(t, database, srv.localAuth.users, "llm-admin", true, "local")
	handler := srv.Handler()
	test := func() llmTestOut {
		return getJSON[llmTestOut](t, handler, withSessionCookie(http.MethodPost, "/api/v1/llm/test", admin, nil))
	}

	// Off by default: Test connection sends nothing.
	assert.Equal(t, "Enable the LLM first.", test().Error)

	first := &fakeLLMServer{want: "key-one"}
	one := httptest.NewServer(first)
	defer one.Close()
	rr := putSettings(t, handler, admin, map[string]any{
		"llm.enabled": true, "llm.baseUrl": one.URL, "llm.model": "qwen2.5:7b", "llm.apiKey": "key-one",
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.NotContains(t, rr.Body.String(), "key-one", "PUT response echoes the key")
	assert.True(t, test().OK)

	// The settings read never returns the key in clear.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/settings", admin, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	assert.NotContains(t, rr.Body.String(), "key-one")
	row := struct {
		Fields []struct {
			Key      string `json:"key"`
			Secret   bool   `json:"secret"`
			HasValue bool   `json:"hasValue"`
			Value    any    `json:"value"`
		} `json:"fields"`
	}{}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &row))
	found := false
	for _, f := range row.Fields {
		if f.Key == "llm.apiKey" {
			found = true
			assert.True(t, f.Secret)
			assert.True(t, f.HasValue)
			assert.Empty(t, f.Value)
		}
	}
	assert.True(t, found, "llm.apiKey missing from GET /api/v1/settings")

	// Re-pointing the endpoint without re-entering the key is refused, so
	// the stored key never follows a new URL.
	second := &fakeLLMServer{want: "key-two"}
	two := httptest.NewServer(second)
	defer two.Close()
	rr = putSettings(t, handler, admin, map[string]any{"llm.baseUrl": two.URL})
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
	assert.Empty(t, second.seen)

	// URL and key together: the next call goes to the new host with the
	// new key.
	rr = putSettings(t, handler, admin, map[string]any{"llm.baseUrl": two.URL, "llm.apiKey": "key-two"})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.True(t, test().OK)
	assert.Equal(t, []string{"Bearer key-two"}, second.seen)

	// A model change is visible to the status route at once.
	require.Equal(t, http.StatusOK, putSettings(t, handler, admin, map[string]any{"llm.model": "llama3.1:8b"}).Code)
	st := getJSON[llmStatusOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/llm/status", admin, nil))
	assert.Equal(t, "llama3.1:8b", st.Model)
	assert.True(t, st.Reachable)
	// httptest listens on loopback: private.
	assert.True(t, st.PrivateEndpoint)
	assert.Equal(t, strings.TrimPrefix(two.URL, "http://"), st.Host)

	// The card polls the status route; repeated polls reuse the health
	// check instead of pinging the endpoint on every request.
	second.mu.Lock()
	before := len(second.seen)
	second.mu.Unlock()
	for range 3 {
		st = getJSON[llmStatusOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/llm/status", admin, nil))
		assert.True(t, st.Reachable)
	}
	second.mu.Lock()
	assert.Equal(t, before, len(second.seen), "status polls pinged the endpoint again")
	second.mu.Unlock()
}

func TestLLMStatusWarnsForPublicEndpoint(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	admin, _ := mintSessionForUser(t, database, srv.localAuth.users, "llm-admin", true, "local")
	handler := srv.Handler()
	for url, private := range map[string]bool{
		"https://api.openai.com/v1": false,
		"http://ollama:11434":       true,
		"http://127.0.0.1:11434":    true,
	} {
		// llm.enabled stays off, so the status route pings nothing.
		require.Equal(t, http.StatusOK, putSettings(t, handler, admin, map[string]any{"llm.baseUrl": url}).Code)
		st := getJSON[llmStatusOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/llm/status", admin, nil))
		assert.Equal(t, private, st.PrivateEndpoint, url)
		assert.False(t, st.Enabled)
		assert.False(t, st.Reachable)
	}
}

func TestLLMRoutesRequireAdmin(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	reader, _ := mintSessionForUser(t, database, srv.localAuth.users, "llm-reader", false, "local")
	for _, req := range []*http.Request{
		withSessionCookie(http.MethodPost, "/api/v1/llm/test", reader, nil),
		withSessionCookie(http.MethodGet, "/api/v1/llm/status", reader, nil),
		withSessionCookie(http.MethodGet, "/api/v1/llm/models", reader, nil),
	} {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		assert.Equal(t, http.StatusForbidden, rr.Code, req.Method+" "+req.URL.Path)
	}
}

type llmModelsOut struct {
	Models []string `json:"models"`
	Error  string   `json:"error"`
}

func TestLLMModelsRoute(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	admin, _ := mintSessionForUser(t, database, srv.localAuth.users, "llm-admin", true, "local")
	var skew time.Duration
	srv.upstream.llmModels.now = func() time.Time { return clock.Real().Add(skew) }
	handler := srv.Handler()
	get := func() llmModelsOut {
		return getJSON[llmModelsOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/llm/models", admin, nil))
	}

	// Disabled: nothing is sent, the error says why, the list is empty.
	out := get()
	assert.Equal(t, "Enable the LLM first.", out.Error)
	assert.Empty(t, out.Models)

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" || r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"b-model"},{"id":"a-model"}]}`)
	}))
	rr := putSettings(t, handler, admin, map[string]any{"llm.enabled": true, "llm.baseUrl": up.URL, "llm.apiKey": "k"})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	out = get()
	assert.Empty(t, out.Error)
	assert.Equal(t, []string{"a-model", "b-model"}, out.Models)

	// Upstream down: the cached list stands until the TTL passes, then 200
	// with an error and no models.
	up.Close()
	assert.Equal(t, []string{"a-model", "b-model"}, get().Models)
	skew = upstreamCacheTTL
	out = get()
	assert.NotEmpty(t, out.Error)
	assert.Empty(t, out.Models)
}
