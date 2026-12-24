package graph

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// activeEdgesFrom lists the active, not rejected edges leaving node.
func activeEdgesFrom(database *db.DB, node int64) ([]sqlcgen.MediaEdge, error) {
	return database.Reader.ListEdgesByMultipleSources(context.Background(), fmt.Sprintf("[%d]", node))
}

// assertAcyclic walks the active media_edges from every node and fails when a
// node can reach itself.
func assertAcyclic(t *testing.T, database *db.DB, nodes ...int64) {
	t.Helper()
	for _, start := range nodes {
		seen := map[int64]bool{}
		queue := []int64{start}
		for len(queue) > 0 {
			id := queue[0]
			queue = queue[1:]
			edges, err := activeEdgesFrom(database, id)
			if err != nil {
				t.Fatalf("edges from node %d: %v", id, err)
			}
			for _, e := range edges {
				if e.TargetNodeID == start {
					t.Fatalf("active cycle through node %d (edge %d: %d -> %d)", start, e.ID, e.SourceNodeID, e.TargetNodeID)
				}
				if !seen[e.TargetNodeID] {
					seen[e.TargetNodeID] = true
					queue = append(queue, e.TargetNodeID)
				}
			}
		}
	}
}

func TestRetypeCameraPairEdgesNeverClosesACycle(t *testing.T) {
	type graphIDs struct{ raw, still, mid int64 }
	cases := []struct {
		name string
		// seed adds everything but the candidate still -> RAW edge.
		seed func(t *testing.T, database *db.DB, ids graphIDs)
		// wantSwap is whether the candidate ends up reoriented RAW -> still.
		wantSwap bool
	}{
		{name: "confirmed edge", seed: func(t *testing.T, database *db.DB, ids graphIDs) {
			seedRetypeEdge(t, database, ids.still, ids.raw, "FINAL_EXPORT", "filename_stem", "CONFIRMED")
		}},
		{name: "other resolver", seed: func(t *testing.T, database *db.DB, ids graphIDs) {
			seedRetypeEdge(t, database, ids.still, ids.raw, "FINAL_EXPORT", "heuristic_spatial_temporal", "AUTO_ACCEPTED")
		}},
		{name: "longer path", seed: func(t *testing.T, database *db.DB, ids graphIDs) {
			seedRetypeEdge(t, database, ids.still, ids.mid, "DERIVED_FROM", "heuristic_spatial_temporal", "AUTO_ACCEPTED")
			seedRetypeEdge(t, database, ids.mid, ids.raw, "DERIVED_FROM", "heuristic_spatial_temporal", "NEEDS_REVIEW")
		}},
		{name: "revive, confirmed edge", seed: func(t *testing.T, database *db.DB, ids graphIDs) {
			seedInactiveCameraPair(t, database, ids.raw, ids.still)
			seedRetypeEdge(t, database, ids.still, ids.raw, "FINAL_EXPORT", "filename_stem", "CONFIRMED")
		}},
		{name: "revive, longer path", seed: func(t *testing.T, database *db.DB, ids graphIDs) {
			seedInactiveCameraPair(t, database, ids.raw, ids.still)
			seedRetypeEdge(t, database, ids.still, ids.mid, "DERIVED_FROM", "heuristic_spatial_temporal", "AUTO_ACCEPTED")
			seedRetypeEdge(t, database, ids.mid, ids.raw, "DERIVED_FROM", "heuristic_spatial_temporal", "AUTO_ACCEPTED")
		}},
		{name: "revive, no other path", wantSwap: true, seed: func(t *testing.T, database *db.DB, ids graphIDs) {
			seedInactiveCameraPair(t, database, ids.raw, ids.still)
		}},
		// A second candidate in the same direction is retired by the pass, so
		// it must not count as a path.
		{name: "sibling candidate", wantSwap: true, seed: func(t *testing.T, database *db.DB, ids graphIDs) {
			seedRetypeEdge(t, database, ids.still, ids.raw, "FINAL_EXPORT", "filename_stem", "NEEDS_REVIEW")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			database := openTestDB(t)
			loc := seedLocation(t, database)
			dir := t.TempDir()
			at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
			node := func(name, ext string) int64 {
				return seedNode(t, database, loc, nodeFixture{Path: filepath.Join(dir, name), FileName: name, FileExt: ext, CameraModel: "ILCE-7RM5", CapturedAt: &at}).ID
			}
			ids := graphIDs{raw: node("A0001.ARW", "arw"), still: node("A0001.JPG", "jpg"), mid: node("other.TIF", "tif")}
			candidate := seedRetypeEdge(t, database, ids.still, ids.raw, "DERIVED_FROM", "filename_stem", "AUTO_ACCEPTED")
			tc.seed(t, database, ids)
			before, err := activeEdgesFrom(database, ids.still)
			if err != nil {
				t.Fatalf("list edges: %v", err)
			}

			if _, err := RetypeCameraPairEdges(ctx, database); err != nil {
				t.Fatalf("RetypeCameraPairEdges: %v", err)
			}
			assertAcyclic(t, database, ids.raw, ids.still, ids.mid)

			got, err := database.Reader.GetMediaEdge(ctx, candidate)
			if err != nil {
				t.Fatalf("candidate edge: %v", err)
			}
			if tc.wantSwap {
				pair, err := activeEdgesFrom(database, ids.raw)
				if err != nil {
					t.Fatalf("list edges: %v", err)
				}
				active := 0
				for _, e := range pair {
					if e.TargetNodeID == ids.still && e.RelationshipType == "CAMERA_PAIR" {
						active++
					}
				}
				if active != 1 {
					t.Errorf("active CAMERA_PAIR RAW -> still edges = %d, want 1: %+v", active, pair)
				}
				return
			}
			if got.SourceNodeID != ids.still || got.TargetNodeID != ids.raw || got.IsActive != 1 ||
				got.RelationshipType != "DERIVED_FROM" || got.ReviewState != "AUTO_ACCEPTED" {
				t.Errorf("candidate = %+v, want it unchanged", got)
			}
			// Nothing else the still already had (human-decided included) moved.
			after, err := activeEdgesFrom(database, ids.still)
			if err != nil {
				t.Fatalf("list edges: %v", err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Errorf("edges from the still changed:\nbefore %+v\nafter  %+v", before, after)
			}
			reverse, err := activeEdgesFrom(database, ids.raw)
			if err != nil {
				t.Fatalf("list edges: %v", err)
			}
			for _, e := range reverse {
				t.Errorf("unexpected active edge from the RAW: %+v", e)
			}
		})
	}
}

func seedInactiveCameraPair(t *testing.T, database *db.DB, raw, still int64) {
	t.Helper()
	ctx := context.Background()
	id := seedRetypeEdge(t, database, raw, still, "CAMERA_PAIR", "filename_stem", "AUTO_ACCEPTED")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.DeactivateSupersededCameraPairSource(ctx, id)
		return err
	}); err != nil {
		t.Fatalf("deactivate edge %d: %v", id, err)
	}
}
