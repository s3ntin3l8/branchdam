package smartsearch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/immichml"
)

// TestRealEngineEndToEnd runs the real pipeline: ffmpeg samples a generated
// clip, the real immich-machine-learning service embeds the frames and a
// text query, and the worker stores and indexes the result. Opt-in, because
// it needs the service (which downloads the CLIP model on first use):
//
//	docker run -d -p 127.0.0.1:33003:3003 ghcr.io/immich-app/immich-machine-learning:<pinned tag>
//	BRANCHDAM_SMART_ML_URL=http://127.0.0.1:33003 go test -tags sqlite_fts5 ./internal/smartsearch -run RealEngine -v
func TestRealEngineEndToEnd(t *testing.T) {
	mlURL := os.Getenv("BRANCHDAM_SMART_ML_URL")
	if mlURL == "" {
		t.Skip("set BRANCHDAM_SMART_ML_URL")
	}
	e := newEnv(t)
	e.cfg.MLURL = mlURL
	ctx := context.Background()
	clip := filepath.Join(e.root, "archive", "bars.mp4")
	still := filepath.Join(e.root, "exports", "gradient.png")
	makeClip(t, clip, 25)
	writePNG(t, still)
	clipID, stillID := e.node(clip, e.locID), e.node(still, e.expID)

	s, err := e.worker().Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Done != 2 {
		t.Fatalf("stats %+v", s)
	}
	enc := immichml.NewCLIP(mlURL, e.cfg.Model)
	q, err := enc.EncodeText(ctx, "a television test pattern with colour bars")
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.idx.Search(Query{Model: e.cfg.Model, Vec: q, MinScore: -1})
	if err != nil || len(got) != 2 {
		t.Fatalf("search = %v %v", got, err)
	}
	t.Logf("scores: %+v (clip %d, still %d)", got, clipID, stillID)
	if got[0].NodeID != clipID {
		t.Fatalf("test pattern query ranked %d first, want the testsrc clip %d", got[0].NodeID, clipID)
	}
	// A misspelt entries key is the service's 422: a plain error.
	if _, err := enc.Predict(ctx, map[string]any{"clip": map[string]any{"visal": map[string]any{"modelName": e.cfg.Model}}}, immichml.Input{Text: "x"}); err == nil || errors.Is(err, immichml.ErrUnavailable) {
		t.Fatalf("misspelt key = %v", err)
	}
}
