package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

type transcriptSeed struct {
	node  sqlcgen.MediaNode
	proxy sqlcgen.MediaNode
	none  sqlcgen.MediaNode
}

// seedTranscript creates a master with a German transcript, a proxy of it,
// and a second asset without a transcript.
func seedTranscript(t *testing.T, database *db.DB) transcriptSeed {
	t.Helper()
	ctx := context.Background()
	var seed transcriptSeed
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "transcripts", RootPath: "/transcripts", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		insert := func(name string) (sqlcgen.MediaNode, error) {
			return q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "tr-" + name, StorageLocationID: loc.ID, FilePath: "/transcripts/" + name,
				FileName: name, FileExt: ".mp4", SizeBytes: 100, MtimeUnix: 1000,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
		}
		master, err := insert("talk.mp4")
		if err != nil {
			return err
		}
		proxy, err := insert("talk_proxy.mp4")
		if err != nil {
			return err
		}
		other, err := insert("silent.mp4")
		if err != nil {
			return err
		}
		none, err := insert("nothing.mp4")
		if err != nil {
			return err
		}
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master.ID, TargetNodeID: proxy.ID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		}); err != nil {
			return err
		}
		const model = "Systran/faster-whisper-large-v3-turbo"
		for _, seg := range []sqlcgen.InsertTranscriptSegmentParams{
			{NodeID: master.ID, StartMs: 0, EndMs: 3200, Text: "Guten Tag, heute sprechen wir über das Wetter."},
			{NodeID: master.ID, StartMs: 3400, EndMs: 6100, Text: "Morgen regnet es im Hafen."},
		} {
			if err := q.InsertTranscriptSegment(ctx, seg); err != nil {
				return err
			}
		}
		// The transcripts triggers build the node's FTS row from the
		// segments, so the upsert follows their inserts, as in the worker.
		if err := q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: master.ID, Language: "german", Model: model, Stamp: "1000:100",
			State: "DONE", Error: "", Attempts: 0,
		}); err != nil {
			return err
		}
		if err := q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: other.ID, Language: "", Model: model, Stamp: "1000:100",
			State: "SKIPPED", Error: "no audio stream",
		}); err != nil {
			return err
		}
		seed.node, seed.proxy, seed.none = master, proxy, none
		return nil
	}))
	return seed
}

// TestTranscriptReadPATScope: an MCP read token reads the plain transcript
// route like the faces and fields sub-resources, not through the admin
// catch-all.
func TestTranscriptReadPATScope(t *testing.T) {
	t.Parallel()
	if scope, ok := enrichmentPATScope(http.MethodGet, "/api/v1/assets/7/transcript"); !ok || scope != "tags-read" {
		t.Fatalf("GET transcript scope = %q, %v; want tags-read, true", scope, ok)
	}
	if _, ok := enrichmentPATScope(http.MethodPost, "/api/v1/assets/7/transcript"); ok {
		t.Fatal("POST transcript resolved to an enrichment scope")
	}
}

func TestListAssetsTranscriptMatch(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedTranscript(t, database)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "tr-user", false, "local")
	handler := srv.Handler()

	type listOut struct {
		Assets []struct {
			ID              int64  `json:"id"`
			FileName        string `json:"fileName"`
			TranscriptMatch *struct {
				StartMs int64  `json:"startMs"`
				Text    string `json:"text"`
			} `json:"transcriptMatch"`
		} `json:"assets"`
		Total int64 `json:"total"`
	}

	// A word only in the transcript finds the master and, through it, the
	// proxy.
	res := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=Hafen&stack=false", cookie, nil))
	require.EqualValues(t, 2, res.Total)
	require.Len(t, res.Assets, 2)
	byID := map[int64]int{}
	for i, a := range res.Assets {
		byID[a.ID] = i
	}
	require.Contains(t, byID, seed.node.ID)
	require.Contains(t, byID, seed.proxy.ID)
	for _, id := range []int64{seed.node.ID, seed.proxy.ID} {
		match := res.Assets[byID[id]].TranscriptMatch
		require.NotNil(t, match, "asset %d has no transcriptMatch", id)
		assert.EqualValues(t, 3400, match.StartMs)
		assert.Contains(t, match.Text, "Morgen regnet es im Hafen")
	}

	// q= ANDs its terms across the whole transcript: "Wetter" is in the
	// first segment and "Hafen" in the second, and both still match.
	cross := getJSON[listOut](t, handler,
		withSessionCookie(http.MethodGet, "/api/v1/assets?q=Wetter%20Hafen&stack=false", cookie, nil))
	require.EqualValues(t, 2, cross.Total)
	require.Len(t, cross.Assets, 2)
	for _, a := range cross.Assets {
		require.NotNil(t, a.TranscriptMatch)
		assert.EqualValues(t, 0, a.TranscriptMatch.StartMs)
		assert.Contains(t, a.TranscriptMatch.Text, "Wetter")
	}

	// A file-name match alone carries no transcriptMatch.
	byName := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=silent", cookie, nil))
	require.Len(t, byName.Assets, 1)
	assert.Nil(t, byName.Assets[0].TranscriptMatch)

	// A word nobody said and no file carries finds nothing.
	none := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=Regenbogen", cookie, nil))
	assert.Empty(t, none.Assets)
}

