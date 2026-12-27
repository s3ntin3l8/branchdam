package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

func TestListSimilarOrdersByHammingDistance(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true)
	ctx := context.Background()
	cookie, adminID := mintSessionForUser(t, database, userSvc, "similar-admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "reader", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	ids := seedSimilarNodes(t, database)
	handler := srv.Handler()

	body := getSimilar(t, handler, cookie, ids.source, "")
	require.Empty(t, body.Reason)
	require.Len(t, body.Assets, 4)
	assert.Equal(t, []int64{ids.exact, ids.hidden, ids.close, ids.mid}, similarIDs(body.Assets))
	assert.Equal(t, []int{0, 1, 4, 8}, similarDistances(body.Assets))

	limited := getSimilar(t, handler, cookie, ids.source, "?limit=2&maxDistance=12")
	require.Len(t, limited.Assets, 2)
	assert.Equal(t, []int64{ids.exact, ids.hidden}, similarIDs(limited.Assets))

	exactOnly := getSimilar(t, handler, cookie, ids.source, "?maxDistance=0")
	require.Len(t, exactOnly.Assets, 1)
	assert.Equal(t, ids.exact, exactOnly.Assets[0].ID)
	assert.Equal(t, 0, *exactOnly.Assets[0].Distance)

	none := getSimilar(t, handler, cookie, ids.unhashed, "")
	assert.Empty(t, none.Assets)
	assert.Equal(t, noPerceptualHashReason, none.Reason)

	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, withSessionCookie(http.MethodGet, "/api/v1/assets/999999/similar", cookie, nil))
	assert.Equal(t, http.StatusNotFound, missing.Code)

	archived := httptest.NewRecorder()
	handler.ServeHTTP(archived, withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(ids.archived, 10)+"/similar", cookie, nil))
	assert.Equal(t, http.StatusNotFound, archived.Code, "body: %s", archived.Body.String())

	session := dialMCP(t, handler, readToken)
	res := callMCP(t, session, "find_similar", map[string]any{"id": ids.source, "limit": 20, "maxDistance": 12})
	require.False(t, res.IsError, "find_similar: %s", mcpText(res))
	assets := structuredSlice(t, res, "assets")
	require.Len(t, assets, 4)
	assert.Equal(t, float64(ids.exact), assets[0]["id"])
	assert.Equal(t, float64(0), assets[0]["distance"])
	assert.Equal(t, float64(ids.mid), assets[3]["id"])
	assert.Equal(t, float64(8), assets[3]["distance"])
	assert.Contains(t, mcpText(res), "4 assets")

	omitted := callMCP(t, session, "find_similar", map[string]any{"id": ids.source})
	require.False(t, omitted.IsError, "default find_similar: %s", mcpText(omitted))
	assert.Len(t, structuredSlice(t, omitted, "assets"), 4)
}

type similarIDsSet struct {
	source, exact, hidden, close, mid, unhashed, archived int64
}

func seedSimilarNodes(t *testing.T, database *db.DB) similarIDsSet {
	t.Helper()
	ctx := context.Background()
	var ids similarIDsSet
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "similar", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		insert := func(uuid, name, life string, phash sql.NullInt64) (int64, error) {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID,
				FilePath: "/" + name, FileName: name, FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: life,
				Phash: phash,
			})
			if err != nil {
				return 0, err
			}
			return node.ID, nil
		}
		hash := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
		if ids.source, err = insert("0198cccc-0000-7000-8000-000000000001", "source.jpg", "ACTIVE", hash(0)); err != nil {
			return err
		}
		if ids.exact, err = insert("0198cccc-0000-7000-8000-000000000002", "exact.jpg", "ACTIVE", hash(0)); err != nil {
			return err
		}
		if ids.hidden, err = insert("0198cccc-0000-7000-8000-000000000003", "hidden.jpg", "HIDDEN", hash(1)); err != nil {
			return err
		}
		if ids.close, err = insert("0198cccc-0000-7000-8000-000000000004", "close.jpg", "ACTIVE", hash(0xF)); err != nil {
			return err
		}
		if ids.mid, err = insert("0198cccc-0000-7000-8000-000000000005", "mid.jpg", "ACTIVE", hash(0xFF)); err != nil {
			return err
		}
		if _, err = insert("0198cccc-0000-7000-8000-000000000006", "far.jpg", "ACTIVE", hash(0xFFFFFFFF)); err != nil {
			return err
		}
		if _, err = insert("0198cccc-0000-7000-8000-000000000007", "trashed.jpg", "TRASHED", hash(1)); err != nil {
			return err
		}
		if _, err = insert("0198cccc-0000-7000-8000-000000000008", "missing.jpg", "MISSING", hash(1)); err != nil {
			return err
		}
		ids.unhashed, err = insert("0198cccc-0000-7000-8000-000000000009", "unhashed.jpg", "ACTIVE", sql.NullInt64{})
		if err != nil {
			return err
		}
		ids.archived, err = insert("0198cccc-0000-7000-8000-00000000000a", "archived.jpg", "ARCHIVED", hash(0))
		return err
	})
	require.NoError(t, err)
	return ids
}

