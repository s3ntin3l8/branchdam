package graph

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestFilenameStemNoCrossSetMatch(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	engine := NewEngine(database, nil, FilenameStemResolver{}, FrameSetResolver{})

	at1 := time.Date(2026, time.August, 9, 8, 1, 0, 0, time.UTC)
	at2 := time.Date(2026, time.August, 11, 3, 34, 0, 0, time.UTC)

	seedAndResolve := func(dir, name, ext string, at time.Time) sqlcgen.MediaNode {
		t.Helper()
		n := seedNode(t, database, loc, nodeFixture{
			Path:        filepath.Join(dir, name),
			FileName:    name,
			FileExt:     ext,
			CameraModel: "AC003",
			CapturedAt:  &at,
		})
		return n
	}

	tl1a := seedAndResolve("/storage/archive/2026/08/timelapse_AC003_001_0022", "TIMELAPSE_0001.DNG", "dng", at1)
	tl1b := seedAndResolve("/storage/archive/2026/08/timelapse_AC003_001_0022", "TIMELAPSE_0002.DNG", "dng", at1.Add(2*time.Second))
	tl2a := seedAndResolve("/storage/archive/2026/08/timelapse_AC003_001_0023", "TIMELAPSE_0001.DNG", "dng", at2)
	tl2b := seedAndResolve("/storage/archive/2026/08/timelapse_AC003_001_0023", "TIMELAPSE_0002.DNG", "dng", at2.Add(2*time.Second))

	pano1a := seedAndResolve("/storage/archive/2026/08/panorama_AC003_001_0007", "PANO_0001.DNG", "dng", at1)
	pano1b := seedAndResolve("/storage/archive/2026/08/panorama_AC003_001_0007", "PANO_0002.DNG", "dng", at1.Add(time.Second))
	pano2a := seedAndResolve("/storage/archive/2026/08/panorama_AC003_001_0008", "PANO_0001.DNG", "dng", at2)
	pano2b := seedAndResolve("/storage/archive/2026/08/panorama_AC003_001_0008", "PANO_0002.DNG", "dng", at2.Add(time.Second))
	// Same card folder number in a different parent directory is still a distinct set.
	pano3a := seedAndResolve("/storage/archive/2026/09/panorama_AC003_001_0007", "PANO_0001.DNG", "dng", at2.Add(24*time.Hour))
	pano3b := seedAndResolve("/storage/archive/2026/09/panorama_AC003_001_0007", "PANO_0002.DNG", "dng", at2.Add(24*time.Hour+time.Second))
	// Bare raw card folders (no <kind>_<model>_ prefix).
	raw1a := seedAndResolve("/ingest/001_0022", "TIMELAPSE_0002.DNG", "dng", at1)
	raw1b := seedAndResolve("/ingest/001_0022", "TIMELAPSE_0003.DNG", "dng", at1.Add(time.Second))
	raw2a := seedAndResolve("/ingest/001_0023", "TIMELAPSE_0002.DNG", "dng", at2)
	raw2b := seedAndResolve("/ingest/001_0023", "TIMELAPSE_0003.DNG", "dng", at2.Add(time.Second))

	allFrames := []sqlcgen.MediaNode{
		tl1a, tl1b, tl2a, tl2b,
		pano1a, pano1b, pano2a, pano2b, pano3a, pano3b,
		raw1a, raw1b, raw2a, raw2b,
	}
	for _, n := range allFrames {
		if _, _, err := engine.ResolveAndCommit(ctx, asGraphNode(n)); err != nil {
			t.Fatalf("ResolveAndCommit(%s): %v", n.FilePath, err)
		}
	}

	assertNoCrossSetEdge := func(a, b sqlcgen.MediaNode) {
		t.Helper()
		for _, pair := range [][2]int64{{a.ID, b.ID}, {b.ID, a.ID}} {
			for _, rel := range []string{"DERIVED_FROM", "PROXY_OF", "FINAL_EXPORT"} {
				if _, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
					SourceNodeID:     pair[0],
					TargetNodeID:     pair[1],
					RelationshipType: rel,
				}); err == nil {
					t.Fatalf("unexpected %s edge between %s (%d) and %s (%d)", rel, a.FilePath, a.ID, b.FilePath, b.ID)
				}
			}
		}
	}

	assertNoCrossSetEdge(tl1a, tl2a)
	assertNoCrossSetEdge(tl1b, tl2b)
	assertNoCrossSetEdge(pano1a, pano2a)
	assertNoCrossSetEdge(pano1b, pano2b)
	assertNoCrossSetEdge(pano1a, pano3a)
	assertNoCrossSetEdge(pano1b, pano3b)
	assertNoCrossSetEdge(raw1a, raw2a)
	assertNoCrossSetEdge(raw1b, raw2b)

	assertFrameOf := func(first, second sqlcgen.MediaNode) {
		t.Helper()
		edge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID:     first.ID,
			TargetNodeID:     second.ID,
			RelationshipType: "FRAME_OF",
		})
		if err != nil {
			t.Fatalf("expected FRAME_OF edge %s -> %s: %v", first.FilePath, second.FilePath, err)
		}
		if edge.IsActive != 1 {
			t.Fatalf("FRAME_OF edge %s -> %s is_active = %d, want 1", first.FilePath, second.FilePath, edge.IsActive)
		}
	}

	assertFrameOf(tl1a, tl1b)
	assertFrameOf(tl2a, tl2b)
	assertFrameOf(pano1a, pano1b)
	assertFrameOf(pano2a, pano2b)
	assertFrameOf(pano3a, pano3b)
	assertFrameOf(raw1a, raw1b)
	assertFrameOf(raw2a, raw2b)

	// Positive control: a developed export outside any set folder still matches
	// by filename_stem.
	tlExport := seedAndResolve("/storage/exports", "TIMELAPSE_0001.jpg", "jpg", at1)
	if _, _, err := engine.ResolveAndCommit(ctx, asGraphNode(tlExport)); err != nil {
		t.Fatalf("ResolveAndCommit(export): %v", err)
	}
	edges, err := database.Reader.ListEdgesByTarget(ctx, tlExport.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget(export): %v", err)
	}
	var gotStemMatch bool
	for _, e := range edges {
		if e.Resolver == "filename_stem" && e.IsActive == 1 && e.SourceNodeID == tl1a.ID {
			gotStemMatch = true
		}
	}
	if !gotStemMatch {
		t.Fatalf("expected filename_stem edge from %s to %s, got %+v", tl1a.FilePath, tlExport.FilePath, edges)
	}
}

