package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadYAML(t *testing.T, body string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLoadLogFormat(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"logFormat: json\n", "json"},
		{"logFormat: text\n", "text"},
		{"logLevel: info\n", "text"},
	} {
		cfg, err := loadYAML(t, tc.body)
		if err != nil {
			t.Fatalf("Load(%q): %v", tc.body, err)
		}
		if cfg.LogFormat != tc.want {
			t.Errorf("Load(%q).LogFormat = %q, want %q", tc.body, cfg.LogFormat, tc.want)
		}
	}
	if _, err := loadYAML(t, "logFormat: xml\n"); err == nil || !strings.Contains(err.Error(), "logFormat") {
		t.Errorf("Load(logFormat: xml) error = %v, want a logFormat validation error", err)
	}
}

func TestLoadAccessLog(t *testing.T) {
	for body, want := range map[string]bool{
		"logLevel: info\n":            true,
		"http:\n  accessLog: false\n": false,
		"http:\n  readTimeoutSecs: 5": true,
	} {
		cfg, err := loadYAML(t, body)
		if err != nil {
			t.Fatalf("Load(%q): %v", body, err)
		}
		if cfg.HTTP.AccessLog != want {
			t.Errorf("Load(%q).HTTP.AccessLog = %v, want %v", body, cfg.HTTP.AccessLog, want)
		}
	}
}
