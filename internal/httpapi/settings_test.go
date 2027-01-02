package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/secrets"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/sse"
)

func settingsTestKey(t *testing.T) *secrets.Box {
	t.Helper()
	box, err := secrets.NewBox("MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=") // 32 bytes
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	return box
}

// settingsTestServer builds a Server backed by a real *settings.Store (not
// the static Deps.Config fallback every other test in this package uses),
// so the GET/PUT /api/v1/settings routes have something to operate on.
//
// adminGroups is baked into the STORE'S BASE config, not set by mutating
// srv.cfg() after construction like every other test in this package does
// -- authz.groups is non-editable, but Store.Apply's reload() rebuilds
// Effective() fresh from base on every write (Resolve(&s.base, ...)), so a
// group list applied only to the pointer srv.cfg() happened to return at
// setup time would silently evaporate after the very first successful PUT,
// and every assertion after it would actually be running under the
// permit-all empty-allowedGroups path instead of real group gating.
func settingsTestServer(t *testing.T, box *secrets.Box, adminGroups []string) *Server {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	base := config.Config{Authz: config.Authz{Groups: adminGroups}}
	store, err := settings.NewStore(context.Background(), database, base, box, nil)
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}

	// Deps.Config is unread here: with Settings set, cfgProvider wraps the
	// store, so s.cfg() resolves through Store.Effective(), never &base.
	// adminGroups must be baked into the store's base config (above), not
	// set by mutating srv.cfg() after construction -- see
	// TestSettingsGroupGatingSurvivesAWrite for why that would silently
	// reset on the next Apply.
	return New(Deps{
		Settings: store,
		DB:       database,
		Hub:      sse.New(),
		Version:  "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
}

func settingsGetJSON(body map[string]any) []byte {
	b, _ := json.Marshal(body)
	return b
}

func TestNamingTemplatePreview(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	const route = "/api/v1/settings/naming-template/preview"
	preview := func(template string) NamingTemplatePreviewOutput {
		t.Helper()
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, adminReq(http.MethodPost, route, settingsGetJSON(map[string]any{"template": template})))
		if rr.Code != http.StatusOK {
			t.Fatalf("preview status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var out NamingTemplatePreviewOutput
		if err := json.Unmarshal(rr.Body.Bytes(), &out.Body); err != nil {
			t.Fatal(err)
		}
		return out
	}

	req := adminReq(http.MethodPost, route, []byte(`{"template":"{original_name}"}`))
	req.Header.Set("X-Authentik-Groups", "dam-users")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin preview status = %d, body = %s", rr.Code, rr.Body.String())
	}

	sample := preview("{camera_make}/{hh}-{min}-{ss}_{media_type}/{stem}.{ext}").Body
	if !sample.Example || len(sample.Errors) != 0 ||
		!slices.Equal(sample.Paths, []string{"Sony/14-30-45_photo/DSC01234.ARW"}) ||
		sample.FramePath != "DJI/14-30-45_timelapse/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG" {
		t.Fatalf("unexpected example: %+v", sample)
	}
	if !slices.ContainsFunc(sample.Tokens, func(token naming.TemplateToken) bool {
		return token.Name == "camera_make" && token.Label == "Camera make" && token.Example == "Sony"
	}) {
		t.Fatalf("camera make missing from catalog: %+v", sample.Tokens)
	}

	invalid := preview("{camera}/folder").Body
	if len(invalid.Errors) != 2 || len(invalid.Paths) != 0 || invalid.FramePath != "" || !slices.Equal(invalid.Tokens, sample.Tokens) {
		t.Fatalf("unexpected invalid preview: %+v", invalid)
	}

	root := t.TempDir()
	loc := seedTestStorageLocation(t, srv, "archive", root, "TIER3_MASTER_ARCHIVE", false)
	for i := 1; i <= 6; i++ {
		seedInheritNode(t, srv.db, loc, filepath.Join(root, fmt.Sprintf("IMG%d.jpg", i)), fmt.Sprintf("uuid-%d", i))
	}
	seedInheritNode(t, srv.db, loc, filepath.Join(root, "panorama_Osmo_001_0023", "PANO_0001.DNG"), "uuid-pano")
	seedInheritNode(t, srv.db, loc, filepath.Join(root, "timelapse_PP-101_001_0275", "TIMELAPSE_0001.DNG"), "uuid-tl")

	recent := preview("{media_type}/{camera_model}/{stem}.{ext}").Body
	want := []string{
		"timelapse/unknown_camera/PP-101_001_0275/TIMELAPSE_0001.DNG",
		"panorama/unknown_camera/Osmo_001_0023/PANO_0001.DNG",
		"photo/unknown_camera/IMG6.jpg", "photo/unknown_camera/IMG5.jpg", "photo/unknown_camera/IMG4.jpg",
	}
	wantFrame := "timelapse/DJI-Pocket-3/DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG"
	if recent.Example || len(recent.Errors) != 0 || !slices.Equal(recent.Paths, want) || recent.FramePath != wantFrame {
		t.Fatalf("recent paths = %+v, want %v + frame %q", recent, want, wantFrame)
	}

	withoutMediaType := preview("{camera_model}/{stem}.{ext}").Body
	wantNoMediaType := []string{
		"unknown_camera/timelapse_PP-101_001_0275/TIMELAPSE_0001.DNG",
		"unknown_camera/panorama_Osmo_001_0023/PANO_0001.DNG",
		"unknown_camera/IMG6.jpg", "unknown_camera/IMG5.jpg", "unknown_camera/IMG4.jpg",
	}
	wantFrameNoMediaType := "DJI-Pocket-3/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG"
	if withoutMediaType.Example || len(withoutMediaType.Errors) != 0 ||
		!slices.Equal(withoutMediaType.Paths, wantNoMediaType) ||
		withoutMediaType.FramePath != wantFrameNoMediaType {
		t.Fatalf("withoutMediaType = %+v, want %v + frame %q", withoutMediaType, wantNoMediaType, wantFrameNoMediaType)
	}
}

func TestSettingsPutValidatesNamingTemplate(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	for _, tc := range []struct {
		template string
		problem  string
	}{
		{"{camera}/{original_name}", "Unknown token"},
		{"{original_name}/folder", "final segment"},
		{"/{original_name}", "start with /"},
		{"./{original_name}", "Path segments"},
		{"folder/../{stem}", "Path segments"},
	} {
		t.Run(tc.template, func(t *testing.T) {
			rr := httptest.NewRecorder()
			req := adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
				"set": map[string]any{"ingest.namingTemplate": tc.template},
			}))
			srv.Handler().ServeHTTP(rr, req)
			if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), tc.problem) {
				t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
			}
		})
	}

	for _, template := range []string{"custom/{stem}.{ext}", ""} {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
			"set": map[string]any{"ingest.namingTemplate": template},
		})))
		if rr.Code != http.StatusOK {
			t.Fatalf("valid save status = %d, body = %s", rr.Code, rr.Body.String())
		}
		field := findField(t, decodeSettingsBody(t, rr), "ingest.namingTemplate")
		if field.Value != template || field.Source != "override" {
			t.Fatalf("saved field = %+v, want override %q", field, template)
		}
	}
}

