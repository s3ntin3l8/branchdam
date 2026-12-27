package geotag

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
)

func (e *env) setUserLocation(nodeID int64, lat, lon float64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, nodeID, lat, lon, e.userID)
	})
}

// confirm accepts a proposal as proposed, as the review does.
func (e *env) confirm(s sqlcgen.NodeLocationSuggestion) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		if err := SetSuggestedLocationTx(context.Background(), q, s, e.userID); err != nil {
			return err
		}
		_, err := q.ConfirmLocationSuggestion(context.Background(), sqlcgen.ConfirmLocationSuggestionParams{
			ID: s.ID, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	})
}

func (e *env) wantIdle() {
	e.t.Helper()
	if s := e.run(); s.Expired != 0 || s.Suggested != 0 {
		e.t.Fatalf("idle run = %+v, want nothing", s)
	}
}

// A clip closer in time that arrives later replaces the pending proposal.
func TestPendingSuggestionIsReplacedByACloserClip(t *testing.T) {
	e := newEnv(t)
	far := e.capturedNode("phone", ".jpg", -28*60, 0)
	e.gps(far, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 0, 0)
	e.run()
	old, _ := e.onlySuggestion(camera)

	near := e.capturedNode("phone", ".jpg", -60, 0)
	e.gps(near, lisbonLat+0.005, lisbonLon)
	if s := e.run(); s.Expired != 1 || s.Suggested != 1 {
		t.Fatalf("run = %+v, want Expired=1 Suggested=1", s)
	}
	if !e.suggestionExpired(old.ID) {
		t.Fatal("the old proposal is still pending")
	}
	if got, _ := e.onlySuggestion(camera); got.BasisNodeID != near || got.Lat != lisbonLat+0.005 {
		t.Fatalf("proposal = %+v, want the point of clip %d", got, near)
	}
	e.wantIdle()

	// A further clip that changes nothing but the count keeps the proposal.
	e.gps(e.capturedNode("phone", ".jpg", -120, 0), lisbonLat, lisbonLon)
	e.wantIdle()
}

func TestPendingSuggestionFollowsItsClipsLocation(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".jpg", 0, 0)
	e.setUserLocation(phone, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 60, 0)
	e.run()

	e.setUserLocation(phone, berlinLat, berlinLon)
	e.run()
	if got, _ := e.onlySuggestion(camera); got.Lat != berlinLat || got.Lon != berlinLon {
		t.Fatalf("proposal = %+v, want the corrected point", got)
	}
	e.wantIdle()

	// Without any located clip left there is nothing to propose.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := ClearUserLocationTx(context.Background(), q, phone)
		return err
	})
	if s := e.run(); s.Expired != 1 || s.Suggested != 0 {
		t.Fatalf("run = %+v, want Expired=1 Suggested=0", s)
	}
	e.wantIdle()
}

// An interpolated proposal whose photo moved between the same two clips gets
// the point for its new time.
func TestInterpolatedSuggestionFollowsTheCaptureTime(t *testing.T) {
	e := newEnv(t)
	e.gps(e.capturedNode("phone", ".jpg", -600, 0), lisbonLat, lisbonLon)
	e.gps(e.capturedNode("phone", ".jpg", 600, 0), lisbonLat+0.01, lisbonLon)
	photo := e.capturedNode("camera", ".DNG", 0, 0)
	e.run()
	old, _ := e.onlySuggestion(photo)
	e.moveCapture(photo, 300)
	if s := e.run(); s.Expired != 1 || s.Suggested != 1 {
		t.Fatalf("run = %+v, want Expired=1 Suggested=1", s)
	}
	if got, _ := e.onlySuggestion(photo); got.Lat <= old.Lat || got.BasisNodeID != old.BasisNodeID {
		t.Fatalf("proposal = %+v, want a later point between the same clips", got)
	}
	e.wantIdle()
}

func TestPendingSuggestionExpiresWhenClipsDisagree(t *testing.T) {
	e := newEnv(t)
	e.gps(e.capturedNode("phone", ".jpg", 60, 0), lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 0, 0)
	e.run()
	e.onlySuggestion(camera)

	e.gps(e.capturedNode("phone", ".jpg", 120, 0), berlinLat, berlinLon)
	if s := e.run(); s.Expired != 1 || s.Suggested != 0 {
		t.Fatalf("run = %+v, want Expired=1 Suggested=0", s)
	}
	e.wantIdle()
}

// A better answer a person already rejected is not brought back, and the
// pass settles instead of swapping proposals forever.
func TestReplacingWithARejectedPointSettles(t *testing.T) {
	e := newEnv(t)
	near := e.capturedNode("phone", ".jpg", 60, 0)
	e.setUserLocation(near, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 0, 0)
	e.run()
	rejected, _ := e.onlySuggestion(camera)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectLocationSuggestion(context.Background(), sqlcgen.RejectLocationSuggestionParams{
			ID: rejected.ID, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	})
	e.setUserLocation(near, berlinLat, berlinLon)
	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("run = %+v, want Suggested=1", s)
	}
	e.setUserLocation(near, lisbonLat, lisbonLon)
	if s := e.run(); s.Expired != 1 || s.Suggested != 0 {
		t.Fatalf("run = %+v, want Expired=1 Suggested=0", s)
	}
	e.wantIdle()
}