func TestAssetTranscriptRoute(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedTranscript(t, database)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "tr-user", false, "local")
	handler := srv.Handler()

	type transcriptOut struct {
		NodeID       int64  `json:"nodeId"`
		SourceNodeID int64  `json:"sourceNodeId"`
		Language     string `json:"language"`
		Model        string `json:"model"`
		State        string `json:"state"`
		Segments     []struct {
			StartMs int64  `json:"startMs"`
			EndMs   int64  `json:"endMs"`
			Text    string `json:"text"`
		} `json:"segments"`
	}

	got := getJSON[transcriptOut](t, handler,
		withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(seed.node.ID, 10)+"/transcript", cookie, nil))
	assert.Equal(t, seed.node.ID, got.NodeID)
	assert.Equal(t, "german", got.Language)
	assert.Equal(t, "DONE", got.State)
	require.Len(t, got.Segments, 2)
	assert.EqualValues(t, 3400, got.Segments[1].StartMs)
	assert.Equal(t, "Morgen regnet es im Hafen.", got.Segments[1].Text)

	// A proxy returns its master's transcript and says whose it is.
	proxy := getJSON[transcriptOut](t, handler,
		withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(seed.proxy.ID, 10)+"/transcript", cookie, nil))
	assert.Equal(t, seed.proxy.ID, proxy.NodeID)
	assert.Equal(t, seed.node.ID, proxy.SourceNodeID)
	require.Len(t, proxy.Segments, 2)

	// An asset that was never transcribed is a 404.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(seed.none.ID, 10)+"/transcript", cookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)
}

func TestAudioCompanionTranscript(t *testing.T) {
	t.Parallel()
	env := newCompanionHTTPTestEnv(t)
	video := env.seedNode(t, "dji/slow.MP4")
	audio := env.seedNode(t, "dji/slow.AAC")
	env.link(t, video.ID, audio.ID, "DERIVED_FROM")
	ctx := t.Context()
	const words = "Inspect the lighthouse"
	seg := transcriptSegmentDTO{StartMs: 1200, EndMs: 2500, Text: words}
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
			NodeID: audio.ID, StartMs: seg.StartMs, EndMs: seg.EndMs, Text: seg.Text,
		}); err != nil {
			return err
		}
		if err := q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: audio.ID, Model: "whisper", Language: "en", Stamp: "1000:100", State: "DONE",
		}); err != nil {
			return err
		}
		tr, err := q.GetTranscript(ctx, audio.ID)
		if err != nil {
			return err
		}
		_, err = q.UpsertTranscriptSummary(ctx, sqlcgen.UpsertTranscriptSummaryParams{
			NodeID: audio.ID, Model: "llm", Stamp: summaryStamp(tr), State: "DONE",
			Summary: "A lighthouse inspection", Chapters: `[{"startMs":1200,"title":"Inspection"}]`,
		})
		return err
	}))

	assetPath := fmt.Sprintf("/api/v1/assets/%d", video.ID)
	checkTranscript := func() {
		t.Helper()
		rr := env.get(t, assetPath+"/transcript")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out AssetTranscriptOutput
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out.Body))
		assert.Equal(t, video.ID, out.Body.NodeID)
		assert.Equal(t, audio.ID, out.Body.SourceNodeID)
		assert.Equal(t, []transcriptSegmentDTO{seg}, out.Body.Segments)
		require.NotNil(t, out.Body.Summary)
		assert.Equal(t, "A lighthouse inspection", out.Body.Summary.Text)
		assert.Equal(t, []transcriptChapterDTO{{StartMs: 1200, Title: "Inspection"}}, out.Body.Summary.Chapters)
	}
	checkTranscript()

	// A normal worker pass records that the video has no audio stream.
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: video.ID, Model: "whisper", State: "SKIPPED", Error: "no audio stream",
		})
	}))
	checkTranscript()
	rr := env.get(t, assetPath+"/enrichment")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var enrichment enrichOut
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &enrichment))
	assert.Equal(t, "done", enrichment.Transcript.State)
	assert.Equal(t, "from the audio companion", enrichment.Transcript.Reason)
	assert.Equal(t, "done", enrichment.Summary.State)
	assert.Equal(t, "from the audio companion", enrichment.Summary.Reason)

	rr = env.get(t, "/api/v1/assets?q=lighthouse")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var list ListAssetsOutput
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list.Body))
	require.EqualValues(t, 1, list.Body.Total)
	require.Len(t, list.Body.Assets, 1)
	assert.Equal(t, video.ID, list.Body.Assets[0].ID)
	assert.Equal(t, &transcriptMatchDTO{StartMs: seg.StartMs, Text: words}, list.Body.Assets[0].TranscriptMatch)
}

