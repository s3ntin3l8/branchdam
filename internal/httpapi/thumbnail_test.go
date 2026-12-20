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
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

func openThumbnailTestDB(t *testing.T) *db.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "thumbnail-route.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func thumbnailTestNode(t *testing.T, database *db.DB, thumbState string) sqlcgen.MediaNode {
	t.Helper()
	return thumbnailTestNodeWithLifecycle(t, database, thumbState, "ACTIVE")
}

func thumbnailTestNodeWithLifecycle(t *testing.T, database *db.DB, thumbState, lifecycleState string) sqlcgen.MediaNode {
	t.Helper()
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "thumb-test", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abcd-0000-7000-8000-000000000001", StorageLocationID: loc.ID,
			FilePath: "/tmp/does-not-matter.jpg", FileName: "photo.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: lifecycleState,
		})
		if err != nil {
			return err
		}
		return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
			ID: node.ID, ThumbState: thumbState, ThumbAttempts: 0,
		})
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}
	node.ThumbState = thumbState
	node.LifecycleState = lifecycleState
	return node
}

func TestHandleThumbnailServesReadyNode(t *testing.T) {
	t.Parallel()
	database := openThumbnailTestDB(t)

	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	node := thumbnailTestNode(t, database, "READY")
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xD9} // minimal JPEG SOI/EOI marker pair, content is never decoded by the handler
	if err := cache.Write(node.NodeUuid, jpegBytes); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}

	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/thumbnail", nil)
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", ct)
	}
	if rr.Header().Get("ETag") == "" {
		t.Error("ETag header missing")
	}
	if cc := rr.Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Errorf("Cache-Control = %q, want %q", cc, "private, no-cache")
	}
	if rr.Body.String() != string(jpegBytes) {
		t.Errorf("body = %v, want %v", rr.Body.Bytes(), jpegBytes)
	}
}

func TestHandleThumbnailNotFoundWhenNotReady(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"PENDING", "UNSUPPORTED", "FAILED"} {
		t.Run(state, func(t *testing.T) {
			database := openThumbnailTestDB(t)

			cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
			node := thumbnailTestNode(t, database, state)

			srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/thumbnail", nil)
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusNotFound {
				t.Errorf("thumb_state=%s: status = %d, want 404", state, rr.Code)
			}
		})
	}
}

func TestHandleThumbnailReadMissSelfHeals(t *testing.T) {
	t.Parallel()
	database := openThumbnailTestDB(t)

	// thumb_state is READY in the DB (as it would be after a partial
	// restore that brought back branchdam.db but not /data/thumbs), but no
	// cache file is written for this node -- simulates the cached JPEG
	// being genuinely gone despite the DB believing otherwise.
	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	node := thumbnailTestNode(t, database, "READY")

	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/thumbnail", nil)
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}

	got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if got.ThumbState != "PENDING" {
		t.Errorf("thumb_state = %q, want PENDING (self-heal on read miss)", got.ThumbState)
	}
	if got.ThumbAttempts != 0 {
		t.Errorf("thumb_attempts = %d, want 0 after invalidation", got.ThumbAttempts)
	}
}

func TestHandleThumbnailReadMissLeavesArchivedOrMissingNodeAlone(t *testing.T) {
	t.Parallel()
	// internal/thumbs.Worker.ProcessPending (via ListPendingThumbnails) only
	// ever claims lifecycle_state IN ('ACTIVE', 'HIDDEN') -- an ARCHIVED or
	// MISSING node has no live file to regenerate a thumbnail from anyway.
	// Invalidating one of these on a read miss would flip it from "stuck
	// READY, 404 forever" to "stuck PENDING, 404 forever" (the worker would
	// never reclaim it either), which is not a self-heal -- so
	// handleThumbnail must leave thumb_state untouched for these instead.
	for _, lifecycle := range []string{"ARCHIVED", "MISSING"} {
		t.Run(lifecycle, func(t *testing.T) {
			database := openThumbnailTestDB(t)

			cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
			node := thumbnailTestNodeWithLifecycle(t, database, "READY", lifecycle)

			srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

			rr := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/thumbnail", nil)
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", rr.Code)
			}

			got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
			if err != nil {
				t.Fatalf("GetMediaNodeByID: %v", err)
			}
			if got.ThumbState != "READY" {
				t.Errorf("thumb_state = %q, want unchanged READY for a %s node", got.ThumbState, lifecycle)
			}
		})
	}
}

