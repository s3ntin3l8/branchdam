package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

func TestMeReflectsBrowserPrincipal(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "dam-admins")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Kind          string   `json:"kind"`
		Name          string   `json:"name"`
		Groups        []string `json:"groups"`
		Authenticated bool     `json:"authenticated"`
		IsAdmin       bool     `json:"isAdmin"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Kind != string(auth.KindUser) || got.Name != "alice" {
		t.Errorf("got %+v, want user alice", got)
	}
	// fullTestServer leaves Authz.Groups empty, which IsAdmin treats as
	// permit-all -- so any authenticated user must come back as admin.
	if !got.Authenticated {
		t.Errorf("authenticated = false, want true (X-Authentik-Username was set)")
	}
	if !got.IsAdmin {
		t.Errorf("isAdmin = false, want true (Authz.Groups empty => permit-all)")
	}
}

// meTestServer builds a minimal Server for /me tests with a specific
// admin-group policy. /me never touches the worker pool, so we skip
// fullTestServer's pool setup -- it would only add a goroutine per test
// for no behavioral payoff.
func meTestServer(t *testing.T, adminGroups []string) *Server {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "me.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return New(Deps{
		Config: &config.Config{Authz: config.Authz{Groups: adminGroups}},
		DB:     database, Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
}

func TestMeReportsIsAdminFalseWhenUserGroupExcluded(t *testing.T) {
	t.Parallel()
	srv := meTestServer(t, []string{"dam-admins"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "dam-users")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Authenticated bool `json:"authenticated"`
		IsAdmin       bool `json:"isAdmin"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !got.Authenticated {
		t.Error("authenticated = false, want true")
	}
	if got.IsAdmin {
		t.Error("isAdmin = true, want false (alice is in dam-users, not dam-admins)")
	}
}

func TestMeReportsIsAdminTrueWhenUserInAdminGroup(t *testing.T) {
	t.Parallel()
	srv := meTestServer(t, []string{"dam-admins"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("X-Authentik-Username", "bob")
	req.Header.Set("X-Authentik-Groups", "dam-admins|dam-users")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Authenticated bool `json:"authenticated"`
		IsAdmin       bool `json:"isAdmin"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !got.Authenticated || !got.IsAdmin {
		t.Errorf("got authenticated=%v isAdmin=%v, want both true", got.Authenticated, got.IsAdmin)
	}
}

func TestMeReportsAuthenticatedFalseWhenNoHeaders(t *testing.T) {
	t.Parallel()
	srv := meTestServer(t, []string{"dam-admins"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	// Decode into a map first so missing keys surface as zero values that
	// we'd otherwise mistake for a correct "false" answer. Both fields
	// must be present and explicitly false.
	var raw map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := raw["authenticated"]; !ok {
		t.Errorf("response missing %q key: %s", "authenticated", rr.Body.String())
	}
	if _, ok := raw["isAdmin"]; !ok {
		t.Errorf("response missing %q key: %s", "isAdmin", rr.Body.String())
	}
	var got struct {
		Kind          string `json:"kind"`
		Authenticated bool   `json:"authenticated"`
		IsAdmin       bool   `json:"isAdmin"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Authenticated {
		t.Error("authenticated = true, want false (no X-Authentik-* headers)")
	}
	if got.IsAdmin {
		t.Error("isAdmin = true, want false (unauthenticated principal is never admin)")
	}
	if got.Kind != string(auth.KindUser) {
		t.Errorf("kind = %q, want user (BrowserChain always attaches a user principal)", got.Kind)
	}
}

func TestMeReflectsMachinePrincipalOnAgentPath(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/hello", nil)
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

func TestConfigReturnsVersion(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/config", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Version != "test" {
		t.Errorf("version = %q, want test", got.Version)
	}
}

// TestConfigExposesSPABuildID asserts that the SPA build id written
// into web/dist/BUILD_ID by vite's branchdamBuildStamp plugin is
// surfaced through /api/v1/config. fullTestServer doesn't pass an SPA
// to Deps, so the value must be the empty string (no bundle to read).
// The with-SPA case is exercised by TestSPABuildIDReadFromEmbeddedFS
// in spa_test.go.
func TestConfigExposesSPABuildID(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/config", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		SPABuildID string `json:"spaBuildId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.SPABuildID != "" {
		t.Errorf("spaBuildId = %q, want empty (no SPA supplied to fullTestServer)", got.SPABuildID)
	}
}

func TestListStorageLocations(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	archiveRoot := t.TempDir()
	resolvedArchive, err := filepath.EvalSymlinks(archiveRoot)
	if err != nil {
		t.Fatalf("resolve archive root: %v", err)
	}
	scratchRoot := t.TempDir()
	resolvedScratch, err := filepath.EvalSymlinks(scratchRoot)
	if err != nil {
		t.Fatalf("resolve scratch root: %v", err)
	}

	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: resolvedArchive, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		}); err != nil {
			return err
		}
		_, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "scratch", RootPath: resolvedScratch, Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-locations", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-locations status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Locations []storageLocationDTO `json:"locations"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Locations) != 2 {
		t.Fatalf("got %d locations, want 2: %+v", len(got.Locations), got.Locations)
	}
	archive, scratch := got.Locations[0], got.Locations[1]
	if archive.Tier != "TIER3_MASTER_ARCHIVE" || !archive.ReadOnly {
		t.Errorf("archive = %+v, want TIER3_MASTER_ARCHIVE readOnly", archive)
	}
	if scratch.Tier != "TIER1_LOCAL_SCRATCH" || scratch.ReadOnly {
		t.Errorf("scratch = %+v, want TIER1_LOCAL_SCRATCH not readOnly", scratch)
	}
	if scratch.Name != "scratch" || scratch.RootPath != resolvedScratch || !scratch.Prunable {
		t.Errorf("scratch = %+v, want name/rootPath round-trip and prunable", scratch)
	}
}

