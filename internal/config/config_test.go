package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	return path
}

func TestLoadTranscribeSpeechFilter(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		want bool
	}{
		{yaml: "transcribe: {enabled: false}", want: true},
		{yaml: "transcribe: {speechFilter: false}", want: false},
	} {
		cfg, err := Load(writeConfig(t, tc.yaml))
		if err != nil || cfg.Transcribe.SpeechFilter != tc.want {
			t.Errorf("Load(%q): SpeechFilter = %t, %v; want %t", tc.yaml, cfg.Transcribe.SpeechFilter, err, tc.want)
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	path := writeConfig(t, "listenAddr: \":9090\"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != ":9090" {
		t.Errorf("ListenAddr = %q, want :9090", cfg.ListenAddr)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel default = %q, want info (unset field should keep default)", cfg.LogLevel)
	}
	if cfg.Database.Path != "/data/branchdam.db" {
		t.Errorf("Database.Path default = %q, want /data/branchdam.db", cfg.Database.Path)
	}
	if cfg.Workers.FullHashPolicy != "tier3_and_collision" {
		t.Errorf("Workers.FullHashPolicy default = %q, want tier3_and_collision", cfg.Workers.FullHashPolicy)
	}
	if !cfg.Thumbnails.Enabled {
		t.Error("Thumbnails.Enabled default = false, want true")
	}
	if cfg.Thumbnails.CacheDir != "/data/thumbs" {
		t.Errorf("Thumbnails.CacheDir default = %q, want /data/thumbs", cfg.Thumbnails.CacheDir)
	}
	if !cfg.Metadata.AutoInherit {
		t.Error("Metadata.AutoInherit default = false, want true")
	}
	if !cfg.Immich.AutoExport {
		t.Error("Immich.AutoExport default = false, want true")
	}
	if cfg.MCP.Enabled {
		t.Error("MCP.Enabled default = true, want false")
	}
	if cfg.SmartSearch.FrameIntervalSec != 5 || cfg.SmartSearch.MaxFramesPerClip != 360 {
		t.Errorf("SmartSearch sampling default = %d s, cap %d; want 5 s, cap 360",
			cfg.SmartSearch.FrameIntervalSec, cfg.SmartSearch.MaxFramesPerClip)
	}
	if cfg.Faces.FrameIntervalSec != 3 || cfg.Faces.MaxFramesPerClip != 200 {
		t.Errorf("Faces sampling default = %d s, cap %d; want 3 s, cap 200",
			cfg.Faces.FrameIntervalSec, cfg.Faces.MaxFramesPerClip)
	}
}

func TestLoadImmichAutoExportDisabled(t *testing.T) {
	path := writeConfig(t, "immich:\n  autoExport: false\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Immich.AutoExport {
		t.Error("Immich.AutoExport = true, want false")
	}
}

func TestLoadMCPEnabled(t *testing.T) {
	path := writeConfig(t, "mcp:\n  enabled: true\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.MCP.Enabled {
		t.Error("MCP.Enabled = false, want true")
	}
}

func TestLoadMCPOAuth(t *testing.T) {
	path := writeConfig(t, `
mcp:
  enabled: true
  oauth:
    issuer: https://auth.example.com/application/o/branchdam/
    audience: https://dam.example.com/mcp
    scopeClaims:
      groups:
        dam-mcp-read: [mcp:read]
        dam-mcp-review: [mcp:review]
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.MCP.OAuthConfigured() {
		t.Fatal("OAuthConfigured = false")
	}
	if cfg.MCP.OAuth.Audience != "https://dam.example.com/mcp" {
		t.Errorf("audience = %q", cfg.MCP.OAuth.Audience)
	}
	got := cfg.MCP.OAuth.ScopeClaims["groups"]["dam-mcp-review"]
	if len(got) != 1 || got[0] != "mcp:review" {
		t.Errorf("scopeClaims = %#v", cfg.MCP.OAuth.ScopeClaims)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml")); err == nil {
		t.Fatal("Load with missing file: want error, got nil")
	}
}

func TestExpandEnvSet(t *testing.T) {
	t.Setenv("BRANCHDAM_TEST_ADDR", ":9999")
	path := writeConfig(t, "listenAddr: \"${BRANCHDAM_TEST_ADDR}\"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != ":9999" {
		t.Errorf("ListenAddr = %q, want :9999", cfg.ListenAddr)
	}
}

func TestExpandEnvUnsetLeftLiteral(t *testing.T) {
	// An unset ${VAR} in a non-sensitive field must be left as literal text,
	// not silently emptied -- a typo'd variable name fails loudly downstream.
	path := writeConfig(t, "listenAddr: \"${BRANCHDAM_DEFINITELY_UNSET_VAR}\"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != "${BRANCHDAM_DEFINITELY_UNSET_VAR}" {
		t.Errorf("ListenAddr = %q, want literal ${BRANCHDAM_DEFINITELY_UNSET_VAR}", cfg.ListenAddr)
	}
}

func TestExpandEnvUnsetInSensitiveFieldRejected(t *testing.T) {
	// An unset ${VAR} in a sensitive field must be rejected by
	// validateSecretExpansion -- leaving an unresolved env var in an API key
	// would silently authenticate with a broken credential.
	t.Setenv("BRANCHDAM_TEST_UNSET_VAR_XYZ", "")
	os.Unsetenv("BRANCHDAM_TEST_UNSET_VAR_XYZ") //nolint:errcheck // intentional: test needs var unset
	path := writeConfig(t, "immich:\n  apiUrl: \"http://test\"\n  apiKey: \"${BRANCHDAM_TEST_UNSET_VAR_XYZ}\"\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load with unresolved secret: want error, got nil")
	}
}

func TestLoadStorageLocations(t *testing.T) {
	path := writeConfig(t, `
storageLocations:
  - name: archive
    rootPath: /storage/archive
    tier: TIER3_MASTER_ARCHIVE
    readOnly: true
  - name: staging
    rootPath: /storage/staging
    tier: TIER0_LOCAL_STAGING
  - name: scratch
    rootPath: /storage/scratch
    tier: TIER1_LOCAL_SCRATCH
    prunable: true
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.StorageLocations) != 3 {
		t.Fatalf("len(StorageLocations) = %d, want 3", len(cfg.StorageLocations))
	}
	if !cfg.StorageLocations[0].ReadOnly || cfg.StorageLocations[0].Tier != "TIER3_MASTER_ARCHIVE" {
		t.Errorf("StorageLocations[0] = %+v, want read-only TIER3_MASTER_ARCHIVE", cfg.StorageLocations[0])
	}
	if cfg.StorageLocations[1].Tier != "TIER0_LOCAL_STAGING" || cfg.StorageLocations[1].RootPath != "/storage/staging" {
		t.Errorf("StorageLocations[1] = %+v, want /storage/staging TIER0_LOCAL_STAGING", cfg.StorageLocations[1])
	}
	if !cfg.StorageLocations[2].Prunable || cfg.StorageLocations[2].Tier != "TIER1_LOCAL_SCRATCH" {
		t.Errorf("StorageLocations[2] = %+v, want prunable TIER1_LOCAL_SCRATCH", cfg.StorageLocations[2])
	}
}

func TestLoadExampleConfig(t *testing.T) {
	t.Setenv("IMMICH_API_KEY", "example-immich-key")
	t.Setenv("IMMICH_API_URL", "http://immich.example.com")
	cfg, err := Load(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatalf("Load(config.example.yaml): %v", err)
	}
	var foundStaging bool
	for _, loc := range cfg.StorageLocations {
		if loc.Name == "staging" {
			foundStaging = true
			if loc.Tier != "TIER0_LOCAL_STAGING" {
				t.Errorf("staging location tier = %q, want %q", loc.Tier, "TIER0_LOCAL_STAGING")
			}
			if loc.RootPath != "/storage/staging" {
				t.Errorf("staging location rootPath = %q, want %q", loc.RootPath, "/storage/staging")
			}
		}
	}
	if !foundStaging {
		t.Error("config.example.yaml missing 'staging' storage location")
	}
}

func TestLoadLocalExampleConfig(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "config.local.example.yaml"))
	if err != nil {
		t.Fatalf("Load(config.local.example.yaml): %v", err)
	}
	if cfg.Auth.Mode != "local" {
		t.Errorf("Auth.Mode = %q, want local", cfg.Auth.Mode)
	}
	if cfg.HTTP.TrustedProxies == nil || len(cfg.HTTP.TrustedProxies) != 0 {
		t.Errorf("HTTP.TrustedProxies = %#v, want an explicit empty list", cfg.HTTP.TrustedProxies)
	}
	// The one location must match the mount in compose.local.yaml.
	if len(cfg.StorageLocations) != 1 {
		t.Fatalf("StorageLocations = %+v, want exactly one", cfg.StorageLocations)
	}
	loc := cfg.StorageLocations[0]
	if loc.RootPath != "/storage/archive" || loc.Tier != "TIER3_MASTER_ARCHIVE" || !loc.ReadOnly {
		t.Errorf("StorageLocations[0] = %+v, want read-only TIER3_MASTER_ARCHIVE at /storage/archive", loc)
	}
}

