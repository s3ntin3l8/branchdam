package settings

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// TestSmartSearchModelOptions: every curated model the settings UI offers
// passes the field's validation, as does a custom name, and the default
// stays the English-only model so an upgrade does not re-index a library.
// (Switching models dropping the old vectors is the index's model and
// dimension guard: TestWorkerModelSwitchChangesDimension in smartsearch.)
func TestSmartSearchModelOptions(t *testing.T) {
	field, ok := Lookup("smartSearch.model")
	if !ok {
		t.Fatal("smartSearch.model not registered")
	}
	if field.Apply != ApplyLive {
		t.Fatalf("apply = %v, want live (the worker re-reads the model every pass)", field.Apply)
	}
	if len(smartsearch.Models) < 2 {
		t.Fatalf("curated models = %v, want the default and a multilingual one", smartsearch.Models)
	}
	for _, m := range append(smartsearch.Models, smartsearch.Model{Name: "nllb-clip-base-siglip__v1"}) {
		if err := field.Validate(m.Name); err != nil {
			t.Errorf("model %q: %v", m.Name, err)
		}
	}
	for _, bad := range []string{"", "ViT B 32", "../ViT-B-32__openai"} {
		if err := field.Validate(bad); err == nil {
			t.Errorf("model %q accepted", bad)
		}
	}

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("listenAddr: \":9090\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SmartSearch.Model != smartsearch.DefaultModel || smartsearch.Models[0].Name != smartsearch.DefaultModel {
		t.Fatalf("default model = %q, curated default %q, want %q", cfg.SmartSearch.Model, smartsearch.Models[0].Name, smartsearch.DefaultModel)
	}
	if got := smartsearch.Languages(smartsearch.DefaultModel); got != "English only" {
		t.Fatalf("default model languages = %q", got)
	}
}