func TestSettingsGetRequiresAdmin(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	t.Run("unauthenticated forbidden", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rr.Code, http.StatusForbidden)
		}
	})

	t.Run("non-admin forbidden", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
		req.Header.Set("X-Authentik-Username", "alice")
		req.Header.Set("X-Authentik-Groups", "dam-users")
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rr.Code, http.StatusForbidden)
		}
	})

	t.Run("admin allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
		req.Header.Set("X-Authentik-Username", "bob")
		req.Header.Set("X-Authentik-Groups", "dam-admins")
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusOK, rr.Body.String())
		}
	})
}

// TestSettingsGroupGatingSurvivesAWrite pins the base-vs-effective-config
// bug class settingsTestServer's doc comment warns about: authz.groups
// lives on Store's base, but Effective() is rebuilt from base on every
// Apply. If group gating were (incorrectly) read off Effective() instead
// of the base config, a successful admin PUT earlier in the test would
// have already proven nothing -- this test performs one first, then
// re-asserts a non-admin is still forbidden afterward.
func TestSettingsGroupGatingSurvivesAWrite(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{"immich.apiUrl": "http://immich.example:2283"},
	})))
	if rr.Code != http.StatusOK {
		t.Fatalf("admin PUT status = %d, body=%s", rr.Code, rr.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "dam-users")
	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, req)
	if rr2.Code != http.StatusForbidden {
		t.Errorf("non-admin GET after a prior write: status = %d, want %d", rr2.Code, http.StatusForbidden)
	}
}

func adminReq(method, path string, body []byte) *http.Request {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.Header.Set("X-Authentik-Username", "admin")
	r.Header.Set("X-Authentik-Groups", "dam-admins")
	return r
}

type settingsFieldsBody struct {
	Fields           []SettingsFieldDTO `json:"fields"`
	PendingRestart   []string           `json:"pendingRestart"`
	SecretsAvailable bool               `json:"secretsAvailable"`
}

func decodeSettingsBody(t *testing.T, rr *httptest.ResponseRecorder) settingsFieldsBody {
	t.Helper()
	var body settingsFieldsBody
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response body: %v (body=%s)", err, rr.Body.String())
	}
	return body
}

func findField(t *testing.T, body settingsFieldsBody, key string) SettingsFieldDTO {
	t.Helper()
	for _, f := range body.Fields {
		if f.Key == key {
			return f
		}
	}
	t.Fatalf("field %q not found in response", key)
	return SettingsFieldDTO{}
}

func TestSettingsGetListsRegisteredFields(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/settings", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rr.Code, rr.Body.String())
	}
	body := decodeSettingsBody(t, rr)

	f := findField(t, body, "immich.apiUrl")
	if f.Source != "config" {
		t.Errorf("immich.apiUrl.Source = %q, want %q before any override", f.Source, "config")
	}
	if !f.Editable {
		t.Error("immich.apiUrl.Editable = false, want true")
	}

	groups := findField(t, body, "authz.groups")
	if groups.Editable {
		t.Error("authz.groups.Editable = true, want false")
	}
	if groups.ReadOnlyReason == "" {
		t.Error("authz.groups.ReadOnlyReason is empty, want an explanation")
	}

	if body.PendingRestart == nil || len(body.PendingRestart) != 0 {
		t.Errorf("PendingRestart = %v, want non-nil empty slice []", body.PendingRestart)
	}

	if !body.SecretsAvailable {
		t.Error("SecretsAvailable = false, want true (test server has a key configured)")
	}
}

