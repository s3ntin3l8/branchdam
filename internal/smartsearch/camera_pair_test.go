package smartsearch

import (
	"context"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/quality"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// pairEncoder answers every picture and prompt with one vector.
type pairEncoder struct{}

func (pairEncoder) Ping(context.Context) error { return nil }
func (pairEncoder) EncodeImage(context.Context, []byte) ([]float32, error) {
	return []float32{1, 0, 0, 0}, nil
}

func (pairEncoder) EncodeText(context.Context, string) ([]float32, error) {
	return []float32{1, 0, 0, 0}, nil
}

// pairFrames decodes every still to the same small picture.
type pairFrames struct{}

func (pairFrames) Duration(context.Context, string) float64 { return 0 }
func (pairFrames) VideoFrame(context.Context, string, float64, int) ([]byte, error) {
	return nil, nil
}

func (pairFrames) Still(context.Context, string, int) (thumbs.Still, error) {
	return thumbs.Still{Image: image.NewRGBA(image.Rect(0, 0, 16, 16))}, nil
}

func TestCameraPairEmbeddedOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	at := func(name string) int64 { return e.node(filepath.Join(e.root, "archive", name), e.locID) }
	pair := func(raw, still int64) {
		e.tx(func(q *sqlcgen.Queries) error {
			_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: raw, TargetNodeID: still, RelationshipType: "CAMERA_PAIR",
				Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			})
			return err
		})
	}
	w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithFrameSource(pairFrames{}),
		WithEncoder(func(Config) Encoder { return pairEncoder{} }))
	run := func() Stats {
		t.Helper()
		s, err := w.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	backlog := func() int64 {
		n, err := e.db.Reader.CountClipScanBacklog(ctx, sqlcgen.CountClipScanBacklogParams{
			Model: e.cfg.Model, Version: EmbedVersion, Sampling: e.cfg.Sampling(), QualityVersion: quality.Version,
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	score := func(id int64) string {
		v, err := e.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
			NodeID: id, Source: qualitySource, Key: keyQualityScore,
		})
		if err != nil {
			t.Fatalf("node %d quality score: %v", id, err)
		}
		return v
	}

	// The RAW arrives first and is embedded.
	raw, lone := at("a.dng"), at("b.arw")
	if s := run(); s.Done != 2 {
		t.Fatalf("stats %+v", s)
	}
	// Its JPEG: the pass that embeds it also retires the RAW's own vectors.
	still := at("a.jpg")
	pair(raw, still)
	if s := run(); s.Done != 1 {
		t.Fatalf("stats %+v, want only the JPEG", s)
	}
	st := e.states()
	if _, ok := st[raw]; ok || e.idx.Has(raw) || !e.idx.Has(still) || !e.idx.Has(lone) {
		t.Fatalf("states %v, index %v", st, e.idx.NodeIDs())
	}
	if score(raw) != score(still) || backlog() != 0 {
		t.Fatalf("score %s vs %s, backlog %d", score(raw), score(still), backlog())
	}
	// A RAW paired before it was ever scanned is left out and scored.
	still2 := at("c.jpg")
	raw2 := at("c.dng")
	pair(raw2, still2)
	if s := run(); s.Done != 1 {
		t.Fatalf("stats %+v", s)
	}
	if score(raw2) != score(still2) {
		t.Fatal("new paired RAW has no score")
	}
	pairs, err := e.db.Reader.ListClipInheritance(ctx)
	if err != nil || len(pairs) != 2 || pairs[0].NodeID != raw || pairs[0].MasterID != still {
		t.Fatalf("inheritance %v %v", pairs, err)
	}
	// A tag rule reaches a paired RAW through its JPEG.
	e.addRule("thing", "a thing", 0)
	w.ruleGen.Add(1)
	run()
	autos, err := e.db.Reader.ListAutoTagsIn(ctx, fmt.Sprintf("[%d,%d]", raw, raw2))
	if err != nil || len(autos) != 2 {
		t.Fatalf("paired RAW rule tags = %v %v", autos, err)
	}
	// The whole breakdown follows, and a settled pair writes nothing more.
	for _, key := range []string{keySharpness, keyExposureMean, keyClippedPct, keyQualityVersion} {
		v, err := e.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: raw, Source: qualitySource, Key: key})
		if err != nil || v == "" {
			t.Fatalf("RAW %s = %q %v", key, v, err)
		}
	}
	stale, err := e.db.Reader.ListClipPairQualityStale(ctx, sqlcgen.ListClipPairQualityStaleParams{Lim: 10})
	if err != nil || len(stale) != 0 {
		t.Fatalf("stale = %v %v", stale, err)
	}
	// The JPEG is trashed: the RAW is embedded again.
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, still) })
	if s := run(); s.Done != 1 {
		t.Fatalf("stats %+v, want the RAW", s)
	}
	if !e.idx.Has(raw) || e.states()[raw].State != "DONE" {
		t.Fatal("RAW not embedded after its JPEG went")
	}
}

// A rule that cannot be scored keeps each node's own tags: the RAW's must not
// travel to its JPEG.
func TestCameraPairRuleTagsDoNotLeakToStill(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	raw := e.node(filepath.Join(e.root, "archive", "a.dng"), e.locID)
	still := e.node(filepath.Join(e.root, "archive", "a.jpg"), e.locID)
	w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithFrameSource(pairFrames{}),
		WithEncoder(func(Config) Encoder { return leakEncoder{} }))
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: raw, TargetNodeID: still, RelationshipType: "CAMERA_PAIR",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	e.addRule("good", "a thing", 0)
	e.addRule("old", "bad", 0)
	e.tx(func(q *sqlcgen.Queries) error {
		uid, err := q.EnsureSystemUser(ctx)
		if err != nil {
			return err
		}
		_, err = q.UpsertAutoTag(ctx, sqlcgen.UpsertAutoTagParams{
			NodeID: raw, Tag: "old", Confidence: 0.5, Model: e.cfg.Model, CreatedByUserID: uid,
		})
		return err
	})
	w.ruleGen.Add(1)
	_, _ = w.Run(ctx)
	got, err := e.db.Reader.ListAutoTagsIn(ctx, fmt.Sprintf("[%d]", still))
	if err != nil || len(got) != 1 || got[0].Tag != "good" {
		t.Fatalf("still tags = %v %v", got, err)
	}
}

// leakEncoder cannot encode the prompt "bad".
type leakEncoder struct{ pairEncoder }

func (leakEncoder) EncodeText(_ context.Context, text string) ([]float32, error) {
	if strings.Contains(text, "bad") {
		return nil, errors.New("cannot encode")
	}
	return []float32{1, 0, 0, 0}, nil
}