func TestLoadAuthzGroups(t *testing.T) {
	path := writeConfig(t, `
authz:
  groups:
    - dam-admins
    - super-users
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Authz.Groups) != 2 || cfg.Authz.Groups[0] != "dam-admins" || cfg.Authz.Groups[1] != "super-users" {
		t.Errorf("Authz.Groups = %v, want [dam-admins super-users]", cfg.Authz.Groups)
	}
}

func TestExposeOpenAPIConfig(t *testing.T) {
	path := writeConfig(t, `
http:
  exposeOpenAPI: true
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.HTTP.ExposeOpenAPI {
		t.Errorf("HTTP.ExposeOpenAPI = false, want true")
	}
}

func writeConfigWithPerm(t *testing.T, contents string, perm os.FileMode) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(contents), perm); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	return path
}

func TestLoadWarnsOnWorldReadableConfig(t *testing.T) {
	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	slog.SetDefault(logger)

	path := writeConfigWithPerm(t, "listenAddr: \":9090\"\n", 0o644)
	_, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !strings.Contains(buf.String(), "world-readable") {
		t.Errorf("expected world-readable warning in log output, got: %s", buf.String())
	}
}

func TestLoadNoWarningOnRestrictedConfig(t *testing.T) {
	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	slog.SetDefault(logger)

	path := writeConfigWithPerm(t, "listenAddr: \":9090\"\n", 0o600)
	_, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if strings.Contains(buf.String(), "world-readable") {
		t.Errorf("unexpected world-readable warning for 0600 config: %s", buf.String())
	}
}