func TestSettingsPutThenGetReflectsOverride(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	putBody := settingsGetJSON(map[string]any{
		"set": map[string]any{"immich.apiUrl": "http://immich.example:2283"},
	})
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", putBody))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body=%s", rr.Code, rr.Body.String())
	}
	putResponse := decodeSettingsBody(t, rr)
	f := findField(t, putResponse, "immich.apiUrl")
	if f.Source != "override" {
		t.Errorf("immich.apiUrl.Source after PUT = %q, want %q", f.Source, "override")
	}
	if f.Value != "http://immich.example:2283" {
		t.Errorf("immich.apiUrl.Value after PUT = %v, want the new value", f.Value)
	}

	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, adminReq(http.MethodGet, "/api/v1/settings", nil))
	getResponse := decodeSettingsBody(t, rr2)
	f2 := findField(t, getResponse, "immich.apiUrl")
	if f2.Source != "override" || f2.Value != "http://immich.example:2283" {
		t.Errorf("GET after PUT: field = %+v, want override with the new value", f2)
	}
}

func TestSettingsPutUnsetReverts(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{"immich.apiUrl": "http://immich.example:2283"},
	})))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT set status = %d, body=%s", rr.Code, rr.Body.String())
	}

	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"unset": []string{"immich.apiUrl"},
	})))
	if rr2.Code != http.StatusOK {
		t.Fatalf("PUT unset status = %d, body=%s", rr2.Code, rr2.Body.String())
	}
	body := decodeSettingsBody(t, rr2)
	f := findField(t, body, "immich.apiUrl")
	if f.Source != "config" {
		t.Errorf("immich.apiUrl.Source after revert = %q, want %q", f.Source, "config")
	}
}

func TestSettingsPutSecretNeverReturnsValue(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{"immich.apiKey": "top-secret-key"},
	})))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body=%s", rr.Code, rr.Body.String())
	}
	if bytes.Contains(rr.Body.Bytes(), []byte("top-secret-key")) {
		t.Fatal("PUT response body contains the plaintext secret value")
	}
	body := decodeSettingsBody(t, rr)
	f := findField(t, body, "immich.apiKey")
	if !f.HasValue {
		t.Error("immich.apiKey.HasValue = false, want true after setting it")
	}
	if f.Value != nil {
		t.Errorf("immich.apiKey.Value = %v, want omitted/nil for a secret field", f.Value)
	}

	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, adminReq(http.MethodGet, "/api/v1/settings", nil))
	if bytes.Contains(rr2.Body.Bytes(), []byte("top-secret-key")) {
		t.Fatal("GET response body contains the plaintext secret value")
	}
}

func TestSettingsPutRejectsNonEditableField(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{"authz.groups": []string{"other-group"}},
	})))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusUnprocessableEntity, rr.Body.String())
	}
}

func TestSettingsPutRejectsInvalidValue(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{"logLevel": "verbose"},
	})))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusUnprocessableEntity, rr.Body.String())
	}
}

func TestSettingsPutSecretWithoutKeyReturns422(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, nil, []string{"dam-admins"}) // no secret box configured

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{"immich.apiKey": "top-secret-key"},
	})))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d, body=%s", rr.Code, http.StatusUnprocessableEntity, rr.Body.String())
	}
	// Pins that the handler surfaces the actionable secrets.ErrUnavailable
	// message, not just settings.ErrInvalidInput's generic wrapper text --
	// the two branches are easy to check in the wrong order since Apply
	// wraps ErrUnavailable inside ErrInvalidInput.
	if !bytes.Contains(rr.Body.Bytes(), []byte("BRANCHDAM_SECRET_KEY")) {
		t.Errorf("body = %s, want it to mention BRANCHDAM_SECRET_KEY", rr.Body.String())
	}
}

func TestSettingsIntFieldAcceptsJSONNumber(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})

	// Marshaled through encoding/json, workers.hashWorkers arrives as a
	// JSON number (float64 once decoded into map[string]any) exactly like
	// a real browser request -- this is normalizeSettingValue's job to
	// convert back to int before it ever reaches internal/settings.
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{"workers.hashWorkers": 8},
	})))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rr.Code, rr.Body.String())
	}
	body := decodeSettingsBody(t, rr)
	f := findField(t, body, "workers.hashWorkers")
	if f.Value != float64(8) {
		t.Errorf("workers.hashWorkers.Value = %v (%T), want 8", f.Value, f.Value)
	}
	if !f.PendingRestart {
		t.Error("workers.hashWorkers.PendingRestart = false, want true (ApplyRestart field)")
	}
	found := false
	for _, k := range body.PendingRestart {
		if k == "workers.hashWorkers" {
			found = true
		}
	}
	if !found {
		t.Errorf("PendingRestart list = %v, want it to include workers.hashWorkers", body.PendingRestart)
	}
}

