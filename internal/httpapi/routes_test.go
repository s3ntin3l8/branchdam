package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

const routeTestAgentKey = "01234567890123456789012345678901" // 32 chars

// fullTestServer builds a Server with a live worker pool and a real,
// running goroutine set -- unlike testServer(t) in server_test.go, which
// deliberately skips Pool.Run since the four basic tests never submit
// work. Route tests that trigger a scan need the pool actually consuming
// jobs.
func fullTestServer(t *testing.T) (*Server, *db.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "routes.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	pool := workers.New[string](2, 16)
	pool.Run(ctx)

	srv := New(Deps{
		Config: &config.Config{Agent: config.Agent{}},
		DB:     database, Prober: probe.New(), Pool: pool,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(),
		Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	return srv, database
}

// doJSON simulates the happy-path browser request: a real deployment always
// sits behind Traefik's ForwardAuth, which asserts X-Authentik-Username
// (see docs/forward-auth.md), so every request that reaches this server has
// one. #164: since RequireAdmin now fails closed on a mutating route when
// that header is absent (Principal.Authenticated), a doJSON call carrying
// no headers at all would no longer represent normal browser traffic.
// Tests that specifically exercise absent-header or non-admin behavior
// (TestMutatingRoutesAuthorization, TestOpenAPIEndpointExposure,
// TestSyncRetryRequiresAdmin) build their requests directly instead of
// through doJSON, so they are unaffected by this default.
func doJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Authentik-Username", "doJSON-test-user")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// TestLoadTagSetReadsNodeMetadataRows covers finding F's "loadTagSet remains
// untested" gap for its primary path: every tag loadTagSet reads out of
// node_metadata (not just the captured_at_unix fallback below), including
// the GPS float-parse branches, and that a non-exiftool-sourced row for the
// same key is ignored rather than silently overriding the exiftool value.
func TestLoadTagSetReadsNodeMetadataRows(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "loadtagset-metadata.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	var node sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loadtagset-metadata", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "eeeeeeeeeeeeeeee"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-loadtagset-metadata", StorageLocationID: loc.ID, FilePath: "/metadata/shot.jpg",
			FileName: "shot.jpg", FileExt: "jpg", SizeBytes: 1, MtimeUnix: time.Now().Unix(), FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraModel: sql.NullString{String: "ILCE-7M4", Valid: true},
		})
		if err != nil {
			return err
		}
		for _, kv := range []struct{ source, key, value string }{
			{"exiftool", "EXIF:Make", "SONY"},
			{"exiftool", "EXIF:LensModel", "FE 24-70mm F2.8 GM"},
			{"exiftool", "EXIF:SerialNumber", "1234567"},
			{"exiftool", "EXIF:DateTimeOriginal", "2024:01:01 12:34:56"},
			{"exiftool", "EXIF:OffsetTimeOriginal", "+02:00"},
			{"exiftool", "Composite:GPSLatitude", "48.858222"},
			{"exiftool", "Composite:GPSLongitude", "2.2945"},
			// A non-exiftool row for a key exiftool also supplies must be
			// ignored, not override the exiftool value.
			{"internal", "EXIF:Make", "WRONG-SOURCE"},
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: node.ID, Source: kv.source, Key: kv.key, Value: kv.value,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	ts, err := loadTagSet(context.Background(), database.Reader, node)
	if err != nil {
		t.Fatalf("loadTagSet: %v", err)
	}
	if ts.Make != "SONY" {
		t.Errorf("Make = %q, want SONY (the exiftool-sourced row, not the heuristic one)", ts.Make)
	}
	if ts.LensModel != "FE 24-70mm F2.8 GM" {
		t.Errorf("LensModel = %q, want FE 24-70mm F2.8 GM", ts.LensModel)
	}
	if ts.SerialNumber != "1234567" {
		t.Errorf("SerialNumber = %q, want 1234567", ts.SerialNumber)
	}
	if ts.DateTimeOriginal != "2024:01:01 12:34:56" {
		t.Errorf("DateTimeOriginal = %q, want 2024:01:01 12:34:56 (node_metadata value, not the captured_at_unix fallback)", ts.DateTimeOriginal)
	}
	if ts.OffsetTimeOriginal != "+02:00" {
		t.Errorf("OffsetTimeOriginal = %q, want +02:00", ts.OffsetTimeOriginal)
	}
	if ts.GPSLatitude == nil || *ts.GPSLatitude != 48.858222 {
		t.Errorf("GPSLatitude = %v, want 48.858222", ts.GPSLatitude)
	}
	if ts.GPSLongitude == nil || *ts.GPSLongitude != 2.2945 {
		t.Errorf("GPSLongitude = %v, want 2.2945", ts.GPSLongitude)
	}
	if ts.Model != "ILCE-7M4" {
		t.Errorf("Model = %q, want ILCE-7M4 (from the promoted camera_model column, not node_metadata)", ts.Model)
	}
	if ts.Identifier != node.NodeUuid {
		t.Errorf("Identifier = %q, want %q (always the node's own uuid)", ts.Identifier, node.NodeUuid)
	}
}

// TestLoadTagSetCapturedAtUnixFallbackEmitsExplicitUTCOffset covers finding
// G directly against loadTagSet: a node with no node_metadata rows for
// EXIF:DateTimeOriginal (a catalog indexed before #54 allowlisted the tag)
// must fall back to the promoted captured_at_unix column, and that fallback
// must pair the UTC-formatted wall clock with an explicit +00:00 offset --
// not a bare, offset-less string that exiftool would misread as local time.
func TestLoadTagSetCapturedAtUnixFallbackEmitsExplicitUTCOffset(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "loadtagset-fallback.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	// The instant this stands in for is 2024-01-01 12:34:56 +02:00 -- i.e.
	// 2024-01-01 10:34:56 UTC. captured_at_unix only ever stores the
	// absolute instant (see probe.capturedAt), never the original offset.
	captured := time.Date(2024, 1, 1, 10, 34, 56, 0, time.UTC).Unix()

	ctx := context.Background()
	var node sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loadtagset-fallback", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "dddddddddddddddd"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-loadtagset-fallback", StorageLocationID: loc.ID, FilePath: "/fallback/shot.jpg",
			FileName: "shot.jpg", FileExt: "jpg", SizeBytes: 1, MtimeUnix: time.Now().Unix(), FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CapturedAtUnix: sql.NullInt64{Int64: captured, Valid: true},
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Deliberately no node_metadata rows for this node -- exercises the
	// captured_at_unix fallback path, not the node_metadata lookup above it.

	ts, err := loadTagSet(context.Background(), database.Reader, node)
	if err != nil {
		t.Fatalf("loadTagSet: %v", err)
	}
	if ts.DateTimeOriginal != "2024:01:01 10:34:56" {
		t.Errorf("DateTimeOriginal = %q, want 2024:01:01 10:34:56 (captured_at_unix formatted as UTC wall clock)", ts.DateTimeOriginal)
	}
	if ts.OffsetTimeOriginal != "+00:00" {
		t.Errorf("OffsetTimeOriginal = %q, want +00:00 -- without an explicit offset, exiftool reads the bare wall clock as local time, silently shifting the instant when this value gets written into a child's file (finding G)", ts.OffsetTimeOriginal)
	}
}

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

func TestGetAssetNotFound(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body = %s", rr.Code, rr.Body.String())
	}
}

