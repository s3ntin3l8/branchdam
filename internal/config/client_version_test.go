package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClientVersionBelow(t *testing.T) {
	for _, tc := range []struct {
		client, min string
		want        bool
	}{
		{"1.0.0", "2.0.0", true},
		{"v1.9.9", "2.0.0", true},
		{"2.0.0-rc.1", "2.0.0", true},
		{"2.0.0", "2.0.0", false},
		{"2.0.0+build.5", "v2.0.0", false},
		{"10.0.0", "9.0.0", false},
		{"1.0.0", "", false},
		{"", "2.0.0", false},
		{"dev", "2.0.0", false},
		{"1", "2.0.0", false},
	} {
		if got := ClientVersionBelow(tc.client, tc.min); got != tc.want {
			t.Errorf("ClientVersionBelow(%q, %q) = %v, want %v", tc.client, tc.min, got, tc.want)
		}
	}
}

func TestLoadValidatesMinClientVersion(t *testing.T) {
	for value, ok := range map[string]bool{
		"": true, "2.0.0": true, "v2.0.0": true, "2.0.0-beta.1": true,
		"2": false, "2.0": false, "latest": false, "02.0.0": false, "${UNSET_MIN_CLIENT}": false,
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		body := "agent:\n  minClientVersion: \"" + value + "\"\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if (err == nil) != ok {
			t.Errorf("Load(minClientVersion=%q) error = %v, want ok=%v", value, err, ok)
		}
		if ok && cfg.Agent.MinClientVersion != value {
			t.Errorf("MinClientVersion = %q, want %q", cfg.Agent.MinClientVersion, value)
		}
	}
}
