package smartsearch

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
)

// budgetEncoder fails an encoding that starts while the worker still holds
// part of the decode budget.
type budgetEncoder struct{ Encoder }

func (b budgetEncoder) EncodeImage(ctx context.Context, data []byte) ([]float32, error) {
	if used := decodebudget.Default().Stats().Used; used != 0 {
		return nil, fmt.Errorf("encoding while holding %d bytes of the decode budget", used)
	}
	return b.Encoder.EncodeImage(ctx, data)
}

// Real still decodes take turns through a budget with room for one, and each
// returns its share before the engine call. Not parallel: the budget is
// process-wide.
func TestStillsReleaseTheirShareBeforeEncoding(t *testing.T) {
	budget, restore := decodebudget.SetForTest(1)
	t.Cleanup(restore)
	e := newEnv(t)
	for _, name := range []string{"a.png", "b.png"} {
		path := filepath.Join(e.root, "archive", name)
		writePNG(t, path)
		e.node(path, e.locID)
	}
	w := e.worker()
	real := w.encoder
	w.encoder = func(c Config) Encoder { return budgetEncoder{real(c)} }
	if _, err := w.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	states := e.states()
	if len(states) != 2 {
		t.Fatalf("states = %v, want 2", states)
	}
	for id, s := range states {
		if s.State != "DONE" {
			t.Errorf("node %d = %s %q, want DONE", id, s.State, s.Reason)
		}
	}
	if got := budget.Stats(); got.Used != 0 || got.Peak != 1 {
		t.Errorf("budget = %+v, want the stills decoded through it", got)
	}
}