func TestGetAssetCaptureTimeMetadata(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "archive", "/archive", "TIER3_MASTER_ARCHIVE", false)
	captured := time.Unix(1000, 0)
	for i, withProvenance := range []bool{false, true} {
		result := pipeline.Result{
			FileName: fmt.Sprintf("capture-%t.jpg", withProvenance),
			FileExt:  "jpg", Size: 100, ModTime: captured, CapturedAt: &captured,
		}
		result.Path = filepath.Join("/archive", result.FileName)
		result.FastHash = fmt.Sprintf("%016x", i)
		if withProvenance {
			result.CapturedAtSource = probe.CaptureSourceExifLocal
			result.CaptureTZ = "Europe/Berlin"
			result.CaptureTZSource = pipeline.CaptureTZGPS
		}
		if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{result}, 0); err != nil {
			t.Fatal(err)
		}
		node, err := database.Reader.GetLiveNodeByPath(ctx, result.Path)
		if err != nil {
			t.Fatal(err)
		}
		rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("get asset: %d %s", rr.Code, rr.Body)
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{
			"captureTimeSource": "exif_local",
			"captureTz":         "Europe/Berlin",
			"captureTzSource":   "gps",
		} {
			raw, ok := body[key]
			if !withProvenance {
				if ok {
					t.Errorf("asset without provenance returned %s = %s", key, raw)
				}
				continue
			}
			var got string
			if err := json.Unmarshal(raw, &got); err != nil || got != want {
				t.Errorf("%s = %s, want %q", key, raw, want)
			}
		}
	}

	// The list reports the source only on the row that has one. Raw maps, so
	// an omitted key differs from an empty value.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list assets: %d %s", rr.Code, rr.Body)
	}
	var list struct {
		Assets []map[string]json.RawMessage `json:"assets"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, a := range list.Assets {
		if _, ok := a["indexedAtUnix"]; !ok {
			t.Errorf("list row %s has no indexedAtUnix", a["fileName"])
		}
		sources[string(a["fileName"])] = string(a["captureTimeSource"])
	}
	want := map[string]string{`"capture-false.jpg"`: "", `"capture-true.jpg"`: `"exif_local"`}
	if !maps.Equal(sources, want) {
		t.Errorf("list captureTimeSource = %v, want %v", sources, want)
	}
}

func TestGetAssetDuplicateCopies(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Backup", "/backup", "TIER2_EXPORTS", false)
	modTime := time.Unix(1000, 0)
	holderPath, copyPath := "/backup/original.jpg", "/backup/copy.jpg"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{
		{Path: holderPath, FileName: "original.jpg", FileExt: "jpg", Size: 100, ModTime: modTime, FastHash: strings.Repeat("a", 16), FullHash: strings.Repeat("b", 64)},
		{Path: copyPath, FileName: "copy.jpg", FileExt: "jpg", Size: 100, ModTime: modTime, FastHash: strings.Repeat("a", 16), FullHash: strings.Repeat("b", 64)},
	}, 0); err != nil {
		t.Fatal(err)
	}
	holder, err := database.Reader.GetLiveNodeByPath(ctx, holderPath)
	if err != nil {
		t.Fatal(err)
	}

	getCopies := func() []duplicateCopyDTO {
		t.Helper()
		response := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", holder.ID), nil)
		if response.Code != http.StatusOK {
			t.Fatalf("get asset: %d %s", response.Code, response.Body)
		}
		var body struct {
			ID              int64              `json:"id"`
			DuplicateCopies []duplicateCopyDTO `json:"duplicateCopies"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.ID != holder.ID || body.DuplicateCopies == nil {
			t.Fatalf("unexpected asset body: %s", response.Body)
		}
		return body.DuplicateCopies
	}
	if copies := getCopies(); len(copies) != 1 || copies[0].StorageLocation != "Backup" ||
		copies[0].Path != copyPath || copies[0].LastSeen <= 0 {
		t.Fatalf("unexpected duplicateCopies: %+v", copies)
	}

	if _, err := database.ExecInTx(ctx, "UPDATE duplicate_copies SET missing = 1 WHERE holder_node_id = ?", holder.ID); err != nil {
		t.Fatal(err)
	}
	if copies := getCopies(); len(copies) != 0 {
		t.Fatalf("asset detail returned missing copies: %+v", copies)
	}
}

func TestDeleteAsset(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "delete-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "aaaaaaaaaaaaaaaa"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-to-delete", StorageLocationID: loc.ID, FilePath: "/media/to_delete.jpg",
			FileName: "to_delete.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Verify initially ACTIVE
	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var before struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &before); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if before.LifecycleState != "ACTIVE" {
		t.Fatalf("expected ACTIVE, got %s", before.LifecycleState)
	}

	// Delete asset (soft-delete to ARCHIVED)
	rrDel := doJSON(t, srv.Handler(), http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrDel.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d, body = %s", rrDel.Code, rrDel.Body.String())
	}

	// Verify state is now ARCHIVED
	rrAfter := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrAfter.Code != http.StatusOK {
		t.Fatalf("GET after status = %d, body = %s", rrAfter.Code, rrAfter.Body.String())
	}
	var after struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rrAfter.Body.Bytes(), &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if after.LifecycleState != "TRASHED" {
		t.Fatalf("expected TRASHED after soft-delete, got %s", after.LifecycleState)
	}

	// Soft-deleting an already ARCHIVED asset is an idempotent 200
	rrDelAgain := doJSON(t, srv.Handler(), http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrDelAgain.Code != http.StatusOK {
		t.Fatalf("DELETE idempotent status = %d, body = %s", rrDelAgain.Code, rrDelAgain.Body.String())
	}

	// Deleting non-existent asset is 404
	rr404 := doJSON(t, srv.Handler(), http.MethodDelete, "/api/v1/assets/999999", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("DELETE 999999 status = %d, want 404", rr404.Code)
	}
}

