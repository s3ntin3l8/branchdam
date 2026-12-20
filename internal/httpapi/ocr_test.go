package httpapi

import (
	"context"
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

type ocrSeed struct {
	node  sqlcgen.MediaNode
	proxy sqlcgen.MediaNode
	none  sqlcgen.MediaNode
}

// seedOCR creates a master with recognised on-screen text, a proxy of it,
// and a second asset without an OCR scan.
func seedOCR(t *testing.T, database *db.DB) ocrSeed {
	t.Helper()
	ctx := context.Background()
	var seed ocrSeed
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "ocr", RootPath: "/ocr", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		insert := func(name string) (sqlcgen.MediaNode, error) {
			return q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "ocr-" + name, StorageLocationID: loc.ID, FilePath: "/ocr/" + name,
				FileName: name, FileExt: ".mp4", SizeBytes: 100, MtimeUnix: 1000,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
		}
		master, err := insert("slate.mp4")
		if err != nil {
			return err
		}
		proxy, err := insert("slate_proxy.mp4")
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
		for _, line := range []sqlcgen.InsertOcrLineParams{
			{NodeID: master.ID, FrameMs: 1000, Text: "SZENE 12 TAKE 3", Confidence: 0.97},
			{NodeID: master.ID, FrameMs: 45000, Text: "HARBOR STREET COFFEE", Confidence: 0.91},
		} {
			if err := q.InsertOcrLine(ctx, line); err != nil {
				return err
			}
		}
		// The ocr_scans triggers build the node's FTS row from its lines, so
		// the upsert follows their inserts, as in the worker.
		if err := q.UpsertOcrScan(ctx, sqlcgen.UpsertOcrScanParams{
			NodeID: master.ID, Stamp: "1000:100", State: "DONE",
			MaxFrames: 20, MinConfidence: 0.6,
		}); err != nil {
			return err
		}
		seed.node, seed.proxy, seed.none = master, proxy, none
		return nil
	}))
	return seed
}

func TestOcrReadPATScope(t *testing.T) {
	t.Parallel()
	if scope, ok := enrichmentPATScope(http.MethodGet, "/api/v1/assets/7/ocr"); !ok || scope != "tags-read" {
		t.Fatalf("GET ocr scope = %q, %v; want tags-read, true", scope, ok)
	}
	if _, ok := enrichmentPATScope(http.MethodPost, "/api/v1/assets/7/ocr"); ok {
		t.Fatal("POST ocr resolved to an enrichment scope")
	}
}

func TestListAssetsOcrMatch(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedOCR(t, database)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "ocr-user", false, "local")
	handler := srv.Handler()

	type listOut struct {
		Assets []struct {
			ID       int64  `json:"id"`
			FileName string `json:"fileName"`
			OcrMatch *struct {
				FrameMs int64  `json:"frameMs"`
				Text    string `json:"text"`
			} `json:"ocrMatch"`
		} `json:"assets"`
		Total int64 `json:"total"`
	}

	// A word only shown on screen finds the master and, through it, the
	// proxy, with the moment it appeared.
	res := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=Harbor&stack=false", cookie, nil))
	require.EqualValues(t, 2, res.Total)
	require.Len(t, res.Assets, 2)
	byID := map[int64]int{}
	for i, a := range res.Assets {
		byID[a.ID] = i
	}
	require.Contains(t, byID, seed.node.ID)
	require.Contains(t, byID, seed.proxy.ID)
	for _, id := range []int64{seed.node.ID, seed.proxy.ID} {
		match := res.Assets[byID[id]].OcrMatch
		require.NotNil(t, match, "asset %d has no ocrMatch", id)
		assert.EqualValues(t, 45000, match.FrameMs)
		assert.Equal(t, "HARBOR STREET COFFEE", match.Text)
	}

	// A German slate word matches too.
	de := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=SZENE&stack=false", cookie, nil))
	require.Len(t, de.Assets, 2)
	assert.EqualValues(t, 1000, de.Assets[0].OcrMatch.FrameMs)
	assert.Equal(t, "SZENE 12 TAKE 3", de.Assets[0].OcrMatch.Text)

	// A file-name match alone carries no ocrMatch.
	byName := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=nothing", cookie, nil))
	require.Len(t, byName.Assets, 1)
	assert.Nil(t, byName.Assets[0].OcrMatch)

	// A word nobody displayed and no file carries finds nothing.
	miss := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=Regenbogen", cookie, nil))
	assert.Empty(t, miss.Assets)
}

func TestAssetOcrRoute(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedOCR(t, database)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "ocr-user", false, "local")
	handler := srv.Handler()

	type ocrOut struct {
		NodeID       int64  `json:"nodeId"`
		SourceNodeID int64  `json:"sourceNodeId"`
		State        string `json:"state"`
		Lines        []struct {
			FrameMs    int64   `json:"frameMs"`
			Text       string  `json:"text"`
			Confidence float64 `json:"confidence"`
		} `json:"lines"`
	}

	got := getJSON[ocrOut](t, handler,
		withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(seed.node.ID, 10)+"/ocr", cookie, nil))
	assert.Equal(t, seed.node.ID, got.NodeID)
	assert.Equal(t, "DONE", got.State)
	require.Len(t, got.Lines, 2)
	assert.EqualValues(t, 1000, got.Lines[0].FrameMs)
	assert.Equal(t, "SZENE 12 TAKE 3", got.Lines[0].Text)
	assert.InDelta(t, 0.97, got.Lines[0].Confidence, 0.001)

	// A proxy returns its master's lines and says whose they are.
	proxy := getJSON[ocrOut](t, handler,
		withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(seed.proxy.ID, 10)+"/ocr", cookie, nil))
	assert.Equal(t, seed.proxy.ID, proxy.NodeID)
	assert.Equal(t, seed.node.ID, proxy.SourceNodeID)
	require.Len(t, proxy.Lines, 2)

	// An asset that was never scanned is a 404.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(seed.none.ID, 10)+"/ocr", cookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)
}

func TestOcrStatusRoute(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seedOCR(t, database)
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{OCR: config.OCR{
		Enabled: true, URL: "http://127.0.0.1:1", MinConfidencePercent: 60, MaxFramesPerClip: 20,
	}}}
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "ocr-user", false, "local")

	st := getJSON[struct {
		Enabled              bool  `json:"enabled"`
		Configured           bool  `json:"configured"`
		Reachable            bool  `json:"reachable"`
		MinConfidencePercent int   `json:"minConfidence"`
		MaxFramesPerClip     int   `json:"maxFramesPerClip"`
		Scanned              int64 `json:"scanned"`
		Backlog              int64 `json:"backlog"`
		Failed               int64 `json:"failed"`
		Skipped              int64 `json:"skipped"`
	}](t, srv.Handler(), withSessionCookie(http.MethodGet, "/api/v1/ocr/status", cookie, nil))
	assert.True(t, st.Enabled)
	assert.True(t, st.Configured)
	assert.False(t, st.Reachable, "an unreachable engine must not report reachable")
	assert.Equal(t, 60, st.MinConfidencePercent)
	assert.Equal(t, 20, st.MaxFramesPerClip)
	assert.EqualValues(t, 1, st.Scanned)
	// The proxy is scanned through its master and the master is DONE; only
	// nothing.mp4 is still to scan.
	assert.EqualValues(t, 1, st.Backlog)
}