func TestSettingsPutBroadcastsOnSuccess(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	nudged, unsubscribe := srv.hub.Subscribe()
	defer unsubscribe()

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{"immich.apiUrl": "http://immich.example:2283"},
	})))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rr.Code, rr.Body.String())
	}

	select {
	case <-nudged:
	default:
		t.Error("hub was not nudged after a successful PUT")
	}
}

// TestSettingsConcurrentGetAndPut is the race-detector proof the atomic
// s.cfgProvider/Store.effective refactor exists for: concurrent GETs
// reading s.cfg() must never race with a concurrent PUT rebuilding
// Effective() underneath them. Run with -race.
func TestSettingsConcurrentGetAndPut(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	handler := srv.Handler()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/settings", nil))
			if rr.Code != http.StatusOK {
				t.Errorf("concurrent GET status = %d", rr.Code)
			}
		}
	}()

	// Deliberately re-applies the same value on every iteration: Store.Apply
	// has no unchanged-value short-circuit, so each PUT still writes and
	// republishes Effective(), which is what this test needs to race against
	// the concurrent GETs above. If Apply ever grows such a short-circuit,
	// this loop stops exercising the writer path and needs revisiting.
	for i := 0; i < 50; i++ {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
			"set": map[string]any{"immich.apiUrl": "http://immich.example:2283"},
		})))
		if rr.Code != http.StatusOK {
			t.Errorf("concurrent PUT status = %d, body=%s", rr.Code, rr.Body.String())
		}
	}
	<-done
}

func TestSettingsPutPathRewrites(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	handler := srv.Handler()

	// 1. PUT valid path rewrites
	putBody := map[string]any{
		"set": map[string]any{
			"pathRewrites": []map[string]string{
				{"from": "Z:\\Footage", "to": "/storage/footage"},
				{"from": "/Volumes/Studio", "to": "/storage/studio"},
			},
		},
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(putBody)))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/settings with pathRewrites status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// 2. Check GET /api/v1/settings returns correct wire JSON shape (lowercase "from" / "to")
	rrSettings := httptest.NewRecorder()
	handler.ServeHTTP(rrSettings, adminReq(http.MethodGet, "/api/v1/settings", nil))
	if rrSettings.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings status = %d", rrSettings.Code)
	}
	var settingsOut struct {
		Fields []struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
		} `json:"fields"`
	}
	if err := json.NewDecoder(rrSettings.Body).Decode(&settingsOut); err != nil {
		t.Fatalf("decode settings output: %v", err)
	}
	var foundPathRewrites any
	for _, f := range settingsOut.Fields {
		if f.Key == "pathRewrites" {
			foundPathRewrites = f.Value
			break
		}
	}
	if foundPathRewrites == nil {
		t.Fatal("pathRewrites field not found in GET /api/v1/settings response")
	}
	// Re-marshal and verify exact keys
	b, _ := json.Marshal(foundPathRewrites)
	if !strings.Contains(string(b), `"from":"Z:\\Footage"`) || !strings.Contains(string(b), `"to":"/storage/footage"`) {
		t.Errorf("GET /api/v1/settings pathRewrites value wire format mismatch: %s", string(b))
	}

	// 3. Check GET /api/v1/config/path-rewrites reflects new rules
	rrGet := httptest.NewRecorder()
	handler.ServeHTTP(rrGet, adminReq(http.MethodGet, "/api/v1/config/path-rewrites", nil))
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/config/path-rewrites status = %d", rrGet.Code)
	}
	var rewrites []PathRewriteDTO
	if err := json.NewDecoder(rrGet.Body).Decode(&rewrites); err != nil {
		t.Fatalf("decode path rewrites: %v", err)
	}
	if len(rewrites) != 2 || rewrites[0].From != "Z:\\Footage" || rewrites[1].To != "/storage/studio" {
		t.Errorf("unexpected path rewrites DTO: %+v", rewrites)
	}

	// 4. PUT invalid path rewrites (empty 'to')
	badPutBody := map[string]any{
		"set": map[string]any{
			"pathRewrites": []map[string]string{
				{"from": "Z:\\Footage", "to": ""},
			},
		},
	}
	rrBad := httptest.NewRecorder()
	handler.ServeHTTP(rrBad, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(badPutBody)))
	if rrBad.Code != http.StatusUnprocessableEntity {
		t.Errorf("PUT invalid pathRewrites status = %d, want %d", rrBad.Code, http.StatusUnprocessableEntity)
	}

	// 5. PUT non-array pathRewrites
	badShapeBody := map[string]any{
		"set": map[string]any{
			"pathRewrites": "not-an-array",
		},
	}
	rrShape := httptest.NewRecorder()
	handler.ServeHTTP(rrShape, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(badShapeBody)))
	if rrShape.Code != http.StatusUnprocessableEntity {
		t.Errorf("PUT non-array pathRewrites status = %d, want %d", rrShape.Code, http.StatusUnprocessableEntity)
	}

	// 6. PUT array with non-object item
	badItemBody := map[string]any{
		"set": map[string]any{
			"pathRewrites": []any{"not-an-object"},
		},
	}
	rrItem := httptest.NewRecorder()
	handler.ServeHTTP(rrItem, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(badItemBody)))
	if rrItem.Code != http.StatusUnprocessableEntity {
		t.Errorf("PUT pathRewrites with non-object item status = %d, want %d", rrItem.Code, http.StatusUnprocessableEntity)
	}

	// 7. PUT array with non-string 'from'
	badTypeBody := map[string]any{
		"set": map[string]any{
			"pathRewrites": []map[string]any{
				{"from": 12345, "to": "/storage/footage"},
			},
		},
	}
	rrType := httptest.NewRecorder()
	handler.ServeHTTP(rrType, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(badTypeBody)))
	if rrType.Code != http.StatusUnprocessableEntity {
		t.Errorf("PUT pathRewrites with non-string 'from' status = %d, want %d", rrType.Code, http.StatusUnprocessableEntity)
	}
}