// A confirmed estimate locates its asset but is never the basis of another
// proposal; a point placed by hand is.
func TestEstimatedLocationIsNoBasis(t *testing.T) {
	e := newEnv(t)
	e.gps(e.capturedNode("phone", ".jpg", 0, 0), lisbonLat, lisbonLon)
	first := e.capturedNode("camera", ".MP4", 25*60, 0)
	second := e.capturedNode("camera", ".MP4", 50*60, 0) // only near first
	e.run()
	sug, _ := e.onlySuggestion(first)
	e.confirm(sug)
	e.run()
	if got := e.suggestions(second); len(got) != 0 {
		t.Fatalf("suggestions = %+v, want none from an estimate", got)
	}

	// Placing the same point by hand vouches for it.
	e.setUserLocation(first, sug.Lat, sug.Lon)
	e.run()
	if got, _ := e.onlySuggestion(second); got.BasisNodeID != first {
		t.Fatalf("basis = %d, want %d", got.BasisNodeID, first)
	}

	// A proposal based on an estimate (from an older release) goes.
	e.tx(func(q *sqlcgen.Queries) error {
		return SetSuggestedLocationTx(context.Background(), q, sug, e.userID)
	})
	if s := e.run(); s.Expired != 1 || s.Suggested != 0 {
		t.Fatalf("run = %+v, want Expired=1 Suggested=0", s)
	}
}

func TestLocationEstimateFollowsLineage(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".jpg", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	original := e.capturedNode("camera", ".MP4", 60, 0)
	export := e.capturedNode("camera", ".MP4", 60, 0)
	copied := e.capturedNode("camera", ".MP4", 60, 0)
	e.edge(original, export, "FINAL_EXPORT", "CONFIRMED", 0.9, "filename_stem", "{}")
	e.edge(export, copied, "DERIVED_FROM", "CONFIRMED", 0.9, "filename_stem", "{}")
	e.run()
	sug, _ := e.onlySuggestion(original)
	e.confirm(sug)
	e.run()
	for _, id := range []int64{original, export, copied} {
		est, err := e.db.Reader.GetLocationEstimate(context.Background(), id)
		if err != nil || est.BasisNodeID != phone || est.BasisAfterNodeID.Valid {
			t.Fatalf("estimate of %d = %+v, %v; want basis %d", id, est, err, phone)
		}
	}
	e.setUserLocation(original, sug.Lat, sug.Lon)
	e.run()
	for _, id := range []int64{phone, original, export, copied} {
		if est, err := e.db.Reader.GetLocationEstimate(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("estimate of %d = %+v, %v; want none", id, est, err)
		}
	}
}

// The preview published for an estimated photo carries the estimate as GPS
// tags. It is still an estimate, and no basis for others.
func TestPublishedCopyOfAnEstimateIsNoBasis(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".jpg", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	raw := e.capturedNode("camera", ".DNG", 25*60, 0)
	later := e.capturedNode("camera", ".MP4", 50*60, 0) // only near raw
	e.run()
	sug, _ := e.onlySuggestion(raw)
	e.confirm(sug)
	preview := e.capturedNode("exports", ".jpg", 25*60, 0)
	e.gps(preview, sug.Lat, sug.Lon)
	if _, err := e.db.ExecInTx(context.Background(), `INSERT INTO published_copies
		(source_node_id, copy_node_id, path, method, state) VALUES (?, ?, 'p.jpg', 'PREVIEW', 'PUBLISHED')`, raw, preview); err != nil {
		t.Fatal(err)
	}
	e.run()
	if got := e.suggestions(later); len(got) != 0 {
		t.Fatalf("suggestions = %+v, want none from the copy of an estimate", got)
	}
	est, err := e.db.Reader.GetLocationEstimate(context.Background(), preview)
	if err != nil || est.BasisNodeID != phone {
		t.Fatalf("estimate of the copy = %+v, %v; want basis %d", est, err, phone)
	}
}

func TestAgreementKmMatchesEveryPair(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for round := range 400 {
		// About 0.2 to 4 km across, so both answers occur.
		size := 0.002 + 0.03*rng.Float64()
		ns := make([]suggestionNeighbour, 1+rng.IntN(40))
		for i := range ns {
			ns[i].lat = lisbonLat + size*rng.Float64()
			ns[i].lon = lisbonLon + size*rng.Float64()
			if i > 0 && rng.IntN(4) == 0 {
				ns[i] = ns[i-1] // several clips at one point
			}
		}
		want := 0.0
		for i := range ns {
			for _, b := range ns[i+1:] {
				want = max(want, geo.DistanceKm(ns[i].lat, ns[i].lon, b.lat, b.lon))
			}
		}
		got, ok := agreementKm(ns)
		if ok != (want <= SuggestionSpreadKm) {
			t.Fatalf("round %d: agree = %v for a spread of %v km", round, ok, want)
		}
		if ok && math.Abs(got-want) > 1e-5 {
			t.Fatalf("round %d: spread = %v, want %v", round, got, want)
		}
	}
}

func BenchmarkAgreementKm(b *testing.B) {
	rng := rand.New(rand.NewPCG(1, 2))
	ns := make([]suggestionNeighbour, 1000)
	for i := range ns {
		ns[i].lat = lisbonLat + 0.008*rng.Float64()
		ns[i].lon = lisbonLon + 0.008*rng.Float64()
	}
	for b.Loop() {
		agreementKm(ns)
	}
}