func TestLoadRejectsUnresolvedSecretEnvVars(t *testing.T) {
	t.Setenv("BRANCHDAM_UNDEFINED_TEST_VAR", "")
	os.Unsetenv("BRANCHDAM_UNDEFINED_TEST_VAR") //nolint:errcheck // intentional: test needs var unset
	path := writeConfig(t, "immich:\n  apiUrl: \"http://test\"\n  apiKey: \"${BRANCHDAM_UNDEFINED_TEST_VAR}\"\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load with unresolved secret: want error, got nil")
	}
	if !strings.Contains(err.Error(), "immich.apiKey") {
		t.Errorf("error = %q, want it to mention immich.apiKey", err.Error())
	}
}

func TestLoadUnresolvedImmichURLDisablesSync(t *testing.T) {
	os.Unsetenv("BRANCHDAM_UNDEFINED_VAR_URL") //nolint:errcheck // intentional: test needs var unset
	path := writeConfig(t, "immich:\n  apiUrl: \"${BRANCHDAM_UNDEFINED_VAR_URL}\"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Immich.APIURL != "" {
		t.Errorf("Immich.APIURL = %q, want empty (unresolved var disables sync)", cfg.Immich.APIURL)
	}
}

func TestLoadUnresolvedImmichKeyWithURLSetIsFatal(t *testing.T) {
	os.Unsetenv("BRANCHDAM_UNDEFINED_VAR_KEY") //nolint:errcheck // intentional: test needs var unset
	path := writeConfig(t, "immich:\n  apiUrl: \"http://immich:2283\"\n  apiKey: \"${BRANCHDAM_UNDEFINED_VAR_KEY}\"\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load: want error for unresolved apiKey with apiUrl set, got nil")
	}
	if !strings.Contains(err.Error(), "immich.apiKey") {
		t.Errorf("error = %q, want it to mention immich.apiKey", err.Error())
	}
}