func TestSettingsPutCameraClockOffsets(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), nil)
	handler := srv.Handler()

	// 1. PUT valid cameraClockOffsets
	body := map[string]any{
		"set": map[string]any{
			"cameraClockOffsets": []map[string]any{
				{"camera": "SN-123", "offsetSeconds": 7200},
				{"camera": "X100V", "offsetSeconds": -3600},
			},
		},
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(body)))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/settings with cameraClockOffsets status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// 2. GET /api/v1/settings returns cameraClockOffsets with live applyMode
	rrGet := httptest.NewRecorder()
	handler.ServeHTTP(rrGet, adminReq(http.MethodGet, "/api/v1/settings", nil))
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings status = %d", rrGet.Code)
	}
	var out struct {
		Fields []struct {
			Key       string `json:"key"`
			Value     any    `json:"value"`
			ApplyMode string `json:"applyMode"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal GET response: %v", err)
	}
	foundIdx := -1
	for i := range out.Fields {
		if out.Fields[i].Key == "cameraClockOffsets" {
			foundIdx = i
			break
		}
	}
	if foundIdx < 0 {
		t.Fatal("cameraClockOffsets field not found in GET /api/v1/settings response")
	}
	found := out.Fields[foundIdx]
	if found.ApplyMode != "live" {
		t.Errorf("cameraClockOffsets applyMode = %q, want live", found.ApplyMode)
	}
	b, _ := json.Marshal(found.Value)
	if string(b) != `[{"camera":"SN-123","offsetSeconds":7200},{"camera":"X100V","offsetSeconds":-3600}]` {
		t.Errorf("GET /api/v1/settings cameraClockOffsets value mismatch: %s", string(b))
	}

	// 3. Invalid inputs return 422
	invalidCases := []struct {
		name string
		val  any
	}{
		{"empty camera", []map[string]any{{"camera": "", "offsetSeconds": 3600}}},
		{"duplicate camera", []map[string]any{{"camera": "X100V", "offsetSeconds": 3600}, {"camera": "X100V", "offsetSeconds": 7200}}},
		{"non-integer offset", []map[string]any{{"camera": "X100V", "offsetSeconds": 1.5}}},
		{"string offset", []map[string]any{{"camera": "X100V", "offsetSeconds": "3600"}}},
		{"non-array", "not-an-array"},
	}
	for _, tc := range invalidCases {
		rrBad := httptest.NewRecorder()
		handler.ServeHTTP(rrBad, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
			"set": map[string]any{"cameraClockOffsets": tc.val},
		})))
		if rrBad.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want %d", tc.name, rrBad.Code, http.StatusUnprocessableEntity)
		}
	}
}

func TestMapCSPDynamicHeader(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), nil)
	handler := srv.Handler()

	getCSP := func() string {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return rr.Header().Get("Content-Security-Policy")
	}

	// 1. Enable map with OSM tile URL.
	rrInit := httptest.NewRecorder()
	handler.ServeHTTP(rrInit, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{
			"map.enabled": true,
			"map.tileUrl": "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
		},
	})))
	if rrInit.Code != http.StatusOK {
		t.Fatalf("PUT map init status = %d, body = %s", rrInit.Code, rrInit.Body.String())
	}
	csp := getCSP()
	if !strings.Contains(csp, "img-src 'self' data: blob: https://tile.openstreetmap.org;") {
		t.Fatalf("enabled CSP = %q, want OSM tile origin in img-src", csp)
	}

	// 2. Changing tileUrl updates CSP img-src immediately.
	rrPut := httptest.NewRecorder()
	handler.ServeHTTP(rrPut, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{
			"map.tileUrl": "https://tiles.example.com:8443/osm/{z}/{x}/{y}.png",
		},
	})))
	if rrPut.Code != http.StatusOK {
		t.Fatalf("PUT map.tileUrl status = %d, body = %s", rrPut.Code, rrPut.Body.String())
	}
	csp = getCSP()
	if !strings.Contains(csp, "img-src 'self' data: blob: https://tiles.example.com:8443;") {
		t.Fatalf("updated CSP = %q, want custom tile origin", csp)
	}
	if strings.Contains(csp, "tile.openstreetmap.org") {
		t.Fatalf("updated CSP = %q, still contains old OSM origin", csp)
	}

	// 3. Disabling map removes the tile origin from CSP img-src.
	rrDisable := httptest.NewRecorder()
	handler.ServeHTTP(rrDisable, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
		"set": map[string]any{
			"map.enabled": false,
		},
	})))
	if rrDisable.Code != http.StatusOK {
		t.Fatalf("PUT map.enabled=false status = %d, body = %s", rrDisable.Code, rrDisable.Body.String())
	}
	csp = getCSP()
	if !strings.Contains(csp, "img-src 'self' data: blob:;") {
		t.Fatalf("disabled CSP = %q, want bare img-src without tile origin", csp)
	}
	if strings.Contains(csp, "tiles.example.com") {
		t.Fatalf("disabled CSP = %q, unexpectedly contains tile origin", csp)
	}

	// 4. Invalid tileUrl (http://, missing placeholder, or unsupported placeholder) is rejected.
	for _, badURL := range []string{
		"http://tile.openstreetmap.org/{z}/{x}/{y}.png",
		"https://tile.openstreetmap.org/{z}/{x}.png",
		"https://tile.openstreetmap.org/{z}/{x}/{y}/{r}.png",
		"https://tile.openstreetmap.org/{s}/{z}/{x}/{y}.png",
		"https://{z}.tile.openstreetmap.org/{z}/{x}/{y}.png",
	} {
		rrBad := httptest.NewRecorder()
		handler.ServeHTTP(rrBad, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
			"set": map[string]any{"map.tileUrl": badURL},
		})))
		if rrBad.Code != http.StatusUnprocessableEntity {
			t.Errorf("PUT invalid map.tileUrl %q status = %d, want 422", badURL, rrBad.Code)
		}
	}
}

func TestMapCSPSubdomainAndDarkTiles(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), nil)
	handler := srv.Handler()

	put := func(set map[string]any) int {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{"set": set})))
		return rr.Code
	}
	getCSP := func() string {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return rr.Header().Get("Content-Security-Policy")
	}

	if code := put(map[string]any{
		"map.enabled": true,
		"map.tileUrl": "https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}.png",
	}); code != http.StatusOK {
		t.Fatalf("PUT {s} map.tileUrl status = %d, want 200", code)
	}
	want := "img-src 'self' data: blob: https://a.basemaps.cartocdn.com https://b.basemaps.cartocdn.com " +
		"https://c.basemaps.cartocdn.com https://d.basemaps.cartocdn.com;"
	if csp := getCSP(); !strings.Contains(csp, want) {
		t.Fatalf("CSP = %q, want %q", csp, want)
	}

	// The dark URL's origins are added; an origin both share appears once.
	if code := put(map[string]any{
		"map.tileUrlDark": "https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}.png",
	}); code != http.StatusOK {
		t.Fatalf("PUT map.tileUrlDark status = %d, want 200", code)
	}
	if csp := getCSP(); !strings.Contains(csp, want) {
		t.Fatalf("CSP with shared dark origin = %q, want %q", csp, want)
	}

	if code := put(map[string]any{"map.tileUrlDark": "https://tiles.example.com/dark/{z}/{x}/{y}.png"}); code != http.StatusOK {
		t.Fatalf("PUT map.tileUrlDark status = %d, want 200", code)
	}
	if csp := getCSP(); !strings.Contains(csp, "https://d.basemaps.cartocdn.com https://tiles.example.com;") {
		t.Fatalf("CSP = %q, want both tile hosts", csp)
	}

	// Clearing the dark URL drops its origin; an invalid one is rejected.
	if code := put(map[string]any{"map.tileUrlDark": ""}); code != http.StatusOK {
		t.Fatalf("PUT empty map.tileUrlDark status = %d, want 200", code)
	}
	if csp := getCSP(); strings.Contains(csp, "tiles.example.com") {
		t.Fatalf("CSP = %q, still names the cleared dark origin", csp)
	}
	if code := put(map[string]any{"map.tileUrlDark": "http://tiles.example.com/{z}/{x}/{y}.png"}); code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT http map.tileUrlDark status = %d, want 422", code)
	}
}

func TestMapVectorRendererConfigAndCSP(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), nil)
	handler := srv.Handler()

	put := func(set map[string]any) int {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{"set": set})))
		return rr.Code
	}
	getCSP := func() string {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return rr.Header().Get("Content-Security-Policy")
	}
	getMap := func() MapConfigDTO {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/config", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/config status = %d", rr.Code)
		}
		var body struct {
			Map MapConfigDTO `json:"map"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Map
	}

	if code := put(map[string]any{"map.enabled": true, "map.tileUrl": "https://tile.openstreetmap.org/{z}/{x}/{y}.png"}); code != http.StatusOK {
		t.Fatalf("PUT map status = %d", code)
	}

	// raster (default): the policy is exactly what it was before the vector renderer existed.
	const rasterCSP = "default-src 'self'; " +
		"img-src 'self' data: blob: https://tile.openstreetmap.org; " +
		"style-src 'self' 'unsafe-inline'; " +
		"font-src 'self'; " +
		"connect-src 'self'; " +
		"frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"
	if csp := getCSP(); csp != rasterCSP {
		t.Fatalf("raster CSP = %q, want %q", csp, rasterCSP)
	}
	if m := getMap(); m.Renderer != "raster" {
		t.Fatalf("default map config = %+v", m)
	}

	if code := put(map[string]any{
		"map.renderer": "vector",
		"map.styleUrl": "https://tiles.openfreemap.org/styles/liberty",
	}); code != http.StatusOK {
		t.Fatalf("PUT map.renderer=vector status = %d", code)
	}
	if m := getMap(); m.Renderer != "vector" || m.StyleURL != "https://tiles.openfreemap.org/styles/liberty" {
		t.Fatalf("vector map config = %+v", m)
	}
	csp := getCSP()
	for _, want := range []string{
		"img-src 'self' data: blob: https://tile.openstreetmap.org https://tiles.openfreemap.org;",
		"connect-src 'self' https://tiles.openfreemap.org;",
		"worker-src 'self' blob:;",
		"child-src 'self' blob:;",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("vector CSP = %q, missing %q", csp, want)
		}
	}
	if strings.Contains(csp, "*") {
		t.Errorf("vector CSP = %q contains a wildcard", csp)
	}

	// Disabling the map drops every vector addition.
	if code := put(map[string]any{"map.enabled": false}); code != http.StatusOK {
		t.Fatalf("PUT map.enabled=false status = %d", code)
	}
	if csp := getCSP(); strings.Contains(csp, "openfreemap") || strings.Contains(csp, "worker-src") {
		t.Errorf("disabled-map CSP = %q still carries vector additions", csp)
	}

	if code := put(map[string]any{"map.renderer": "foo"}); code != http.StatusUnprocessableEntity {
		t.Errorf("PUT map.renderer=foo status = %d, want 422", code)
	}
	if code := put(map[string]any{"map.styleUrl": "http://tiles.openfreemap.org/styles/liberty"}); code != http.StatusUnprocessableEntity {
		t.Errorf("PUT http map.styleUrl status = %d, want 422", code)
	}
}