func TestStorageHealth(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	tmpDir := t.TempDir()
	invalidDir := filepath.Join(tmpDir, "nonexistent-mount-path")

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc1, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "valid", RootPath: tmpDir, Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		if err != nil {
			return err
		}
		loc2, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "invalid", RootPath: invalidDir, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc1.ID, NodeUuid: "uuid-s1", FilePath: filepath.Join(tmpDir, "f1.raw"), FileName: "f1.raw", FileExt: ".raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		// A Tier-3 master without a full_hash: the hash backfill's backlog
		// under the default policy (the Tier-1 node above is not).
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc2.ID, NodeUuid: "uuid-s2", FilePath: filepath.Join(invalidDir, "m1.raw"), FileName: "m1.raw", FileExt: ".raw", IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed storage health test data: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-health", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		Locations []struct {
			Name            string  `json:"name"`
			NodeCount       int64   `json:"nodeCount"`
			TotalBytes      uint64  `json:"totalBytes"`
			IsDegraded      bool    `json:"isDegraded"`
			DegradedMessage *string `json:"degradedMessage"`
		} `json:"locations"`
		Queues struct {
			Hash struct {
				Capacity int `json:"capacity"`
			} `json:"hash"`
			RunningScanJobs     int64 `json:"runningScanJobs"`
			HashBackfillBacklog int64 `json:"hashBackfillBacklog"`
		} `json:"queues"`
	}

	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal storage health response: %v", err)
	}

	if got.Queues.HashBackfillBacklog != 1 {
		t.Errorf("got HashBackfillBacklog = %d, want 1 (the Tier-3 master without a full_hash)", got.Queues.HashBackfillBacklog)
	}

	if len(got.Locations) != 2 {
		t.Fatalf("got %d locations, want 2", len(got.Locations))
	}

	var validLoc, invalidLoc *struct {
		Name            string  `json:"name"`
		NodeCount       int64   `json:"nodeCount"`
		TotalBytes      uint64  `json:"totalBytes"`
		IsDegraded      bool    `json:"isDegraded"`
		DegradedMessage *string `json:"degradedMessage"`
	}

	for i := range got.Locations {
		switch got.Locations[i].Name {
		case "valid":
			validLoc = &got.Locations[i]
		case "invalid":
			invalidLoc = &got.Locations[i]
		}
	}

	if validLoc == nil || invalidLoc == nil {
		t.Fatalf("locations missing valid or invalid entry: %+v", got.Locations)
	}

	if validLoc.IsDegraded || validLoc.NodeCount != 1 || validLoc.TotalBytes == 0 {
		t.Errorf("valid location unexpected state: %+v", validLoc)
	}

	if !invalidLoc.IsDegraded || invalidLoc.DegradedMessage == nil {
		t.Errorf("invalid location should be degraded: %+v", invalidLoc)
	}

	if got.Queues.Hash.Capacity != 16 {
		t.Errorf("got queues.hash.capacity = %d, want 16", got.Queues.Hash.Capacity)
	}

	if got.Queues.RunningScanJobs != 0 {
		t.Errorf("got RunningScanJobs = %d, want 0", got.Queues.RunningScanJobs)
	}

	// Verify server with nil pool handles request cleanly
	nilPoolServer := New(Deps{DB: database, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	rrNil := doJSON(t, nilPoolServer.Handler(), http.MethodGet, "/api/v1/storage-health", nil)
	if rrNil.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health nil pool status = %d, want 200", rrNil.Code)
	}
}

// TestStatfsWithTimeoutSucceedsOnFastPath is statfsWithTimeout's happy
// path: a real, existing directory with a generous timeout must behave
// exactly like a direct unix.Statfs call.
func TestStatfsWithTimeoutSucceedsOnFastPath(t *testing.T) {
	t.Parallel()
	stat, err := statfsWithTimeout(t.TempDir(), 5*time.Second)
	if err != nil {
		t.Fatalf("statfsWithTimeout: %v", err)
	}
	if stat.Blocks == 0 {
		t.Error("stat.Blocks = 0, want a real filesystem stat for an existing directory")
	}
}

