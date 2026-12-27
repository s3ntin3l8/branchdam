package geotag

import (
	"context"
	"fmt"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// A proxy indexed before its original gets a proposal of its own. Once it is
// linked it takes the original's location, so that proposal goes and only the
// original is left to review. A link that gives no location leaves it.
func TestSuggestionExpiresPendingWhenNodeGetsALocatedParent(t *testing.T) {
	for _, tc := range []struct {
		name, parentExt, rel, state string
		want                        bool
	}{
		{"proxy", ".MP4", "PROXY_OF", "AUTO_ACCEPTED", true},
		{"confirmed proxy", ".MP4", "PROXY_OF", "CONFIRMED", true},
		{"derived", ".MP4", "DERIVED_FROM", "AUTO_ACCEPTED", true},
		{"export", ".MP4", "FINAL_EXPORT", "AUTO_ACCEPTED", true},
		{"camera pair", ".DNG", "CAMERA_PAIR", "AUTO_ACCEPTED", true},
		{"unreviewed proxy", ".MP4", "PROXY_OF", "NEEDS_REVIEW", false},
		{"export of a project file", ".drp", "FINAL_EXPORT", "AUTO_ACCEPTED", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			phone := e.capturedNode("phone", ".jpg", 0, 0)
			e.gps(phone, lisbonLat, lisbonLon)
			child := e.capturedNode("camera", ".LRF", 60, 0)
			e.run()
			sug, _ := e.onlySuggestion(child)

			parent := e.capturedNode("camera", tc.parentExt, 60, 0)
			e.edge(parent, child, tc.rel, tc.state, 0.9, "filename_stem", "{}")
			e.run()
			if got := e.suggestionExpired(sug.ID); got != tc.want {
				t.Fatalf("expired = %v, want %v", got, tc.want)
			}
			// The expiry and the candidate rule agree: nothing is written again.
			if s := e.run(); s.Expired != 0 || s.Suggested != 0 {
				t.Fatalf("idle run = %+v, want nothing", s)
			}
			if !tc.want {
				return
			}
			if got := len(e.suggestions(child)); got != 0 {
				t.Fatalf("child has %d pending suggestions, want 0", got)
			}
			e.onlySuggestion(parent)

			// Locating the original locates the child too.
			e.tx(func(q *sqlcgen.Queries) error {
				return SetUserLocationTx(context.Background(), q, parent, lisbonLat, lisbonLon, e.userID)
			})
			e.run()
			loc, err := e.db.Reader.GetNodeLocation(context.Background(), child)
			if err != nil || loc.Source != "lineage" || loc.Lat != lisbonLat || loc.Lon != lisbonLon {
				t.Fatalf("child location = %+v, %v; want the original's", loc, err)
			}
		})
	}
}

// A trashed original is never put up for review, so its proxy keeps its own
// proposal, unless the original already has a location to pass on.
func TestSuggestionStaysWhenParentIsTrashedWithoutALocation(t *testing.T) {
	for _, located := range []bool{false, true} {
		t.Run(fmt.Sprintf("parent located %v", located), func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			phone := e.capturedNode("phone", ".jpg", 0, 0)
			e.gps(phone, lisbonLat, lisbonLon)
			child := e.capturedNode("camera", ".LRF", 60, 0)
			e.run()
			sug, _ := e.onlySuggestion(child)

			parent := e.capturedNode("camera", ".MP4", 60, 0)
			e.edge(parent, child, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "{}")
			if located {
				e.tx(func(q *sqlcgen.Queries) error {
					return SetUserLocationTx(ctx, q, parent, lisbonLat, lisbonLon, e.userID)
				})
			}
			e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, parent) })
			e.run()
			if got := e.suggestionExpired(sug.ID); got != located {
				t.Fatalf("expired = %v, want %v", got, located)
			}

			// A proxy that never had a proposal gets one by the same rule.
			fresh := e.capturedNode("camera", ".LRF", 90, 0)
			e.edge(parent, fresh, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "{}")
			e.run()
			want := 1
			if located {
				want = 0
			}
			if got := len(e.suggestions(fresh)); got != want {
				t.Fatalf("fresh proxy has %d pending suggestions, want %d", got, want)
			}
			if s := e.run(); s.Expired != 0 || s.Suggested != 0 {
				t.Fatalf("idle run = %+v, want nothing", s)
			}
		})
	}
}
