package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

type frameSetFixture struct {
	t        *testing.T
	database *db.DB
	handler  http.Handler
	cookie   string
	root     string
	loc      storage.Location
	deps     pipeline.ScanDeps
}

func newFrameSetFixture(t *testing.T) *frameSetFixture {
	t.Helper()
	srv, database, _, _ := newMCPReviewServer(t)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	var locID int64
	require.NoError(t, database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		row, err := q.CreateStorageLocation(t.Context(), sqlcgen.CreateStorageLocationParams{
			Name: "frames", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		locID = row.ID
		return err
	}))
	loc := storage.Location{ID: locID, Name: "frames", RootPath: root, Tier: "TIER2_EXPORTS"}

	pool := workers.New[string](1, 64)
	poolCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	pool.Run(poolCtx)
	return &frameSetFixture{
		t: t, database: database, handler: srv.Handler(), cookie: cookie, root: root, loc: loc,
		deps: pipeline.ScanDeps{
			DB: database, Guard: storage.NewGuard([]storage.Location{loc}), Prober: probe.New(), Pool: pool,
			FullHashPolicy: "never",
			Engine: graph.NewEngine(database, nil,
				graph.XMPOriginalDocumentIDResolver{}, graph.FilenameStemResolver{},
				graph.HeuristicSpatialTemporalResolver{}, graph.FrameSetResolver{}),
		},
	}
}

func (f *frameSetFixture) write(paths ...string) {
	f.t.Helper()
	for _, p := range paths {
		full := filepath.Join(f.root, p)
		require.NoError(f.t, os.MkdirAll(filepath.Dir(full), 0o755))
		// Distinct bytes, so no file is a duplicate of another.
		require.NoError(f.t, os.WriteFile(full, []byte("frame "+p), 0o600))
	}
}

func (f *frameSetFixture) scan() {
	f.t.Helper()
	id, err := pipeline.RunScan(f.t.Context(), f.deps, f.loc)
	require.NoError(f.t, err)
	require.Eventually(f.t, func() bool {
		job, err := f.database.Reader.GetScanJob(f.t.Context(), id)
		return err == nil && job.State != "RUNNING"
	}, 30*time.Second, 20*time.Millisecond)
	job, err := f.database.Reader.GetScanJob(f.t.Context(), id)
	require.NoError(f.t, err)
	require.Equal(f.t, "COMPLETED", job.State)
}

func (f *frameSetFixture) node(path string) sqlcgen.MediaNode {
	f.t.Helper()
	n, err := f.database.Reader.GetLiveNodeByPath(f.t.Context(), filepath.Join(f.root, path))
	require.NoError(f.t, err, path)
	return n
}

// frameEdges returns "source>target" (paths relative to the root) for every
// FRAME_OF edge that is active or not, as asked.
func (f *frameSetFixture) frameEdges(active bool) []string {
	f.t.Helper()
	want := 0
	if active {
		want = 1
	}
	rows, err := f.database.Reader.ListFrameEdges(f.t.Context(), f.allIDs())
	require.NoError(f.t, err)
	out := []string{}
	for _, e := range rows {
		if int(e.IsActive) == want {
			out = append(out, f.rel(e.SourceNodeID)+">"+f.rel(e.TargetNodeID))
		}
	}
	slices.Sort(out)
	return out
}

// allIDs names every node in the database, in any directory and lifecycle
// state. Node ids run from 1 without gaps, since rows are never deleted.
func (f *frameSetFixture) allIDs() string {
	f.t.Helper()
	ids := []int64{}
	for id := int64(1); ; id++ {
		_, err := f.database.Reader.GetMediaNodeByID(f.t.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		require.NoError(f.t, err)
		ids = append(ids, id)
	}
	b, err := json.Marshal(ids)
	require.NoError(f.t, err)
	return string(b)
}

func (f *frameSetFixture) rel(id int64) string {
	f.t.Helper()
	n, err := f.database.Reader.GetMediaNodeByID(f.t.Context(), id)
	require.NoError(f.t, err)
	rel, err := filepath.Rel(f.root, n.FilePath)
	require.NoError(f.t, err)
	return rel
}

func (f *frameSetFixture) get(path string, out any) {
	f.t.Helper()
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, f.cookie, nil))
	require.Equal(f.t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
	require.NoError(f.t, json.Unmarshal(rr.Body.Bytes(), out))
}