func TestRestoreAsset(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	var loc sqlcgen.StorageLocation
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "restore-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "aaaaaaaaaaaaaaaa"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-to-restore", StorageLocationID: loc.ID, FilePath: "/media/to_restore.jpg",
			FileName: "to_restore.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// 1. Restore asset -> 200
	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST restore status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// 2. Verify state is now ACTIVE
	rrGet := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rrGet.Code)
	}
	var after struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &after); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if after.LifecycleState != "ACTIVE" {
		t.Fatalf("expected ACTIVE after restore, got %s", after.LifecycleState)
	}

	// 3. Restoring an already ACTIVE asset is an idempotent 200
	rrAgain := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", node.ID), nil)
	if rrAgain.Code != http.StatusOK {
		t.Fatalf("POST restore idempotent status = %d", rrAgain.Code)
	}

	// 4. Restoring non-existent asset is 404
	rr404 := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/999999/restore", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("POST 999999 restore status = %d, want 404", rr404.Code)
	}

	// 5. Conflict: if another live asset occupies the same path, restore returns 409
	var archivedNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash2 := "bbbbbbbbbbbbbbbb"
		var err error
		archivedNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-archived-dup", StorageLocationID: loc.ID, FilePath: "/media/to_restore.jpg",
			FileName: "to_restore.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash2,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("insert archivedNode: %v", err)
	}
	rr409 := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", archivedNode.ID), nil)
	if rr409.Code != http.StatusConflict {
		t.Fatalf("POST restore conflict status = %d, want 409, body = %s", rr409.Code, rr409.Body.String())
	}

	// 6. Conflict: if an archived asset has been superseded by a newer version, restore returns 409
	var supersededNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash3 := "cccccccccccccccc"
		var err error
		supersededNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-superseded", StorageLocationID: loc.ID, FilePath: "/media/different_path.jpg",
			FileName: "different_path.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash3,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		if err != nil {
			return err
		}
		return q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{
			ID:           supersededNode.ID,
			SupersededBy: sql.NullInt64{Int64: node.ID, Valid: true},
		})
	})
	if err != nil {
		t.Fatalf("insert supersededNode: %v", err)
	}
	rrSuperseded := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", supersededNode.ID), nil)
	if rrSuperseded.Code != http.StatusConflict {
		t.Fatalf("POST restore superseded asset status = %d, want 409, body = %s", rrSuperseded.Code, rrSuperseded.Body.String())
	}

	// 7. Conflict: attempting to restore an asset with MISSING state returns 409
	var missingNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash4 := "dddddddddddddddd"
		var err error
		missingNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-missing", StorageLocationID: loc.ID, FilePath: "/media/missing_node.jpg",
			FileName: "missing_node.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash4,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "MISSING",
		})
		return err
	})
	if err != nil {
		t.Fatalf("insert missingNode: %v", err)
	}
	rrMissing := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", missingNode.ID), nil)
	if rrMissing.Code != http.StatusConflict {
		t.Fatalf("POST restore missing asset status = %d, want 409, body = %s", rrMissing.Code, rrMissing.Body.String())
	}
}

func TestGetAssetMetadata(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "meta-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "bbbbbbbbbbbbbbbb"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-meta-test", StorageLocationID: loc.ID, FilePath: "/media/meta_test.jpg",
			FileName: "meta_test.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: node.ID,
			Source: "exiftool",
			Key:    "Make",
			Value:  "Sony",
		}); err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: node.ID,
			Source: "exiftool",
			Key:    "Model",
			Value:  "ILCE-7RM5",
		})
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/metadata", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET metadata status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		Metadata []struct {
			NodeID int64  `json:"nodeId"`
			Source string `json:"source"`
			Key    string `json:"key"`
			Value  string `json:"value"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Metadata) != 2 {
		t.Fatalf("got %d metadata items, want 2", len(got.Metadata))
	}
	if got.Metadata[0].Key != "Make" || got.Metadata[0].Value != "Sony" {
		t.Errorf("metadata[0] = %+v, want Make=Sony", got.Metadata[0])
	}
	if got.Metadata[1].Key != "Model" || got.Metadata[1].Value != "ILCE-7RM5" {
		t.Errorf("metadata[1] = %+v, want Model=ILCE-7RM5", got.Metadata[1])
	}

	// 404 for non-existent node
	rr404 := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999/metadata", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr404.Code)
	}
}

// TestGetAssetMetadataVideoProductionFields backs #741: the production
// fields a scan commits are served by the asset detail's metadata route.
func TestGetAssetMetadataVideoProductionFields(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Footage", "/footage", "TIER2_EXPORTS", false)
	fps := 30000.0 / 1001.0
	rotation := 90
	clipPath := "/footage/C0001.MP4"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{{
		Path: clipPath, FileName: "C0001.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
		FastHash: strings.Repeat("c", 16),
		FFProbe: &probe.FFProbeResult{
			VideoCodec: "hevc", FrameRate: "30000/1001", AvgFrameRate: "30000/1001", FPS: &fps,
			StartTimecode: "01:02:03;04", Rotation: &rotation, ColorTransfer: "smpte2084",
			BitDepth: 10, AudioChannels: 2,
		},
		ExifRaw:    map[string]string{"XMP:TapeName": "A001", "XMP:Scene": "12", "XMP:TakeNumber": "3"},
		ExifProbed: true,
	}}, 0); err != nil {
		t.Fatal(err)
	}
	node, err := database.Reader.GetLiveNodeByPath(ctx, clipPath)
	if err != nil {
		t.Fatal(err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/metadata", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET metadata status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Metadata []nodeMetadatumDTO `json:"metadata"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := map[string]string{}
	for _, m := range body.Metadata {
		got[m.Source+"|"+m.Key] = m.Value
	}
	for k, v := range map[string]string{
		"ffprobe|ffprobe:fps":            "29.97",
		"ffprobe|ffprobe:frame_rate":     "30000/1001",
		"ffprobe|ffprobe:start_timecode": "01:02:03;04",
		"ffprobe|ffprobe:rotation":       "90",
		"ffprobe|ffprobe:color_transfer": "smpte2084",
		"ffprobe|ffprobe:hdr":            "pq",
		"ffprobe|ffprobe:bit_depth":      "10",
		"ffprobe|ffprobe:audio_channels": "2",
		"exiftool|XMP:TapeName":          "A001",
		"exiftool|XMP:Scene":             "12",
		"exiftool|XMP:TakeNumber":        "3",
	} {
		if got[k] != v {
			t.Errorf("metadata[%s] = %q, want %q", k, got[k], v)
		}
	}
}