type similarBody struct {
	Assets []similarAssetDTO `json:"assets"`
	Reason string            `json:"reason"`
}

func getSimilar(t *testing.T, handler http.Handler, cookie string, id int64, query string) similarBody {
	t.Helper()
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(id, 10)+"/similar"+query, cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
	var body similarBody
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	return body
}

func similarIDs(assets []similarAssetDTO) []int64 {
	out := make([]int64, len(assets))
	for i, a := range assets {
		out[i] = a.ID
	}
	return out
}

func similarDistances(assets []similarAssetDTO) []int {
	out := make([]int, len(assets))
	for i, a := range assets {
		out[i] = *a.Distance
	}
	return out
}

func TestSimilarBoundsMatchHandlerTags(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeOf(SimilarAssetsInput{})
	limit, ok := typ.FieldByName("Limit")
	require.True(t, ok)
	dist, ok := typ.FieldByName("MaxDistance")
	require.True(t, ok)
	assert.Equal(t, strconv.Itoa(SimilarDefaultLimit), limit.Tag.Get("default"))
	assert.Equal(t, strconv.Itoa(SimilarMaxLimit), limit.Tag.Get("maximum"))
	assert.Equal(t, strconv.Itoa(SimilarDefaultDistance), dist.Tag.Get("default"))
	assert.Equal(t, strconv.Itoa(SimilarMaxDistance), dist.Tag.Get("maximum"))
}

func TestListSimilarVideoReencodedCopy(t *testing.T) {
	t.Parallel()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("skipping: required tool \"ffmpeg\" not found on PATH")
	}

	dir := t.TempDir()
	origPath := filepath.Join(dir, "orig.mp4")
	reencPath := filepath.Join(dir, "reenc.mp4")

	out, err := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=2",
		"-pix_fmt", "yuv420p", origPath,
	).CombinedOutput()
	require.NoError(t, err, "ffmpeg generate orig.mp4: %s", string(out))

	out, err = exec.Command(ffmpeg, "-v", "error", "-y",
		"-i", origPath,
		"-c:v", "libx264", "-crf", "28", "-preset", "ultrafast",
		"-pix_fmt", "yuv420p", reencPath,
	).CombinedOutput()
	require.NoError(t, err, "ffmpeg re-encode reenc.mp4: %s", string(out))

	prober := probe.New()
	pCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dur := 2.0
	origPH, _, err := prober.ExtractVideoPHash(pCtx, origPath, &dur)
	require.NoError(t, err)
	require.NotNil(t, origPH)
	reencPH, _, err := prober.ExtractVideoPHash(pCtx, reencPath, &dur)
	require.NoError(t, err)
	require.NotNil(t, reencPH)

	srv, database, _, userSvc, _ := newMCPReadServer(t, true)
	ctx := context.Background()
	cookie, _ := mintSessionForUser(t, database, userSvc, "similar-video-admin", true, "local")

	var origID, reencID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "similar-video", RootPath: dir, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		origNode, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198dddd-0000-7000-8000-000000000001", StorageLocationID: loc.ID,
			FilePath: origPath, FileName: "orig.mp4", FileExt: "mp4",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			Phash: sql.NullInt64{Int64: *origPH, Valid: true},
		})
		if err != nil {
			return err
		}
		origID = origNode.ID
		reencNode, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198dddd-0000-7000-8000-000000000002", StorageLocationID: loc.ID,
			FilePath: reencPath, FileName: "reenc.mp4", FileExt: "mp4",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			Phash: sql.NullInt64{Int64: *reencPH, Valid: true},
		})
		if err != nil {
			return err
		}
		reencID = reencNode.ID
		return nil
	})
	require.NoError(t, err)

	body := getSimilar(t, srv.Handler(), cookie, origID, "")
	require.Empty(t, body.Reason)
	require.Len(t, body.Assets, 1)
	assert.Equal(t, reencID, body.Assets[0].ID)
	assert.LessOrEqual(t, *body.Assets[0].Distance, 10)
}

