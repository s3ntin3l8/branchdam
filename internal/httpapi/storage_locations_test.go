package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func itoa(id int64) string {
	return strconv.FormatInt(id, 10)
}

// seedTestStorageLocation inserts a storage_locations row directly (not
// through seedStorageLocations, which lives in cmd/branchdam and isn't
// reachable from this package) and returns its id.
func seedTestStorageLocation(t *testing.T, srv *Server, name, rootPath, tier string, prunable bool) int64 {
	t.Helper()
	pr := int64(0)
	if prunable {
		pr = 1
	}
	var loc sqlcgen.StorageLocation
	err := srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.UpsertStorageLocation(context.Background(), sqlcgen.UpsertStorageLocationParams{
			Name: name, RootPath: rootPath, Tier: tier, Prunable: pr,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed storage location: %v", err)
	}
	return loc.ID
}

func decodePutStorageLocationBody(t *testing.T, rr *httptest.ResponseRecorder) struct {
	OK bool `json:"ok"`
} {
	t.Helper()
	var body struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response body: %v (body=%s)", err, rr.Body.String())
	}
	return body
}

func TestPutStorageLocationRequiresAdmin(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	id := seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), bytes.NewReader(settingsGetJSON(map[string]any{
		"set": map[string]any{"watch": true},
	})))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusForbidden, rr.Body.String())
	}
}

// TestPutStorageLocationRejectsMachinePrincipal pins requireSettingsAdmin's
// KindMachine == forbidden branch specifically through this route -- an
// agent holding only its API key must not be able to rename or disable a
// storage location, the same guarantee requireSettingsAdmin exists to give
// the generic settings routes.
func TestPutStorageLocationRejectsMachinePrincipal(t *testing.T) {
	t.Parallel()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "storage-location-machine.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	base := config.Config{
		Authz: config.Authz{Groups: []string{"dam-admins"}},
		Agent: config.Agent{}, // 33 chars, >= minAgentKeyLength
	}
	store, err := settings.NewStore(context.Background(), database, base, settingsTestKey(t), nil)
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}
	srv := New(Deps{Settings: store, DB: database, Hub: sse.New(), Version: "test", agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	id := seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), bytes.NewReader(settingsGetJSON(map[string]any{
		"set": map[string]any{"watch": true},
	})))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "01234567890123456789012345678901")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusForbidden, rr.Body.String())
	}
}

func TestPutStorageLocationSetThenGetReflectsOverride(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	id := seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"set": map[string]any{"watch": true, "sweepIntervalSecs": float64(600)},
	})))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body=%s", rr.Code, rr.Body.String())
	}
	if !decodePutStorageLocationBody(t, rr).OK {
		t.Fatal("PUT response ok = false")
	}

	overrides, err := settings.LoadStorageLocationOverrides(context.Background(), srv.db.Reader)
	if err != nil {
		t.Fatalf("LoadStorageLocationOverrides: %v", err)
	}
	ov, ok := overrides["/data/tier1"]
	if !ok {
		t.Fatal("no override recorded for /data/tier1")
	}
	if ov.Watch == nil || !*ov.Watch {
		t.Errorf("Watch = %v, want true", ov.Watch)
	}
	if ov.SweepIntervalSecs == nil || *ov.SweepIntervalSecs != 600 {
		t.Errorf("SweepIntervalSecs = %v, want 600", ov.SweepIntervalSecs)
	}
}

func TestPutStorageLocationUnsetRemovesOverride(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	id := seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"set": map[string]any{"watch": true},
	})))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT (set) status = %d, body=%s", rr.Code, rr.Body.String())
	}

	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"unset": []string{"watch"},
	})))
	if rr2.Code != http.StatusOK {
		t.Fatalf("PUT (unset) status = %d, body=%s", rr2.Code, rr2.Body.String())
	}

	overrides, err := settings.LoadStorageLocationOverrides(context.Background(), srv.db.Reader)
	if err != nil {
		t.Fatalf("LoadStorageLocationOverrides: %v", err)
	}
	if ov, ok := overrides["/data/tier1"]; ok && ov.Watch != nil {
		t.Errorf("Watch override = %v, want nil after unset", ov.Watch)
	}
}