func (f *frameSetFixture) listed(query string) int {
	f.t.Helper()
	var body struct {
		Assets []assetDTO `json:"assets"`
	}
	f.get("/api/v1/assets?limit=100"+query, &body)
	return len(body.Assets)
}

func (f *frameSetFixture) edge(source, target string) sqlcgen.MediaEdge {
	f.t.Helper()
	e, err := f.database.Reader.GetMediaEdgeBySourceTargetRel(f.t.Context(), sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: f.node(source).ID, TargetNodeID: f.node(target).ID, RelationshipType: "FRAME_OF",
	})
	require.NoError(f.t, err)
	return e
}

func TestFrameSetScanFoldsFramesUnderFirst(t *testing.T) {
	f := newFrameSetFixture(t)
	for _, n := range []string{"1", "2", "3", "4", "5"} {
		f.write("001_0189/TIMELAPSE_000" + n + ".JPG")
	}
	f.scan()

	assert.Equal(t, []string{
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0002.JPG",
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0003.JPG",
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0004.JPG",
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0005.JPG",
	}, f.frameEdges(true))
	e := f.edge("001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0002.JPG")
	assert.Equal(t, "AUTO_ACCEPTED", e.ReviewState)
	assert.Equal(t, int64(1), e.Tier)
	assert.JSONEq(t, `{"frame_set":{"kind":"timelapse","folder":"001_0189","frames":5}}`, e.EvidenceJson)
	assert.Equal(t, "LINKED", f.node("001_0189/TIMELAPSE_0002.JPG").GraphStatus)

	assert.Equal(t, 1, f.listed(""))
	assert.Equal(t, 5, f.listed("&includeCompanions=true"))

	require.NoError(t, f.database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		for i, n := range []string{"1", "2", "3", "4", "5"} {
			if _, err := q.UpsertDerivedNodeLocation(t.Context(), sqlcgen.UpsertDerivedNodeLocationParams{
				NodeID: f.node("001_0189/TIMELAPSE_000" + n + ".JPG").ID, Lat: 22 + float64(i)*0.01, Lon: 114,
				Source: "exif", GeocoderVersion: 1,
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	var points []map[string]any
	f.get("/api/v1/locations/points?bbox=113,21,115,23&zoom=18", &points)
	require.Len(t, points, 1)

	// A settled set is not rewritten by a rescan.
	before := e.UpdatedAt
	time.Sleep(1100 * time.Millisecond)
	f.scan()
	assert.Equal(t, before, f.edge("001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0002.JPG").UpdatedAt)
}

func TestFrameSetOutOfOrderArrivalMovesFirstFrame(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write("001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0003.JPG")
	f.scan()
	assert.Equal(t, []string{"001_0189/TIMELAPSE_0002.JPG>001_0189/TIMELAPSE_0003.JPG"}, f.frameEdges(true))

	f.write("001_0189/TIMELAPSE_0001.JPG")
	f.scan()
	assert.Equal(t, []string{
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0002.JPG",
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0003.JPG",
	}, f.frameEdges(true))
	assert.Equal(t, []string{"001_0189/TIMELAPSE_0002.JPG>001_0189/TIMELAPSE_0003.JPG"}, f.frameEdges(false))
	assert.Equal(t, "UNLINKED", f.node("001_0189/TIMELAPSE_0001.JPG").GraphStatus)
	assert.Equal(t, 1, f.listed(""))
}

func TestFrameSetMembershipIsOneDirectory(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write(
		"001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0002.JPG",
		"001_0190/TIMELAPSE_0001.JPG", "001_0190/TIMELAPSE_0002.JPG",
		// "_" in the folder name must not act as a wildcard.
		"001x0189/TIMELAPSE_0009.JPG",
		"001_0189/sub/TIMELAPSE_0003.JPG",
		"timelapse_DJI-Pocket-3_001_0191/TIMELAPSE_0001.JPG", "timelapse_DJI-Pocket-3_001_0191/TIMELAPSE_0002.JPG",
		"DJI_001/DJI_20260801120000_0011_D.JPG", "DJI_001/DJI_20260801120001_0012_D.JPG",
		"001_0192/PANO_0001.JPG",
	)
	f.scan()
	assert.Equal(t, []string{
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0002.JPG",
		"001_0190/TIMELAPSE_0001.JPG>001_0190/TIMELAPSE_0002.JPG",
		"timelapse_DJI-Pocket-3_001_0191/TIMELAPSE_0001.JPG>timelapse_DJI-Pocket-3_001_0191/TIMELAPSE_0002.JPG",
	}, f.frameEdges(true))
	e := f.edge("timelapse_DJI-Pocket-3_001_0191/TIMELAPSE_0001.JPG", "timelapse_DJI-Pocket-3_001_0191/TIMELAPSE_0002.JPG")
	assert.Contains(t, e.EvidenceJson, `"folder":"001_0191"`)
}

func TestFrameSetRejectedFrameStaysOut(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write("001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0003.JPG", "001_0189/TIMELAPSE_0004.JPG")
	f.scan()
	rejected := f.edge("001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0003.JPG")
	require.NoError(t, f.database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(t.Context(), sqlcgen.RejectMediaEdgeParams{
			ID: rejected.ID, ReviewedBy: sql.NullString{String: "admin", Valid: true},
			ReviewSource: sql.NullString{String: "human", Valid: true},
		})
		return err
	}))
	f.scan()
	assert.Equal(t, "REJECTED", f.edge("001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0003.JPG").ReviewState)
	assert.Equal(t, 2, f.listed(""))

	// A new first frame does not pull the rejected frame back in.
	f.write("001_0189/TIMELAPSE_0001.JPG")
	f.scan()
	assert.Equal(t, []string{
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0002.JPG",
		"001_0189/TIMELAPSE_0001.JPG>001_0189/TIMELAPSE_0004.JPG",
		// The human's row is left exactly as it was.
		"001_0189/TIMELAPSE_0002.JPG>001_0189/TIMELAPSE_0003.JPG",
	}, f.frameEdges(true))
	assert.Equal(t, 2, f.listed(""))
}

func TestFrameSetRawIsFirstDespiteFinalExport(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write("001_0023/PANO_0001.DNG", "001_0023/PANO_0001.JPG")
	// Without the resolver first, so the pair carries the stem resolver's
	// edge before frame grouping sees it.
	engine := f.deps.Engine
	f.deps.Engine = nil
	f.scan()
	dng, jpg := f.node("001_0023/PANO_0001.DNG"), f.node("001_0023/PANO_0001.JPG")
	require.NoError(t, f.database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		_, err := q.UpsertMediaEdge(t.Context(), sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID: dng.ID, TargetNodeID: jpg.ID, RelationshipType: "FINAL_EXPORT",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
	_, _, err := engine.ResolveAndCommit(t.Context(), graph.ToNode(jpg))
	require.NoError(t, err)
	assert.Equal(t, []string{"001_0023/PANO_0001.DNG>001_0023/PANO_0001.JPG"}, f.frameEdges(true))
	assert.Equal(t, 1, f.listed(""))
}

func TestFrameSetFirstFrameMovedOutReElects(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write("001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0003.JPG")
	f.scan()
	first := f.node("001_0189/TIMELAPSE_0001.JPG")
	moved := filepath.Join(f.root, "elsewhere", "TIMELAPSE_0001.JPG")
	require.NoError(t, f.database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		return q.RebaseMissingNodePath(t.Context(), sqlcgen.RebaseMissingNodePathParams{
			ID: first.ID, FilePath: moved, FileName: first.FileName, StorageLocationID: f.loc.ID,
		})
	}))
	node, err := f.database.Reader.GetMediaNodeByID(t.Context(), first.ID)
	require.NoError(t, err)
	_, _, err = f.deps.Engine.ResolveAndCommit(t.Context(), graph.ToNode(node))
	require.NoError(t, err)
	assert.Equal(t, []string{"001_0189/TIMELAPSE_0002.JPG>001_0189/TIMELAPSE_0003.JPG"}, f.frameEdges(true))
}

func TestFrameSetUnreviewedEdgeDoesNotFold(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write("a.jpg", "b.jpg")
	f.scan()
	require.NoError(t, f.database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		_, err := q.UpsertMediaEdge(t.Context(), sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID: f.node("a.jpg").ID, TargetNodeID: f.node("b.jpg").ID, RelationshipType: "FRAME_OF",
			Confidence: 0.6, Tier: 2, Resolver: "agent", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		return err
	}))
	assert.Equal(t, 2, f.listed(""))
}

func TestFrameSetFollowsFirstFrameThroughTrashAndRestore(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write("001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0003.JPG")
	f.scan()
	first := f.node("001_0189/TIMELAPSE_0001.JPG")

	_, err := pipeline.TrashAsset(t.Context(), f.database, f.deps.Guard, slog.New(slog.DiscardHandler), first.ID, false)
	require.NoError(t, err)
	assert.Equal(t, 0, f.listed("&includeCompanions=true"))

	_, err = pipeline.RestoreTrashedAsset(t.Context(), f.database, f.deps.Guard, slog.New(slog.DiscardHandler), first.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, f.listed(""))
	assert.Equal(t, 3, f.listed("&includeCompanions=true"))
}

func (f *frameSetFixture) review(source, target string, confirm bool) {
	f.t.Helper()
	id := f.edge(source, target).ID
	by := sql.NullString{String: "admin", Valid: true}
	human := sql.NullString{String: "human", Valid: true}
	require.NoError(f.t, f.database.InTx(f.t.Context(), func(q *sqlcgen.Queries) error {
		if confirm {
			_, err := q.ConfirmMediaEdge(f.t.Context(), sqlcgen.ConfirmMediaEdgeParams{ID: id, ReviewedBy: by, ReviewSource: human})
			return err
		}
		_, err := q.RejectMediaEdge(f.t.Context(), sqlcgen.RejectMediaEdgeParams{ID: id, ReviewedBy: by, ReviewSource: human})
		return err
	}))
}

func TestFrameSetRejectionOutlivesItsFirstFrameAndVersion(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write("001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0005.JPG")
	f.scan()
	f.review("001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0005.JPG", false)
	// New content at the rejected path, and the frame it was rejected under goes.
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "001_0189/TIMELAPSE_0005.JPG"), []byte("re-exported"), 0o600))
	require.NoError(t, os.Remove(filepath.Join(f.root, "001_0189/TIMELAPSE_0001.JPG")))
	f.write("001_0189/TIMELAPSE_0003.JPG")
	// The sweep marks the first frame MISSING a second after it was last seen;
	// the scan after that one elects a new first frame.
	time.Sleep(1100 * time.Millisecond)
	f.scan()
	f.scan()
	// Still a set of 2 and 3 only, plus the rejected frame's new version loose.
	edges := f.frameEdges(true)
	assert.Contains(t, edges, "001_0189/TIMELAPSE_0002.JPG>001_0189/TIMELAPSE_0003.JPG")
	five := f.node("001_0189/TIMELAPSE_0005.JPG")
	incoming, err := f.database.Reader.ListEdgesByTarget(t.Context(), five.ID)
	require.NoError(t, err)
	for _, e := range incoming {
		assert.NotEqual(t, "FRAME_OF", e.RelationshipType)
	}
}