// TestListSimilarPerceptualWireUnchanged pins the perceptual body: the
// semantic mode made distance a pointer, and 0 must still be on the wire.
func TestListSimilarPerceptualWireUnchanged(t *testing.T) {
	t.Parallel()
	srv, database, _, userSvc, _ := newMCPReadServer(t, true)
	cookie, _ := mintSessionForUser(t, database, userSvc, "similar-wire", true, "local")
	ids := seedSimilarNodes(t, database)
	handler := srv.Handler()
	raw := func(query string) string {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(ids.source, 10)+"/similar"+query, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
		return rr.Body.String()
	}
	omitted := raw("?maxDistance=0")
	node, err := database.Reader.GetMediaNodeByID(context.Background(), ids.exact)
	require.NoError(t, err)
	want := `{"$schema":"https://example.com/schemas/SimilarAssetsOutputBody.json","assets":[{"id":` + strconv.FormatInt(ids.exact, 10) + `,"nodeUuid":"` + node.NodeUuid +
		`","filePath":"/exact.jpg","fileName":"exact.jpg","thumbState":"` + node.ThumbState + `","distance":0,"mediaType":"photo"}]}`
	assert.Equal(t, want, strings.TrimSpace(omitted))
	assert.Contains(t, omitted, `"distance":0`)
	assert.NotContains(t, omitted, "smartMatch")
	assert.Equal(t, omitted, raw("?maxDistance=0&mode=perceptual"))
}

func TestListSimilarSemantic(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, userSvc, _ := newMCPReadServer(t, true)
	ctx := context.Background()
	cookie, adminID := mintSessionForUser(t, database, userSvc, "semantic-admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "reader", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.9, MaxResults: 1}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return &fakeCLIP{} })

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "semantic", RootPath: "/semantic", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for _, n := range []struct{ name, life string }{
			{"master", "ACTIVE"}, {"proxy", "ACTIVE"}, {"proxy2", "ACTIVE"},
			{"best", "ACTIVE"}, {"bestproxy", "ACTIVE"}, {"hidden", "HIDDEN"}, {"mid", "ACTIVE"}, {"low", "ACTIVE"},
			{"trashed", "TRASHED"}, {"missing", "MISSING"}, {"novec", "ACTIVE"},
		} {
			row, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "semantic-" + n.name, StorageLocationID: loc.ID, FilePath: "/semantic/" + n.name + ".mp4", FileName: n.name + ".mp4",
				FileExt: ".mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: n.life,
			})
			if err != nil {
				return err
			}
			ids[n.name] = row.ID
		}
		for _, e := range [][2]string{{"master", "proxy"}, {"master", "proxy2"}, {"best", "bestproxy"}} {
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: ids[e[0]], TargetNodeID: ids[e[1]], RelationshipType: "PROXY_OF",
				Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	set := func(name string, frames ...smartsearch.Frame) {
		require.NoError(t, idx.Set(model, ids[name], frames))
	}
	// The source's frames are e0 and e1; scoreVec(s) scores s against e0.
	set("master", smartsearch.Frame{Ms: 0, Vec: []float32{1, 0}}, smartsearch.Frame{Ms: 9000, Vec: []float32{0, 1}})
	set("best", smartsearch.Frame{Ms: 0, Vec: scoreVec(0.3)}, smartsearch.Frame{Ms: 3000, Vec: []float32{1, 0}})
	set("hidden", smartsearch.Frame{Vec: scoreVec(0.97)})
	// mid scores 0.6 against e0 but 0.8 against the source's other frame.
	set("mid", smartsearch.Frame{Ms: 1500, Vec: scoreVec(0.6)})
	set("low", smartsearch.Frame{Vec: []float32{-1, 0}})
	set("trashed", smartsearch.Frame{Vec: []float32{1, 0}})
	set("missing", smartsearch.Frame{Vec: []float32{1, 0}})

	handler := srv.Handler()
	semantic := func(name, query string) similarBody {
		t.Helper()
		return getSimilar(t, handler, cookie, ids[name], "?mode=semantic"+query)
	}
	names := func(b similarBody) []string {
		out := make([]string, len(b.Assets))
		for i, a := range b.Assets {
			out[i] = a.FileName
		}
		return out
	}

	// Ranked by best frame pair; trashed/missing never listed; the source's
	// proxies excluded; another master's proxy scores as that master (tie:
	// id ascending). No text threshold or result cap applies.
	body := semantic("master", "")
	require.Empty(t, body.Reason)
	want := []string{"best.mp4", "bestproxy.mp4", "hidden.mp4", "mid.mp4", "low.mp4"}
	require.Equal(t, want, names(body))
	require.NotNil(t, body.Assets[0].SmartMatch)
	assert.InDelta(t, 1, body.Assets[0].SmartMatch.Score, 0.01)
	assert.EqualValues(t, 3000, body.Assets[0].SmartMatch.FrameMs)
	assert.EqualValues(t, 3000, body.Assets[1].SmartMatch.FrameMs)
	assert.InDelta(t, 0.97, body.Assets[2].SmartMatch.Score, 0.01)
	assert.InDelta(t, 0.8, body.Assets[3].SmartMatch.Score, 0.01)
	assert.EqualValues(t, 1500, body.Assets[3].SmartMatch.FrameMs)
	for _, a := range body.Assets {
		assert.Nil(t, a.Distance, a.FileName)
	}

	// limit is taken after the lifecycle filter: the trashed 1.0 does not
	// take a slot.
	require.Equal(t, []string{"best.mp4", "bestproxy.mp4"}, names(semantic("master", "&limit=2")))

	// A proxy source uses its master's vectors and excludes the master and
	// every proxy of it.
	require.Equal(t, want, names(semantic("proxy", "")))

	// No vectors: empty list and a reason.
	none := semantic("novec", "")
	assert.Empty(t, none.Assets)
	assert.Equal(t, noSmartVectorsReason, none.Reason)

	status := func(path string) int {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, cookie, nil))
		return rr.Code
	}
	base := "/api/v1/assets/" + strconv.FormatInt(ids["master"], 10) + "/similar"
	assert.Equal(t, http.StatusUnprocessableEntity, status(base+"?mode=nearest"))

	// MCP passthrough.
	session := dialMCP(t, handler, readToken)
	res := callMCP(t, session, "find_similar", map[string]any{"id": ids["proxy"], "mode": "semantic"})
	require.False(t, res.IsError, "find_similar: %s", mcpText(res))
	assets := structuredSlice(t, res, "assets")
	require.Len(t, assets, len(want))
	assert.Equal(t, float64(ids["best"]), assets[0]["id"])
	match, ok := assets[0]["smartMatch"].(map[string]any)
	require.True(t, ok, "smartMatch: %v", assets[0])
	assert.Equal(t, float64(3000), match["frameMs"])
	assert.NotContains(t, assets[0], "distance")
	bad := callMCP(t, session, "find_similar", map[string]any{"id": ids["master"], "mode": "nearest"})
	require.True(t, bad.IsError)

	// Index still loading another model: 503.
	idx.Reset("other-model")
	assert.Equal(t, http.StatusServiceUnavailable, status(base+"?mode=semantic"))
	// Smart search off, or not wired: 503; perceptual mode is unaffected.
	cfg.Enabled = false
	assert.Equal(t, http.StatusServiceUnavailable, status(base+"?mode=semantic"))
	off := callMCP(t, session, "find_similar", map[string]any{"id": ids["master"], "mode": "semantic"})
	require.True(t, off.IsError)
	srv.smartSearch = nil
	assert.Equal(t, http.StatusServiceUnavailable, status(base+"?mode=semantic"))
	assert.Equal(t, http.StatusOK, status(base))
}