func TestLoadBothImmichVarsUnresolvedLoads(t *testing.T) {
	os.Unsetenv("BRANCHDAM_UNDEFINED_VAR_A") //nolint:errcheck // intentional: test needs var unset
	os.Unsetenv("BRANCHDAM_UNDEFINED_VAR_B") //nolint:errcheck // intentional: test needs var unset
	path := writeConfig(t, "immich:\n  apiUrl: \"${BRANCHDAM_UNDEFINED_VAR_A}\"\n  apiKey: \"${BRANCHDAM_UNDEFINED_VAR_B}\"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Immich.APIURL != "" || cfg.Immich.APIKey != "" {
		t.Errorf("Immich = %+v, want empty URL and key", cfg.Immich)
	}
}

func TestLoadAcceptsResolvedSecretEnvVars(t *testing.T) {
	t.Setenv("BRANCHDAM_TEST_IMMICH_KEY", "my-immich-key")
	path := writeConfig(t, "immich:\n  apiUrl: \"http://test\"\n  apiKey: \"${BRANCHDAM_TEST_IMMICH_KEY}\"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Immich.APIKey != "my-immich-key" {
		t.Errorf("Immich.APIKey = %q, want my-immich-key", cfg.Immich.APIKey)
	}
}

func TestLoadAllowsEmptySecretFields(t *testing.T) {
	path := writeConfig(t, "immich:\n  apiUrl: \"\"\n  apiKey: \"\"\n")
	_, err := Load(path)
	if err != nil {
		t.Fatalf("Load with empty secrets: %v, want nil", err)
	}
}

func TestStorageLocationIsVirtual(t *testing.T) {
	trueVal := true
	falseVal := false

	// Default for Tier 0 is true when nil
	t0Default := StorageLocation{Tier: "TIER0_LOCAL_STAGING"}
	if !t0Default.IsVirtual() {
		t.Errorf("t0Default.IsVirtual() = false, want true")
	}

	// Explicit virtual: false on Tier 0
	t0ExplicitFalse := StorageLocation{Tier: "TIER0_LOCAL_STAGING", Virtual: &falseVal}
	if t0ExplicitFalse.IsVirtual() {
		t.Errorf("t0ExplicitFalse.IsVirtual() = true, want false")
	}

	// Default for Tier 3 is false when nil
	t3Default := StorageLocation{Tier: "TIER3_MASTER_ARCHIVE"}
	if t3Default.IsVirtual() {
		t.Errorf("t3Default.IsVirtual() = true, want false")
	}

	// Explicit virtual: true on Tier 2
	t2ExplicitTrue := StorageLocation{Tier: "TIER2_EXPORTS", Virtual: &trueVal}
	if !t2ExplicitTrue.IsVirtual() {
		t.Errorf("t2ExplicitTrue.IsVirtual() = false, want true")
	}
}

func TestValidateStorageLocationsRejectsRelativeRootPath(t *testing.T) {
	path := writeConfig(t, `
storageLocations:
  - name: staging
    rootPath: relative/staging
    tier: TIER0_LOCAL_STAGING
`)
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load with relative storage location rootPath: want error, got nil")
	}
	if !strings.Contains(err.Error(), "must be an absolute path") {
		t.Errorf("error = %q, want mention of absolute path", err.Error())
	}
}

