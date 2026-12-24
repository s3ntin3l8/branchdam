package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

const (
	cacheForever    = "private, max-age=31536000, immutable"
	cacheRevalidate = "private, no-cache"
)

// The web test (web/src/lib/thumbnailVersion.test.ts) reads the same cases.
func TestThumbnailVersionMatchesWebCases(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../web/src/lib/thumbnailVersion.cases.json")
	if err != nil {
		t.Fatalf("read cases: %v", err)
	}
	var cases []struct {
		FullHash       string `json:"fullHash"`
		FastHash       string `json:"fastHash"`
		ThumbVersion   string `json:"thumbVersion"`
		ThumbUpdatedAt int64  `json:"thumbUpdatedAt"`
		Version        string `json:"version"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("parse cases: %v (%d cases)", err, len(cases))
	}
	for _, c := range cases {
		// The hashes and ThumbVersion must not leak into the version.
		node := sqlcgen.MediaNode{FullHash: &c.FullHash, FastHash: &c.FastHash, ThumbVersion: c.ThumbVersion, UpdatedAt: c.ThumbUpdatedAt}
		if got := thumbnailURLVersion(thumbUpdatedAt(node)); got != c.Version {
			t.Errorf("version for stamp %d = %q, want %q", c.ThumbUpdatedAt, got, c.Version)
		}
		if got := thumbnailVersionMatches(node, c.Version); got != (c.Version != "") {
			t.Errorf("match for stamp %d, v=%q = %v", c.ThumbUpdatedAt, c.Version, got)
		}
	}
}

func serveTestRequest(srv *Server, path string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range header {
		req.Header[k] = v
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

// Not parallel: it freezes the process clock.
func TestHandleThumbnailCacheControl(t *testing.T) {
	database := openThumbnailTestDB(t)
	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	seeded := thumbnailTestNode(t, database, "PENDING")
	// The worker's order: write the file, then stamp the row.
	if err := cache.Write(seeded.NodeUuid, []byte{0xFF, 0xD8, 0xFF, 0xD9}); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}
	ctx := context.Background()
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetThumbState(ctx, sqlcgen.SetThumbStateParams{ID: seeded.ID, ThumbState: "READY", ThumbVersion: "1"})
	}); err != nil {
		t.Fatalf("stamp: %v", err)
	}
	node, err := database.Reader.GetMediaNodeByID(ctx, seeded.ID)
	if err != nil {
		t.Fatalf("read node: %v", err)
	}
	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	path := "/api/v1/assets/" + fmt.Sprint(node.ID) + "/thumbnail"
	current := strconv.FormatInt(node.UpdatedAt, 10)
	at := func(age int64) {
		clock.Freeze(time.Unix(node.UpdatedAt+age, 0))
	}
	t.Cleanup(clock.Unfreeze)

	check := func(name, query, want string) {
		t.Helper()
		rr := serveTestRequest(srv, path+query, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: code=%d", name, rr.Code)
		}
		if got := rr.Header().Get("Cache-Control"); got != want {
			t.Errorf("%s: Cache-Control = %q, want %q", name, got, want)
		}
		if rr.Header().Get("ETag") == "" {
			t.Errorf("%s: no ETag", name)
		}
	}

	at(3600)
	check("matching", "?v="+current, cacheForever)
	check("missing", "", cacheRevalidate)
	check("empty", "?v=", cacheRevalidate)
	check("stale", "?v="+strconv.FormatInt(node.UpdatedAt-1, 10), cacheRevalidate)
	check("future", "?v="+strconv.FormatInt(node.UpdatedAt+1, 10), cacheRevalidate)
	check("malformed", "?v=abc-1-"+current, cacheRevalidate)
	check("padded", "?v=0"+current, cacheRevalidate)

	for _, age := range []int64{0, thumbnailSettleSeconds, -10} {
		at(age)
		check(fmt.Sprintf("age %d", age), "?v="+current, cacheRevalidate)
	}
	at(thumbnailSettleSeconds + 1)
	check("settled", "?v="+current, cacheForever)

	// The unversioned URL still answers conditional requests.
	etag := serveTestRequest(srv, path, nil).Header().Get("ETag")
	if rr := serveTestRequest(srv, path, http.Header{"If-None-Match": {etag}}); rr.Code != http.StatusNotModified {
		t.Errorf("conditional GET: code=%d, want 304", rr.Code)
	}

	// The device route ignores v.
	agent := "/api/v1/agent/assets/" + node.NodeUuid + "/thumbnail?v=" + current
	rr := serveTestRequest(srv, agent, http.Header{"X-Api-Key": {routeTestAgentKey}})
	if rr.Code != http.StatusOK || rr.Header().Get("Cache-Control") != cacheRevalidate {
		t.Errorf("agent: code=%d Cache-Control=%q, want 200 %q", rr.Code, rr.Header().Get("Cache-Control"), cacheRevalidate)
	}

	// A second write within the row's second changes the versioned ETag, so a
	// 304 cannot mark the older image immutable.
	sameSecond := func(nanos int64) {
		t.Helper()
		mt := time.Unix(node.UpdatedAt, nanos)
		if err := os.Chtimes(cache.Path(node.NodeUuid), mt, mt); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
	}
	sameSecond(1000)
	stored := serveTestRequest(srv, path+"?v="+current, nil).Header().Get("ETag")
	if rr := serveTestRequest(srv, path+"?v="+current, http.Header{"If-None-Match": {stored}}); rr.Code != http.StatusNotModified {
		t.Errorf("unchanged versioned conditional GET: code=%d, want 304", rr.Code)
	}
	sameSecond(2000)
	if rr := serveTestRequest(srv, path+"?v="+current, http.Header{"If-None-Match": {stored}}); rr.Code != http.StatusOK {
		t.Errorf("rewritten within the second: code=%d, want 200", rr.Code)
	}

	// A file written after the row (regeneration not yet stamped) is not kept.
	later := time.Unix(node.UpdatedAt+60, 0)
	if err := os.Chtimes(cache.Path(node.NodeUuid), later, later); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	at(3600)
	check("file newer than row", "?v="+current, cacheRevalidate)

	// A 404 never carries the long-lived header.
	if err := os.Remove(cache.Path(node.NodeUuid)); err != nil {
		t.Fatalf("remove: %v", err)
	}
	gone := serveTestRequest(srv, path+"?v="+current, nil)
	if gone.Code != http.StatusNotFound || gone.Header().Get("Cache-Control") == cacheForever {
		t.Errorf("missing file: code=%d Cache-Control=%q", gone.Code, gone.Header().Get("Cache-Control"))
	}
}

// Not parallel: it freezes the process clock.
func TestHandleThumbnailOldVersionAfterRegeneration(t *testing.T) {
	database := openThumbnailTestDB(t)
	locDir := t.TempDir()
	imgPath := filepath.Join(locDir, "photo.png")
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewRGBA(image.Rect(0, 0, 1600, 1200))); err != nil {
		t.Fatalf("encode source: %v", err)
	}
	if err := os.WriteFile(imgPath, src.Bytes(), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	ctx := context.Background()
	var loc sqlcgen.StorageLocation
	var node sqlcgen.MediaNode
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "thumb-immutable", RootPath: locDir, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abcd-0000-7000-8000-000000000097", StorageLocationID: loc.ID,
			FilePath: imgPath, FileName: "photo.png", FileExt: "png",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	}); err != nil {
		t.Fatalf("seed node: %v", err)
	}
	guard := storage.NewGuard([]storage.Location{{ID: loc.ID, Name: loc.Name, RootPath: locDir, Tier: loc.Tier}})
	cacheDir := t.TempDir()
	cache := thumbs.New(cacheDir, guard, probe.New(), 0)
	if _, err := thumbs.NewWorker(database, cache, nil).ProcessPending(ctx); err != nil {
		t.Fatalf("initial ProcessPending: %v", err)
	}
	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache})

	listed := func() string {
		t.Helper()
		rr := serveTestRequest(srv, "/api/v1/assets", nil)
		var body struct {
			Assets []struct {
				ThumbUpdatedAt int64 `json:"thumbUpdatedAt"`
			} `json:"assets"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || len(body.Assets) != 1 {
			t.Fatalf("list assets: code=%d err=%v body=%s", rr.Code, err, rr.Body)
		}
		return thumbnailURLVersion(body.Assets[0].ThumbUpdatedAt)
	}
	path := "/api/v1/assets/" + fmt.Sprint(node.ID) + "/thumbnail?v="

	clock.Freeze(clock.Now().Add(time.Minute))
	t.Cleanup(clock.Unfreeze)
	oldVersion := listed()
	first := serveTestRequest(srv, path+oldVersion, nil)
	if got := first.Header().Get("Cache-Control"); got != cacheForever {
		t.Fatalf("before regeneration: Cache-Control = %q, want %q", got, cacheForever)
	}

	// Regenerate in a later second, at another size.
	clock.Freeze(clock.Now().Add(time.Hour))
	bigger := thumbs.New(cacheDir, guard, probe.New(), 1024)
	if _, err := thumbs.NewWorker(database, bigger, nil).ProcessPending(ctx); err != nil {
		t.Fatalf("regenerating ProcessPending: %v", err)
	}
	clock.Freeze(clock.Now().Add(time.Minute))

	newVersion := listed()
	if newVersion == oldVersion {
		t.Fatalf("asset list version stayed %q after regeneration", oldVersion)
	}
	old := serveTestRequest(srv, path+oldVersion, nil)
	if old.Code != http.StatusOK || bytes.Equal(old.Body.Bytes(), first.Body.Bytes()) {
		t.Fatalf("old URL after regeneration: code=%d, want the new image", old.Code)
	}
	if got := old.Header().Get("Cache-Control"); got != cacheRevalidate {
		t.Errorf("old v: Cache-Control = %q, want %q", got, cacheRevalidate)
	}
	if got := serveTestRequest(srv, path+newVersion, nil).Header().Get("Cache-Control"); got != cacheForever {
		t.Errorf("new v: Cache-Control = %q, want %q", got, cacheForever)
	}
}