func TestMapTerrainCSP(t *testing.T) {
	t.Parallel()
	const terrain = "https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{z}/{x}/{y}.png"
	srv := settingsTestServer(t, settingsTestKey(t), nil)
	handler := srv.Handler()
	put := func(set map[string]any) {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{"set": set})))
		if rr.Code != http.StatusOK {
			t.Fatalf("PUT %v status = %d: %s", set, rr.Code, rr.Body.String())
		}
	}
	csp := func() string {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return rr.Header().Get("Content-Security-Policy")
	}
	const origin = "https://s3.amazonaws.com"

	// Raster renderer: a terrain URL changes nothing.
	put(map[string]any{"map.enabled": true, "map.tileUrl": "https://tile.openstreetmap.org/{z}/{x}/{y}.png", "map.terrainUrl": terrain})
	rasterCSP := csp()
	if strings.Contains(rasterCSP, origin) {
		t.Errorf("raster CSP = %q names the terrain origin", rasterCSP)
	}

	// Vector renderer without a terrain URL: only the style origin is added.
	put(map[string]any{"map.renderer": "vector", "map.styleUrl": "https://tiles.openfreemap.org/styles/liberty", "map.terrainUrl": ""})
	noTerrain := csp()
	if strings.Contains(noTerrain, origin) {
		t.Errorf("vector CSP without terrain = %q names the terrain origin", noTerrain)
	}

	// Vector renderer with a terrain URL: the origin joins connect-src and img-src.
	put(map[string]any{"map.terrainUrl": terrain})
	withTerrain := csp()
	for _, want := range []string{
		"img-src 'self' data: blob: https://tile.openstreetmap.org https://tiles.openfreemap.org " + origin + ";",
		"connect-src 'self' https://tiles.openfreemap.org " + origin + ";",
	} {
		if !strings.Contains(withTerrain, want) {
			t.Errorf("terrain CSP = %q, missing %q", withTerrain, want)
		}
	}
	if strings.Contains(withTerrain, "*") {
		t.Errorf("terrain CSP = %q contains a wildcard", withTerrain)
	}

	// Switching back to raster restores the terrain-free policy.
	put(map[string]any{"map.renderer": "raster"})
	if got := csp(); got != rasterCSP {
		t.Errorf("raster CSP after vector = %q, want %q", got, rasterCSP)
	}
	// A map that is off drops the terrain origin too.
	put(map[string]any{"map.renderer": "vector", "map.enabled": false})
	if got := csp(); strings.Contains(got, origin) {
		t.Errorf("disabled-map CSP = %q names the terrain origin", got)
	}
}