func TestFrameSetConfirmedFrameFollowsNewFirstFrame(t *testing.T) {
	f := newFrameSetFixture(t)
	// 0005 is indexed before 0002, so it has the lower node id.
	f.write("001_0189/TIMELAPSE_0005.JPG")
	f.scan()
	f.write("001_0189/TIMELAPSE_0002.JPG")
	f.scan()
	f.review("001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0005.JPG", true)
	f.write("001_0189/TIMELAPSE_0001.JPG")
	f.scan()
	assert.Equal(t, "CONFIRMED", f.edge("001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0005.JPG").ReviewState)
	assert.Equal(t, 1, f.listed(""))

	first := f.node("001_0189/TIMELAPSE_0001.JPG")
	log := slog.New(slog.DiscardHandler)
	_, err := pipeline.TrashAsset(t.Context(), f.database, f.deps.Guard, log, first.ID, false)
	require.NoError(t, err)
	assert.Equal(t, 0, f.listed("&includeCompanions=true"))
	_, err = pipeline.RestoreTrashedAsset(t.Context(), f.database, f.deps.Guard, log, first.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, f.listed(""))
	assert.Equal(t, 3, f.listed("&includeCompanions=true"))
}

func (f *frameSetFixture) send(method, path, body string) int {
	f.t.Helper()
	rr := httptest.NewRecorder()
	var raw []byte
	if body != "" {
		raw = []byte(body)
	}
	f.handler.ServeHTTP(rr, withSessionCookie(method, path, f.cookie, raw))
	return rr.Code
}