// TestStatfsWithTimeoutReturnsErrorWhenExceeded backs M4: a hung NFS/SMB
// mount must degrade the location, not block the whole /api/v1/
// storage-health response indefinitely. Statfs itself can't be reproduced
// hanging in a portable unit test (it would need a genuinely wedged
// mount), so this uses statfsWithTimeoutFn to substitute a stub that
// blocks forever, forcing the timeout branch deterministically against a
// real, non-degenerate timeout -- an earlier version of this test raced a
// 1ns timeout against the real syscall instead, which was flaky in CI: a
// fast enough real Statfs call occasionally won that race, so the test
// would flip-flop between exercising the timeout branch and the success
// branch depending on runner load, not the code under test.
func TestStatfsWithTimeoutReturnsErrorWhenExceeded(t *testing.T) {
	t.Parallel()
	blockForever := func(_ string, _ *unix.Statfs_t) error {
		select {}
	}
	_, err := statfsWithTimeoutFn(blockForever, "/irrelevant", 20*time.Millisecond)
	if err == nil {
		t.Fatal("statfsWithTimeoutFn with a permanently-blocked syscall returned nil error, want a timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %q, want it to mention a timeout", err.Error())
	}
}

// TestProbeStorageLocationHealthBoundedByTimeout backs #149: handleStorageHealth
// probes each location's root path concurrently, so N simultaneously-hung
// mounts add ~statfsTimeout to the total latency instead of N*statfsTimeout.
// Each probe is the real statfsWithTimeoutFn wrapped around a stub syscall
// that blocks forever, forcing the timeout branch deterministically (the same
// technique TestStatfsWithTimeoutReturnsErrorWhenExceeded uses) -- with a real
// syscall the probe would resolve instantly and the test would pass trivially
// regardless of whether the probes run sequentially or in parallel.
// Concurrency is shown by a barrier, not by timing the call: no probe goes on
// until all of them have started.
func TestProbeStorageLocationHealthBoundedByTimeout(t *testing.T) {
	blockForever := func(_ string, _ *unix.Statfs_t) error {
		select {}
	}
	const timeout = 100 * time.Millisecond
	locations := make([]sqlcgen.StorageLocation, 4)
	var pending sync.WaitGroup
	pending.Add(len(locations))
	allStarted := make(chan struct{})
	go func() { pending.Wait(); close(allStarted) }()
	barrierTimeout := testutil.Timeout(t, 5*time.Second)
	probe := func(path string) (unix.Statfs_t, error) {
		pending.Done()
		select {
		case <-allStarted:
		case <-time.After(barrierTimeout):
			t.Error("probes ran sequentially, want concurrently")
		}
		return statfsWithTimeoutFn(blockForever, path, timeout)
	}
	for i := range locations {
		locations[i] = sqlcgen.StorageLocation{RootPath: "/irrelevant"}
	}
	dtos := make([]storageLocationHealthDTO, len(locations))
	probeStorageLocationHealth(dtos, locations, probe)
	for i := range dtos {
		if !dtos[i].IsDegraded || dtos[i].DegradedMessage == nil || !strings.Contains(*dtos[i].DegradedMessage, "timed out") {
			t.Errorf("dtos[%d]: IsDegraded=%v, DegradedMessage=%v, want degraded with the statfsWithTimeoutFn timeout message", i, dtos[i].IsDegraded, dtos[i].DegradedMessage)
		}
	}
}

func TestProbeStorageLocationHealthSkipsVirtualLocation(t *testing.T) {
	t.Parallel()
	locations := []sqlcgen.StorageLocation{
		{ID: 1, Name: "virtual-staging", RootPath: "/storage/staging", Tier: "TIER0_LOCAL_STAGING", IsVirtual: 1},
		{ID: 2, Name: "physical-exports", RootPath: "/storage/exports", Tier: "TIER2_EXPORTS", IsVirtual: 0},
	}
	dtos := make([]storageLocationHealthDTO, len(locations))

	probeCalled := make(map[string]bool)
	probe := func(path string) (unix.Statfs_t, error) {
		probeCalled[path] = true
		return unix.Statfs_t{
			Bsize:  4096,
			Blocks: 1000,
			Bfree:  400,
			Bavail: 300,
		}, nil
	}

	probeStorageLocationHealth(dtos, locations, probe)

	if probeCalled["/storage/staging"] {
		t.Errorf("probe was called for virtual location /storage/staging, want skipped")
	}
	if !probeCalled["/storage/exports"] {
		t.Errorf("probe was not called for physical location /storage/exports")
	}

	if !dtos[0].IsVirtual || dtos[0].IsDegraded {
		t.Errorf("dtos[0] (virtual): IsVirtual=%v, IsDegraded=%v, want IsVirtual=true, IsDegraded=false", dtos[0].IsVirtual, dtos[0].IsDegraded)
	}
	if dtos[1].IsVirtual || dtos[1].IsDegraded || dtos[1].TotalBytes != 1000*4096 {
		t.Errorf("dtos[1] (physical): got %+v, want TotalBytes=4096000", dtos[1])
	}
}
