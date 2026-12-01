package settings

import (
	"encoding/json"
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
	for _, m := range append(smartsearch.Models, smartsearch.Model{Name: "ViT-L-14__openai"}) {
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

// TestSmartSearchModelDimensions: each curated model's Dimensions matches
// the vector length recorded from the pinned ML image for both its text and
// image encode, so the list and the fixtures cannot drift apart.
func TestSmartSearchModelDimensions(t *testing.T) {
	fixtures := map[string][2]string{
		"ViT-B-32__openai":               {"clip_text.json", "clip_image.json"},
		"XLM-Roberta-Large-Vit-B-16Plus": {"clip_text_xlm_roberta.json", "clip_image_xlm_roberta.json"},
	}
	want := map[string]int{"ViT-B-32__openai": 512, "XLM-Roberta-Large-Vit-B-16Plus": 640}
	for _, m := range smartsearch.Models {
		if m.Dimensions != want[m.Name] {
			t.Errorf("%s: Dimensions = %d, want %d", m.Name, m.Dimensions, want[m.Name])
		}
		files, ok := fixtures[m.Name]
		if !ok {
			t.Errorf("%s: no recorded fixture in internal/immichml/testdata", m.Name)
			continue
		}
		for _, f := range files {
			raw, err := os.ReadFile(filepath.Join("..", "immichml", "testdata", f))
			if err != nil {
				t.Fatal(err)
			}
			var resp struct {
				Clip string `json:"clip"`
			}
			if err := json.Unmarshal(raw, &resp); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			var vec []float32
			if err := json.Unmarshal([]byte(resp.Clip), &vec); err != nil {
				t.Fatalf("%s: clip: %v", f, err)
			}
			if len(vec) != m.Dimensions {
				t.Errorf("%s: %s has %d dims, curated Dimensions = %d", m.Name, f, len(vec), m.Dimensions)
			}
		}
	}
}