func TestLoadMetadataAutoInheritConfigured(t *testing.T) {
	path := writeConfig(t, `
metadata:
  autoInherit: false
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Metadata.AutoInherit {
		t.Errorf("Metadata.AutoInherit = true, want false")
	}
}

func TestBootstrapPATUnresolvedVarDisablesBootstrap(t *testing.T) {
	// `bootstrapPAT: ${ADMIN_BOOTSTRAP_PAT}` is the documented off-switch
	// shape. With the variable unset the literal "${...}" text must NOT
	// survive as a non-empty value, or startup would mint a wildcard admin
	// PAT from it.
	t.Setenv("BRANCHDAM_TEST_BOOTSTRAP_UNSET", "")
	os.Unsetenv("BRANCHDAM_TEST_BOOTSTRAP_UNSET") //nolint:errcheck // intentional: test needs var unset
	path := writeConfig(t, "admin:\n  bootstrapPAT: \"${BRANCHDAM_TEST_BOOTSTRAP_UNSET}\"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Admin.BootstrapPAT != "" {
		t.Errorf("Admin.BootstrapPAT = %q, want empty (unresolved var disables bootstrap)", cfg.Admin.BootstrapPAT)
	}
}

func TestBootstrapPATResolvedVarKept(t *testing.T) {
	t.Setenv("BRANCHDAM_TEST_BOOTSTRAP_SET", "s3cret-value")
	path := writeConfig(t, "admin:\n  bootstrapPAT: \"${BRANCHDAM_TEST_BOOTSTRAP_SET}\"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Admin.BootstrapPAT != "s3cret-value" {
		t.Errorf("Admin.BootstrapPAT = %q, want s3cret-value", cfg.Admin.BootstrapPAT)
	}
}

// TestLoadAuthMode pins auth.mode validation: the three documented modes
// and an absent key load, and anything else fails Load with an error that
// names the bad value and the key. Before this, an unknown mode (a typo,
// or the wrong case) booted forward-only without a word in the log.
func TestLoadAuthMode(t *testing.T) {
	for _, mode := range []string{"", "forward", "local", "both"} {
		t.Run("valid/"+mode, func(t *testing.T) {
			body := "listenAddr: \":8080\"\n"
			if mode != "" {
				body += "auth:\n  mode: " + mode + "\n"
			}
			cfg, err := Load(writeConfig(t, body))
			if err != nil {
				t.Fatalf("Load(mode=%q): %v", mode, err)
			}
			want := mode
			if want == "" {
				want = "forward" // defaultConfig
			}
			if cfg.Auth.Mode != want {
				t.Errorf("Auth.Mode = %q, want %q", cfg.Auth.Mode, want)
			}
		})
	}
	for _, mode := range []string{"Both", "lcoal", "forward-auth", "none"} {
		t.Run("invalid/"+mode, func(t *testing.T) {
			_, err := Load(writeConfig(t, "auth:\n  mode: "+mode+"\n"))
			if err == nil {
				t.Fatalf("Load(mode=%q) succeeded; want a validation error", mode)
			}
			if !strings.Contains(err.Error(), "auth.mode") || !strings.Contains(err.Error(), mode) {
				t.Errorf("error %q should name auth.mode and the bad value %q", err, mode)
			}
		})
	}
}

func TestClockFixed(t *testing.T) {
	const yaml = "clock:\n  fixed: \"2026-10-15T09:00:00Z\"\n"

	t.Run("unset is the system clock", func(t *testing.T) {
		cfg, err := Load(writeConfig(t, "listenAddr: \":9090\"\n"))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if _, ok, _ := cfg.Clock.FixedInstant(); ok {
			t.Fatal("clock fixed by default")
		}
	})

	t.Run("accepted in a demo", func(t *testing.T) {
		t.Setenv("BRANCHDAM_DEMO", "1")
		cfg, err := Load(writeConfig(t, yaml))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		at, ok, err := cfg.Clock.FixedInstant()
		if err != nil || !ok || at.Unix() != 1792054800 {
			t.Fatalf("FixedInstant = %v %v %v", at, ok, err)
		}
	})

	t.Run("refused outside a demo", func(t *testing.T) {
		t.Setenv("BRANCHDAM_DEMO", "")
		if _, err := Load(writeConfig(t, yaml)); err == nil || !strings.Contains(err.Error(), "BRANCHDAM_DEMO") {
			t.Fatalf("err = %v, want a refusal naming BRANCHDAM_DEMO", err)
		}
	})

	t.Run("must be an RFC 3339 instant", func(t *testing.T) {
		t.Setenv("BRANCHDAM_DEMO", "1")
		for _, bad := range []string{"2026-10-15", "2026-10-15T09:00:00", "yesterday"} {
			if _, err := Load(writeConfig(t, "clock:\n  fixed: \""+bad+"\"\n")); err == nil || !strings.Contains(err.Error(), "RFC 3339") {
				t.Errorf("%q: err = %v, want an RFC 3339 error", bad, err)
			}
		}
	})
}

func TestLoadCameraClockOffsetsValidation(t *testing.T) {
	t.Run("accepts ±7 days bounds", func(t *testing.T) {
		cfg, err := Load(writeConfig(t, `
cameraClockOffsets:
  - camera: "SN-POS"
    offsetSeconds: 604800
  - camera: "SN-NEG"
    offsetSeconds: -604800
`))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.CameraClockOffsets) != 2 {
			t.Fatalf("got %d offsets, want 2", len(cfg.CameraClockOffsets))
		}
	})

	t.Run("rejects offsetSeconds outside ±7 days", func(t *testing.T) {
		for _, bad := range []string{"604801", "-604801", "99999999"} {
			_, err := Load(writeConfig(t, "cameraClockOffsets:\n  - camera: \"SN-1\"\n    offsetSeconds: "+bad+"\n"))
			if err == nil {
				t.Errorf("offsetSeconds=%s: expected error, got nil", bad)
			}
		}
	})

	t.Run("rejects empty or duplicate camera", func(t *testing.T) {
		if _, err := Load(writeConfig(t, "cameraClockOffsets:\n  - camera: \"  \"\n    offsetSeconds: 60\n")); err == nil {
			t.Error("expected error for empty camera")
		}
		if _, err := Load(writeConfig(t, "cameraClockOffsets:\n  - camera: \"X100V\"\n    offsetSeconds: 60\n  - camera: \"X100V\"\n    offsetSeconds: 120\n")); err == nil {
			t.Error("expected error for duplicate camera")
		}
	})
}

func TestIngestWorkerCounts(t *testing.T) {
	t.Run("defaults to four per stage", func(t *testing.T) {
		cfg, err := Load(writeConfig(t, "listenAddr: \":9090\"\n"))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := cfg.IngestHashWorkers(); got != DefaultIngestWorkers {
			t.Errorf("IngestHashWorkers() = %d, want %d", got, DefaultIngestWorkers)
		}
		if got := cfg.IngestProbeWorkers(); got != DefaultIngestWorkers {
			t.Errorf("IngestProbeWorkers() = %d, want %d", got, DefaultIngestWorkers)
		}
	})

	t.Run("ingest keys win over the legacy workers.hashWorkers", func(t *testing.T) {
		cfg, err := Load(writeConfig(t, `
workers:
  hashWorkers: 3
ingest:
  hashWorkers: 7
  probeWorkers: 2
`))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := cfg.IngestHashWorkers(); got != 7 {
			t.Errorf("IngestHashWorkers() = %d, want 7", got)
		}
		if got := cfg.IngestProbeWorkers(); got != 2 {
			t.Errorf("IngestProbeWorkers() = %d, want 2", got)
		}
	})

	t.Run("legacy workers.hashWorkers still sizes the hash stage", func(t *testing.T) {
		cfg, err := Load(writeConfig(t, "workers:\n  hashWorkers: 3\n"))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := cfg.IngestHashWorkers(); got != 3 {
			t.Errorf("IngestHashWorkers() = %d, want the legacy 3", got)
		}
	})

	t.Run("rejects negative counts", func(t *testing.T) {
		for _, body := range []string{
			"ingest:\n  hashWorkers: -1\n",
			"ingest:\n  probeWorkers: -1\n",
		} {
			if _, err := Load(writeConfig(t, body)); err == nil {
				t.Errorf("Load(%q): expected error, got nil", body)
			}
		}
	})
}

func TestStorageLocationMaxConcurrentReads(t *testing.T) {
	cfg, err := Load(writeConfig(t, `
storageLocations:
  - name: nas
    rootPath: /storage/nas
    tier: TIER2_EXPORTS
    maxConcurrentReads: 2
  - name: exports
    rootPath: /storage/exports
    tier: TIER2_EXPORTS
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.StorageLocations[0].MaxConcurrentReads; got != 2 {
		t.Errorf("maxConcurrentReads = %d, want 2", got)
	}
	if got := cfg.StorageLocations[1].MaxConcurrentReads; got != 0 {
		t.Errorf("unset maxConcurrentReads = %d, want 0 (unlimited)", got)
	}

	if _, err := Load(writeConfig(t, `
storageLocations:
  - name: nas
    rootPath: /storage/nas
    tier: TIER2_EXPORTS
    maxConcurrentReads: -1
`)); err == nil {
		t.Error("negative maxConcurrentReads: expected error, got nil")
	}
}

func TestLoadExampleConfigIngestStages(t *testing.T) {
	t.Setenv("IMMICH_API_KEY", "example-immich-key")
	t.Setenv("IMMICH_API_URL", "http://immich.example.com")
	cfg, err := Load(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatalf("Load(config.example.yaml): %v", err)
	}
	for _, loc := range cfg.StorageLocations {
		if loc.Name == "nas-share" && loc.MaxConcurrentReads != 2 {
			t.Errorf("config.example.yaml nas-share maxConcurrentReads = %d, want 2", loc.MaxConcurrentReads)
		}
	}
}

func TestStorageLocationWriteSidecarsValidation(t *testing.T) {
	for _, tc := range []struct {
		value   string
		ok      bool
		wantMod string
	}{
		{"", true, "off"}, {"off", true, "off"}, {"create", true, "create"}, {"merge", true, "merge"},
		{"overwrite", false, ""}, {"Create", false, ""},
	} {
		cfg := Config{StorageLocations: []StorageLocation{{Name: "a", RootPath: "/data/a", WriteSidecars: tc.value}}}
		err := validateStorageLocations(cfg)
		if (err == nil) != tc.ok {
			t.Errorf("writeSidecars %q: err = %v, want ok=%v", tc.value, err, tc.ok)
		}
		if tc.ok && cfg.StorageLocations[0].SidecarMode() != tc.wantMod {
			t.Errorf("writeSidecars %q: mode = %q, want %q", tc.value, cfg.StorageLocations[0].SidecarMode(), tc.wantMod)
		}
	}
}

func TestDefaultMapThreeDOn(t *testing.T) {
	if !defaultConfig().Map.ThreeD {
		t.Fatal("default map.threeD = false, want true")
	}
}

func TestDefaultMapboxStyle(t *testing.T) {
	m := defaultConfig().Map
	if m.MapboxStyleURL != "mapbox://styles/mapbox/standard" || m.MapboxToken != "" {
		t.Fatalf("default mapbox = %q / %q", m.MapboxStyleURL, m.MapboxToken)
	}
}

func TestLoadRefusesSecretMapboxToken(t *testing.T) {
	if _, err := Load(writeConfig(t, "map:\n  mapboxToken: sk.abc\n")); err == nil {
		t.Fatal("Load accepted a secret sk. map token")
	}
	cfg, err := Load(writeConfig(t, "map:\n  mapboxToken: pk.abc\n"))
	if err != nil || cfg.Map.MapboxToken != "pk.abc" {
		t.Fatalf("public token: %v / %q", err, cfg.Map.MapboxToken)
	}
}

func TestLoadAdminConfirmMaxAge(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		want time.Duration
	}{
		{yaml: "logLevel: info", want: 720 * time.Hour},
		{yaml: "authz: {adminConfirmMaxAge: 48h}", want: 48 * time.Hour},
		{yaml: "authz: {adminConfirmMaxAge: 0}", want: 0},
		{yaml: "authz: {adminConfirmMaxAge: 0s}", want: 0},
	} {
		cfg, err := Load(writeConfig(t, tc.yaml))
		if err != nil || time.Duration(cfg.Authz.AdminConfirmMaxAge) != tc.want {
			t.Errorf("Load(%q): AdminConfirmMaxAge = %v, %v; want %v", tc.yaml, cfg.Authz.AdminConfirmMaxAge, err, tc.want)
		}
	}
	if _, err := Load(writeConfig(t, "authz: {adminConfirmMaxAge: -1h}")); err == nil {
		t.Error("Load accepted a negative authz.adminConfirmMaxAge")
	}
}
