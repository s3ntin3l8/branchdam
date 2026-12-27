package geotag

import (
	"context"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
)

// backlog is the metrics count of the location pass's candidates, which
// duplicates the worker's query.
func (e *env) backlog() int64 {
	e.t.Helper()
	n, err := e.db.Reader.CountGeotagCandidates(context.Background(), sqlcgen.CountGeotagCandidatesParams{
		Version: geo.Version, Exts: LocatableExtensionsJSON(),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) setUser(nodeID int64, lat, lon float64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, nodeID, lat, lon, e.userID)
	})
}

func (e *env) trash(nodeID int64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(context.Background(), nodeID) })
}

func TestParentThatCannotHaveALocationIsSkipped(t *testing.T) {
	cases := []struct {
		name string
		// higher makes the parent that outranks the .mp4 one.
		higher func(e *env) int64
	}{
		{"trashed", func(e *env) int64 {
			id := e.node(".mp4")
			e.trash(id)
			return id
		}},
		{"project file", func(e *env) int64 { return e.node(".drp") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			higher := tc.higher(e)
			parent := e.node(".MP4")
			child := e.node(".mov")
			e.edge(higher, child, "DERIVED_FROM", "CONFIRMED", 0.99, "manual", "")
			e.edge(parent, child, "DERIVED_FROM", "CONFIRMED", 0.91, "sidecar", "")
			e.run()
			if _, ok := e.loc(child); ok {
				t.Fatal("child located before any parent was")
			}

			e.setUser(parent, lisbonLat, lisbonLon)
			if n := e.backlog(); n != 1 {
				t.Fatalf("backlog = %d, want 1", n)
			}
			e.run()
			if l := e.mustLoc(child, "lineage", "Lisbon"); l.SourceNodeID.Int64 != parent {
				t.Fatalf("source node = %v, want %d", l.SourceNodeID, parent)
			}
			if s := e.run(); s.Written+s.Removed != 0 {
				t.Fatalf("second run changed something: %+v", s)
			}
			if n := e.backlog(); n != 0 {
				t.Fatalf("backlog after run = %d, want 0", n)
			}
		})
	}
}

func TestLocatedParentWinsWhateverItIs(t *testing.T) {
	cases := []struct {
		name  string
		ext   string
		trash bool
	}{
		{"trashed", ".mp4", true},
		{"project file", ".drp", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			higher := e.node(tc.ext)
			e.setUser(higher, berlinLat, berlinLon)
			if tc.trash {
				e.trash(higher)
			}
			parent := e.node(".mp4")
			e.setUser(parent, lisbonLat, lisbonLon)
			child := e.node(".mov")
			e.edge(higher, child, "DERIVED_FROM", "CONFIRMED", 0.99, "manual", "")
			e.edge(parent, child, "DERIVED_FROM", "CONFIRMED", 0.91, "sidecar", "")
			e.run()
			if l := e.mustLoc(child, "lineage", "Berlin"); l.SourceNodeID.Int64 != higher {
				t.Fatalf("source node = %v, want %d", l.SourceNodeID, higher)
			}
			if s := e.run(); s.Written+s.Removed != 0 {
				t.Fatalf("second run changed something: %+v", s)
			}
		})
	}
}
