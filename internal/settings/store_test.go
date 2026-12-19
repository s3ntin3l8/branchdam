package settings

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/secrets"
)

func testDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "settings_test.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func testBox(t *testing.T) *secrets.Box {
	t.Helper()
	box, err := secrets.NewBox("MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=") // 32 bytes, fixed test key
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	return box
}

func TestStoreApplyThenEffectiveReflectsOverride(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)
	base := config.Config{Immich: config.Immich{APIURL: "${IMMICH_API_URL}"}}

	store, err := NewStore(ctx, database, base, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if got := store.Effective().Immich.APIURL; got != "" {
		t.Fatalf("before Apply: Immich.APIURL = %q, want empty (unresolved ref normalized)", got)
	}

	if err := store.Apply(ctx, map[string]any{"immich.apiUrl": "http://immich.example:2283"}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := store.Effective().Immich.APIURL; got != "http://immich.example:2283" {
		t.Errorf("after Apply: Immich.APIURL = %q, want override value", got)
	}
}

func TestStoreLoadsLegacyNamingTemplateFromConfig(t *testing.T) {
	const legacy = "{camera}/{original_name}"
	base := config.Config{Ingest: config.Ingest{NamingTemplate: legacy}}
	store, err := NewStore(context.Background(), testDB(t), base, testBox(t), nil)
	if err != nil {
		t.Fatalf("boot with configured template: %v", err)
	}
	if got := store.Effective().Ingest.NamingTemplate; got != legacy {
		t.Fatalf("effective template = %q, want %q", got, legacy)
	}
}

func TestStorePreservesLegacyNamingTemplateOverride(t *testing.T) {
	const key = "ingest.namingTemplate"
	const legacy = "{camera}/{original_name}"
	ctx := context.Background()
	database := testDB(t)
	writeRawAppSetting(t, database, key, `"`+legacy+`"`)
	base := config.Config{Ingest: config.Ingest{NamingTemplate: "{yyyy}/{original_name}"}}

	store, err := NewStore(ctx, database, base, testBox(t), nil)
	if err != nil {
		t.Fatalf("boot with saved template: %v", err)
	}
	if got := store.Effective().Ingest.NamingTemplate; got != legacy {
		t.Errorf("effective template = %q, want %q", got, legacy)
	}
	if !store.IsOverridden(key) {
		t.Errorf("%s should still be marked as an override", key)
	}
}

func TestStoreApplyEmptyStringDisablesOverPopulatedBase(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)
	base := config.Config{Immich: config.Immich{APIURL: "http://from-env.example:2283"}}

	store, err := NewStore(ctx, database, base, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	if err := store.Apply(ctx, map[string]any{"immich.apiUrl": ""}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := store.Effective().Immich.APIURL; got != "" {
		t.Errorf("Immich.APIURL = %q, want empty (explicit disable must beat populated env base)", got)
	}
}

func TestStoreRevertToConfigViaUnset(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)
	base := config.Config{Immich: config.Immich{APIURL: "http://from-env.example:2283"}}

	store, err := NewStore(ctx, database, base, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Apply(ctx, map[string]any{"immich.apiUrl": "http://override.example:2283"}, nil, "tester"); err != nil {
		t.Fatalf("Apply set: %v", err)
	}
	if err := store.Apply(ctx, nil, []string{"immich.apiUrl"}, "tester"); err != nil {
		t.Fatalf("Apply unset: %v", err)
	}
	if got := store.Effective().Immich.APIURL; got != "http://from-env.example:2283" {
		t.Errorf("after revert: Immich.APIURL = %q, want base value restored", got)
	}
}

// TestStoreSurvivesRestartWithOverridePresent is the seeder-does-not-clobber
// regression the plan calls out: an override applied before a "restart"
// (a fresh NewStore against the same DB) must still be in effect after.
func TestStoreSurvivesRestartWithOverridePresent(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)
	base := config.Config{Immich: config.Immich{LibraryID: "${IMMICH_LIBRARY_ID}"}}
	box := testBox(t)

	first, err := NewStore(ctx, database, base, box, nil)
	if err != nil {
		t.Fatalf("NewStore (first boot): %v", err)
	}
	if err := first.Apply(ctx, map[string]any{"immich.libraryId": "my-library"}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	second, err := NewStore(ctx, database, base, box, nil)
	if err != nil {
		t.Fatalf("NewStore (second boot): %v", err)
	}
	if got := second.Effective().Immich.LibraryID; got != "my-library" {
		t.Errorf("after restart: Immich.LibraryID = %q, want override to survive", got)
	}
}

func TestStoreSecretRoundTripsThroughEncryption(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)
	box := testBox(t)

	store, err := NewStore(ctx, database, config.Config{}, box, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Apply(ctx, map[string]any{"immich.apiKey": "top-secret-key"}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := store.Effective().Immich.APIKey; got != "top-secret-key" {
		t.Errorf("Immich.APIKey = %q, want plaintext round-trip through Effective()", got)
	}

	rows, err := database.Reader.ListAppSettings(ctx)
	if err != nil {
		t.Fatalf("ListAppSettings: %v", err)
	}
	for _, row := range rows {
		if row.Key != "immich.apiKey" {
			continue
		}
		if row.IsSecret == 0 {
			t.Error("immich.apiKey row not marked is_secret")
		}
		if row.Value == `"top-secret-key"` {
			t.Error("app_settings.value stores the plaintext secret unencrypted")
		}
	}
}

func TestStoreApplyRejectsUnknownField(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Apply(ctx, map[string]any{"not.a.real.field": "x"}, nil, "tester"); err == nil {
		t.Error("Apply with unknown field key = nil error, want an error")
	}
}

func TestStoreApplyPartialFailureWritesNothing(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)
	store, err := NewStore(ctx, database, config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	err = store.Apply(ctx, map[string]any{
		"immich.apiUrl":    "http://immich.example:2283",
		"not.a.real.field": "x",
	}, nil, "tester")
	if err == nil {
		t.Fatal("Apply with one invalid key = nil error, want an error")
	}
	if got := store.Effective().Immich.APIURL; got != "" {
		t.Errorf("Immich.APIURL = %q, want unchanged -- a rejected batch must write nothing", got)
	}
}

// TestStoreDegradesWhenSecretKeyUnavailable pins the invalid-override
// degradation contract: a secret row that cannot be decrypted (here,
// because no key was ever configured) must not prevent the store from
// booting -- it drops back to the config/env base value for that field
// only.
func TestStoreDegradesWhenSecretKeyUnavailable(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)

	seedStore, err := NewStore(ctx, database, config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore (seed): %v", err)
	}
	if err := seedStore.Apply(ctx, map[string]any{"immich.apiKey": "top-secret-key"}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	base := config.Config{Immich: config.Immich{APIKey: "from-env-key"}}
	degraded, err := NewStore(ctx, database, base, nil /* no secret box available */, nil)
	if err != nil {
		t.Fatalf("NewStore with nil box should not fail to boot: %v", err)
	}
	if got := degraded.Effective().Immich.APIKey; got != "from-env-key" {
		t.Errorf("Immich.APIKey = %q, want fallback to config/env base value when secret key is unavailable", got)
	}
}

func TestStoreDegradesOnUndecryptableSecret(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)

	seedStore, err := NewStore(ctx, database, config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore (seed): %v", err)
	}
	if err := seedStore.Apply(ctx, map[string]any{"immich.apiKey": "top-secret-key"}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	wrongBox, err := secrets.NewBox("ZmZmZmZmZmZmZmZmZmZmZmZmZmZmZmZmZmZmZmZmZmY=")
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	base := config.Config{Immich: config.Immich{APIKey: "from-env-key"}}
	degraded, err := NewStore(ctx, database, base, wrongBox, nil)
	if err != nil {
		t.Fatalf("NewStore with wrong key should not fail to boot: %v", err)
	}
	if got := degraded.Effective().Immich.APIKey; got != "from-env-key" {
		t.Errorf("Immich.APIKey = %q, want fallback to config/env base value on decrypt failure", got)
	}
}

func TestStorePendingRestartEmptyForLiveFields(t *testing.T) {
	// immich.apiUrl is ApplyLive, so applying it must never show up in
	// PendingRestart -- see TestStorePendingRestartReportsRestartFields for
	// the ApplyRestart counterpart.
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Apply(ctx, map[string]any{"immich.apiUrl": "http://x.example:2283"}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := store.PendingRestart(); len(got) != 0 {
		t.Errorf("PendingRestart() = %v, want empty (no ApplyRestart fields registered yet)", got)
	}
}

func TestStoreSubscribeNotifiedOnApply(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	var notified *config.Config
	store.Subscribe(func(cfg *config.Config) { notified = cfg })

	if err := store.Apply(ctx, map[string]any{"immich.apiUrl": "http://x.example:2283"}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if notified == nil {
		t.Fatal("subscriber was never called")
	}
	if notified.Immich.APIURL != "http://x.example:2283" {
		t.Errorf("subscriber saw Immich.APIURL = %q, want the new value", notified.Immich.APIURL)
	}
}

func TestStorePendingRestartReportsRestartFields(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Apply(ctx, map[string]any{"workers.hashWorkers": 8}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	pending := store.PendingRestart()
	found := false
	for _, k := range pending {
		if k == "workers.hashWorkers" {
			found = true
		}
	}
	if !found {
		t.Errorf("PendingRestart() = %v, want it to include workers.hashWorkers", pending)
	}
}

func TestStoreApplyRejectsNonEditableField(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	err = store.Apply(ctx, map[string]any{"authz.groups": []string{"admins"}}, nil, "tester")
	if !errors.Is(err, ErrNotEditable) {
		t.Errorf("Apply(authz.groups) = %v, want ErrNotEditable", err)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Apply(authz.groups) = %v, want it wrapped in ErrInvalidInput", err)
	}
}

func TestStoreApplyRejectsInvalidValue(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	err = store.Apply(ctx, map[string]any{"logLevel": "verbose"}, nil, "tester")
	if !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Apply(logLevel=verbose) = %v, want ErrInvalidInput", err)
	}
}

func TestStoreIsOverridden(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if store.IsOverridden("immich.apiUrl") {
		t.Error("IsOverridden before any Apply = true, want false")
	}
	if err := store.Apply(ctx, map[string]any{"immich.apiUrl": "http://x.example:2283"}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !store.IsOverridden("immich.apiUrl") {
		t.Error("IsOverridden after Apply = false, want true")
	}
	if err := store.Apply(ctx, nil, []string{"immich.apiUrl"}, "tester"); err != nil {
		t.Fatalf("Apply unset: %v", err)
	}
	if store.IsOverridden("immich.apiUrl") {
		t.Error("IsOverridden after revert = true, want false")
	}
}

func TestStoreApplyPathRewrites(t *testing.T) {
	ctx := context.Background()
	base := config.Config{
		PathRewrites: []config.PathRewrite{
			{From: "D:\\Base", To: "/storage/base"},
		},
	}
	store, err := NewStore(ctx, testDB(t), base, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	if len(store.Effective().PathRewrites) != 1 || store.Effective().PathRewrites[0].From != "D:\\Base" {
		t.Fatalf("unexpected base PathRewrites: %+v", store.Effective().PathRewrites)
	}

	// Apply invalid (empty prefix)
	err = store.Apply(ctx, map[string]any{
		"pathRewrites": []config.PathRewrite{{From: "", To: "/storage/dest"}},
	}, nil, "tester")
	if !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Apply empty 'from' prefix = %v, want ErrInvalidInput", err)
	}

	// Apply valid override
	newRewrites := []config.PathRewrite{
		{From: "E:\\Project", To: "/storage/project"},
		{From: "/Volumes/Media", To: "/storage/media"},
	}
	if err := store.Apply(ctx, map[string]any{"pathRewrites": newRewrites}, nil, "tester"); err != nil {
		t.Fatalf("Apply pathRewrites: %v", err)
	}

	eff := store.Effective().PathRewrites
	if len(eff) != 2 || eff[0].From != "E:\\Project" || eff[1].From != "/Volumes/Media" {
		t.Errorf("Effective PathRewrites mismatch: %+v", eff)
	}
	if !store.IsOverridden("pathRewrites") {
		t.Error("IsOverridden(pathRewrites) = false, want true")
	}

	// Revert override
	if err := store.Apply(ctx, nil, []string{"pathRewrites"}, "tester"); err != nil {
		t.Fatalf("Apply unset pathRewrites: %v", err)
	}
	eff = store.Effective().PathRewrites
	if len(eff) != 1 || eff[0].From != "D:\\Base" {
		t.Errorf("after revert, Effective PathRewrites mismatch: %+v", eff)
	}
	if store.IsOverridden("pathRewrites") {
		t.Error("IsOverridden(pathRewrites) after revert = true, want false")
	}

	// Apply empty list override
	if err := store.Apply(ctx, map[string]any{"pathRewrites": []config.PathRewrite{}}, nil, "tester"); err != nil {
		t.Fatalf("Apply empty pathRewrites list: %v", err)
	}
	if len(store.Effective().PathRewrites) != 0 {
		t.Errorf("Effective PathRewrites after empty override = %+v, want empty", store.Effective().PathRewrites)
	}
	if !store.IsOverridden("pathRewrites") {
		t.Error("IsOverridden(pathRewrites) for empty list override = false, want true")
	}
}

func TestStoreApplyCameraClockOffsets(t *testing.T) {
	ctx := context.Background()
	base := config.Config{
		CameraClockOffsets: []config.CameraClockOffset{
			{Camera: "SN-BASE", OffsetSeconds: 3600},
		},
	}
	store, err := NewStore(ctx, testDB(t), base, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	if len(store.Effective().CameraClockOffsets) != 1 || store.Effective().CameraClockOffsets[0].Camera != "SN-BASE" {
		t.Fatalf("unexpected base CameraClockOffsets: %+v", store.Effective().CameraClockOffsets)
	}

	// Empty camera rejected
	err = store.Apply(ctx, map[string]any{
		"cameraClockOffsets": []config.CameraClockOffset{{Camera: "  ", OffsetSeconds: 3600}},
	}, nil, "tester")
	if err == nil {
		t.Fatal("expected error for empty camera, got nil")
	}

	// Duplicate camera rejected
	err = store.Apply(ctx, map[string]any{
		"cameraClockOffsets": []config.CameraClockOffset{
			{Camera: "X100V", OffsetSeconds: 3600},
			{Camera: "X100V", OffsetSeconds: -3600},
		},
	}, nil, "tester")
	if err == nil {
		t.Fatal("expected error for duplicate camera, got nil")
	}

	// Out-of-range offset (> 7 days) rejected
	err = store.Apply(ctx, map[string]any{
		"cameraClockOffsets": []config.CameraClockOffset{
			{Camera: "X100V", OffsetSeconds: 7*24*3600 + 1},
		},
	}, nil, "tester")
	if err == nil {
		t.Fatal("expected error for offset exceeding 7 days, got nil")
	}

	// Apply valid override (positive and negative offsets)
	newOffsets := []config.CameraClockOffset{
		{Camera: "SN-1", OffsetSeconds: 7200},
		{Camera: "Sony A7IV", OffsetSeconds: -3600},
	}
	if err := store.Apply(ctx, map[string]any{"cameraClockOffsets": newOffsets}, nil, "tester"); err != nil {
		t.Fatalf("Apply cameraClockOffsets: %v", err)
	}
	eff := store.Effective().CameraClockOffsets
	if len(eff) != 2 || eff[0].Camera != "SN-1" || eff[0].OffsetSeconds != 7200 || eff[1].Camera != "Sony A7IV" || eff[1].OffsetSeconds != -3600 {
		t.Errorf("Effective CameraClockOffsets mismatch: %+v", eff)
	}
	if !store.IsOverridden("cameraClockOffsets") {
		t.Error("IsOverridden(cameraClockOffsets) = false, want true")
	}

	// Revert override
	if err := store.Apply(ctx, nil, []string{"cameraClockOffsets"}, "tester"); err != nil {
		t.Fatalf("Apply unset cameraClockOffsets: %v", err)
	}
	eff = store.Effective().CameraClockOffsets
	if len(eff) != 1 || eff[0].Camera != "SN-BASE" {
		t.Errorf("after revert, Effective CameraClockOffsets mismatch: %+v", eff)
	}
	if store.IsOverridden("cameraClockOffsets") {
		t.Error("IsOverridden(cameraClockOffsets) after revert = true, want false")
	}
}

func TestStoreSecretsAvailable(t *testing.T) {
	ctx := context.Background()
	storeWithBox, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if !storeWithBox.SecretsAvailable() {
		t.Error("SecretsAvailable with box = false, want true")
	}

	storeWithoutBox, err := NewStore(ctx, testDB(t), config.Config{}, nil, nil)
	if err != nil {
		t.Fatalf("NewStore without box: %v", err)
	}
	if storeWithoutBox.SecretsAvailable() {
		t.Error("SecretsAvailable without box = true, want false")
	}
}

func TestStoreApplyRequiresApiKeyWhenImmichUrlChanges(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Apply(ctx, map[string]any{
		"immich.apiUrl": "https://old.example", "immich.apiKey": "k",
	}, nil, "tester"); err != nil {
		t.Fatalf("initial Apply: %v", err)
	}
	err = store.Apply(ctx, map[string]any{"immich.apiUrl": "https://evil.example"}, nil, "tester")
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("url change without key: err = %v, want ErrInvalidInput", err)
	}
	if got := store.Effective().Immich.APIURL; got != "https://old.example" {
		t.Errorf("rejected Apply still changed APIURL to %q", got)
	}
	if err := store.Apply(ctx, map[string]any{
		"immich.apiUrl": "https://new.example", "immich.apiKey": "k2",
	}, nil, "tester"); err != nil {
		t.Fatalf("url change with key: %v", err)
	}
	// Re-submitting the unchanged URL alone stays fine.
	if err := store.Apply(ctx, map[string]any{"immich.apiUrl": "https://new.example"}, nil, "tester"); err != nil {
		t.Fatalf("unchanged url: %v", err)
	}
}

func TestStoreApplyCaptureTimezones(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	bad := []map[string]any{
		{"metadata.defaultTimezone": "Mars/Olympus"},
		{"metadata.defaultTimezone": "Local"},
		{"cameraTimezones": []config.CameraTimezone{{Camera: " ", Timezone: "Europe/Berlin"}}},
		{"cameraTimezones": []config.CameraTimezone{{Camera: "A", Timezone: "Nowhere/Land"}}},
		{"cameraTimezones": []config.CameraTimezone{{Camera: "A", Timezone: "UTC"}, {Camera: "A", Timezone: "Asia/Tokyo"}}},
	}
	for _, set := range bad {
		if err := store.Apply(ctx, set, nil, "tester"); err == nil {
			t.Errorf("Apply(%v) = nil, want a validation error", set)
		}
	}
	if err := store.Apply(ctx, map[string]any{
		"metadata.defaultTimezone": "Europe/Berlin",
		"cameraTimezones":          []config.CameraTimezone{{Camera: "EOS 600D", Timezone: "Asia/Tokyo"}},
	}, nil, "tester"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	eff := store.Effective()
	if eff.Metadata.DefaultTimezone != "Europe/Berlin" || len(eff.CameraTimezones) != 1 || eff.CameraTimezones[0].Timezone != "Asia/Tokyo" {
		t.Errorf("effective = %q %+v", eff.Metadata.DefaultTimezone, eff.CameraTimezones)
	}
	// An empty default means UTC and is allowed (blanking an override).
	if err := store.Apply(ctx, map[string]any{"metadata.defaultTimezone": ""}, nil, "tester"); err != nil {
		t.Fatalf("Apply empty default: %v", err)
	}
	if store.Effective().Metadata.DefaultTimezone != "" {
		t.Error("empty default override not applied")
	}
}

func TestStoreKeepsStoredThumbnailMaxEdgeOutsideRange(t *testing.T) {
	ctx := context.Background()
	database := testDB(t)
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertAppSetting(ctx, sqlcgen.UpsertAppSettingParams{
			Key: "thumbnails.maxEdgePx", Value: "4096", UpdatedBy: "tester",
		})
		return err
	}); err != nil {
		t.Fatalf("seed override: %v", err)
	}
	store, err := NewStore(ctx, database, config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if got := store.Effective().Thumbnails.MaxEdgePx; got != 4096 {
		t.Errorf("MaxEdgePx = %d, want the stored 4096", got)
	}
}

func TestStoreApplyThumbnailMaxEdgeRange(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(ctx, testDB(t), config.Config{}, testBox(t), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for _, n := range []int{100, 255, 2049, 4096} {
		err := store.Apply(ctx, map[string]any{"thumbnails.maxEdgePx": n}, nil, "tester")
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("Apply(thumbnails.maxEdgePx=%d) = %v, want ErrInvalidInput", n, err)
		}
	}
	for _, n := range []int{0, 256, 1024, 2048} {
		if err := store.Apply(ctx, map[string]any{"thumbnails.maxEdgePx": n}, nil, "tester"); err != nil {
			t.Errorf("Apply(thumbnails.maxEdgePx=%d) = %v, want nil", n, err)
		}
	}
}

func TestStoreLegacyTrashOnDeviceDeletionPrecedence(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		cfg      bool
		override string // raw app_settings value; "" = no row
		want     bool
	}{
		{"config off, no row", false, "", false},
		{"config on, no row", true, "", true},
		{"override true beats config off", false, "true", true},
		{"override false beats config on", true, "false", false},
		{"undecodable row falls back to config", true, "\"yes\"", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database := testDB(t)
			if tc.override != "" {
				if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
					_, err := q.UpsertAppSetting(ctx, sqlcgen.UpsertAppSettingParams{
						Key: LegacyTrashOnDeviceDeletionKey, Value: tc.override, UpdatedBy: "tester",
					})
					return err
				}); err != nil {
					t.Fatalf("seed: %v", err)
				}
			}
			base := config.Config{}
			base.Agent.TrashOnDeviceDeletion = tc.cfg
			store, err := NewStore(ctx, database, base, testBox(t), nil)
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			got, err := store.LegacyTrashOnDeviceDeletion(ctx)
			if err != nil {
				t.Fatalf("LegacyTrashOnDeviceDeletion: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