// TestHandleThumbnailInvalidateSurvivesCanceledRequestContext proves the
// design choice behind handleThumbnail's context.WithoutCancel(r.Context())
// derivation: without it, a canceled request context (a browser aborting an
// in-flight thumbnail GET, routine on a scrolled/lazy-loaded asset grid)
// would roll back the self-heal write along with the response.
//
// This is deliberately NOT wired through a full srv.Handler().ServeHTTP()
// round trip with a pre-canceled http.Request context: handleThumbnail's
// very first DB call, GetMediaNodeByID(r.Context(), id), also uses
// r.Context() and fails immediately given an already-canceled context (an
// empirical check with database.Reader.GetMediaNodeByID confirmed this
// returns "context canceled" before ever reaching the fs.ErrNotExist
// branch), so pre-canceling before ServeHTTP can never exercise the
// invalidation path at all -- it would just 404 for the wrong reason and
// leave thumb_state untouched, which isn't what this test is meant to
// prove. There is also no way to reliably cancel the context mid-handler
// (i.e. strictly after the read succeeds but before the write) without
// depending on driver-internal call timing, which would make the test
// flaky. So this reproduces the exact same context derivation
// handleThumbnail performs -- context.WithTimeout(context.WithoutCancel(reqCtx),
// thumbnailInvalidateTimeout) -- directly against a canceled reqCtx, and
// contrasts it with reqCtx used unmodified, to prove the derivation is load
// bearing.
func TestHandleThumbnailInvalidateSurvivesCanceledRequestContext(t *testing.T) {
	t.Parallel()
	database := openThumbnailTestDB(t)
	node := thumbnailTestNode(t, database, "READY")

	reqCtx, cancel := context.WithCancel(context.Background())
	cancel() // simulate the client having already aborted the request

	// Sanity check: using the canceled request context directly (i.e. what
	// handleThumbnail would do without context.WithoutCancel) must fail --
	// otherwise this test wouldn't be exercising anything meaningful.
	if err := database.InTx(reqCtx, func(q *sqlcgen.Queries) error {
		return q.InvalidateThumbnail(reqCtx, node.ID)
	}); err == nil {
		t.Fatal("InTx with a canceled context unexpectedly succeeded -- sanity check invalid")
	}

	// The actual derivation handleThumbnail uses.
	ictx, healCancel := context.WithTimeout(context.WithoutCancel(reqCtx), thumbnailInvalidateTimeout)
	defer healCancel()
	if err := database.InTx(ictx, func(q *sqlcgen.Queries) error {
		return q.InvalidateThumbnail(ictx, node.ID)
	}); err != nil {
		t.Fatalf("InTx with context.WithoutCancel(canceled): %v", err)
	}

	got, err := database.Reader.GetMediaNodeByID(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if got.ThumbState != "PENDING" {
		t.Errorf("thumb_state = %q, want PENDING -- the heal must survive a canceled request context", got.ThumbState)
	}
}

func TestHandleThumbnailNotFoundWhenCacheNil(t *testing.T) {
	t.Parallel()
	database := openThumbnailTestDB(t)

	node := thumbnailTestNode(t, database, "READY")

	// No ThumbCache in Deps -- must 404, not panic on a nil dereference.
	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/thumbnail", nil)
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rr.Code)
	}
}

func TestHandleThumbnailNotFoundWhenUnknownID(t *testing.T) {
	t.Parallel()
	database := openThumbnailTestDB(t)

	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/999999/thumbnail", nil)
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rr.Code)
	}
}