func TestMapThreeDRoundTrip(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), nil)
	handler := srv.Handler()

	putThreeD := func(v any) int {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
			"set": map[string]any{"map.threeD": v},
		})))
		return rr.Code
	}
	settingValue := func() any {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/settings", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/settings status = %d", rr.Code)
		}
		var out struct {
			Fields []struct {
				Key       string `json:"key"`
				Value     any    `json:"value"`
				ApplyMode string `json:"applyMode"`
			} `json:"fields"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		for _, f := range out.Fields {
			if f.Key == "map.threeD" {
				if f.ApplyMode != "live" {
					t.Errorf("map.threeD applyMode = %q, want live", f.ApplyMode)
				}
				return f.Value
			}
		}
		t.Fatal("map.threeD missing from GET /api/v1/settings")
		return nil
	}
	configThreeD := func() bool {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/config", nil))
		var body struct {
			Map MapConfigDTO `json:"map"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Map.ThreeD
	}

	// The test server starts from a zero config; the true default is covered in the config package.
	if code := putThreeD(true); code != http.StatusOK {
		t.Fatalf("PUT map.threeD=true status = %d", code)
	}
	if v := settingValue(); v != true {
		t.Fatalf("map.threeD after PUT true = %v", v)
	}
	if !configThreeD() {
		t.Fatal("/api/v1/config map.threeD = false after PUT true")
	}
	if code := putThreeD(false); code != http.StatusOK {
		t.Fatalf("PUT map.threeD=false status = %d", code)
	}
	if v := settingValue(); v != false {
		t.Errorf("map.threeD after PUT false = %v", v)
	}
	if configThreeD() {
		t.Error("/api/v1/config map.threeD = true after PUT false")
	}
	if code := putThreeD(true); code != http.StatusOK {
		t.Fatalf("PUT map.threeD=true status = %d", code)
	}
	if !configThreeD() {
		t.Error("/api/v1/config map.threeD = false after PUT true")
	}
	if code := putThreeD("yes"); code != http.StatusUnprocessableEntity {
		t.Errorf("PUT map.threeD=\"yes\" status = %d, want 422", code)
	}
}