func TestListSimilarExcludesFrameSetsAndProxy(t *testing.T) {
	t.Parallel()
	srv, database, _, userSvc, _ := newMCPReadServer(t, true)
	ctx := context.Background()
	cookie, _ := mintSessionForUser(t, database, userSvc, "similar-frameset-admin", true, "local")

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "similar-frameset", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		insert := func(name, ext string, phash int64) error {
			row, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "frameset-" + name, StorageLocationID: loc.ID,
				FilePath: "/" + name, FileName: name, FileExt: ext,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				Phash: sql.NullInt64{Int64: phash, Valid: true},
			})
			if err != nil {
				return err
			}
			ids[name] = row.ID
			return nil
		}
		// Two frame sets with identical perceptual hashes.
		for _, name := range []string{
			"TIMELAPSE_0001.DNG", "TIMELAPSE_0002.DNG", "TIMELAPSE_0003.DNG",
			"PANO_0001.DNG", "PANO_0002.DNG", "PANO_0003.DNG",
		} {
			if err := insert(name, "dng", 0); err != nil {
				return err
			}
		}
		// A video with a folded .lrf proxy and a sibling video sharing a distinct hash.
		const videoHash = int64(0x7FFF0000FFFF0000)
		for _, n := range []struct{ name, ext string }{
			{"CLIP1.MP4", "mp4"},
			{"CLIP1.LRF", "lrf"},
			{"CLIP2.MP4", "mp4"},
		} {
			if err := insert(n.name, n.ext, videoHash); err != nil {
				return err
			}
		}
		link := func(src, dst, rel string) error {
			_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: ids[src], TargetNodeID: ids[dst], RelationshipType: rel,
				Confidence: 1, Tier: 1, Resolver: "frame_set", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			})
			return err
		}
		for _, e := range [][3]string{
			{"TIMELAPSE_0001.DNG", "TIMELAPSE_0002.DNG", "FRAME_OF"},
			{"TIMELAPSE_0001.DNG", "TIMELAPSE_0003.DNG", "FRAME_OF"},
			{"PANO_0001.DNG", "PANO_0002.DNG", "FRAME_OF"},
			{"PANO_0001.DNG", "PANO_0003.DNG", "FRAME_OF"},
			{"CLIP1.MP4", "CLIP1.LRF", "PROXY_OF"},
		} {
			if err := link(e[0], e[1], e[2]); err != nil {
				return err
			}
		}
		return nil
	}))

	handler := srv.Handler()
	// A folded frame's similar list excludes every folded frame of both sets
	// and its own set's first frame, while keeping the second set's first frame.
	frameRes := getSimilar(t, handler, cookie, ids["TIMELAPSE_0002.DNG"], "")
	assert.Equal(t, []int64{ids["PANO_0001.DNG"]}, similarIDs(frameRes.Assets))

	// A set's first frame also excludes folded frames of both sets.
	headRes := getSimilar(t, handler, cookie, ids["TIMELAPSE_0001.DNG"], "")
	assert.Equal(t, []int64{ids["PANO_0001.DNG"]}, similarIDs(headRes.Assets))

	// A folded .lrf proxy is not returned for its video's sibling assets.
	siblingRes := getSimilar(t, handler, cookie, ids["CLIP2.MP4"], "")
	assert.Equal(t, []int64{ids["CLIP1.MP4"]}, similarIDs(siblingRes.Assets))
}