func TestRetryFailedThumbnailsRequiresAdminAndAuditsReset(t *testing.T) {
	t.Parallel()
	srv := newAuditWiredServer(t, true, true, nil)
	ctx := context.Background()
	failed := thumbnailTestNode(t, srv.db, "FAILED")
	nodes := []struct {
		state, lifecycle string
		staging          bool
	}{
		{state: "FAILED", lifecycle: "ACTIVE"},
		{state: "UNSUPPORTED", lifecycle: "HIDDEN"},
		{state: "READY", lifecycle: "ACTIVE"},
		{state: "PENDING", lifecycle: "ACTIVE"},
		{state: "FAILED", lifecycle: "MISSING"},
		{state: "UNSUPPORTED", lifecycle: "ACTIVE", staging: true},
	}
	ids := []int64{failed.ID}
	stagingDir := t.TempDir()
	if err := srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		staging, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "thumb-test-staging", RootPath: stagingDir, Tier: "TIER0_LOCAL_STAGING",
		})
		if err != nil {
			return err
		}
		for i, fixture := range nodes {
			if i > 0 {
				locID, dir := failed.StorageLocationID, filepath.Dir(failed.FilePath)
				if fixture.staging {
					locID, dir = staging.ID, stagingDir
				}
				name := fmt.Sprintf("thumbnail-%d.jpg", i)
				node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
					NodeUuid:          fmt.Sprintf("0198abcd-0000-7000-8000-%012d", i+1),
					StorageLocationID: locID,
					FilePath:          filepath.Join(dir, name),
					FileName:          name, FileExt: "jpg", IndexingStatus: "INDEXED_SHALLOW",
					GraphStatus: "UNLINKED", LifecycleState: fixture.lifecycle,
				})
				if err != nil {
					return err
				}
				ids = append(ids, node.ID)
			}
			params := sqlcgen.SetThumbStateParams{ID: ids[i], ThumbState: fixture.state}
			switch fixture.state {
			case "FAILED", "UNSUPPORTED":
				params.ThumbAttempts = 3
				params.ThumbCapability = "current"
			case "PENDING":
				params.ThumbAttempts = 1
				params.ThumbNextAttemptUnix = 1_900_000_000
			}
			if err := q.SetThumbState(ctx, params); err != nil {
				return err
			}
		}
		if _, err := q.SetPreviewClipState(ctx, sqlcgen.SetPreviewClipStateParams{
			ID: ids[0], FromState: "NONE", State: "FAILED", Version: "current", Attempts: 5,
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	const path = "/api/v1/settings/retry-failed-thumbnails"
	for _, username := range []string{"", "reader"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if username != "" {
			req.Header.Set("X-Authentik-Username", username)
			req.Header.Set("X-Authentik-Groups", "dam-users")
		}
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("user %q: status = %d, want 403, body=%s", username, rr.Code, rr.Body)
		}
	}
	if _, _, found := findActorAuditRow(t, srv, audit.EventThumbnailsRetried); found {
		t.Fatal("forbidden request created a retry audit row")
	}

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPost, path, nil))
	var body struct{ Requeued int64 }
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rr.Code, rr.Body)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.Requeued != 2 {
		t.Fatalf("retry response = %s, want 2 requeued, err=%v", rr.Body, err)
	}

	if got, err := srv.db.Reader.GetMediaNodeByID(ctx, ids[0]); err != nil ||
		got.PreviewClipState != "PENDING" || got.PreviewClipAttempts != 0 {
		t.Fatalf("failed clip after retry = %+v (%v), want PENDING with no attempts", got, err)
	}
	want := []sqlcgen.SetThumbStateParams{
		{ThumbState: "PENDING"},
		{ThumbState: "PENDING"},
		{ThumbState: "READY"},
		{ThumbState: "PENDING", ThumbAttempts: 1, ThumbNextAttemptUnix: 1_900_000_000},
		{ThumbState: "PENDING"}, // MISSING, reset for when the file returns.
		{ThumbState: "PENDING"}, // Tier 0, reset for when the server can read it.
	}
	for i, id := range ids {
		got, err := srv.db.Reader.GetMediaNodeByID(ctx, id)
		if err != nil || got.ThumbState != want[i].ThumbState || got.ThumbAttempts != want[i].ThumbAttempts ||
			got.ThumbNextAttemptUnix != want[i].ThumbNextAttemptUnix || got.ThumbCapability != "" {
			t.Fatalf("node %d: got %+v, want thumbnail fields %+v, err=%v", id, got, want[i], err)
		}
	}
	if kind, name, found := findActorAuditRow(t, srv, audit.EventThumbnailsRetried); !found || kind != "user" || name != "admin" {
		t.Fatalf("retry audit actor = %q/%q (found=%t), want user/admin", kind, name, found)
	}
}