type framesBody struct {
	Frames []assetFrameDTO `json:"frames"`
	Total  int             `json:"total"`
}

func (b framesBody) names() []string {
	out := []string{}
	for _, fr := range b.Frames {
		out = append(out, fr.FileName)
	}
	return out
}

func TestFrameSetAssetDTOAndFramesEndpoint(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write(
		"001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0001.DNG",
		"001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0002.DNG",
		"001_0189/TIMELAPSE_0010.JPG",
		"001_0023/PANO_0001.JPG", "001_0023/PANO_0002.JPG",
		"plain.jpg",
	)
	f.scan()
	first := f.node("001_0189/TIMELAPSE_0001.DNG")
	pano := f.node("001_0023/PANO_0001.JPG")

	var list struct {
		Assets []assetDTO `json:"assets"`
	}
	f.get("/api/v1/assets?limit=100", &list)
	sets := map[string]*frameSetDTO{}
	for _, a := range list.Assets {
		sets[a.FileName] = a.FrameSet
	}
	assert.Equal(t, map[string]*frameSetDTO{
		"TIMELAPSE_0001.DNG": {Kind: "timelapse", FrameCount: 5, FoldedCount: 4},
		"PANO_0001.JPG":      {Kind: "panorama", FrameCount: 2, FoldedCount: 1},
		"plain.jpg":          nil,
	}, sets)

	var one assetDTO
	f.get(fmt.Sprintf("/api/v1/assets/%d", first.ID), &one)
	assert.Equal(t, &frameSetDTO{Kind: "timelapse", FrameCount: 5, FoldedCount: 4}, one.FrameSet)
	one = assetDTO{}
	f.get(fmt.Sprintf("/api/v1/assets/%d", f.node("001_0189/TIMELAPSE_0002.JPG").ID), &one)
	assert.Nil(t, one.FrameSet)

	want := []string{
		"TIMELAPSE_0001.DNG", "TIMELAPSE_0001.JPG",
		"TIMELAPSE_0002.DNG", "TIMELAPSE_0002.JPG", "TIMELAPSE_0010.JPG",
	}
	var page framesBody
	f.get(fmt.Sprintf("/api/v1/assets/%d/frames", first.ID), &page)
	assert.Equal(t, 5, page.Total)
	assert.Equal(t, want, page.names())
	assert.Equal(t, first.ID, page.Frames[0].ID)
	assert.Regexp(t, fmt.Sprintf(`^/api/v1/assets/%d/thumbnail\?v=`, first.ID), page.Frames[0].ThumbnailURL)
	for offset, names := range map[int][]string{0: want[0:2], 2: want[2:4], 4: want[4:], 9: {}} {
		page = framesBody{}
		f.get(fmt.Sprintf("/api/v1/assets/%d/frames?limit=2&offset=%d", first.ID, offset), &page)
		assert.Equal(t, names, page.names(), "offset %d", offset)
		assert.Equal(t, 5, page.Total)
	}

	for _, id := range []int64{
		f.node("001_0189/TIMELAPSE_0002.JPG").ID, f.node("plain.jpg").ID, 999999,
	} {
		assert.Equal(t, http.StatusNotFound, f.send(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/frames", id), ""), "id %d", id)
	}
	assert.Equal(t, http.StatusOK, f.send(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/frames", pano.ID), ""))
}

func TestFrameSetTrashAndRestoreThroughRoutes(t *testing.T) {
	f := newFrameSetFixture(t)
	paths := []string{"001_0189/TIMELAPSE_0001.JPG", "001_0189/TIMELAPSE_0002.JPG", "001_0189/TIMELAPSE_0003.JPG"}
	f.write(paths...)
	f.scan()
	nodes := []sqlcgen.MediaNode{}
	for _, p := range paths {
		nodes = append(nodes, f.node(p))
	}
	first := fmt.Sprintf("/api/v1/assets/%d", nodes[0].ID)

	require.Equal(t, http.StatusOK, f.send(http.MethodPost, first+"/trash", `{"keepExports":false}`))
	times := map[int64]bool{}
	for _, n := range nodes {
		got, err := f.database.Reader.GetMediaNodeByID(t.Context(), n.ID)
		require.NoError(t, err)
		assert.Equal(t, "TRASHED", got.LifecycleState, n.FileName)
		row, err := f.database.Reader.GetTrashedNodeTrashTime(t.Context(), n.NodeUuid)
		require.NoError(t, err, n.FileName)
		times[row.TrashedAt.Int64] = true
	}
	assert.Len(t, times, 1, "every frame is trashed at the same recorded time")

	// The trashed set still reads as one, so the restore can name its size.
	// Trashed frames are in no companionCount, so none are folded.
	var one assetDTO
	f.get(first, &one)
	assert.Equal(t, &frameSetDTO{Kind: "timelapse", FrameCount: 3}, one.FrameSet)

	require.Equal(t, http.StatusOK, f.send(http.MethodPost, first+"/restore", ""))
	for _, n := range nodes {
		got, err := f.database.Reader.GetMediaNodeByID(t.Context(), n.ID)
		require.NoError(t, err)
		assert.Equal(t, "ACTIVE", got.LifecycleState, n.FileName)
		assert.FileExists(t, n.FilePath)
	}

	audit, err := f.database.Reader.ListActorAudit(t.Context(), sqlcgen.ListActorAuditParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, audit, 2)
	for _, row := range audit {
		var details struct {
			FrameAssetIDs []int64 `json:"frameAssetIds"`
		}
		require.NoError(t, json.Unmarshal([]byte(row.DetailsJson), &details))
		assert.ElementsMatch(t, []int64{nodes[1].ID, nodes[2].ID}, details.FrameAssetIDs, row.Event)
	}
}

func TestFrameSetCountLeavesOutAFrameAnotherParentHolds(t *testing.T) {
	f := newFrameSetFixture(t)
	f.write("TIMELAPSE_0001.JPG", "TIMELAPSE_0002.JPG", "TIMELAPSE_0003.JPG", "TIMELAPSE_0009.JPG")
	f.scan()
	require.NoError(t, f.database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		for _, pair := range [][2]string{{"0001", "0002"}, {"0001", "0003"}, {"0009", "0003"}} {
			if _, err := q.UpsertMediaEdge(t.Context(), sqlcgen.UpsertMediaEdgeParams{
				SourceNodeID:     f.node("TIMELAPSE_" + pair[0] + ".JPG").ID,
				TargetNodeID:     f.node("TIMELAPSE_" + pair[1] + ".JPG").ID,
				RelationshipType: "FRAME_OF", Confidence: 1, Tier: 1, Resolver: "manual",
				EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}
		return nil
	}))

	first := fmt.Sprintf("/api/v1/assets/%d", f.node("TIMELAPSE_0001.JPG").ID)
	var one assetDTO
	f.get(first, &one)
	assert.Equal(t, &frameSetDTO{Kind: "timelapse", FrameCount: 2, FoldedCount: 2}, one.FrameSet)
	var list struct {
		Assets []assetDTO `json:"assets"`
	}
	f.get("/api/v1/assets", &list)
	i := slices.IndexFunc(list.Assets, func(a assetDTO) bool { return a.ID == one.ID })
	require.GreaterOrEqual(t, i, 0)
	require.NotNil(t, list.Assets[i].FrameSet)
	assert.EqualValues(t, list.Assets[i].FrameSet.FoldedCount, list.Assets[i].CompanionCount,
		"the held frame is a companion too, so the tile shows no companion badge")

	require.Equal(t, http.StatusOK, f.send(http.MethodPost, first+"/trash", `{"keepExports":false}`))
	assert.Equal(t, "ACTIVE", f.node("TIMELAPSE_0003.JPG").LifecycleState, "the other parent keeps it")
}

// The count, the strip and the audit must name exactly what the trash moves,
// which depends on the order it walks frames that other frames also hold.
func TestFrameSetCountMatchesWhatTheTrashMoves(t *testing.T) {
	for name, edges := range map[string][][2]int{
		"plain":                  {{1, 2}, {1, 3}, {1, 4}},
		"held by another parent": {{1, 2}, {1, 3}, {4, 3}},
		"held within the set":    {{1, 2}, {1, 3}, {1, 4}, {2, 3}, {4, 2}},
		"chain":                  {{1, 2}, {1, 3}, {1, 4}, {2, 3}, {3, 4}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFrameSetFixture(t)
			// No set folder, so the scan adds no edges of its own.
			files := []string{"a.jpg", "b.jpg", "c.jpg", "d.jpg"}
			for i := range files {
				files[i] = fmt.Sprintf("TIMELAPSE_000%d.JPG", i+1)
			}
			f.write(files...)
			f.scan()
			nodes := make([]sqlcgen.MediaNode, len(files))
			for i, p := range files {
				nodes[i] = f.node(p)
			}
			require.NoError(t, f.database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
				for _, e := range edges {
					if _, err := q.UpsertMediaEdge(t.Context(), sqlcgen.UpsertMediaEdgeParams{
						SourceNodeID: nodes[e[0]-1].ID, TargetNodeID: nodes[e[1]-1].ID,
						RelationshipType: "FRAME_OF", Confidence: 1, Tier: 1, Resolver: "manual",
						EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
					}); err != nil {
						return err
					}
				}
				return nil
			}))

			first := fmt.Sprintf("/api/v1/assets/%d", nodes[0].ID)
			var one assetDTO
			f.get(first, &one)
			var page framesBody
			f.get(first+"/frames", &page)
			listed := []int64{}
			for _, fr := range page.Frames {
				listed = append(listed, fr.ID)
			}

			require.Equal(t, http.StatusOK, f.send(http.MethodPost, first+"/trash", `{"keepExports":false}`))
			moved := []int64{}
			for _, n := range nodes {
				got, err := f.database.Reader.GetMediaNodeByID(t.Context(), n.ID)
				require.NoError(t, err)
				if got.LifecycleState == "TRASHED" {
					moved = append(moved, n.ID)
				}
			}
			require.NotNil(t, one.FrameSet)
			assert.Equal(t, len(moved), one.FrameSet.FrameCount)
			assert.Equal(t, len(moved), page.Total)
			assert.ElementsMatch(t, moved, listed)

			audit, err := f.database.Reader.ListActorAudit(t.Context(), sqlcgen.ListActorAuditParams{Limit: 10})
			require.NoError(t, err)
			require.Len(t, audit, 1)
			var details struct {
				FrameAssetIDs []int64 `json:"frameAssetIds"`
			}
			require.NoError(t, json.Unmarshal([]byte(audit[0].DetailsJson), &details))
			assert.ElementsMatch(t, moved[1:], details.FrameAssetIDs)
		})
	}
}
