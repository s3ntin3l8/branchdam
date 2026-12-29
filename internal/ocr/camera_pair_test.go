package ocr

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestCameraPairReadOnce(t *testing.T) {
	e := newOcrEnv(t)
	ctx := context.Background()
	at := func(name string) int64 {
		p := filepath.Join(e.root, "archive", name)
		e.write(p)
		return e.node(p, 0)
	}
	run := func() Stats {
		t.Helper()
		s, err := e.worker(e.frames).Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	backlog := func() int64 {
		n, err := e.db.Reader.CountOcrScanBacklog(ctx, sqlcgen.CountOcrScanBacklogParams{
			Exts: CandidateExtensionsJSON(), MaxAttempts: MaxAttempts,
			MaxFrames: int64(e.cfg.MaxFrames()), MinConfidence: e.cfg.MinConfidence(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	raw, lone := at("a.dng"), at("b.arw")
	if s := run(); s.Done != 2 {
		t.Fatalf("stats %+v", s)
	}
	// The RAW came first; reading its JPEG retires the RAW's own text.
	still := at("a.jpg")
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: raw, TargetNodeID: still, RelationshipType: "CAMERA_PAIR",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if s := run(); s.Done != 1 {
		t.Fatalf("stats %+v, want only the JPEG", s)
	}
	if _, ok := e.scans()[raw]; ok || len(e.lines(raw)) != 0 || len(e.lines(lone)) == 0 || backlog() != 0 {
		t.Fatalf("scans %v, backlog %d", e.scans(), backlog())
	}
	src, err := e.db.Reader.GetOcrSource(ctx, raw)
	if err != nil || src.MasterID != still || src.Via != 1 {
		t.Fatalf("source %+v %v", src, err)
	}
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, still) })
	if s := run(); s.Done != 1 {
		t.Fatalf("stats %+v, want the RAW", s)
	}
	if len(e.lines(raw)) == 0 {
		t.Fatal("RAW not read after its JPEG went")
	}
}

// A JPEG with no text still replaces the RAW's own lines; a JPEG that cannot
// be read leaves the RAW to be read itself.
func TestCameraPairSkippedStill(t *testing.T) {
	for _, tc := range []struct {
		reason  string
		covered bool
	}{
		{"no text detected", true},
		{"image format not decodable", false},
	} {
		e := newOcrEnv(t)
		ctx := context.Background()
		at := func(name string) int64 {
			p := filepath.Join(e.root, "archive", name)
			e.write(p)
			return e.node(p, 0)
		}
		raw := at("a.dng")
		if _, err := e.worker(e.frames).Run(ctx); err != nil {
			t.Fatal(err)
		}
		still := at("a.jpg")
		e.tx(func(q *sqlcgen.Queries) error {
			if err := q.UpsertOcrScan(ctx, sqlcgen.UpsertOcrScanParams{
				NodeID: still, Stamp: "1000:100", State: "SKIPPED", Error: tc.reason,
				MaxFrames: int64(e.cfg.MaxFrames()), MinConfidence: e.cfg.MinConfidence(),
			}); err != nil {
				return err
			}
			_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: raw, TargetNodeID: still, RelationshipType: "CAMERA_PAIR",
				Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			})
			return err
		})
		if _, err := e.worker(e.frames).Run(ctx); err != nil {
			t.Fatal(err)
		}
		if removed := len(e.lines(raw)) == 0; removed != tc.covered {
			t.Fatalf("%q: RAW lines removed = %v", tc.reason, removed)
		}
	}
}
