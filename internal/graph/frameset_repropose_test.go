package graph

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestFrameSetProposedAgainAfterLeavingItsFolder(t *testing.T) {
	// Resolving after every move meets rows that are already inactive;
	// resolving once, after all moves, meets rows retired by the same plan.
	for _, oneByOne := range []bool{false, true} {
		t.Run(fmt.Sprintf("oneByOne=%v", oneByOne), func(t *testing.T) {
			ctx := context.Background()
			database := openTestDB(t)
			location := seedLocation(t, database)
			engine := NewEngine(database, nil, FrameSetResolver{})

			resolve := func(id int64) int {
				t.Helper()
				row, err := database.Reader.GetMediaNodeByID(ctx, id)
				if err != nil {
					t.Fatalf("get node: %v", err)
				}
				_, created, err := engine.ResolveAndCommit(ctx, asGraphNode(row))
				if err != nil {
					t.Fatalf("ResolveAndCommit: %v", err)
				}
				return created
			}
			seedSet := func(folder string, n int) []int64 {
				var ids []int64
				for i := 1; i <= n; i++ {
					name := fmt.Sprintf("TIMELAPSE_%04d.JPG", i)
					at := time.Date(2026, time.August, 10, 12, 0, 2*i, 0, time.UTC)
					ids = append(ids, seedNode(t, database, location, nodeFixture{
						Path: filepath.Join("/lib/DCIM", folder, name), FileName: name, FileExt: "jpg",
						CapturedAt: &at, CameraSerial: "SN1",
					}).ID)
				}
				for _, id := range ids {
					resolve(id)
				}
				return ids
			}
			moved := seedSet("001_0189", 6)
			kept := seedSet("001_0190", 3)

			rows := func(ids []int64) map[[2]int64]sqlcgen.MediaEdge {
				t.Helper()
				raw, err := idList(ids)
				if err != nil {
					t.Fatal(err)
				}
				edges, err := database.Reader.ListFrameEdges(ctx, raw)
				if err != nil {
					t.Fatalf("ListFrameEdges: %v", err)
				}
				out := map[[2]int64]sqlcgen.MediaEdge{}
				for _, e := range edges {
					out[[2]int64{e.SourceNodeID, e.TargetNodeID}] = e
				}
				return out
			}
			pair := func(target int) [2]int64 { return [2]int64{moved[0], moved[target]} }

			confirmedPair, rejectedPair := pair(4), pair(5)
			before := rows(moved)
			by := sql.NullString{String: "tester", Valid: true}
			source := sql.NullString{String: "human", Valid: true}
			err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
					ID: before[confirmedPair].ID, ReviewedBy: by, ReviewSource: source,
				}); err != nil {
					return err
				}
				_, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
					ID: before[rejectedPair].ID, ReviewedBy: by, ReviewSource: source,
				})
				return err
			})
			if err != nil {
				t.Fatalf("review: %v", err)
			}
			before = rows(moved)
			keptBefore := rows(kept)

			for i, id := range moved {
				name := fmt.Sprintf("TIMELAPSE_%04d.JPG", i+1)
				row, err := database.Reader.GetMediaNodeByID(ctx, id)
				if err != nil {
					t.Fatalf("get node: %v", err)
				}
				err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
					return q.RebaseNodePathByUUID(ctx, sqlcgen.RebaseNodePathByUUIDParams{
						NodeUuid: row.NodeUuid, FilePath: filepath.Join("/lib/DCIM", name), FileName: name,
						StorageLocationID: location, MtimeUnix: row.MtimeUnix,
					})
				})
				if err != nil {
					t.Fatalf("rebase: %v", err)
				}
				if oneByOne {
					resolve(id)
				}
			}
			for _, id := range moved {
				resolve(id)
			}

			after := rows(moved)
			for target := 1; target <= 3; target++ {
				e := after[pair(target)]
				if e.ID != before[pair(target)].ID || e.IsActive != 1 || e.ReviewState != "NEEDS_REVIEW" ||
					e.Confidence != flatFrameConfidence || e.Tier != flatFrameTier || e.Resolver != flatFrameResolver {
					t.Errorf("edge to frame %d = %+v, want it proposed for review", target+1, e)
				}
			}
			for _, p := range [][2]int64{confirmedPair, rejectedPair} {
				if !reflect.DeepEqual(after[p], before[p]) {
					t.Errorf("reviewed edge changed: %+v -> %+v", before[p], after[p])
				}
			}
			if got := rows(kept); !reflect.DeepEqual(got, keptBefore) {
				t.Errorf("set still in its folder changed: %+v -> %+v", keptBefore, got)
			}

			for _, id := range moved {
				plan, err := planFrameSets(ctx, database.Reader, frameDir{location: location, dir: "/lib/DCIM"}, id)
				if err != nil {
					t.Fatalf("planFrameSets: %v", err)
				}
				if !plan.empty() {
					t.Errorf("plan after settling = %+v, want empty", plan)
				}
				if created := resolve(id); created != 0 {
					t.Errorf("further pass created %d edges", created)
				}
			}
			if got := rows(moved); !reflect.DeepEqual(got, after) {
				t.Errorf("further pass changed edges: %+v -> %+v", after, got)
			}
		})
	}
}