func TestListSimilarSemanticExcludesCompanionsAndFrameSet(t *testing.T) {
	t.Parallel()
	srv, database, _, userSvc, _ := newMCPReadServer(t, true)
	ctx := context.Background()
	cookie, _ := mintSessionForUser(t, database, userSvc, "semantic-comp-admin", true, "local")

	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.9, MaxResults: 1}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return &fakeCLIP{} })

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "semantic-comp", RootPath: "/semantic-comp", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		for _, n := range []struct{ name, ext string }{
			{"TL_0001.DNG", "dng"}, {"TL_0002.DNG", "dng"},
			{"PANO_0001.DNG", "dng"}, {"PANO_0002.DNG", "dng"},
			{"CLIP1.MP4", "mp4"}, {"CLIP1.LRF", "lrf"}, {"CLIP2.MP4", "mp4"},
		} {
			row, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "semcomp-" + n.name, StorageLocationID: loc.ID,
				FilePath: "/semantic-comp/" + n.name, FileName: n.name, FileExt: n.ext,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[n.name] = row.ID
		}
		for _, e := range [][3]string{
			{"TL_0001.DNG", "TL_0002.DNG", "FRAME_OF"},
			{"PANO_0001.DNG", "PANO_0002.DNG", "FRAME_OF"},
			{"CLIP1.MP4", "CLIP1.LRF", "PROXY_OF"},
		} {
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: ids[e[0]], TargetNodeID: ids[e[1]], RelationshipType: e[2],
				Confidence: 1, Tier: 1, Resolver: "frame_set", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	for _, name := range []string{"TL_0001.DNG", "TL_0002.DNG", "PANO_0001.DNG", "PANO_0002.DNG", "CLIP1.MP4", "CLIP1.LRF", "CLIP2.MP4"} {
		require.NoError(t, idx.Set(model, ids[name], []smartsearch.Frame{{Ms: 0, Vec: []float32{1, 0}}}))
	}

	handler := srv.Handler()
	names := func(b similarBody) []string {
		out := make([]string, len(b.Assets))
		for i, a := range b.Assets {
			out[i] = a.FileName
		}
		return out
	}

	frameRes := getSimilar(t, handler, cookie, ids["TL_0002.DNG"], "?mode=semantic")
	assert.Equal(t, []string{"PANO_0001.DNG", "CLIP1.MP4", "CLIP2.MP4"}, names(frameRes))

	siblingRes := getSimilar(t, handler, cookie, ids["CLIP2.MP4"], "?mode=semantic")
	assert.Equal(t, []string{"TL_0001.DNG", "PANO_0001.DNG", "CLIP1.MP4"}, names(siblingRes))
}
