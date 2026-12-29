package smartsearch

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/quality"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// countingFrames is a faces.FrameSource that serves a synthetic frame and
// counts every decode it is asked for.
type countingFrames struct {
	videoFrames atomic.Int64
	stills      atomic.Int64
	failStills  atomic.Bool
	emptyVideo  atomic.Bool
}

func testFrame() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 160, 120))
	for y := range 120 {
		for x := range 160 {
			v := uint8(70)
			if (x/8+y/8)%2 == 0 {
				v = 190
			}
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return img
}

func (c *countingFrames) Duration(context.Context, string) float64 { return 25 }

func (c *countingFrames) VideoFrame(context.Context, string, float64, int) ([]byte, error) {
	c.videoFrames.Add(1)
	if c.emptyVideo.Load() {
		return nil, nil
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, testFrame(), &jpeg.Options{Quality: 95}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (c *countingFrames) Still(context.Context, string, int) (thumbs.Still, error) {
	c.stills.Add(1)
	if c.failStills.Load() {
		return thumbs.Still{}, errors.New("read: input/output error")
	}
	return thumbs.Still{Image: testFrame()}, nil
}

func (c *countingFrames) total() int64 { return c.videoFrames.Load() + c.stills.Load() }

func (e *env) meta(node int64) map[string]string {
	e.t.Helper()
	rows, err := e.db.Reader.ListNodeMetadata(context.Background(), node)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		if r.Source == "internal" {
			out[r.Key] = r.Value
		}
	}
	return out
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerStoresQualityWithoutExtraDecode(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip := filepath.Join(e.root, "archive", "take.mp4")
	still := filepath.Join(e.root, "archive", "portrait.jpg")
	touch(t, clip)
	touch(t, still)
	clipID, stillID := e.node(clip, e.locID), e.node(still, e.locID)
	frames := &countingFrames{}
	w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithFrameSource(frames))

	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	st := e.states()
	// Every decode fed both CLIP and quality: one per stored frame.
	if got, want := frames.total(), st[clipID].Frames+st[stillID].Frames; got != want || got != 3 {
		t.Fatalf("decodes %d (video %d, still %d), stored frames %d; want 3 and equal",
			got, frames.videoFrames.Load(), frames.stills.Load(), want)
	}
	for _, id := range []int64{clipID, stillID} {
		m := e.meta(id)
		for _, k := range []string{"quality:sharpness", "quality:exposure_mean", "quality:clipped_pct", "quality:score"} {
			if m[k] == "" {
				t.Fatalf("node %d: %s missing in %v", id, k, m)
			}
		}
		if m["quality:version"] != quality.Version {
			t.Fatalf("node %d version %q", id, m["quality:version"])
		}
		if _, ok := m["quality:face_score"]; ok {
			t.Fatalf("node %d has a face score without faces", id)
		}
	}
	scoreBefore, _ := strconv.ParseFloat(e.meta(stillID)["quality:score"], 64)

	// The face worker finds a face later: the next pass adds the face
	// score from the database alone, with no decode and no encode.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
			NodeID: stillID, Embedding: []byte{0}, BestScore: 0.9, X1: 0.2, Y1: 0.2, X2: 0.6, Y2: 0.7,
			Frames: 1, State: "UNNAMED", Model: "buffalo_l",
		})
		return err
	})
	decodes, encodes := frames.total(), e.engine.images.Load()
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if frames.total() != decodes || e.engine.images.Load() != encodes {
		t.Fatalf("face refresh decoded %d / encoded %d more", frames.total()-decodes, e.engine.images.Load()-encodes)
	}
	m := e.meta(stillID)
	if m["quality:face_score"] != "0.180000" {
		t.Fatalf("face score %q, want 0.9 * 0.4 * 0.5", m["quality:face_score"])
	}
	if scoreAfter, _ := strconv.ParseFloat(m["quality:score"], 64); scoreAfter == scoreBefore {
		t.Fatalf("score unchanged by the face: %v", scoreAfter)
	}

	// A formula change (stale version stamp) recomputes the scores from a
	// fresh sample, without re-embedding: CLIP frames and state stay.
	e.tx(func(q *sqlcgen.Queries) error {
		for _, id := range []int64{clipID, stillID} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: id, Source: "internal", Key: "quality:version", Value: "0",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	statesBefore := e.states()
	decodes, encodes = frames.total(), e.engine.images.Load()
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if got := frames.total() - decodes; got != 3 {
		t.Fatalf("version bump decoded %d frames, want 3", got)
	}
	if e.engine.images.Load() != encodes {
		t.Fatal("version bump re-encoded CLIP frames")
	}
	for id, s := range e.states() {
		if s.ScannedAt != statesBefore[id].ScannedAt || s.Frames != statesBefore[id].Frames {
			t.Fatalf("node %d scan state changed: %+v -> %+v", id, statesBefore[id], s)
		}
	}
	for _, id := range []int64{clipID, stillID} {
		if v := e.meta(id)["quality:version"]; v != quality.Version {
			t.Fatalf("node %d version %q after recompute", id, v)
		}
	}
	if e.meta(stillID)["quality:face_score"] != "0.180000" {
		t.Fatal("recompute lost the face score")
	}

	// A storage blip during a quality-only recompute does not stamp the
	// node: it keeps its old scores and is retried on the next pass.
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: stillID, Source: "internal", Key: "quality:version", Value: "0",
		})
	})
	frames.failStills.Store(true)
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if v := e.meta(stillID)["quality:version"]; v != "0" {
		t.Fatalf("failed recompute stamped version %q", v)
	}
	if e.states()[stillID].State != "DONE" || e.meta(stillID)["quality:score"] == "" {
		t.Fatal("failed recompute touched the CLIP state or dropped the old score")
	}
	frames.failStills.Store(false)
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if v := e.meta(stillID)["quality:version"]; v != quality.Version {
		t.Fatalf("retry left version %q", v)
	}
	if _, ok := e.meta(stillID)["quality:attempts"]; ok {
		t.Fatal("stamping left the retry counter")
	}

	// A node that never decodes again is retried a bounded number of
	// times, then stamped with its old scores so it stops being listed.
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: stillID, Source: "internal", Key: "quality:version", Value: "0",
		})
	})
	oldScore := e.meta(stillID)["quality:score"]
	frames.failStills.Store(true)
	for pass := 1; pass <= 3; pass++ {
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		v := e.meta(stillID)["quality:version"]
		if pass < 3 && v != "0" {
			t.Fatalf("pass %d stamped version %q before the retry bound", pass, v)
		}
		if pass == 3 && v != quality.Version {
			t.Fatalf("pass %d left version %q past the retry bound", pass, v)
		}
	}
	if m := e.meta(stillID); m["quality:score"] != oldScore || m["quality:attempts"] != "" {
		t.Fatalf("give-up lost the old score or kept the counter: %v", m)
	}
	frames.failStills.Store(false)

	// Likewise a clip whose frames all come back empty (an ffmpeg timeout).
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: clipID, Source: "internal", Key: "quality:version", Value: "0",
		})
	})
	frames.emptyVideo.Store(true)
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if v := e.meta(clipID)["quality:version"]; v != "0" {
		t.Fatalf("empty-frame recompute stamped version %q", v)
	}
	frames.emptyVideo.Store(false)
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if v := e.meta(clipID)["quality:version"]; v != quality.Version {
		t.Fatalf("clip retry left version %q", v)
	}

	// Nothing stale: a further pass decodes nothing.
	decodes = frames.total()
	if _, err := w.Run(ctx); err != nil || frames.total() != decodes {
		t.Fatalf("idle pass decoded %d (%v)", frames.total()-decodes, err)
	}
}