func TestAssetDetailColorProfile(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Footage", "/footage", "TIER2_EXPORTS", false)
	djiPath := "/footage/DJI_0001.MP4"
	plainPath := "/footage/PLAIN.MP4"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{
		{
			Path: djiPath, FileName: "DJI_0001.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
			FastHash: strings.Repeat("d", 16),
			FFProbe: &probe.FFProbeResult{
				VideoCodec: "hevc", ColorTransfer: "bt709", ColorProfile: probe.ColorProfileDLogM,
			},
		},
		{
			Path: plainPath, FileName: "PLAIN.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
			FastHash: strings.Repeat("e", 16),
			FFProbe: &probe.FFProbeResult{
				VideoCodec: "h264", ColorTransfer: "bt709",
			},
		},
	}, 0); err != nil {
		t.Fatal(err)
	}

	djiNode, err := database.Reader.GetLiveNodeByPath(ctx, djiPath)
	if err != nil {
		t.Fatal(err)
	}
	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", djiNode.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get dji asset: %d %s", rr.Code, rr.Body.String())
	}
	var djiBody map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &djiBody); err != nil {
		t.Fatal(err)
	}
	var gotProfile string
	if err := json.Unmarshal(djiBody["colorProfile"], &gotProfile); err != nil || gotProfile != probe.ColorProfileDLogM {
		t.Errorf("colorProfile = %s, want %q", djiBody["colorProfile"], probe.ColorProfileDLogM)
	}

	plainNode, err := database.Reader.GetLiveNodeByPath(ctx, plainPath)
	if err != nil {
		t.Fatal(err)
	}
	rr = doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", plainNode.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get plain asset: %d %s", rr.Code, rr.Body.String())
	}
	var plainBody map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &plainBody); err != nil {
		t.Fatal(err)
	}
	if raw, ok := plainBody["colorProfile"]; ok {
		t.Errorf("plain asset unexpectedly returned colorProfile = %s", raw)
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

// TestScanEndToEndThroughHTTP is the capstone: POST /api/v1/scan against a
// real directory, poll /api/v1/progress until it completes, then confirm
// the resulting nodes are visible through GET /api/v1/assets -- proving
// the HTTP layer actually wires storage.Guard + workers.Pool + pipeline +
// graph.Engine together, not just that each layer works standalone.
func TestScanEndToEndThroughHTTP(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "two.txt"), []byte("bravo"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	guard := storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})
	srv.guard = guard

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var scanResp struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}
	if scanResp.JobID == 0 {
		t.Fatal("jobId is 0")
	}

	deadline := time.Now().Add(10 * time.Second)
	var job sqlcgen.ScanJob
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, scanResp.JobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "COMPLETED" {
		t.Fatalf("job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.FilesSeen != 2 {
		t.Errorf("FilesSeen = %d, want 2", job.FilesSeen)
	}

	rr = doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var assetsResp struct {
		Assets []assetDTO `json:"assets"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &assetsResp); err != nil {
		t.Fatalf("unmarshal assets response: %v", err)
	}
	if len(assetsResp.Assets) != 2 {
		t.Fatalf("got %d assets, want 2: %+v", len(assetsResp.Assets), assetsResp.Assets)
	}
}

// TestStartScanRejectsDuplicateRunningScan backs #163: POSTing /api/v1/scan
// for a location that already has a RUNNING FULL_SCAN job must return 409,
// not silently start a second walk that starves on workers.Pool.Submit's
// per-path dedup. A terminalized prior job must not block a following scan.
func TestStartScanRejectsDuplicateRunningScan(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	var runningJobID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-dup-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locationID = loc.ID
		job, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: loc.ID, Valid: true},
			Kind:              "FULL_SCAN",
		})
		runningJobID = job.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location + running job: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-dup-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST /api/v1/scan while a FULL_SCAN is RUNNING: status = %d, body = %s", rr.Code, rr.Body.String())
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.CompleteScanJob(ctx, runningJobID)
	}); err != nil {
		t.Fatalf("terminalize seeded job: %v", err)
	}

	rr = doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan after prior job terminalized: status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

// TestStartScanDifferentialRejectedForNonTier3 backs #226's decision: the
// differential fast path is permitted specifically against
// TIER3_MASTER_ARCHIVE locations. A differential:true request against any
// other tier must be rejected (422), not silently fall back to a full scan
// or silently run the sweep anyway -- every other tier already gets a
// differential pass for free via the opt-in background SweeperSupervisor,
// so this field intentionally isn't a general-purpose trigger for that.
func TestStartScanDifferentialRejectedForNonTier3(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-differential-non-tier3", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-differential-non-tier3", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]any{"storageLocationId": locationID, "differential": true})
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /api/v1/scan {differential:true} against TIER2_EXPORTS: status = %d, body = %s", rr.Code, rr.Body.String())
	}

	running, err := database.Reader.CountRunningScanJobs(ctx)
	if err != nil {
		t.Fatalf("CountRunningScanJobs: %v", err)
	}
	if running != 0 {
		t.Errorf("running scan jobs = %d, want 0 (rejected request must not have created a job)", running)
	}
}

// TestStartScanDifferentialOmittedDefaultsToFullScan proves an existing
// caller sending only {"storageLocationId": N} -- with no "differential" key
// at all -- keeps working unchanged: the field must be optional in Huma's
// generated schema (StartScanInput.Differential's `omitempty` json tag), not
// silently required, and its zero value must route through the ordinary
// FULL_SCAN path.
func TestStartScanDifferentialOmittedDefaultsToFullScan(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-differential-omitted", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-differential-omitted", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan with no differential key: status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var scanResp struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	var job sqlcgen.ScanJob
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, scanResp.JobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "COMPLETED" {
		t.Fatalf("job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.Kind != "FULL_SCAN" {
		t.Errorf("job kind = %q, want FULL_SCAN (omitted differential must not route through the sweep path)", job.Kind)
	}
}

// TestStartScanDifferentialAgainstTier3UsesSweepFastPath is #226's HTTP-level
// wiring proof: differential:true against a TIER3_MASTER_ARCHIVE location
// creates an INCREMENTAL job and reuses the same touch-only fast path
// internal/pipeline's sweep tests already cover at the package level --
// verified here via the node id staying stable (proof it never took
// Commit's version-collision branch) and files_hashed counting only the
// file that actually changed, exactly like TestScanEndToEndThroughHTTP's
// full-scan capstone but through the differential branch.
func TestStartScanDifferentialAgainstTier3UsesSweepFastPath(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "master-a.dng"), []byte("master alpha content"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-differential-tier3", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-differential-tier3", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	})

	// Baseline full scan (differential omitted -- must still work against
	// Tier 3, matching today's only path there).
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan (baseline) status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var scanResp struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}
	waitForHTTPJobDone(t, ctx, database, scanResp.JobID)

	before, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "master-a.dng"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath: %v", err)
	}

	// last_seen_at/updated_at are unixepoch() -- 1s granularity -- so the two
	// scans must cross a second boundary or the "did it advance" assertion
	// below is flaky by construction (mirrors internal/pipeline's own
	// waitForNextSecond helper for the same reason).
	time.Sleep(1100 * time.Millisecond)

	rr = doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]any{"storageLocationId": locationID, "differential": true})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan {differential:true} against TIER3_MASTER_ARCHIVE: status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var scanResp2 struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &scanResp2); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}
	job2 := waitForHTTPJobDone(t, ctx, database, scanResp2.JobID)
	if job2.Kind != "INCREMENTAL" {
		t.Errorf("differential job kind = %q, want INCREMENTAL", job2.Kind)
	}
	if job2.FilesHashed != 0 {
		t.Errorf("differential job files_hashed = %d, want 0 (unchanged file must not be re-hashed)", job2.FilesHashed)
	}

	after, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "master-a.dng"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath: %v", err)
	}
	if after.ID != before.ID {
		t.Errorf("node id changed from %d to %d, want unchanged (differential must have touched, not Commit'd)", before.ID, after.ID)
	}
	if after.LastSeenAt <= before.LastSeenAt {
		t.Errorf("last_seen_at did not advance (got %d, was %d)", after.LastSeenAt, before.LastSeenAt)
	}
}

// waitForHTTPJobDone polls a scan_jobs row until it reaches a terminal
// state, failing the test if it doesn't within 10s. Shared by the
// differential-Tier-3 HTTP test above; other tests in this file inline the
// same loop since it predates this helper.
func waitForHTTPJobDone(t *testing.T, ctx context.Context, database *db.DB, jobID int64) sqlcgen.ScanJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var job sqlcgen.ScanJob
	var err error
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, jobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "COMPLETED" {
		t.Fatalf("job %d state = %q, want COMPLETED (last_error=%v)", jobID, job.State, job.LastError)
	}
	return job
}

// TestStartScanDifferentialRejectsDuplicateRunningIncremental backs #226's
// widening of createScanJob's already-running guard from FULL_SCAN-only to
// FULL_SCAN-or-INCREMENTAL: before this PR a manual INCREMENTAL job could
// never exist (only SweeperSupervisor created one, and its own ticker loop
// already serializes per location), so this guard's INCREMENTAL branch was
// unreachable. Now an operator can trigger it directly via
// differential:true, so two concurrent differential requests against the
// same Tier-3 location must be rejected exactly like #163 already rejects
// two concurrent full scans -- otherwise both would walk the location
// independently, the same starved-by-per-path-dedup failure mode #163
// fixed for FULL_SCAN.
//
// The second assertion is the deliberate converse: with that INCREMENTAL
// job still RUNNING, a plain (non-differential) POST for the same location
// is accepted (202), not blocked -- the guard is same-kind-only by design.
// A FULL_SCAN and a manually-triggered INCREMENTAL can therefore still run
// concurrently against the same location after this PR (they couldn't
// collide before it, since manual INCREMENTAL didn't exist) -- see the PR
// description for why that's an accepted, fail-safe gap (Pool.Submit's
// per-path dedup marks the loser's paths uncertain, which excludes them
// from the MISSING sweep, rather than corrupting anything) and not
// something this PR closes.
func TestStartScanDifferentialRejectsDuplicateRunningIncremental(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	var runningJobID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-differential-dup-test", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locationID = loc.ID
		job, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: loc.ID, Valid: true},
			Kind:              "INCREMENTAL",
		})
		runningJobID = job.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location + running INCREMENTAL job: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-differential-dup-test", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]any{"storageLocationId": locationID, "differential": true})
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST /api/v1/scan {differential:true} while an INCREMENTAL is RUNNING: status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// Converse: a plain FULL_SCAN request for the same location is a
	// different kind, so it must NOT be blocked by the RUNNING INCREMENTAL.
	rr = doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan (full) while an INCREMENTAL is RUNNING: status = %d, body = %s", rr.Code, rr.Body.String())
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.CompleteScanJob(ctx, runningJobID)
	}); err != nil {
		t.Fatalf("terminalize seeded job: %v", err)
	}
}

// TestScanJobOutlivesRequestContext is the C1 regression guard: the scan
// goroutine must outlive the HTTP request context that started it. A real TCP
// server (httptest.NewServer) cancels the request's context the moment the
// handler returns -- unlike doJSON's direct ServeHTTP, which never does -- so
// this test fails if RunScan inherits the request ctx: the walk's per-entry
// check aborts with context.Canceled (job FAILED) or the commit/sweep InTxs
// fail on the canceled ctx (job stuck RUNNING forever).
func TestScanJobOutlivesRequestContext(t *testing.T) {
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-request-ctx", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-request-ctx", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body, err := json.Marshal(map[string]int64{"storageLocationId": locationID})
	if err != nil {
		t.Fatalf("marshal scan request: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/scan", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build scan request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// #164: a real deployment always sits behind Traefik's ForwardAuth,
	// which asserts this header -- see doJSON's doc comment.
	req.Header.Set("X-Authentik-Username", "http-scan-request-ctx-test-user")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/v1/scan: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan status = %d", resp.StatusCode)
	}
	var scanResp struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&scanResp); err != nil {
		t.Fatalf("decode scan response: %v", err)
	}
	if scanResp.JobID == 0 {
		t.Fatal("jobId is 0")
	}

	deadline := time.Now().Add(10 * time.Second)
	var job sqlcgen.ScanJob
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, scanResp.JobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "COMPLETED" {
		t.Fatalf("job state = %q, want COMPLETED (last_error=%v) -- scan did not outlive the request context", job.State, job.LastError)
	}
	if job.FilesSeen != 1 {
		t.Errorf("FilesSeen = %d, want 1", job.FilesSeen)
	}
}

func TestCancelScanJobEndpoint(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	// 1. Not Found
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/jobs/999999/cancel", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("POST /api/v1/jobs/999999/cancel: status = %d, want 404", rr.Code)
	}

	var locID int64
	var jobCompletedID int64
	var jobRunningID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-cancel-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		jobCompleted, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: locID, Valid: true},
			Kind:              "FULL_SCAN",
		})
		if err != nil {
			return err
		}
		jobCompletedID = jobCompleted.ID
		if err := q.CompleteScanJob(ctx, jobCompleted.ID); err != nil {
			return err
		}
		jobRunning, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: locID, Valid: true},
			Kind:              "FULL_SCAN",
		})
		if err != nil {
			return err
		}
		jobRunningID = jobRunning.ID
		return nil
	}); err != nil {
		t.Fatalf("seed scan jobs: %v", err)
	}

	// 2. Conflict on completed job
	rr = doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/cancel", jobCompletedID), nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST /api/v1/jobs/%d/cancel: status = %d, want 409", jobCompletedID, rr.Code)
	}

	// 3. Conflict on untracked RUNNING job
	rr = doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/cancel", jobRunningID), nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST /api/v1/jobs/%d/cancel (untracked): status = %d, want 409", jobRunningID, rr.Code)
	}

	// 4. Cancel succeeds when registered in ScanTracker
	tracker := &pipeline.ScanTracker{}
	srv.tracker = tracker
	cancelledCalled := false
	tracker.Register(jobRunningID, func() {
		cancelledCalled = true
	})

	rr = doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/cancel", jobRunningID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/jobs/%d/cancel: status = %d, want 200, body = %s", jobRunningID, rr.Code, rr.Body.String())
	}

	var resp struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal cancel response: %v", err)
	}
	if !resp.OK {
		t.Fatalf("resp.OK = false, want true")
	}
	if !cancelledCalled {
		t.Fatalf("tracker cancel func was not called")
	}
}

func TestMutatingRoutesAuthorization(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	srv.cfg().Authz.Groups = []string{"dam-admins"}

	mutatingPaths := []string{
		"/api/v1/scan",
		"/api/v1/jobs/1/cancel",
		"/api/v1/edges/1/confirm",
		"/api/v1/edges/1/reject",
		"/api/v1/prune",
		"/api/v1/repath/plan",
		"/api/v1/repath/apply",
	}

	for _, path := range mutatingPaths {
		t.Run("non-admin forbidden: "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Authentik-Username", "alice")
			req.Header.Set("X-Authentik-Groups", "dam-users")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("status = %d, want %d for non-admin on %s", rr.Code, http.StatusForbidden, path)
			}
		})

		t.Run("admin allowed: "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Authentik-Username", "bob")
			req.Header.Set("X-Authentik-Groups", "dam-users|dam-admins")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code == http.StatusForbidden {
				t.Errorf("status = %d, want non-403 for admin on %s", rr.Code, path)
			}
		})
	}
}

func TestOpenAPIEndpointExposure(t *testing.T) {
	t.Parallel()
	t.Run("disabled by default", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = false

		paths := []string{"/openapi.json", "/openapi.yaml", "/docs"}
		for _, p := range paths {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set("X-Authentik-Username", "alice")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusNotFound {
				t.Errorf("GET %s when exposeOpenAPI=false: status = %d, want %d", p, rr.Code, http.StatusNotFound)
			}
		}
	})

	t.Run("enabled and gated by admin check", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = true
		srv.cfg().Authz.Groups = []string{"dam-admins"}

		paths := []string{"/openapi.json", "/docs"}
		for _, p := range paths {
			// Non-admin -> 403 Forbidden
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set("X-Authentik-Username", "alice")
			req.Header.Set("X-Authentik-Groups", "dam-users")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("GET %s non-admin when exposeOpenAPI=true: status = %d, want %d", p, rr.Code, http.StatusForbidden)
			}

			// Admin -> 200 OK
			reqAdmin := httptest.NewRequest(http.MethodGet, p, nil)
			reqAdmin.Header.Set("X-Authentik-Username", "bob")
			reqAdmin.Header.Set("X-Authentik-Groups", "dam-admins")
			rrAdmin := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rrAdmin, reqAdmin)

			if rrAdmin.Code != http.StatusOK {
				t.Errorf("GET %s admin when exposeOpenAPI=true: status = %d, want %d", p, rrAdmin.Code, http.StatusOK)
			}
		}
	})

	// #164: openAPIMiddleware's admin check has its own !ok/group-check
	// logic, separate from RequireAdmin's -- a request with zero identity
	// headers at all must not slip past it via the empty-allowedGroups
	// permits-all path, the same gap this issue closes for mutating routes.
	t.Run("no identity headers denied even with empty allowedGroups", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = true

		paths := []string{"/openapi.json", "/docs"}
		for _, p := range paths {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("GET %s with no identity headers, empty allowedGroups: status = %d, want %d", p, rr.Code, http.StatusForbidden)
			}
		}
	})
}

func TestHandleListPathRewrites(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	srv.cfg().PathRewrites = []config.PathRewrite{
		{From: "D:\\Footage", To: "/storage/footage"},
		{From: "/Volumes/NAS", To: "/storage/nas"},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/config/path-rewrites", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/config/path-rewrites: status = %d, want %d", rr.Code, http.StatusOK)
	}

	var rewrites []PathRewriteDTO
	if err := json.NewDecoder(rr.Body).Decode(&rewrites); err != nil {
		t.Fatalf("decode json response: %v", err)
	}

	if len(rewrites) != 2 {
		t.Fatalf("got %d path rewrites, want 2", len(rewrites))
	}
	if rewrites[0].From != "D:\\Footage" || rewrites[0].To != "/storage/footage" {
		t.Errorf("rewrite 0 mismatch: %+v", rewrites[0])
	}
	if rewrites[1].From != "/Volumes/NAS" || rewrites[1].To != "/storage/nas" {
		t.Errorf("rewrite 1 mismatch: %+v", rewrites[1])
	}
}

func TestAssetLineageNotFound(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999/lineage", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAssetLineageInvalidDepth(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/1/lineage?depth=10", nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 for out-of-range depth, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAssetLineageTraversalDiamondAndDepth(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	// Seed 4-level deep graph with a diamond and rejected/archived nodes:
	// N1 (Root) -> N2 -> N4 (Diamond)
	// N1 (Root) -> N3 -> N4 (Diamond) -> N5 (Level 4)
	// N6 -> N1 (REJECTED edge)
	// N7 (ARCHIVED node)
	var n1, n2, n3, n4, n5, n6, n7 sqlcgen.MediaNode

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: "/tmp/loc", Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}

		createNode := func(name string, state string) (sqlcgen.MediaNode, error) {
			return q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuid.New().String(),
				StorageLocationID: loc.ID,
				FilePath:          "/tmp/" + name,
				FileName:          name,
				FileExt:           ".jpg",
				SizeBytes:         100,
				MtimeUnix:         time.Now().Unix(),
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "LINKED",
				LifecycleState:    state,
			})
		}

		if n1, err = createNode("n1.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n2, err = createNode("n2.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n3, err = createNode("n3.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n4, err = createNode("n4.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n5, err = createNode("n5.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n6, err = createNode("n6.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n7, err = createNode("n7.jpg", "ARCHIVED"); err != nil {
			return err
		}

		createEdge := func(src, tgt int64, state string) error {
			e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID:     src,
				TargetNodeID:     tgt,
				RelationshipType: "DERIVED_FROM",
				Confidence:       0.9,
				ReviewState:      "AUTO_ACCEPTED",
				Resolver:         "test",
				Tier:             1,
			})
			if err != nil {
				return err
			}
			if state == "CONFIRMED" {
				_, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
					ID:         e.ID,
					ReviewedBy: sql.NullString{String: "tester", Valid: true},
				})
				return err
			}
			if state == "REJECTED" {
				_, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
					ID:         e.ID,
					ReviewedBy: sql.NullString{String: "tester", Valid: true},
				})
				return err
			}
			return nil
		}

		if err := createEdge(n1.ID, n2.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n1.ID, n3.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n2.ID, n4.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n3.ID, n4.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n4.ID, n5.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n6.ID, n1.ID, "REJECTED"); err != nil {
			return err
		}
		if err := createEdge(n1.ID, n7.ID, "CONFIRMED"); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		t.Fatalf("seed test graph: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+toStr(n1.ID)+"/lineage?depth=3", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		RootID int64      `json:"rootId"`
		Nodes  []assetDTO `json:"nodes"`
		Edges  []edgeDTO  `json:"edges"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if got.RootID != n1.ID {
		t.Errorf("rootId = %d, want %d", got.RootID, n1.ID)
	}

	// Verify diamond deduplication: n4 should appear exactly ONCE
	n4Count := 0
	nodeIDs := make(map[int64]bool)
	for _, node := range got.Nodes {
		nodeIDs[node.ID] = true
		if node.ID == n4.ID {
			n4Count++
		}
		if node.ID == n6.ID {
			t.Errorf("node %d (REJECTED edge source) should not be included in lineage", n6.ID)
		}
		if node.ID == n7.ID {
			t.Errorf("node %d (ARCHIVED node) should not be included in lineage", n7.ID)
		}
	}

	if n4Count != 1 {
		t.Errorf("node n4 count = %d, want 1 (diamond deduplication failure)", n4Count)
	}

	if !nodeIDs[n1.ID] || !nodeIDs[n2.ID] || !nodeIDs[n3.ID] || !nodeIDs[n4.ID] || !nodeIDs[n5.ID] {
		t.Errorf("nodes set missing expected graph nodes: got %+v", nodeIDs)
	}

	// Verify querying an ARCHIVED root asset returns 404
	rrArchived := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+toStr(n7.ID)+"/lineage", nil)
	if rrArchived.Code != http.StatusNotFound {
		t.Errorf("GET /api/v1/assets/%d/lineage (ARCHIVED) status = %d, want 404", n7.ID, rrArchived.Code)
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
// Asserts a wall-clock bound, so it stays serial (see the 400-node batch test).
func TestProbeStorageLocationHealthBoundedByTimeout(t *testing.T) {
	blockForever := func(_ string, _ *unix.Statfs_t) error {
		select {}
	}
	const timeout = 100 * time.Millisecond
	probe := func(path string) (unix.Statfs_t, error) {
		return statfsWithTimeoutFn(blockForever, path, timeout)
	}
	locations := make([]sqlcgen.StorageLocation, 4)
	for i := range locations {
		locations[i] = sqlcgen.StorageLocation{RootPath: "/irrelevant"}
	}
	dtos := make([]storageLocationHealthDTO, len(locations))
	start := time.Now()
	probeStorageLocationHealth(dtos, locations, probe)
	elapsed := time.Since(start)
	if elapsed >= 2*timeout {
		t.Errorf("probed %d hung locations in %v, want < 2*%v (concurrent, not sequential)", len(locations), elapsed, timeout)
	}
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

func TestFilteredAssetsAndFacets(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "scratch", RootPath: "/scratch", Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-c1", FilePath: "/scratch/c1.jpg", FileName: "c1.jpg", FileExt: ".jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			CameraMake: sql.NullString{String: "Sony", Valid: true}, CameraModel: sql.NullString{String: "Sony A7IV", Valid: true},
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-c2", FilePath: "/scratch/c2.jpg", FileName: "c2.jpg", FileExt: ".jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraMake: sql.NullString{String: "Canon", Valid: true}, CameraModel: sql.NullString{String: "Canon R5", Valid: true},
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed test nodes: %v", err)
	}

	// 1. Facets endpoint
	rrFacets := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/facets", nil)
	if rrFacets.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets/facets status = %d, want 200", rrFacets.Code)
	}
	var facets struct {
		CameraMakes  []string `json:"cameraMakes"`
		CameraModels []string `json:"cameraModels"`
	}
	if err := json.Unmarshal(rrFacets.Body.Bytes(), &facets); err != nil {
		t.Fatalf("unmarshal facets: %v", err)
	}
	if len(facets.CameraMakes) != 2 {
		t.Errorf("got %d camera makes %v, want 2", len(facets.CameraMakes), facets.CameraMakes)
	}
	if len(facets.CameraModels) != 2 {
		t.Errorf("got %d camera models %v, want 2", len(facets.CameraModels), facets.CameraModels)
	}

	// 2. Filtered assets: unlinkedOnly=true
	rrUnlinked := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?unlinkedOnly=true", nil)
	if rrUnlinked.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?unlinkedOnly=true status = %d, want 200", rrUnlinked.Code)
	}
	var unlinkedRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrUnlinked.Body.Bytes(), &unlinkedRes); err != nil {
		t.Fatalf("unmarshal unlinked res: %v", err)
	}
	if len(unlinkedRes.Assets) != 1 || unlinkedRes.Total != 1 {
		t.Errorf("unlinked filter got %d assets (total %d), want 1", len(unlinkedRes.Assets), unlinkedRes.Total)
	}

	// 3. Filtered assets: cameraModel=Canon R5
	rrCamera := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?cameraModel=Canon+R5", nil)
	if rrCamera.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?cameraModel=Canon+R5 status = %d, want 200", rrCamera.Code)
	}
	var cameraRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrCamera.Body.Bytes(), &cameraRes); err != nil {
		t.Fatalf("unmarshal camera res: %v", err)
	}
	if len(cameraRes.Assets) != 1 || cameraRes.Assets[0].CameraModel != "Canon R5" {
		t.Errorf("camera filter got %+v, want Canon R5", cameraRes.Assets)
	}

	// 4. Filtered assets: cameraMake=Sony
	rrMake := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?cameraMake=Sony", nil)
	if rrMake.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?cameraMake=Sony status = %d, want 200", rrMake.Code)
	}
	var makeRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrMake.Body.Bytes(), &makeRes); err != nil {
		t.Fatalf("unmarshal make res: %v", err)
	}
	if len(makeRes.Assets) != 1 || makeRes.Assets[0].CameraMake != "Sony" {
		t.Errorf("cameraMake filter got %+v, want Sony", makeRes.Assets)
	}
}