func TestPutStorageLocationSetsAndUnsetsWriteSidecars(t *testing.T) {
	t.Parallel()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "storage-location-sidecars.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	base := config.Config{
		StorageLocations: []config.StorageLocation{
			{Name: "Photos", RootPath: "/data/photos", Tier: "TIER2_EXPORTS", WriteSidecars: config.WriteSidecarsMerge},
		},
	}
	store, err := settings.NewStore(context.Background(), database, base, settingsTestKey(t), nil)
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}
	srv := New(Deps{Settings: store, DB: database, Hub: sse.New(), Version: "test", agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	id := seedTestStorageLocation(t, srv, "Photos", "/data/photos", "TIER2_EXPORTS", false)

	writeSidecars := func(t *testing.T) (mode string, overridden []string) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/storage-health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/storage-health: %d %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Locations []struct {
				WriteSidecars    string   `json:"writeSidecars"`
				OverriddenFields []string `json:"overriddenFields"`
			} `json:"locations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Locations) != 1 {
			t.Fatalf("decode storage-health: %v (%s)", err, rec.Body.String())
		}
		return body.Locations[0].WriteSidecars, body.Locations[0].OverriddenFields
	}

	if mode, _ := writeSidecars(t); mode != config.WriteSidecarsMerge {
		t.Fatalf("initial writeSidecars = %q, want %q from config", mode, config.WriteSidecarsMerge)
	}

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id),
		settingsGetJSON(map[string]any{"set": map[string]any{"writeSidecars": config.WriteSidecarsCreate}})))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body=%s", rr.Code, rr.Body.String())
	}
	mode, overridden := writeSidecars(t)
	if mode != config.WriteSidecarsCreate {
		t.Errorf("writeSidecars = %q, want the override %q", mode, config.WriteSidecarsCreate)
	}
	if !slices.Contains(overridden, "writeSidecars") {
		t.Errorf("overriddenFields = %v, want writeSidecars listed", overridden)
	}

	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id),
		settingsGetJSON(map[string]any{"unset": []string{"writeSidecars"}})))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT (unset) status = %d, body=%s", rr.Code, rr.Body.String())
	}
	mode, overridden = writeSidecars(t)
	if mode != config.WriteSidecarsMerge {
		t.Errorf("writeSidecars = %q, want config's %q after unset", mode, config.WriteSidecarsMerge)
	}
	if slices.Contains(overridden, "writeSidecars") {
		t.Errorf("overriddenFields = %v, want writeSidecars gone after unset", overridden)
	}
}

func TestPutStorageLocationRejectsInvalidWriteSidecars(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	id := seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	for _, value := range []any{"rewrite", "CREATE", float64(1)} {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
			"set": map[string]any{"writeSidecars": value},
		})))
		if rr.Code != http.StatusUnprocessableEntity {
			t.Errorf("writeSidecars %v: status = %d, want %d, body=%s", value, rr.Code, http.StatusUnprocessableEntity, rr.Body.String())
		}
	}
}

func TestPutStorageLocationRejectsUnknownField(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	id := seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"set": map[string]any{"rootPath": "/etc/passwd"},
	})))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusUnprocessableEntity, rr.Body.String())
	}
}

func TestPutStorageLocationRejectsCacheTTLOnNonPrunable(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	id := seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"set": map[string]any{"cacheTtlHours": float64(24)},
	})))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusUnprocessableEntity, rr.Body.String())
	}
}

func TestPutStorageLocationAllowsCacheTTLOnPrunable(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	id := seedTestStorageLocation(t, srv, "Tier 1 Cache", "/data/cache", "TIER1_LOCAL_SCRATCH", true)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"set": map[string]any{"cacheTtlHours": float64(24)},
	})))
	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
}

// settingsTestServerWithLocations builds a server whose store's effective
// config.StorageLocations matches locs -- countEnabledStorageLocations reads
// s.cfg().StorageLocations (the config.yaml-effective list), not the
// storage_locations table, so a test exercising the last-enabled guard must
// populate both the DB rows (via seedTestStorageLocation) and this config
// list, the same way main.go's resolve-then-seed keeps them in agreement.
func settingsTestServerWithLocations(t *testing.T, adminGroups []string, locs []config.StorageLocation) *Server {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "storage-locations.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	base := config.Config{Authz: config.Authz{Groups: adminGroups}, StorageLocations: locs}
	store, err := settings.NewStore(context.Background(), database, base, settingsTestKey(t), nil)
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}
	return New(Deps{Settings: store, DB: database, Hub: sse.New(), Version: "test", agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
}

func TestPutStorageLocationRejectsDisablingLastEnabledLocation(t *testing.T) {
	t.Parallel()
	srv := settingsTestServerWithLocations(t, []string{"dam-admins"}, []config.StorageLocation{
		{Name: "Only Location", RootPath: "/data/only", Tier: "TIER1_LOCAL_SCRATCH"},
	})
	id := seedTestStorageLocation(t, srv, "Only Location", "/data/only", "TIER1_LOCAL_SCRATCH", false)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"set": map[string]any{"enabled": false},
	})))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusUnprocessableEntity, rr.Body.String())
	}
}

func TestPutStorageLocationAllowsDisablingWhenAnotherRemainsEnabled(t *testing.T) {
	t.Parallel()
	srv := settingsTestServerWithLocations(t, []string{"dam-admins"}, []config.StorageLocation{
		{Name: "Location 1", RootPath: "/data/one", Tier: "TIER1_LOCAL_SCRATCH"},
		{Name: "Location 2", RootPath: "/data/two", Tier: "TIER1_LOCAL_SCRATCH"},
	})
	id1 := seedTestStorageLocation(t, srv, "Location 1", "/data/one", "TIER1_LOCAL_SCRATCH", false)
	seedTestStorageLocation(t, srv, "Location 2", "/data/two", "TIER1_LOCAL_SCRATCH", false)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id1), settingsGetJSON(map[string]any{
		"set": map[string]any{"enabled": false},
	})))
	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
}

// TestPutStorageLocationLastEnabledGuardIgnoresOrphanedDBRow pins the fix
// for the guard's data source: a DB row can outlive its rootPath being
// removed from config.yaml (deactivated, never deleted -- see the schema's
// "rows are never deleted" invariant). Before this fix,
// countEnabledStorageLocations walked storage_locations directly, so this
// orphaned row would count as "still enabled" and wrongly block disabling
// the only location config.yaml actually still lists.
func TestPutStorageLocationLastEnabledGuardIgnoresOrphanedDBRow(t *testing.T) {
	t.Parallel()
	srv := settingsTestServerWithLocations(t, []string{"dam-admins"}, []config.StorageLocation{
		{Name: "Only Location", RootPath: "/data/only", Tier: "TIER1_LOCAL_SCRATCH"},
	})
	id := seedTestStorageLocation(t, srv, "Only Location", "/data/only", "TIER1_LOCAL_SCRATCH", false)
	// A row config.yaml no longer lists -- e.g. removed after a prior scan.
	seedTestStorageLocation(t, srv, "Orphaned", "/data/orphaned", "TIER1_LOCAL_SCRATCH", false)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"set": map[string]any{"enabled": false},
	})))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d, body=%s -- an orphaned DB row must not count as \"still enabled\"", rr.Code, http.StatusUnprocessableEntity, rr.Body.String())
	}
}

// TestPutStorageLocationConcurrentDisablesLeaveOneEnabled pins the fix for
// the TOCTOU Hermes flagged on PR #282: with exactly two enabled locations,
// two concurrent "disable" requests (one per location) must not both pass
// the last-enabled guard. Before the fix, countEnabledStorageLocations read
// via the multi-conn reader pool outside any transaction, so both requests
// could observe n=1 and both proceed, leaving zero enabled. The guard now
// runs its count and its write inside one db.InTx block, and the writer's
// single connection (SetMaxOpenConns(1)) serializes those transactions, so
// exactly one request must see the other's write and be refused.
func TestPutStorageLocationConcurrentDisablesLeaveOneEnabled(t *testing.T) {
	t.Parallel()
	srv := settingsTestServerWithLocations(t, []string{"dam-admins"}, []config.StorageLocation{
		{Name: "Location 1", RootPath: "/data/one", Tier: "TIER1_LOCAL_SCRATCH"},
		{Name: "Location 2", RootPath: "/data/two", Tier: "TIER1_LOCAL_SCRATCH"},
	})
	id1 := seedTestStorageLocation(t, srv, "Location 1", "/data/one", "TIER1_LOCAL_SCRATCH", false)
	id2 := seedTestStorageLocation(t, srv, "Location 2", "/data/two", "TIER1_LOCAL_SCRATCH", false)

	disable := func(id int64) int {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
			"set": map[string]any{"enabled": false},
		})))
		return rr.Code
	}

	var wg sync.WaitGroup
	codes := make([]int, 2)
	wg.Add(2)
	go func() { defer wg.Done(); codes[0] = disable(id1) }()
	go func() { defer wg.Done(); codes[1] = disable(id2) }()
	wg.Wait()

	oks, unprocessable := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			oks++
		case http.StatusUnprocessableEntity:
			unprocessable++
		default:
			t.Fatalf("unexpected status %d, want 200 or 422", c)
		}
	}
	if oks != 1 || unprocessable != 1 {
		t.Fatalf("codes = %v, want exactly one 200 and one 422 -- both requests must not be allowed to disable their location", codes)
	}
}

func TestPutStorageLocationReturns404ForUnknownID(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/999", settingsGetJSON(map[string]any{
		"set": map[string]any{"watch": true},
	})))
	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusNotFound, rr.Body.String())
	}
}

func TestPutStorageLocationBroadcastsOnSuccess(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	id := seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	nudged, unsubscribe := srv.hub.Subscribe()
	defer unsubscribe()

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(id), settingsGetJSON(map[string]any{
		"set": map[string]any{"watch": true},
	})))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body=%s", rr.Code, rr.Body.String())
	}

	select {
	case <-nudged:
	default:
		t.Error("no SSE nudge broadcast on a successful PUT")
	}
}

// TestStorageHealthReflectsStorageLocationOverrides pins the
// handleStorageHealth merge logic: Watch/Sweep/SweepIntervalSecs come from
// the live resolved config (s.cfg().StorageLocations) with any
// storageLocation.* override layered on top, and Disabled is sourced from
// an "enabled": false override independently of IsActive -- an operator
// disabling a location via PUT must see it immediately, without waiting
// for a restart's seed to flip is_active.
func TestStorageHealthReflectsStorageLocationOverrides(t *testing.T) {
	t.Parallel()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "storage-health-overrides.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	base := config.Config{
		StorageLocations: []config.StorageLocation{
			{Name: "Tier 1", RootPath: "/data/tier1", Tier: "TIER1_LOCAL_SCRATCH", Watch: true, Sweep: false, SweepIntervalSecs: 300},
			{Name: "Tier 2", RootPath: "/data/tier2", Tier: "TIER1_LOCAL_SCRATCH", Watch: false, Sweep: true, SweepIntervalSecs: 600},
		},
	}
	// settingsTestKey (settings_test.go) is passed here purely for
	// consistency with settingsTestServer's construction -- no secret field
	// is touched in this test, so a nil box would behave identically.
	store, err := settings.NewStore(context.Background(), database, base, settingsTestKey(t), nil)
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}
	srv := New(Deps{Settings: store, DB: database, Hub: sse.New(), Version: "test", agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)
	seedTestStorageLocation(t, srv, "Tier 2", "/data/tier2", "TIER1_LOCAL_SCRATCH", false)

	if err := settings.ApplyStorageLocationOverride(context.Background(), database, "/data/tier1",
		map[string]any{"sweep": true, "name": "Renamed Tier 1"}, nil, "tester"); err != nil {
		t.Fatalf("ApplyStorageLocationOverride (tier1): %v", err)
	}
	if err := settings.ApplyStorageLocationOverride(context.Background(), database, "/data/tier2",
		map[string]any{"enabled": false}, nil, "tester"); err != nil {
		t.Fatalf("ApplyStorageLocationOverride (tier2): %v", err)
	}

	rr := httptest.NewRequest(http.MethodGet, "/api/v1/storage-health", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, rr)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health status = %d, body=%s", rec.Code, rec.Body.String())
	}

	var body struct {
		Locations []struct {
			Name              string   `json:"name"`
			RootPath          string   `json:"rootPath"`
			Watch             bool     `json:"watch"`
			Sweep             bool     `json:"sweep"`
			SweepIntervalSecs int      `json:"sweepIntervalSecs"`
			Disabled          bool     `json:"disabled"`
			IsActive          bool     `json:"isActive"`
			OverriddenFields  []string `json:"overriddenFields"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response body: %v (body=%s)", err, rec.Body.String())
	}

	byRootPath := make(map[string]struct {
		Name              string   `json:"name"`
		RootPath          string   `json:"rootPath"`
		Watch             bool     `json:"watch"`
		Sweep             bool     `json:"sweep"`
		SweepIntervalSecs int      `json:"sweepIntervalSecs"`
		Disabled          bool     `json:"disabled"`
		IsActive          bool     `json:"isActive"`
		OverriddenFields  []string `json:"overriddenFields"`
	})
	for _, l := range body.Locations {
		byRootPath[l.RootPath] = l
	}

	tier1, ok := byRootPath["/data/tier1"]
	if !ok {
		t.Fatal("no /data/tier1 in response")
	}
	if tier1.Name != "Renamed Tier 1" {
		t.Errorf("tier1.Name = %q, want overridden value", tier1.Name)
	}
	if !tier1.Watch {
		t.Error("tier1.Watch = false, want true (from base config, untouched by override)")
	}
	if !tier1.Sweep {
		t.Error("tier1.Sweep = false, want true (overridden)")
	}
	if tier1.SweepIntervalSecs != 300 {
		t.Errorf("tier1.SweepIntervalSecs = %d, want 300 (from base config, untouched by override)", tier1.SweepIntervalSecs)
	}
	if tier1.Disabled {
		t.Error("tier1.Disabled = true, want false")
	}
	wantTier1Overridden := map[string]bool{"sweep": true, "name": true}
	if len(tier1.OverriddenFields) != len(wantTier1Overridden) {
		t.Errorf("tier1.OverriddenFields = %v, want exactly %v", tier1.OverriddenFields, wantTier1Overridden)
	}
	for _, f := range tier1.OverriddenFields {
		if !wantTier1Overridden[f] {
			t.Errorf("tier1.OverriddenFields contains unexpected field %q", f)
		}
	}

	tier2, ok := byRootPath["/data/tier2"]
	if !ok {
		t.Fatal("no /data/tier2 in response")
	}
	if !tier2.Disabled {
		t.Error("tier2.Disabled = false, want true (enabled: false override)")
	}
	if !tier2.IsActive {
		t.Error("tier2.IsActive = false, want true -- Disabled must be independent of IsActive until the next restart's seed catches up")
	}
	if len(tier2.OverriddenFields) != 1 || tier2.OverriddenFields[0] != "enabled" {
		t.Errorf("tier2.OverriddenFields = %v, want [\"enabled\"]", tier2.OverriddenFields)
	}
}

