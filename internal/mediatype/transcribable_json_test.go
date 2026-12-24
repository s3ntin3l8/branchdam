package mediatype

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite web/src/generated/transcribable-extensions.json")

// TestTranscribableExtensionsJSON keeps the committed list the web UI is tested
// against (web/src/lib/transcriptFormats.test.ts) equal to the Go registry.
func TestTranscribableExtensionsJSON(t *testing.T) {
	path := filepath.Join("..", "..", "web", "src", "generated", "transcribable-extensions.json")
	want, err := json.MarshalIndent(TranscribableExtensions(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')

	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (regenerate with: go test -tags sqlite_fts5 ./internal/mediatype -update)", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is stale; regenerate with: go test -tags sqlite_fts5 ./internal/mediatype -update", path)
	}
}
