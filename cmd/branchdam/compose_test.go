package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// TestComposeStopGracePeriod keeps the compose examples from killing the server
// inside its own shutdown budget: run() allows 10 s for the HTTP server and
// then 10 s for the joins, and Docker's default grace is only 10 s.
func TestComposeStopGracePeriod(t *testing.T) {
	const minGrace = 25 * time.Second
	// Compose file at the repo root -> the service that runs the server.
	services := map[string]string{
		"compose.yaml":       "branchdam",
		"compose.local.yaml": "branchdam",
		"compose-dev.yaml":   "backend",
	}
	// Every compose file on disk must be listed above, so a new example
	// cannot skip the checks.
	files, err := filepath.Glob(filepath.Join("..", "..", "*compose*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if _, ok := services[filepath.Base(path)]; !ok {
			t.Errorf("%s: add it to this test with the service that runs the server", filepath.Base(path))
		}
	}
	for file, service := range services {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", file))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Services map[string]struct {
					StopGracePeriod string `yaml:"stop_grace_period"`
					Init            bool   `yaml:"init"`
				} `yaml:"services"`
			}
			if err := yaml.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			svc, ok := doc.Services[service]
			if !ok {
				t.Fatalf("no service %q", service)
			}
			grace, err := time.ParseDuration(svc.StopGracePeriod)
			if err != nil {
				t.Fatalf("services.%s.stop_grace_period %q: %v", service, svc.StopGracePeriod, err)
			}
			if grace < minGrace {
				t.Errorf("services.%s.stop_grace_period = %v, want at least %v", service, grace, minGrace)
			}
			if !svc.Init {
				t.Errorf("services.%s.init is not true", service)
			}
		})
	}
}
