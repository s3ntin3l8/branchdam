package graph

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func seedRetypeEdge(t *testing.T, database *db.DB, src, tgt int64, typ, resolver, state string) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		initial := state
		if state == "CONFIRMED" || state == "REJECTED" {
			initial = "NEEDS_REVIEW"
		}
		e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: src, TargetNodeID: tgt, RelationshipType: typ,
			Confidence: 0.9, Tier: 2, Resolver: resolver, EvidenceJson: "{}", ReviewState: initial,
		})
		if err != nil {
			return err
		}
		id = e.ID
		switch state {
		case "CONFIRMED":
			_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: e.ID})
		case "REJECTED":
			_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: e.ID})
		}
		return err
	})
	if err != nil {
		t.Fatalf("seed edge: %v", err)
	}
	return id
}

func TestRetypeCameraPairEdges(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	dir := t.TempDir()
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	pair := func(stem string, mutate func(raw, jpg *nodeFixture)) (int64, int64) {
		raw := nodeFixture{Path: filepath.Join(dir, stem+".ARW"), FileName: stem + ".ARW", FileExt: "arw", CameraModel: "ILCE-7RM5", CapturedAt: &at}
		jpg := nodeFixture{Path: filepath.Join(dir, stem+".JPG"), FileName: stem + ".JPG", FileExt: "jpg", CameraModel: "ILCE-7RM5", CapturedAt: &at}
		if mutate != nil {
			mutate(&raw, &jpg)
		}
		return seedNode(t, database, loc, raw).ID, seedNode(t, database, loc, jpg).ID
	}

	exportRaw, exportJPG := pair("A0001", nil)
	exportEdge := seedRetypeEdge(t, database, exportRaw, exportJPG, "FINAL_EXPORT", "filename_stem", "AUTO_ACCEPTED")

	derivedRaw, derivedJPG := pair("A0002", nil)
	derivedEdge := seedRetypeEdge(t, database, derivedRaw, derivedJPG, "DERIVED_FROM", "filename_stem", "NEEDS_REVIEW")

	phoneRaw, phoneJPG := pair("PXL_1", func(_, jpg *nodeFixture) { jpg.CameraModel = "" })
	phoneEdge := seedRetypeEdge(t, database, phoneRaw, phoneJPG, "DERIVED_FROM", graphAndroid, "AUTO_ACCEPTED")

	confirmedRaw, confirmedJPG := pair("A0003", nil)
	confirmedEdge := seedRetypeEdge(t, database, confirmedRaw, confirmedJPG, "FINAL_EXPORT", "filename_stem", "CONFIRMED")

	rejectedRaw, rejectedJPG := pair("A0004", nil)
	rejectedEdge := seedRetypeEdge(t, database, rejectedRaw, rejectedJPG, "FINAL_EXPORT", "filename_stem", "REJECTED")

	editedRaw, editedJPG := pair("A0005", func(_, jpg *nodeFixture) { jpg.CreatorTool = "Adobe Lightroom" })
	editedEdge := seedRetypeEdge(t, database, editedRaw, editedJPG, "FINAL_EXPORT", "filename_stem", "AUTO_ACCEPTED")

	otherModelRaw, otherModelJPG := pair("A0006", func(_, jpg *nodeFixture) { jpg.CameraModel = "ILCE-7M4" })
	otherModelEdge := seedRetypeEdge(t, database, otherModelRaw, otherModelJPG, "FINAL_EXPORT", "filename_stem", "AUTO_ACCEPTED")

	// A CAMERA_PAIR row already exists for the pair: the old edge is retired.
	dupRaw, dupJPG := pair("A0007", nil)
	dupExisting := seedRetypeEdge(t, database, dupRaw, dupJPG, "CAMERA_PAIR", "filename_stem", "AUTO_ACCEPTED")
	dupOld := seedRetypeEdge(t, database, dupRaw, dupJPG, "FINAL_EXPORT", "filename_stem", "AUTO_ACCEPTED")

	// An export that is not a camera pair (proxy-style tier edge from another resolver) is not a candidate.
	otherResolverRaw, otherResolverJPG := pair("A0008", nil)
	otherResolverEdge := seedRetypeEdge(t, database, otherResolverRaw, otherResolverJPG, "FINAL_EXPORT", "heuristic_spatial_temporal", "AUTO_ACCEPTED")

	// A HEIC resolved before its RAW is stored still -> RAW; it is reoriented.
	heicRaw, heicStill := pair("IMG_1", func(raw, still *nodeFixture) {
		raw.FileName, raw.FileExt, raw.Path = "IMG_1.DNG", "dng", filepath.Join(dir, "IMG_1.DNG")
		still.FileName, still.FileExt, still.Path = "IMG_1.HEIC", "heic", filepath.Join(dir, "IMG_1.HEIC")
	})
	heicEdge := seedRetypeEdge(t, database, heicStill, heicRaw, "DERIVED_FROM", "filename_stem", "AUTO_ACCEPTED")

	type edgeState struct {
		typ    string
		active int64
		state  string
	}
	snapshot := func() map[int64]edgeState {
		t.Helper()
		out := map[int64]edgeState{}
		for _, id := range []int64{exportEdge, derivedEdge, phoneEdge, confirmedEdge, rejectedEdge, editedEdge, otherModelEdge, dupExisting, dupOld, otherResolverEdge} {
			e, err := database.Reader.GetMediaEdge(ctx, id)
			if err != nil {
				t.Fatalf("edge %d: %v", id, err)
			}
			out[id] = edgeState{e.RelationshipType, e.IsActive, e.ReviewState}
		}
		return out
	}

	n, err := RetypeCameraPairEdges(ctx, database)
	if err != nil {
		t.Fatalf("RetypeCameraPairEdges: %v", err)
	}
	if n != 5 {
		t.Errorf("retyped = %d, want 4 (export, derived, phone, duplicate, reversed heic)", n)
	}
	got := snapshot()
	want := map[int64]edgeState{
		exportEdge:        {"CAMERA_PAIR", 1, "AUTO_ACCEPTED"},
		derivedEdge:       {"CAMERA_PAIR", 1, "NEEDS_REVIEW"},
		phoneEdge:         {"CAMERA_PAIR", 1, "AUTO_ACCEPTED"},
		confirmedEdge:     {"FINAL_EXPORT", 1, "CONFIRMED"},
		rejectedEdge:      {"FINAL_EXPORT", 1, "REJECTED"},
		editedEdge:        {"FINAL_EXPORT", 1, "AUTO_ACCEPTED"},
		otherModelEdge:    {"FINAL_EXPORT", 1, "AUTO_ACCEPTED"},
		dupExisting:       {"CAMERA_PAIR", 1, "AUTO_ACCEPTED"},
		dupOld:            {"FINAL_EXPORT", 0, "AUTO_ACCEPTED"},
		otherResolverEdge: {"FINAL_EXPORT", 1, "AUTO_ACCEPTED"},
	}
	if e, err := database.Reader.GetMediaEdge(ctx, heicEdge); err != nil ||
		e.RelationshipType != "CAMERA_PAIR" || e.SourceNodeID != heicRaw || e.TargetNodeID != heicStill {
		t.Errorf("reversed heic edge = %+v, %v; want CAMERA_PAIR %d -> %d", e, err, heicRaw, heicStill)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("edge %d = %+v, want %+v", id, got[id], w)
		}
	}

	// The marker makes a second run a no-op, and so would the data: nothing
	// qualifying is left to rewrite.
	if n, err := RetypeCameraPairEdges(ctx, database); err != nil || n != 0 {
		t.Errorf("second run = %d, %v; want 0, nil", n, err)
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{Worker: cameraPairRetypeKey, Fingerprint: "0"})
	}); err != nil {
		t.Fatalf("clear marker: %v", err)
	}
	if n, err := RetypeCameraPairEdges(ctx, database); err != nil || n != 0 {
		t.Errorf("run without marker = %d, %v; want 0, nil", n, err)
	}
	after := snapshot()
	for id, w := range want {
		if after[id] != w {
			t.Errorf("edge %d after reruns = %+v, want %+v", id, after[id], w)
		}
	}
}

const graphAndroid = AndroidCameraPairResolver