func TestListAssetsExcludesArchivedFromTotalCount(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash1 := "1111111111111111"
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-active", StorageLocationID: loc.ID, FilePath: "/media/active.jpg",
			FileName: "active.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash1,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		hash2 := "2222222222222222"
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-archived", StorageLocationID: loc.ID, FilePath: "/media/archived.jpg",
			FileName: "archived.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash2,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var res struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Assets) != 1 {
		t.Errorf("got %d assets, want 1", len(res.Assets))
	}
	if res.Total != 1 {
		t.Errorf("got total = %d, want 1 (archived node must be excluded from total)", res.Total)
	}
}

// TestListAssetsStructuredFilterHidesTrashedAndArchived pins that a
// structured filter (unlinkedOnly here, which also backs the nav badge)
// lists the same lifecycle states as the unfiltered path: ARCHIVED and
// TRASHED only when lifecycleState names them.
func TestListAssetsStructuredFilterHidesTrashedAndArchived(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		for i, state := range []string{"ACTIVE", "MISSING", "ARCHIVED", "TRASHED", "TRASHED"} {
			hash := fmt.Sprintf("%016d", i+1)
			name := fmt.Sprintf("n%d.jpg", i)
			if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("uuid-%d", i), StorageLocationID: loc.ID, FilePath: "/media/" + name,
				FileName: name, FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: state,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	for _, tc := range []struct {
		query string
		want  int64
	}{
		{"/api/v1/assets", 2},
		{"/api/v1/assets?unlinkedOnly=true&limit=1", 2},
		{"/api/v1/assets?graphStatus=UNLINKED", 2},
		{"/api/v1/assets?lifecycleState=TRASHED", 2},
		{"/api/v1/assets?lifecycleState=TRASHED&unlinkedOnly=true", 2},
		{"/api/v1/assets?lifecycleState=ARCHIVED", 1},
		{"/api/v1/assets?lifecycleState=MISSING", 1},
	} {
		rr := doJSON(t, srv.Handler(), http.MethodGet, tc.query, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", tc.query, rr.Code, rr.Body.String())
		}
		var res struct {
			Total int64 `json:"total"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.query, err)
		}
		if res.Total != tc.want {
			t.Errorf("GET %s total = %d, want %d", tc.query, res.Total, tc.want)
		}
	}
}

func TestListJobsFiltered(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: "/loc", Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		if err != nil {
			return err
		}
		_, err = q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: loc.ID, Valid: true}, Kind: "FULL_SCAN",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed scan job: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/jobs?kind=FULL_SCAN", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/jobs status = %d, want 200", rr.Code)
	}

	var res struct {
		Jobs  []scanJobDTO `json:"jobs"`
		Total int64        `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal jobs res: %v", err)
	}

	if len(res.Jobs) != 1 || res.Total != 1 || res.Jobs[0].Kind != "FULL_SCAN" {
		t.Errorf("jobs filter got %+v (total %d), want 1 FULL_SCAN job", res.Jobs, res.Total)
	}
}

func toStr(v int64) string {
	return fmt.Sprintf("%d", v)
}

func TestPickWinningParentTieBreaksByID(t *testing.T) {
	t.Parallel()
	edges := []sqlcgen.MediaEdge{
		{ID: 5, Confidence: 0.9, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM"},
		{ID: 3, Confidence: 0.9, ReviewState: "CONFIRMED", RelationshipType: "DERIVED_FROM"},
		{ID: 7, Confidence: 0.9, ReviewState: "REJECTED", RelationshipType: "DERIVED_FROM"},
		{ID: 9, Confidence: 0.9, ReviewState: "NEEDS_REVIEW", RelationshipType: "DERIVED_FROM"},
		{ID: 2, Confidence: 0.99, ReviewState: "REJECTED", RelationshipType: "DERIVED_FROM"},
	}

	got := pickWinningParent(edges)
	if got == nil {
		t.Fatal("pickWinningParent = nil, want the lowest-ID eligible edge")
	}
	if got.ID != 3 {
		t.Errorf("winning edge id = %d, want 3 (id 2's 0.99 REJECTED edge must be excluded by the review_state filter, not the tie-break)", got.ID)
	}
	if got.ReviewState != "CONFIRMED" {
		t.Errorf("winning review state = %q, want CONFIRMED", got.ReviewState)
	}

	edges = append(edges, sqlcgen.MediaEdge{ID: 1, Confidence: 0.95, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM"})
	got = pickWinningParent(edges)
	if got == nil {
		t.Fatal("pickWinningParent = nil, want the higher-confidence edge")
	}
	if got.ID != 1 {
		t.Errorf("winning edge id = %d, want 1 (higher confidence beats the tie-break)", got.ID)
	}
}

// TestPickWinningParentExcludesIneligibleCandidates covers findings B: a
// Tier-3 (heuristic) edge and a DUPLICATE_OF/PROJECT_SIDECAR edge are never
// eligible identity sources, regardless of confidence -- and a lower-
// confidence valid Tier-1/2 ancestry edge must win over them, not be
// shadowed by them.
func TestPickWinningParentExcludesIneligibleCandidates(t *testing.T) {
	t.Parallel()
	t.Run("tier-3 alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 0.99, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 3},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil (Tier-3 is never an identity source)", got)
		}
		if !hasResolvedButIneligibleParent(edges) {
			t.Error("hasResolvedButIneligibleParent = false, want true")
		}
	})

	t.Run("DUPLICATE_OF alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 1.0, ReviewState: "CONFIRMED", RelationshipType: "DUPLICATE_OF", Tier: 1},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil (a duplicate is not ancestry)", got)
		}
		if !hasResolvedButIneligibleParent(edges) {
			t.Error("hasResolvedButIneligibleParent = false, want true")
		}
	})

	t.Run("PROJECT_SIDECAR alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 1.0, ReviewState: "AUTO_ACCEPTED", RelationshipType: "PROJECT_SIDECAR", Tier: 1},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil", got)
		}
	})

	t.Run("a lower-confidence valid parent wins over a higher-confidence Tier-3 edge", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 0.99, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 3},
			{ID: 2, Confidence: 0.70, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 2},
		}
		got := pickWinningParent(edges)
		if got == nil {
			t.Fatal("pickWinningParent = nil, want edge 2 (the Tier-3 edge must not shadow the valid one)")
		}
		if got.ID != 2 {
			t.Errorf("winning edge id = %d, want 2", got.ID)
		}
	})

	t.Run("no edges at all is distinct from a resolved-but-ineligible edge", func(t *testing.T) {
		if hasResolvedButIneligibleParent(nil) {
			t.Error("hasResolvedButIneligibleParent(nil) = true, want false")
		}
	})
}

// fakeExiftoolOnPath puts a do-nothing "exiftool" first on PATH so a
// probe.New() built afterwards reports exiftool as available. Only for
// paths that never run it (the dry run plans from stored metadata).
func fakeExiftoolOnPath(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake exiftool: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
