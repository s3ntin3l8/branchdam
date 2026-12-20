package httpapi

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// fakeCLIP encodes every query as e0; a node's vector [s, sqrt(1-s^2)]
// therefore scores exactly s.
type fakeCLIP struct {
	down  atomic.Bool
	calls atomic.Int64
}

func (f *fakeCLIP) Ping(context.Context) error {
	if f.down.Load() {
		return smartsearch.ErrUnavailable
	}
	return nil
}

func (f *fakeCLIP) EncodeImage(context.Context, []byte) ([]float32, error) {
	return nil, errors.New("unused")
}

func (f *fakeCLIP) EncodeText(context.Context, string) ([]float32, error) {
	f.calls.Add(1)
	if f.down.Load() {
		return nil, fmt.Errorf("clip textual: %w", smartsearch.ErrUnavailable)
	}
	return []float32{1, 0}, nil
}

func scoreVec(s float64) []float32 { return []float32{float32(s), float32(math.Sqrt(1 - s*s))} }

func TestListAssetsSmart(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	userCookie, userID := mintSessionForUser(t, database, srv.localAuth.users, "smartuser", false, "local")
	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 3}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	fake := &fakeCLIP{}
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return fake })

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "smart", RootPath: "/smart", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for _, name := range []string{"top1", "top2", "top3", "top4", "anna", "sea", "weak", "master", "proxy", "trashed"} {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "smart-" + name, StorageLocationID: loc.ID, FilePath: "/smart/" + name + ".mp4", FileName: name + ".mp4",
				FileExt: ".mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[name] = n.ID
		}
		if err := q.MarkNodeTrashed(ctx, ids["trashed"]); err != nil {
			return err
		}
		if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: ids["anna"], PersonName: "Anna", Source: "immich"}); err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: ids["anna"], Source: "exiftool", Key: "XMP:Rating", Value: "5"}); err != nil {
			return err
		}
		// The rating filter reads the projected (effective) rating.
		if _, err := fields.RefreshEmbeddedTx(ctx, q, []int64{ids["anna"]}); err != nil {
			return err
		}
		for key, value := range map[string]string{
			probe.ConflictMetadataPrefix + "rating": "1",
			probe.ConflictSidecarPrefix + "rating":  "5",
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: ids["anna"], Source: "internal", Key: key, Value: value}); err != nil {
				return err
			}
		}
		if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: ids["sea"], Tag: "sea", Source: "user", CreatedByUserID: userID}); err != nil {
			return err
		}
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: ids["master"], TargetNodeID: ids["proxy"], RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
	set := func(name string, frames ...smartsearch.Frame) {
		require.NoError(t, idx.Set(model, ids[name], frames))
	}
	set("top1", smartsearch.Frame{Ms: 0, Vec: scoreVec(0.2)}, smartsearch.Frame{Ms: 20000, Vec: scoreVec(0.95)})
	set("top2", smartsearch.Frame{Vec: scoreVec(0.9)})
	set("top3", smartsearch.Frame{Vec: scoreVec(0.85)})
	set("top4", smartsearch.Frame{Vec: scoreVec(0.8)})
	set("anna", smartsearch.Frame{Ms: 5000, Vec: scoreVec(0.3)})
	set("sea", smartsearch.Frame{Vec: scoreVec(0.4)})
	set("weak", smartsearch.Frame{Vec: scoreVec(0.1)})
	set("master", smartsearch.Frame{Ms: 10000, Vec: scoreVec(0.5)})
	set("trashed", smartsearch.Frame{Vec: scoreVec(0.99)})

	handler := srv.Handler()
	type list struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	get := func(query string) list {
		t.Helper()
		return getJSON[list](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?stack=false&"+query, userCookie, nil))
	}
	names := func(l list) []string {
		out := make([]string, len(l.Assets))
		for i, a := range l.Assets {
			out[i] = a.FileName
		}
		return out
	}

	// smart alone: everything scored, the cap (3) taken after ordering, the
	// trashed asset dropped by the list's own lifecycle rule; relevance is
	// the default sort and total equals the list.
	out := get("smart=sunset+at+the+beach")
	require.Equal(t, []string{"top1.mp4", "top2.mp4", "top3.mp4"}, names(out))
	require.EqualValues(t, 3, out.Total)
	require.NotNil(t, out.Assets[0].SmartMatch)
	require.InDelta(t, 0.95, out.Assets[0].SmartMatch.Score, 0.01)
	require.EqualValues(t, 20000, out.Assets[0].SmartMatch.FrameMs)

	// A structural filter scores the same lifecycle states: the trashed
	// asset (0.99, the best score) must not take one of the 3 slots and
	// then vanish from the list.
	out = get("smart=sunset+at+the+beach&graphStatus=UNLINKED")
	require.Equal(t, []string{"top1.mp4", "top2.mp4", "top3.mp4"}, names(out))
	require.EqualValues(t, 3, out.Total)
	out = get("smart=sunset+at+the+beach&lifecycleState=TRASHED")
	require.Equal(t, []string{"trashed.mp4"}, names(out))

	// Paging keeps the relevance order.
	out = get("smart=beach&limit=1&offset=1")
	require.Equal(t, []string{"top2.mp4"}, names(out))
	require.EqualValues(t, 3, out.Total)

	// A filter scores only its assets: Anna's clip ranks even though it is
	// far outside the global top 3. Both list paths (unfiltered and
	// structural filter) behave the same.
	for _, q := range []string{"smart=beach&person=Anna", "smart=beach&person=Anna&graphStatus=UNLINKED"} {
		out = get(q)
		require.Equal(t, []string{"anna.mp4"}, names(out), q)
		require.EqualValues(t, 1, out.Total, q)
		require.EqualValues(t, 5000, out.Assets[0].SmartMatch.FrameMs, q)
	}
	// Rating and metadata conflicts both find Anna's clip outside the
	// global top 3, on either list path.
	for _, filter := range []string{"minRating=5", "hasMetadataConflicts=true"} {
		for _, suffix := range []string{"", "&graphStatus=UNLINKED"} {
			q := "smart=beach&" + filter + suffix
			out = get(q)
			require.Equal(t, []string{"anna.mp4"}, names(out), q)
			require.EqualValues(t, 1, out.Total, q)
		}
	}
	out = get("smart=beach&tag=sea")
	require.Equal(t, []string{"sea.mp4"}, names(out))
	// A proxy has no vectors of its own and scores as its master.
	out = get("smart=beach&q=proxy")
	require.Equal(t, []string{"proxy.mp4"}, names(out))
	require.InDelta(t, 0.5, out.Assets[0].SmartMatch.Score, 0.01)
	require.EqualValues(t, 10000, out.Assets[0].SmartMatch.FrameMs)
	// Below minScore: no match, an empty list rather than everything.
	out = get("smart=beach&q=weak")
	require.Empty(t, out.Assets)
	require.Zero(t, out.Total)

	// Another sort still applies to the matched set.
	out = get("smart=beach&sort=name_desc")
	require.Equal(t, []string{"top3.mp4", "top2.mp4", "top1.mp4"}, names(out))
	// With the cap lifted the whole match set comes back, ranked (ties: id descending).
	cfg.MaxResults = 2000
	out = get("smart=beach&limit=100")
	require.Equal(t, []string{"top1.mp4", "top2.mp4", "top3.mp4", "top4.mp4", "proxy.mp4", "master.mp4", "sea.mp4", "anna.mp4"}, names(out))
	require.EqualValues(t, 8, out.Total)

	// Lists without smart are untouched by smart search being down.
	calls := fake.calls.Load()
	fake.down.Store(true)
	plain := get("person=Anna")
	require.Len(t, plain.Assets, 1)
	require.Nil(t, plain.Assets[0].SmartMatch)

	// The query vector is cached by text and model: a repeat does not
	// reach the (now down) service.
	out = get("smart=beach&limit=100")
	require.Len(t, out.Assets, 8)
	require.Equal(t, calls, fake.calls.Load())

	// Engine down: 503 with a clear message.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?smart=something+new", userCookie, nil))
	require.Equal(t, http.StatusServiceUnavailable, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "unreachable")
	fake.down.Store(false)

	// Disabled: 503 too.
	cfg.Enabled = false
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?smart=beach", userCookie, nil))
	require.Equal(t, http.StatusServiceUnavailable, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "smartSearch.enabled")
	cfg.Enabled = true

	// A model change the worker has not loaded yet: 503, not stale scores.
	cfg.Model = "other"
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?smart=beach", userCookie, nil))
	require.Equal(t, http.StatusServiceUnavailable, rr.Code, rr.Body.String())
	cfg.Model = model

	// MCP passthrough.
	body, err := mcpBackend{s: srv}.SearchAssets(ctx, mcp.SearchAssetsInput{AssetFilterInput: mcp.AssetFilterInput{Smart: "beach", Person: "Anna"}})
	require.NoError(t, err)
	res := body.(struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	})
	require.Len(t, res.Assets, 1)
	require.Equal(t, "anna.mp4", res.Assets[0].FileName)
	_, err = mcpBackend{s: srv}.SearchAssets(ctx, mcp.SearchAssetsInput{AssetFilterInput: mcp.AssetFilterInput{Smart: "beach"}, Sort: "relevance"})
	require.NoError(t, err)

	// Status.
	st := getJSON[struct {
		Enabled bool   `json:"enabled"`
		Model   string `json:"model"`
		Backlog int64  `json:"backlog"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/smart-search/status", userCookie, nil))
	require.True(t, st.Enabled)
	require.Equal(t, model, st.Model)
	// No clip_scan_state rows in this test: every live non-proxy asset is backlog.
	require.EqualValues(t, 8, st.Backlog)
}