func TestTranscribeStatusRoute(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seedTranscript(t, database)
	const model = "Systran/faster-whisper-large-v3-turbo"
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{Transcribe: config.Transcribe{
		Enabled: true, URL: "http://127.0.0.1:1", Model: model, Language: "auto", MaxDurationMin: 120,
	}}}
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "tr-user", false, "local")

	st := getJSON[struct {
		Enabled     bool   `json:"enabled"`
		Configured  bool   `json:"configured"`
		Reachable   bool   `json:"reachable"`
		Model       string `json:"model"`
		Transcribed int64  `json:"transcribed"`
		Backlog     int64  `json:"backlog"`
		Failed      int64  `json:"failed"`
		Skipped     int64  `json:"skipped"`
	}](t, srv.Handler(), withSessionCookie(http.MethodGet, "/api/v1/transcribe/status", cookie, nil))
	assert.True(t, st.Enabled)
	assert.True(t, st.Configured)
	assert.False(t, st.Reachable, "an unreachable engine must not report reachable")
	assert.Equal(t, model, st.Model)
	assert.EqualValues(t, 1, st.Transcribed)
	assert.EqualValues(t, 1, st.Skipped)
	// talk_proxy.mp4 is a proxy (transcribed through its master), the master
	// and the silent clip carry a matching stamp/model (DONE and SKIPPED),
	// and only nothing.mp4 has no transcript: one.
	assert.EqualValues(t, 1, st.Backlog)

	// With word timestamps on, the master's DONE transcript (which never
	// asked) is a candidate again: it joins the backlog.
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{Transcribe: config.Transcribe{
		Enabled: true, URL: "http://127.0.0.1:1", Model: model, Language: "auto", MaxDurationMin: 120,
		WordTimestamps: true,
	}}}
	st2 := getJSON[struct {
		Backlog int64 `json:"backlog"`
	}](t, srv.Handler(), withSessionCookie(http.MethodGet, "/api/v1/transcribe/status", cookie, nil))
	assert.EqualValues(t, 2, st2.Backlog)
}

func TestMCPTranscriptTools(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	seed := seedTranscript(t, database)
	_, bobID := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	token, _, err := patSvc.Mint(context.Background(), bobID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	handler := srv.Handler()
	session := dialMCP(t, handler, token)

	res := callMCP(t, session, "get_transcript", map[string]any{"id": seed.node.ID})
	require.False(t, res.IsError, "get_transcript: %s", mcpText(res))
	body := structuredMap(t, res)
	assert.Equal(t, "german", body["language"])
	segments, _ := body["segments"].([]any)
	require.Len(t, segments, 2)
	assert.Contains(t, mcpText(res), "2 segments")

	detail := callMCP(t, session, "get_asset", map[string]any{"id": seed.node.ID})
	require.False(t, detail.IsError, "get_asset: %s", mcpText(detail))
	asset := structuredMap(t, detail)
	excerpt, ok := asset["transcript"].(map[string]any)
	require.True(t, ok, "get_asset has no transcript excerpt: %v", asset["transcript"])
	assert.Equal(t, "german", excerpt["language"])
	assert.Equal(t, float64(2), excerpt["segments"])
	assert.Contains(t, excerpt["excerpt"], "Guten Tag")

	// Untranscribed assets: get_transcript is an error, get_asset's
	// transcript is null.
	missing := callMCP(t, session, "get_transcript", map[string]any{"id": seed.none.ID})
	require.True(t, missing.IsError)
	noTranscript := callMCP(t, session, "get_asset", map[string]any{"id": seed.none.ID})
	require.False(t, noTranscript.IsError, "get_asset: %s", mcpText(noTranscript))
	assert.Nil(t, structuredMap(t, noTranscript)["transcript"])
}

// seedTranscriptWords adds word timestamps to the seeded master's two
// segments (0..3200 and 3400..6100) and marks the transcript as having asked.
func seedTranscriptWords(t *testing.T, database *db.DB, nodeID int64) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, w := range []sqlcgen.InsertTranscriptWordParams{
			{NodeID: nodeID, StartMs: 0, EndMs: 900, Word: "Guten"},
			{NodeID: nodeID, StartMs: 1000, EndMs: 2000, Word: "Tag,"},
			{NodeID: nodeID, StartMs: 3400, EndMs: 4400, Word: "Morgen"},
			{NodeID: nodeID, StartMs: 4500, EndMs: 6100, Word: "regnet"},
		} {
			if err := q.InsertTranscriptWord(ctx, w); err != nil {
				return err
			}
		}
		tr, err := q.GetTranscript(ctx, nodeID)
		if err != nil {
			return err
		}
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: nodeID, Language: tr.Language, Model: tr.Model, Stamp: tr.Stamp, State: tr.State,
			WordsRequested: 1, WordsReturned: 1,
		})
	}))
}

