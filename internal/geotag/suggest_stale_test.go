package geotag

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// moveCapture changes a node's capture time without expiring its proposals,
// as a writer that forgets to (or a row from an older release) leaves it.
func (e *env) moveCapture(nodeID int64, offsetSeconds int) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		return q.SetNodeCapturedAt(context.Background(), sqlcgen.SetNodeCapturedAtParams{
			ID: nodeID, CapturedAtUnix: sql.NullInt64{Int64: baseTime + int64(offsetSeconds), Valid: true},
		})
	})
}

func (e *env) suggestionExpired(id int64) bool {
	e.t.Helper()
	row, err := e.db.Reader.GetLocationSuggestion(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return row.ExpiredAt.Valid
}

// A zone-less photo was matched while its local time was read as UTC. Once its
// time is corrected by 8 hours, the proposal goes and the clip that really was
// shot alongside is proposed.
func TestSuggestionIsReplacedWhenCaptureTimeMovesOutOfTheWindow(t *testing.T) {
	const hour = 3600
	e := newEnv(t)
	night := e.capturedNode("phone", ".jpg", 24*60, 0)
	e.gps(night, berlinLat, berlinLon)
	afternoon := e.capturedNode("phone", ".jpg", -8*hour+11*60, 0)
	e.gps(afternoon, lisbonLat, lisbonLon)
	photo := e.capturedNode("camera", ".DNG", 0, 0)

	e.run()
	old, _ := e.onlySuggestion(photo)
	if old.BasisNodeID != night {
		t.Fatalf("basis = %d, want %d", old.BasisNodeID, night)
	}

	e.moveCapture(photo, -8*hour)
	if s := e.run(); s.Expired != 1 || s.Suggested != 1 {
		t.Fatalf("run = %+v, want Expired=1 Suggested=1", s)
	}
	if !e.suggestionExpired(old.ID) {
		t.Fatal("the outdated proposal is still pending")
	}
	fresh, _ := e.onlySuggestion(photo)
	if fresh.BasisNodeID != afternoon || fresh.Lat != lisbonLat || fresh.Lon != lisbonLon {
		t.Fatalf("new proposal = %+v, want the afternoon clip %d", fresh, afternoon)
	}
	if s := e.run(); s.Expired != 0 || s.Suggested != 0 {
		t.Fatalf("idle run = %+v, want nothing", s)
	}
}

func TestOutOfWindowExpiryOfInterpolatedSuggestion(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		before, photo, after int
		want                 bool
	}{
		{"still between", -600, 60, 600, false},
		{"at the edges of the window", -1800, 0, 1800, false},
		{"photo now after both", -600, 700, 600, true},
		{"photo now before both", -600, -700, 600, true},
		{"after clip out of the window", -600, 0, 1801, true},
		{"before clip out of the window", -1801, 0, 600, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			before := e.capturedNode("phone", ".jpg", -600, 0)
			e.gps(before, lisbonLat, lisbonLon)
			after := e.capturedNode("phone", ".jpg", 600, 0)
			e.gps(after, lisbonLat+0.01, lisbonLon)
			photo := e.capturedNode("camera", ".DNG", 0, 0)
			e.run()
			sug, _ := e.onlySuggestion(photo)
			if !sug.BasisAfterNodeID.Valid {
				t.Fatal("want an interpolated proposal")
			}
			e.moveCapture(before, tc.before)
			e.moveCapture(photo, tc.photo)
			e.moveCapture(after, tc.after)
			// The rule on its own: a whole pass also replaces a proposal
			// whose point merely moved.
			e.tx(func(q *sqlcgen.Queries) error {
				_, err := q.ExpireOutdatedPendingSuggestions(context.Background(), int64(SuggestionWindow/time.Second))
				return err
			})
			if got := e.suggestionExpired(sug.ID); got != tc.want {
				t.Fatalf("expired = %v, want %v", got, tc.want)
			}
		})
	}
}

// A person's decision stays, whatever happens to the capture time.
func TestOutOfWindowExpiryLeavesReviewedSuggestions(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".jpg", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	photo := e.capturedNode("camera", ".DNG", 60, 0)
	e.run()
	sug, _ := e.onlySuggestion(photo)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectLocationSuggestion(context.Background(), sqlcgen.RejectLocationSuggestionParams{
			ID: sug.ID, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	})
	e.moveCapture(photo, 8*3600)
	if s := e.run(); s.Expired != 0 {
		t.Fatalf("expired = %d, want 0", s.Expired)
	}
	if e.suggestionExpired(sug.ID) {
		t.Fatal("a rejected proposal was expired")
	}
}

// A hand-set time carries no clock offset, whatever its camera's setting. Its
// asset must still get a proposal, and one a person can act on.
func TestSuggestionForHandSetTimeOnCameraWithClockOffset(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	phone := e.capturedNode("phone", ".jpg", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	photo := e.capturedCameraNode("camera", ".DNG", 60, 0, "SER1", "Cam")
	e.applyCameraClockOffsets([]config.CameraClockOffset{{Camera: "SER1", OffsetSeconds: 600}})
	e.tx(func(q *sqlcgen.Queries) error {
		if _, err := q.SetNodeUserCaptureTime(ctx, sqlcgen.SetNodeUserCaptureTimeParams{
			ID: photo, CapturedAtUnix: sql.NullInt64{Int64: baseTime + 300, Valid: true},
		}); err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: photo, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: probe.CaptureSourceUser,
		})
	})
	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("run = %+v, want Suggested=1", s)
	}
	sug, _ := e.onlySuggestion(photo)
	if current, err := e.db.Reader.LocationSuggestionOffsetsCurrent(ctx, sug.ID); err != nil || !current {
		t.Fatalf("current = %v, %v; want true", current, err)
	}
	// A camera change that is still being applied does not block the review.
	e.setCameraClockOffsets([]config.CameraClockOffset{{Camera: "SER1", OffsetSeconds: 900}})
	if current, err := e.db.Reader.LocationSuggestionOffsetsCurrent(ctx, sug.ID); err != nil || !current {
		t.Fatalf("while pending: current = %v, %v; want true", current, err)
	}
	if s := e.run(); s.Expired != 0 {
		t.Fatalf("idle run = %+v, want nothing expired", s)
	}
}

// An offset that changes on the node alone makes the proposal impossible to
// confirm or reject, so the pass replaces it even inside the window.
func TestSuggestionIsReplacedWhenOnlyTheClockOffsetChanges(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".jpg", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	photo := e.capturedNode("camera", ".DNG", 60, 0)
	e.run()
	old, _ := e.onlySuggestion(photo)
	e.tx(func(q *sqlcgen.Queries) error {
		return q.ApplyNodeClockOffset(context.Background(), sqlcgen.ApplyNodeClockOffsetParams{ID: photo, CaptureClockOffsetSeconds: 600})
	})
	if s := e.run(); s.Expired != 1 || s.Suggested != 1 {
		t.Fatalf("run = %+v, want Expired=1 Suggested=1", s)
	}
	fresh, ev := e.onlySuggestion(photo)
	if fresh.ID == old.ID || ev.OffsetSeconds != 600 {
		t.Fatalf("proposal = %+v, evidence %+v; want a new one with offset 600", fresh, ev)
	}
}