func TestHandleThumbnailServesOldImageDuringStaleReadyRegeneration(t *testing.T) {
	t.Parallel()
	database := openThumbnailTestDB(t)
	locDir := t.TempDir()
	var node sqlcgen.MediaNode
	imgPath := filepath.Join(locDir, "photo.jpg")
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "thumb-regen", RootPath: locDir, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abcd-0000-7000-8000-000000000099", StorageLocationID: loc.ID,
			FilePath: imgPath, FileName: "photo.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		return q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
			ID: node.ID, ThumbState: "READY", ThumbVersion: "0",
		})
	}); err != nil {
		t.Fatalf("seed node: %v", err)
	}

	cache := thumbs.New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	oldJPEG := []byte{0xFF, 0xD8, 0xFF, 0xD9, 0x11, 0x22}
	if err := cache.Write(node.NodeUuid, oldJPEG); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}

	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	// Even when the cached node has a stale thumb_version, GET /thumbnail
	// keeps returning 200 with the existing JPEG (never 404).
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/thumbnail", nil)
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !bytes.Equal(rr.Body.Bytes(), oldJPEG) {
		t.Fatalf("stale READY GET: code=%d body=%v, want 200 oldJPEG", rr.Code, rr.Body.Bytes())
	}

	// Run the worker pass on the stale node (missing source fails generation
	// and preserves the old JPEG while stamping GenerationVersion).
	w := thumbs.NewWorker(database, cache, nil)
	if _, err := w.ProcessPending(context.Background()); err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}

	rr2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/thumbnail", nil)
	srv.Handler().ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK || !bytes.Equal(rr2.Body.Bytes(), oldJPEG) {
		t.Fatalf("post-pass GET: code=%d body=%v, want 200 oldJPEG", rr2.Code, rr2.Body.Bytes())
	}
}

func TestHandleThumbnailRevalidatesAfterRegeneration(t *testing.T) {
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
			Name: "thumb-etag", RootPath: locDir, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abcd-0000-7000-8000-000000000098", StorageLocationID: loc.ID,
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
	srv := New(Deps{DB: database, Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test", ThumbCache: cache, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	get := func(ifNoneMatch string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/thumbnail", nil)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		return rr
	}

	dtoFields := func() (string, int64) {
		t.Helper()
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID), nil))
		var body struct {
			ThumbVersion   string `json:"thumbVersion"`
			ThumbUpdatedAt int64  `json:"thumbUpdatedAt"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("GET asset: code=%d err=%v", rr.Code, err)
		}
		return body.ThumbVersion, body.ThumbUpdatedAt
	}

	dtoVersion := func() string { v, _ := dtoFields(); return v }
	versionBefore, stampBefore := dtoFields()
	if stampBefore == 0 {
		t.Fatalf("thumbUpdatedAt = 0 after generation, want the regeneration stamp")
	}
	// Move the clock so the regeneration lands in a later second.
	clock.Freeze(clock.Now().Add(time.Hour))
	t.Cleanup(clock.Unfreeze)
	first := get("")
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" {
		t.Fatalf("first GET: code=%d etag=%q", first.Code, etag)
	}
	if got := first.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Fatalf("Cache-Control = %q, want private, no-cache so the browser revalidates", got)
	}
	if rr := get(etag); rr.Code != http.StatusNotModified {
		t.Fatalf("unchanged conditional GET: code=%d, want 304", rr.Code)
	}

	bigger := thumbs.New(cacheDir, guard, probe.New(), 1024)
	if _, err := thumbs.NewWorker(database, bigger, nil).ProcessPending(ctx); err != nil {
		t.Fatalf("regenerating ProcessPending: %v", err)
	}
	after := get(etag)
	if after.Code != http.StatusOK || after.Header().Get("ETag") == etag || bytes.Equal(after.Body.Bytes(), first.Body.Bytes()) {
		t.Fatalf("after regeneration: code=%d etag=%q, want 200 with a new ETag and image", after.Code, after.Header().Get("ETag"))
	}
	if _, stampAfter := dtoFields(); stampAfter <= stampBefore {
		t.Fatalf("thumbUpdatedAt %d -> %d, want it to move when the thumbnail is regenerated", stampBefore, stampAfter)
	}
	if versionAfter := dtoVersion(); versionBefore == "" || versionAfter == versionBefore {
		t.Fatalf("thumbVersion %q -> %q, want the asset DTO to change so the image URL does", versionBefore, versionAfter)
	}
}