func TestMCPTranscriptWordsAndWindow(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	seed := seedTranscript(t, database)
	seedTranscriptWords(t, database, seed.node.ID)
	_, bobID := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	token, _, err := patSvc.Mint(context.Background(), bobID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)
	handler := srv.Handler()
	session := dialMCP(t, handler, token)

	// Default output carries no words, even though some are stored.
	plain := callMCP(t, session, "get_transcript", map[string]any{"id": seed.node.ID})
	require.False(t, plain.IsError, mcpText(plain))
	explicitOff := callMCP(t, session, "get_transcript", map[string]any{"id": seed.node.ID, "words": false})
	require.False(t, explicitOff.IsError, mcpText(explicitOff))
	plainJSON, err := json.Marshal(structuredMap(t, plain))
	require.NoError(t, err)
	offJSON, err := json.Marshal(structuredMap(t, explicitOff))
	require.NoError(t, err)
	assert.JSONEq(t, string(plainJSON), string(offJSON))
	assert.NotContains(t, string(plainJSON), `"words"`)

	// words=true nests each word in its segment.
	res := callMCP(t, session, "get_transcript", map[string]any{"id": seed.node.ID, "words": true})
	require.False(t, res.IsError, mcpText(res))
	segs, _ := structuredMap(t, res)["segments"].([]any)
	require.Len(t, segs, 2)
	first := segs[0].(map[string]any)
	second := segs[1].(map[string]any)
	assert.Equal(t, []any{
		map[string]any{"startMs": float64(0), "endMs": float64(900), "word": "Guten"},
		map[string]any{"startMs": float64(1000), "endMs": float64(2000), "word": "Tag,"},
	}, first["words"])
	secondWords, _ := second["words"].([]any)
	require.Len(t, secondWords, 2)
	assert.Equal(t, "Morgen", secondWords[0].(map[string]any)["word"])

	// fromMs/toMs bound the segments: a window inside the second segment.
	res = callMCP(t, session, "get_transcript", map[string]any{"id": seed.node.ID, "fromMs": 4000, "words": true})
	require.False(t, res.IsError, mcpText(res))
	segs, _ = structuredMap(t, res)["segments"].([]any)
	require.Len(t, segs, 1)
	assert.EqualValues(t, 3400, segs[0].(map[string]any)["startMs"])
	assert.Len(t, segs[0].(map[string]any)["words"], 2, "words stay with their segment, not trimmed to the window")

	res = callMCP(t, session, "get_transcript", map[string]any{"id": seed.node.ID, "toMs": 3400})
	require.False(t, res.IsError, mcpText(res))
	segs, _ = structuredMap(t, res)["segments"].([]any)
	require.Len(t, segs, 1, "a segment starting at toMs is outside the window")
	assert.EqualValues(t, 0, segs[0].(map[string]any)["startMs"])

	res = callMCP(t, session, "get_transcript", map[string]any{"id": seed.node.ID, "fromMs": 3200, "toMs": 3400})
	require.False(t, res.IsError, mcpText(res))
	segs, _ = structuredMap(t, res)["segments"].([]any)
	assert.Empty(t, segs, "the gap between segments holds none")

	for _, arg := range []string{"fromMs", "toMs"} {
		res = callMCP(t, session, "get_transcript", map[string]any{"id": seed.node.ID, arg: -1})
		assert.True(t, res.IsError, "negative %s is rejected like the route does", arg)
	}
}

func TestTranscriptRouteWordsQuery(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedTranscript(t, database)
	seedTranscriptWords(t, database, seed.node.ID)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "tr-route", false, "local")
	path := "/api/v1/assets/" + strconv.FormatInt(seed.node.ID, 10) + "/transcript"
	type out struct {
		Segments []transcriptSegmentDTO `json:"segments"`
	}
	read := func(query string) (out, string) {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodGet, path+query, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var o out
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &o))
		return o, rr.Body.String()
	}
	plain, raw := read("")
	require.Len(t, plain.Segments, 2)
	assert.NotContains(t, raw, "words")
	withWords, _ := read("?words=true")
	assert.Len(t, withWords.Segments[0].Words, 2)
	windowed, _ := read("?fromMs=3300&toMs=9000&words=true")
	require.Len(t, windowed.Segments, 1)
	assert.Equal(t, "Morgen", windowed.Segments[0].Words[0].Word)
}
