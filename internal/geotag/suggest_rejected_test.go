package geotag

import (
	"context"
	"database/sql"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func (e *env) reject(s sqlcgen.NodeLocationSuggestion) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectLocationSuggestion(context.Background(), sqlcgen.RejectLocationSuggestionParams{
			ID: s.ID, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	})
}

// pending returns the node's proposal awaiting review, nil for none.
func (e *env) pending(nodeID int64) *sqlcgen.NodeLocationSuggestion {
	e.t.Helper()
	for _, s := range e.suggestions(nodeID) {
		if s.State == "NEEDS_REVIEW" {
			return &s
		}
	}
	return nil
}

func TestRejectionHoldsUntilTheEvidenceChanges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(e *env, phone, camera int64)
		want   bool // a new proposal is made
	}{
		{"another clip further away in time", func(e *env, _, _ int64) {
			e.gps(e.capturedNode("phone", ".jpg", -900, 0), lisbonLat+0.002, lisbonLon)
		}, false},
		{"another clip just as close, on the other side", func(e *env, _, _ int64) {
			e.gps(e.capturedNode("phone", ".jpg", 600, 0), lisbonLat+0.002, lisbonLon)
		}, false},
		{"a closer clip", func(e *env, _, _ int64) {
			e.gps(e.capturedNode("phone", ".jpg", -60, 0), lisbonLat+0.002, lisbonLon)
		}, true},
		{"a closer clip at the rejected point", func(e *env, _, _ int64) {
			e.gps(e.capturedNode("phone", ".jpg", -60, 0), lisbonLat, lisbonLon)
		}, false},
		{"the clip's location corrected", func(e *env, phone, _ int64) {
			e.setUserLocation(phone, lisbonLat+0.002, lisbonLon)
		}, true},
		{"the clip's location gone", func(e *env, phone, _ int64) {
			if _, err := e.db.ExecInTx(context.Background(), `DELETE FROM node_locations WHERE node_id = ?`, phone); err != nil {
				e.t.Fatal(err)
			}
			if _, err := e.db.ExecInTx(context.Background(), `DELETE FROM node_metadata WHERE node_id = ?`, phone); err != nil {
				e.t.Fatal(err)
			}
			e.gps(e.capturedNode("phone", ".jpg", -700, 0), lisbonLat+0.002, lisbonLon)
		}, false},
		{"the clip's time corrected", func(e *env, phone, _ int64) {
			e.moveCapture(phone, -700)
			e.gps(e.capturedNode("phone", ".jpg", -650, 0), lisbonLat+0.002, lisbonLon)
		}, true},
		{"the asset's own time corrected", func(e *env, _, camera int64) {
			e.moveCapture(camera, 5000)
			e.gps(e.capturedNode("phone", ".jpg", 4000, 0), berlinLat, berlinLon)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			phone := e.capturedNode("phone", ".jpg", -600, 0)
			e.gps(phone, lisbonLat, lisbonLon)
			camera := e.capturedNode("camera", ".MP4", 0, 0)
			e.run()
			sug, _ := e.onlySuggestion(camera)
			e.reject(sug)
			e.wantIdle()

			tc.change(e, phone, camera)
			e.run()
			if got := e.pending(camera); (got != nil) != tc.want {
				t.Fatalf("new proposal = %+v, want one: %v", got, tc.want)
			}
			e.wantIdle()
		})
	}
}

func TestRejectionOfAnInterpolatedProposal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(e *env, before, after int64)
		want   bool
	}{
		{"a clip further away than the closer one", func(e *env, _, _ int64) {
			e.gps(e.capturedNode("phone", ".jpg", -400, 0), lisbonLat+0.004, lisbonLon)
		}, false},
		{"a clip closer than both", func(e *env, _, _ int64) {
			e.gps(e.capturedNode("phone", ".jpg", -100, 0), lisbonLat+0.004, lisbonLon)
		}, true},
		{"the after clip's location corrected", func(e *env, _, after int64) {
			e.setUserLocation(after, lisbonLat+0.004, lisbonLon)
		}, true},
		{"the after clip's time corrected", func(e *env, _, after int64) {
			e.moveCapture(after, 500)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			before := e.capturedNode("phone", ".jpg", -600, 0)
			e.gps(before, lisbonLat, lisbonLon)
			after := e.capturedNode("phone", ".jpg", 300, 0)
			e.gps(after, lisbonLat+0.01, lisbonLon)
			camera := e.capturedNode("camera", ".MP4", 0, 0)
			e.run()
			sug, _ := e.onlySuggestion(camera)
			e.reject(sug)
			e.wantIdle()

			tc.change(e, before, after)
			e.run()
			if got := e.pending(camera); (got != nil) != tc.want {
				t.Fatalf("new proposal = %+v, want one: %v", got, tc.want)
			}
			e.wantIdle()
		})
	}
}

// A row rejected before the gaps were recorded still holds against clips that
// are no closer.
func TestRejectionWithoutRecordedGapsHolds(t *testing.T) {
	e := newEnv(t)
	e.gps(e.capturedNode("phone", ".jpg", -600, 0), lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 0, 0)
	e.run()
	sug, _ := e.onlySuggestion(camera)
	e.reject(sug)
	if _, err := e.db.ExecInTx(context.Background(),
		`UPDATE node_location_suggestions SET evidence_json = '{"windowMinutes":30}'`); err != nil {
		t.Fatal(err)
	}
	e.gps(e.capturedNode("phone", ".jpg", 700, 0), lisbonLat+0.002, lisbonLon)
	e.wantIdle()
	e.gps(e.capturedNode("phone", ".jpg", 60, 0), lisbonLat+0.002, lisbonLon)
	e.run()
	if e.pending(camera) == nil {
		t.Fatal("a closer clip gave no proposal")
	}
}