func TestMapboxRendererConfigAndCSP(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), nil)
	handler := srv.Handler()
	put := func(set map[string]any) int {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{"set": set})))
		return rr.Code
	}
	csp := func() string {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return rr.Header().Get("Content-Security-Policy")
	}
	getMap := func() MapConfigDTO {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/config", nil))
		var body struct {
			Map MapConfigDTO `json:"map"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Map
	}
	mapbox := []string{"https://api.mapbox.com", "https://events.mapbox.com"}

	if code := put(map[string]any{"map.enabled": true, "map.tileUrl": "https://tile.openstreetmap.org/{z}/{x}/{y}.png"}); code != http.StatusOK {
		t.Fatalf("PUT map status = %d", code)
	}
	if m := getMap(); m.MapboxToken != "" {
		t.Errorf("default mapbox config = %+v", m)
	}
	// raster and vector never name a Mapbox origin.
	for _, renderer := range []string{"raster", "vector"} {
		if code := put(map[string]any{"map.renderer": renderer, "map.mapboxToken": "pk.abc"}); code != http.StatusOK {
			t.Fatalf("PUT renderer=%s status = %d", renderer, code)
		}
		for _, o := range mapbox {
			if strings.Contains(csp(), o) {
				t.Errorf("%s CSP names %s: %q", renderer, o, csp())
			}
		}
	}

	if code := put(map[string]any{"map.renderer": "mapbox", "map.mapboxStyleUrl": "mapbox://styles/mapbox/light-v11"}); code != http.StatusOK {
		t.Fatalf("PUT renderer=mapbox status = %d", code)
	}
	m := getMap()
	if m.Renderer != "mapbox" || m.MapboxToken != "pk.abc" || m.MapboxStyleURL != "mapbox://styles/mapbox/light-v11" {
		t.Errorf("mapbox map config = %+v", m)
	}
	got := csp()
	for _, want := range []string{
		"img-src 'self' data: blob: https://tile.openstreetmap.org https://api.mapbox.com;",
		"connect-src 'self' https://api.mapbox.com https://events.mapbox.com;",
		"worker-src 'self' blob:;",
		"child-src 'self' blob:;",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("mapbox CSP = %q, missing %q", got, want)
		}
	}
	if strings.Contains(got, "openfreemap") || strings.Contains(got, "amazonaws") || strings.Contains(got, "*") {
		t.Errorf("mapbox CSP = %q names a MapLibre origin or a wildcard", got)
	}

	// A disabled map drops the Mapbox origins.
	if code := put(map[string]any{"map.enabled": false}); code != http.StatusOK {
		t.Fatal(code)
	}
	if got := csp(); strings.Contains(got, "mapbox") {
		t.Errorf("disabled-map CSP = %q names Mapbox", got)
	}

	if code := put(map[string]any{"map.mapboxToken": "sk.abc"}); code != http.StatusUnprocessableEntity {
		t.Errorf("PUT sk. token status = %d, want 422", code)
	}
	if code := put(map[string]any{"map.mapboxStyleUrl": "https://example.com/style.json"}); code != http.StatusUnprocessableEntity {
		t.Errorf("PUT https style status = %d, want 422", code)
	}
}

func TestMapAttributionValidation(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), nil)
	handler := srv.Handler()

	put := func(val string) int {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{
			"set": map[string]any{"map.attribution": val},
		})))
		return rr.Code
	}

	for _, bad := range []string{
		`<img src=x onerror=alert(1)>`,
		`<script>alert(1)</script>`,
		`a < b`,
		`a > b`,
	} {
		if code := put(bad); code != http.StatusUnprocessableEntity {
			t.Errorf("PUT map.attribution %q status = %d, want 422", bad, code)
		}
	}

	for _, good := range []string{
		"© OpenStreetMap contributors",
		"Map data © OpenStreetMap contributors, SRTM | Map style © OpenTopoMap (CC-BY-SA)",
		"",
	} {
		if code := put(good); code != http.StatusOK {
			t.Errorf("PUT map.attribution %q status = %d, want 200", good, code)
		}
	}
}