// TestStorageHealthCacheTtlHoursFallsBackWhenOverrideBecomesInvalid pins the
// fix for a Hermes review finding on PR #282: handleStorageHealth's
// cacheTtlHours must default to base.CacheTTLHours (config) like every
// sibling field, and apply the same validity rule ResolveStorageLocations
// uses, rather than showing a raw override that's since become invalid
// purely from a config.yaml edit flipping prunable to false with no PUT
// involved.
// TestReloadGuardLocationsPicksUpOverrides verifies that reloadGuardLocations
// rebuilds the Guard from the same source-of-truth main.go uses
// (cfg.StorageLocations + app_settings overrides), not from the
// storage_locations table directly. The override-only flow (PUT writes
// app_settings, not the table) would otherwise be invisible to the Guard.
func TestReloadGuardLocationsPicksUpOverrides(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "reload.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	guard := storage.NewGuard(nil) // empty initial set

	base := config.Config{Authz: config.Authz{Groups: []string{"dam-admins"}}, StorageLocations: []config.StorageLocation{
		{Name: "scratch", RootPath: root, Tier: "TIER1_LOCAL_SCRATCH"},
	}}
	store, err := settings.NewStore(context.Background(), database, base, settingsTestKey(t), nil)
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}
	srv := New(Deps{Settings: store, DB: database, Hub: sse.New(), Guard: guard, Version: "test", agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	// main.go seeds a storage_locations row for every config entry before
	// the Guard is built; reloadGuardLocations takes each location's id
	// from that row.
	seedTestStorageLocation(t, srv, "scratch", root, "TIER1_LOCAL_SCRATCH", false)

	// Initial reload: Guard has the base location.
	if err := srv.reloadGuardLocations(context.Background()); err != nil {
		t.Fatalf("initial reload: %v", err)
	}
	if _, err := guard.Resolve(filepath.Join(resolvedRoot, "a.txt")); err != nil {
		t.Fatalf("resolve base location after initial reload: %v", err)
	}

	// PUT an override that renames the location. The storage_locations
	// table is NOT touched (only app_settings is), so a reload that reads
	// from the table would see the old name.
	if err := settings.ApplyStorageLocationOverride(context.Background(), database, root,
		map[string]any{"name": "renamed"}, nil, "tester"); err != nil {
		t.Fatalf("ApplyStorageLocationOverride: %v", err)
	}

	if err := srv.reloadGuardLocations(context.Background()); err != nil {
		t.Fatalf("reload after override: %v", err)
	}

	// The Guard must reflect the override: still resolvable by path
	// (rootPath didn't change), but the name changed.
	locs := guard.Locations()
	if len(locs) != 1 {
		t.Fatalf("guard.Locations() returned %d, want 1", len(locs))
	}
	if locs[0].Name != "renamed" {
		t.Errorf("guard location name = %q, want %q (override not applied)", locs[0].Name, "renamed")
	}
}

func TestStorageHealthCacheTtlHoursFallsBackWhenOverrideBecomesInvalid(t *testing.T) {
	t.Parallel()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "storage-health-cachettl.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	base := config.Config{
		StorageLocations: []config.StorageLocation{
			// Prunable: false in the live config, but an override set while
			// it *was* prunable (never re-validated by ApplyStorageLocationOverride
			// itself -- only ResolveStorageLocations and this display path
			// re-check it) still has cacheTtlHours: 24 on file.
			{Name: "Tier 1", RootPath: "/data/tier1", Tier: "TIER1_LOCAL_SCRATCH", Prunable: false, CacheTTLHours: 0},
		},
	}
	store, err := settings.NewStore(context.Background(), database, base, settingsTestKey(t), nil)
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}
	srv := New(Deps{Settings: store, DB: database, Hub: sse.New(), Version: "test", agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	seedTestStorageLocation(t, srv, "Tier 1", "/data/tier1", "TIER1_LOCAL_SCRATCH", false)

	if err := settings.ApplyStorageLocationOverride(context.Background(), database, "/data/tier1",
		map[string]any{"cacheTtlHours": 24}, nil, "tester"); err != nil {
		t.Fatalf("ApplyStorageLocationOverride: %v", err)
	}

	rr := httptest.NewRequest(http.MethodGet, "/api/v1/storage-health", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, rr)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health status = %d, body=%s", rec.Code, rec.Body.String())
	}

	var body struct {
		Locations []struct {
			RootPath      string `json:"rootPath"`
			CacheTtlHours int    `json:"cacheTtlHours"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response body: %v (body=%s)", err, rec.Body.String())
	}
	if len(body.Locations) != 1 {
		t.Fatalf("len(Locations) = %d, want 1", len(body.Locations))
	}
	if body.Locations[0].CacheTtlHours != 0 {
		t.Errorf("CacheTtlHours = %d, want 0 (base value -- the stored override is invalid on a non-prunable location)", body.Locations[0].CacheTtlHours)
	}
}

func seedTestNodeForStats(t *testing.T, srv *Server, locID int64, fileName, fileExt string, sizeBytes int64, lifecycleState string) int64 {
	t.Helper()
	var nodeID int64
	err := srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: locID,
			FilePath:          "/loc/" + itoa(locID) + "/" + uuid.NewString() + "/" + fileName,
			FileName:          fileName,
			FileExt:           fileExt,
			SizeBytes:         sizeBytes,
			MtimeUnix:         1700000000,
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "UNLINKED",
			LifecycleState:    lifecycleState,
		})
		if err != nil {
			return err
		}
		nodeID = n.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed media node %s: %v", fileName, err)
	}
	return nodeID
}

func TestStorageHealthIndexedAndTrashedBytes(t *testing.T) {
	t.Parallel()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "storage-health-bytes.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	srv := New(Deps{
		Config:         &config.Config{},
		DB:             database,
		Hub:            sse.New(),
		Version:        "test",
		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey),
	})

	loc1 := seedTestStorageLocation(t, srv, "Loc 1", "/data/loc1", "TIER1_LOCAL_SCRATCH", true)
	loc2 := seedTestStorageLocation(t, srv, "Loc 2", "/data/loc2", "TIER3_MASTER_ARCHIVE", false)
	var locEmpty int64
	err = srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "Virtual Empty", RootPath: "virtual://empty", Tier: "TIER2_EXPORTS", IsVirtual: 1,
		})
		if err != nil {
			return err
		}
		locEmpty = loc.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed virtual location: %v", err)
	}

	// Loc 1: ACTIVE (100) + HIDDEN (250) = 350 indexed; TRASHED (400 + 50 = 450); MISSING (999) and ARCHIVED (888) excluded.
	seedTestNodeForStats(t, srv, loc1, "a.jpg", "jpg", 100, "ACTIVE")
	seedTestNodeForStats(t, srv, loc1, "b.jpg", "jpg", 250, "HIDDEN")
	seedTestNodeForStats(t, srv, loc1, "c.jpg", "jpg", 400, "TRASHED")
	seedTestNodeForStats(t, srv, loc1, "d.jpg", "jpg", 50, "TRASHED")
	seedTestNodeForStats(t, srv, loc1, "e.jpg", "jpg", 999, "MISSING")
	seedTestNodeForStats(t, srv, loc1, "f.jpg", "jpg", 888, "ARCHIVED")

	// Loc 2: ACTIVE (1000), no trashed.
	seedTestNodeForStats(t, srv, loc2, "g.mp4", "mp4", 1000, "ACTIVE")

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-health", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health status = %d, body=%s", rr.Code, rr.Body.String())
	}

	var body struct {
		Locations []struct {
			ID           int64 `json:"id"`
			IndexedBytes int64 `json:"indexedBytes"`
			TrashedBytes int64 `json:"trashedBytes"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response body: %v", err)
	}

	byID := make(map[int64]struct{ indexed, trashed int64 }, len(body.Locations))
	for _, l := range body.Locations {
		byID[l.ID] = struct{ indexed, trashed int64 }{l.IndexedBytes, l.TrashedBytes}
	}

	if got := byID[loc1]; got.indexed != 350 || got.trashed != 450 {
		t.Errorf("loc1 = %+v, want indexed=350 trashed=450", got)
	}
	if got := byID[loc2]; got.indexed != 1000 || got.trashed != 0 {
		t.Errorf("loc2 = %+v, want indexed=1000 trashed=0", got)
	}
	if got := byID[locEmpty]; got.indexed != 0 || got.trashed != 0 {
		t.Errorf("locEmpty = %+v, want indexed=0 trashed=0", got)
	}
}

func TestStorageLocationStats(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clock.Freeze(t0)
	t.Cleanup(clock.Unfreeze)

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "stats.db")
	cacheDir := filepath.Join(tmpDir, "thumbs")
	if err := os.MkdirAll(filepath.Join(cacheDir, "aa"), 0o755); err != nil {
		t.Fatalf("mkdir cacheDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "aa", "1.jpg"), make([]byte, 1234), 0o644); err != nil {
		t.Fatalf("write thumb 1: %v", err)
	}

	database, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	srv := New(Deps{
		Config: &config.Config{
			Database:   config.Database{Path: dbPath},
			Thumbnails: config.Thumbnails{CacheDir: cacheDir},
		},
		DB:             database,
		Hub:            sse.New(),
		Version:        "test",
		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey),
	})

	loc1 := seedTestStorageLocation(t, srv, "Loc 1", "/data/loc1", "TIER1_LOCAL_SCRATCH", true)
	loc2 := seedTestStorageLocation(t, srv, "Loc 2", "/data/loc2", "TIER3_MASTER_ARCHIVE", false)

	// Seed live nodes on loc1 across multiple kinds (deliberately omit "audio" to check omission).
	idPhoto1 := seedTestNodeForStats(t, srv, loc1, "p1.jpg", "jpg", 100, "ACTIVE")
	idPhoto2 := seedTestNodeForStats(t, srv, loc1, "p2.png", "PNG", 500, "HIDDEN")
	idRaw := seedTestNodeForStats(t, srv, loc1, "r1.arw", "ARW", 2000, "ACTIVE")
	idVideo := seedTestNodeForStats(t, srv, loc1, "v1.braw", "braw", 5000, "ACTIVE")
	idProxy := seedTestNodeForStats(t, srv, loc1, "px1.lrf", "lrf", 300, "ACTIVE")
	_ = seedTestNodeForStats(t, srv, loc1, "s1.xmp", "xmp", 20, "ACTIVE")
	idProj := seedTestNodeForStats(t, srv, loc1, "edit.drp", "drp", 400, "ACTIVE")
	_ = seedTestNodeForStats(t, srv, loc1, "shoot.dam.json", "json", 150, "ACTIVE")
	_ = seedTestNodeForStats(t, srv, loc1, "notes.json", "json", 40, "ACTIVE")

	// Non-live nodes on loc1.
	seedTestNodeForStats(t, srv, loc1, "miss1.jpg", "jpg", 700, "MISSING")
	seedTestNodeForStats(t, srv, loc1, "miss2.mp4", "mp4", 800, "MISSING")
	seedTestNodeForStats(t, srv, loc1, "trash1.jpg", "jpg", 900, "TRASHED")
	seedTestNodeForStats(t, srv, loc1, "arch1.jpg", "jpg", 99999, "ARCHIVED")

	// Nodes on loc2 must not be counted for loc1.
	seedTestNodeForStats(t, srv, loc2, "other_loc.mp3", "mp3", 77777, "ACTIVE")
	seedTestNodeForStats(t, srv, loc2, "other_trash.jpg", "jpg", 88888, "TRASHED")

	// Unknown id returns 404.
	rr404 := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-health/locations/999999/stats", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("unknown id status = %d, want 404 (body=%s)", rr404.Code, rr404.Body.String())
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-health/locations/"+itoa(loc1)+"/stats", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET stats status = %d, want 200 (body=%s)", rr.Code, rr.Body.String())
	}

	var got storageLocationStatsDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode stats body: %v", err)
	}

	wantKinds := []storageLocationKindStatsDTO{
		{Kind: "photo", Count: 2, Bytes: 600},
		{Kind: "raw", Count: 1, Bytes: 2000},
		{Kind: "video", Count: 1, Bytes: 5000},
		{Kind: "proxy", Count: 1, Bytes: 300},
		{Kind: "sidecar", Count: 1, Bytes: 20},
		{Kind: "project", Count: 2, Bytes: 550},
		{Kind: "other", Count: 1, Bytes: 40},
	}
	if !slices.Equal(got.Kinds, wantKinds) {
		t.Errorf("kinds = %+v, want %+v", got.Kinds, wantKinds)
	}
	if got.Missing != (storageLocationLifecycleStatsDTO{Count: 2, Bytes: 1500}) {
		t.Errorf("missing = %+v, want {Count:2 Bytes:1500}", got.Missing)
	}
	if got.Trashed != (storageLocationLifecycleStatsDTO{Count: 1, Bytes: 900}) {
		t.Errorf("trashed = %+v, want {Count:1 Bytes:900}", got.Trashed)
	}

	wantLargest := []storageLocationLargestFileDTO{
		{NodeID: idVideo, FileName: "v1.braw", Bytes: 5000},
		{NodeID: idRaw, FileName: "r1.arw", Bytes: 2000},
		{NodeID: idPhoto2, FileName: "p2.png", Bytes: 500},
		{NodeID: idProj, FileName: "edit.drp", Bytes: 400},
		{NodeID: idProxy, FileName: "px1.lrf", Bytes: 300},
	}
	_ = idPhoto1
	if !slices.Equal(got.LargestFiles, wantLargest) {
		t.Errorf("largestFiles = %+v, want %+v", got.LargestFiles, wantLargest)
	}

	if got.ServerData.DatabaseBytes <= 0 {
		t.Errorf("databaseBytes = %d, want > 0", got.ServerData.DatabaseBytes)
	}
	if got.ServerData.ThumbnailBytes != 1234 {
		t.Errorf("thumbnailBytes = %d, want 1234", got.ServerData.ThumbnailBytes)
	}
	if got.ServerData.ThumbnailBytesAt != t0.Unix() {
		t.Errorf("thumbnailBytesAt = %d, want %d", got.ServerData.ThumbnailBytesAt, t0.Unix())
	}

	// Add another thumbnail file and advance clock by 5 minutes (< 10m TTL): must return cached total.
	if err := os.WriteFile(filepath.Join(cacheDir, "aa", "2.jpg"), make([]byte, 500), 0o644); err != nil {
		t.Fatalf("write thumb 2: %v", err)
	}
	clock.Freeze(t0.Add(5 * time.Minute))
	rrWithin := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-health/locations/"+itoa(loc1)+"/stats", nil)
	if rrWithin.Code != http.StatusOK {
		t.Fatalf("GET stats within TTL status = %d", rrWithin.Code)
	}
	var gotWithin storageLocationStatsDTO
	if err := json.Unmarshal(rrWithin.Body.Bytes(), &gotWithin); err != nil {
		t.Fatalf("decode stats within TTL: %v", err)
	}
	if gotWithin.ServerData.ThumbnailBytes != 1234 {
		t.Errorf("within TTL thumbnailBytes = %d, want cached 1234", gotWithin.ServerData.ThumbnailBytes)
	}
	if gotWithin.ServerData.ThumbnailBytesAt != t0.Unix() {
		t.Errorf("within TTL thumbnailBytesAt = %d, want cached %d", gotWithin.ServerData.ThumbnailBytesAt, t0.Unix())
	}

	// Advance clock to t0 + 10 minutes: cache expired, must re-walk and include 2.jpg.
	tAfter := t0.Add(10 * time.Minute)
	clock.Freeze(tAfter)
	rrAfter := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-health/locations/"+itoa(loc1)+"/stats", nil)
	if rrAfter.Code != http.StatusOK {
		t.Fatalf("GET stats after TTL status = %d", rrAfter.Code)
	}
	var gotAfter storageLocationStatsDTO
	if err := json.Unmarshal(rrAfter.Body.Bytes(), &gotAfter); err != nil {
		t.Fatalf("decode stats after TTL: %v", err)
	}
	if gotAfter.ServerData.ThumbnailBytes != 1734 {
		t.Errorf("after TTL thumbnailBytes = %d, want 1734", gotAfter.ServerData.ThumbnailBytes)
	}
	if gotAfter.ServerData.ThumbnailBytesAt != tAfter.Unix() {
		t.Errorf("after TTL thumbnailBytesAt = %d, want %d", gotAfter.ServerData.ThumbnailBytesAt, tAfter.Unix())
	}
}