func TestRetireCrossSetStemEdges(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)

	at1 := time.Date(2026, time.August, 9, 8, 1, 0, 0, time.UTC)
	at2 := time.Date(2026, time.August, 11, 3, 34, 0, 0, time.UTC)

	seed := func(dir, name, ext string, at time.Time) sqlcgen.MediaNode {
		t.Helper()
		return seedNode(t, database, loc, nodeFixture{
			Path:        filepath.Join(dir, name),
			FileName:    name,
			FileExt:     ext,
			CameraModel: "AC003",
			CapturedAt:  &at,
		})
	}

	tl1 := seed("/storage/archive/2026/08/timelapse_AC003_001_0022", "TIMELAPSE_0001.DNG", "dng", at1)
	tl2 := seed("/storage/archive/2026/08/timelapse_AC003_001_0023", "TIMELAPSE_0001.DNG", "dng", at2)
	pano1 := seed("/storage/archive/2026/08/panorama_AC003_001_0007", "PANO_0001.DNG", "dng", at1)
	pano2 := seed("/storage/archive/2026/08/panorama_AC003_001_0008", "PANO_0001.DNG", "dng", at2)
	panoSameNum := seed("/storage/archive/2026/09/panorama_AC003_001_0007", "PANO_0001.DNG", "dng", at2.Add(24*time.Hour))
	tl1Jpg := seed("/storage/archive/2026/08/timelapse_AC003_001_0022", "TIMELAPSE_0001.JPG", "jpg", at1)
	raw1 := seed("/ingest/001_0022", "TIMELAPSE_0002.DNG", "dng", at1)
	raw2 := seed("/ingest/001_0023", "TIMELAPSE_0002.DNG", "dng", at2)
	rej1 := seed("/ingest/001_0022", "TIMELAPSE_0003.DNG", "dng", at1)
	rej2 := seed("/ingest/001_0023", "TIMELAPSE_0003.DNG", "dng", at2)
	export := seed("/storage/exports", "TIMELAPSE_0001.jpg", "jpg", at1)

	var idNeedsReview, idAutoAccepted, idSameNum, idSameSetSibling, idConfirmed, idRejected, idLegit int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		insert := func(src, dst int64, rel, state string, conf float64) (int64, error) {
			e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID:     src,
				TargetNodeID:     dst,
				RelationshipType: rel,
				Confidence:       conf,
				Tier:             2,
				Resolver:         "filename_stem",
				EvidenceJson:     "{}",
				ReviewState:      state,
			})
			return e.ID, err
		}
		var err error
		if idNeedsReview, err = insert(tl1.ID, tl2.ID, "DERIVED_FROM", "NEEDS_REVIEW", 0.70); err != nil {
			return err
		}
		if idAutoAccepted, err = insert(pano1.ID, pano2.ID, "DERIVED_FROM", "AUTO_ACCEPTED", 0.90); err != nil {
			return err
		}
		if idSameNum, err = insert(pano1.ID, panoSameNum.ID, "DERIVED_FROM", "NEEDS_REVIEW", 0.70); err != nil {
			return err
		}
		if idSameSetSibling, err = insert(tl1.ID, tl1Jpg.ID, "DERIVED_FROM", "AUTO_ACCEPTED", 0.90); err != nil {
			return err
		}
		if idConfirmed, err = insert(raw1.ID, raw2.ID, "DERIVED_FROM", "NEEDS_REVIEW", 0.70); err != nil {
			return err
		}
		if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
			ID:         idConfirmed,
			ReviewedBy: sql.NullString{String: "operator", Valid: true},
		}); err != nil {
			return err
		}
		if idRejected, err = insert(rej1.ID, rej2.ID, "DERIVED_FROM", "NEEDS_REVIEW", 0.70); err != nil {
			return err
		}
		if _, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
			ID:         idRejected,
			ReviewedBy: sql.NullString{String: "operator", Valid: true},
		}); err != nil {
			return err
		}
		if idLegit, err = insert(tl1.ID, export.ID, "FINAL_EXPORT", "NEEDS_REVIEW", 0.70); err != nil {
			return err
		}

		for _, u := range []struct {
			id     int64
			status string
		}{
			{tl2.ID, "NEEDS_REVIEW"},
			{pano2.ID, "LINKED"},
			{panoSameNum.ID, "NEEDS_REVIEW"},
			{tl1Jpg.ID, "LINKED"},
			{raw2.ID, "LINKED"},
			{export.ID, "NEEDS_REVIEW"},
		} {
			if err := q.UpdateMediaNodeGraphStatus(ctx, sqlcgen.UpdateMediaNodeGraphStatusParams{
				ID: u.id, GraphStatus: u.status,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed edges: %v", err)
	}

	retired, err := RetireCrossSetStemEdges(ctx, database)
	if err != nil {
		t.Fatalf("RetireCrossSetStemEdges: %v", err)
	}
	if retired != 3 {
		t.Fatalf("retired = %d, want 3", retired)
	}

	// Second call is a no-op (guarded + idempotent).
	retiredAgain, err := RetireCrossSetStemEdges(ctx, database)
	if err != nil {
		t.Fatalf("RetireCrossSetStemEdges (2nd): %v", err)
	}
	if retiredAgain != 0 {
		t.Fatalf("retiredAgain = %d, want 0", retiredAgain)
	}

	assertEdge := func(id int64, wantActive int64, wantState string) {
		t.Helper()
		e, err := database.Reader.GetMediaEdge(ctx, id)
		if err != nil {
			t.Fatalf("GetMediaEdge(%d): %v", id, err)
		}
		if e.IsActive != wantActive || e.ReviewState != wantState {
			t.Fatalf("edge %d: is_active=%d review_state=%q, want is_active=%d review_state=%q",
				id, e.IsActive, e.ReviewState, wantActive, wantState)
		}
	}

	assertEdge(idNeedsReview, 0, "NEEDS_REVIEW")
	assertEdge(idAutoAccepted, 0, "AUTO_ACCEPTED")
	assertEdge(idSameNum, 0, "NEEDS_REVIEW")
	assertEdge(idSameSetSibling, 1, "AUTO_ACCEPTED")
	assertEdge(idConfirmed, 1, "CONFIRMED")
	assertEdge(idRejected, 1, "REJECTED")
	assertEdge(idLegit, 1, "NEEDS_REVIEW")

	assertStatus := func(id int64, want string) {
		t.Helper()
		n, err := database.Reader.GetMediaNodeByID(ctx, id)
		if err != nil {
			t.Fatalf("GetMediaNodeByID(%d): %v", id, err)
		}
		if n.GraphStatus != want {
			t.Fatalf("node %d graph_status = %q, want %q", id, n.GraphStatus, want)
		}
	}

	assertStatus(tl2.ID, "UNLINKED")
	assertStatus(pano2.ID, "UNLINKED")
	assertStatus(panoSameNum.ID, "UNLINKED")
	assertStatus(tl1Jpg.ID, "LINKED")
	assertStatus(raw2.ID, "LINKED")
	assertStatus(export.ID, "NEEDS_REVIEW")
}
