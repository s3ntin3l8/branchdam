package geotag

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/captureclock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

// The base time the clips below are shot around: 2026-03-14T10:00:00Z.
const baseTime = 1773482400

// capturedNode inserts a node shot at the given offset (in seconds) from
// baseTime, uploaded by the given user (0 means nobody). The folder is
// part of the name: the owner's camera footage and phone clips live in
// separate folders, and the match must work anyway.
func (e *env) capturedNode(folder, ext string, offsetSeconds int, uploader int64) int64 {
	e.t.Helper()
	e.n++
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		var up sql.NullInt64
		if uploader != 0 {
			up = sql.NullInt64{Int64: uploader, Valid: true}
		}
		stem := stemFor(e.n)
		path := filepath.Join(e.root, folder, stem+ext)
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "captured-" + stem,
			StorageLocationID: e.locID,
			FilePath:          path,
			FileName:          filepath.Base(path),
			FileExt:           ext,
			FilenameStem:      sql.NullString{String: stem, Valid: true},
			SizeBytes:         1,
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
			CapturedAtUnix:    sql.NullInt64{Int64: baseTime + int64(offsetSeconds), Valid: true},
			UploadedByUserID:  up,
		})
		id = n.ID
		return err
	})
	return id
}

func stemFor(n int) string {
	return "clip" + itoa(n)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// suggestions returns every proposal for the given node.
func (e *env) suggestions(nodeID int64) []sqlcgen.NodeLocationSuggestion {
	e.t.Helper()
	rows, err := e.db.Reader.ListLocationSuggestions(context.Background(), sqlcgen.ListLocationSuggestionsParams{
		Lim: 100, Off: 0, State: "all",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	var out []sqlcgen.NodeLocationSuggestion
	for _, row := range rows {
		if row.NodeID != nodeID {
			continue
		}
		out = append(out, sqlcgen.NodeLocationSuggestion{
			ID: row.ID, NodeID: row.NodeID, Lat: row.Lat, Lon: row.Lon,
			BasisNodeID: row.BasisNodeID, BasisAfterNodeID: row.BasisAfterNodeID, State: row.State, EvidenceJson: row.EvidenceJson,
			ReviewedByUserID: row.ReviewedByUserID, ReviewedAt: row.ReviewedAt, CreatedAt: row.CreatedAt,
		})
	}
	return out
}

// A clip with no GPS of its own, shot 10 minutes after a phone clip in
// another folder, gets the phone clip's point proposed.
func TestSuggestionFromClipShotAlongside(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 600, 0)

	s := e.run()
	if s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	if s.Candidates != 1 {
		t.Fatalf("candidates = %d, want 1 (the phone clip has a point, the camera clip does not)", s.Candidates)
	}
	sug := e.suggestions(camera)
	if len(sug) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(sug))
	}
	if sug[0].BasisNodeID != phone {
		t.Fatalf("basis node = %d, want %d", sug[0].BasisNodeID, phone)
	}
	if sug[0].Lat != lisbonLat || sug[0].Lon != lisbonLon {
		t.Fatalf("point = %v,%v want %v,%v", sug[0].Lat, sug[0].Lon, lisbonLat, lisbonLon)
	}
	if sug[0].State != "NEEDS_REVIEW" {
		t.Fatalf("state = %q, want NEEDS_REVIEW", sug[0].State)
	}
	// The suggestion is a proposal: the asset has no location yet.
	if _, ok := e.loc(camera); ok {
		t.Fatal("suggestion wrote a location")
	}
	// A second pass writes nothing: the proposal is idempotent.
	if s := e.run(); s.Suggested != 0 {
		t.Fatalf("second run suggested = %d, want 0", s.Suggested)
	}
	if got := len(e.suggestions(camera)); got != 1 {
		t.Fatalf("suggestions after second run = %d, want 1", got)
	}
}

// Clips 45 minutes apart are not shot alongside: no window covers them.
func TestSuggestionOutsideTheWindowIsNotProposed(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 45*60, 0)

	if s := e.run(); s.Suggested != 0 {
		t.Fatalf("suggested = %d, want 0", s.Suggested)
	}
	if got := len(e.suggestions(camera)); got != 0 {
		t.Fatalf("suggestions = %d, want 0", got)
	}
}

// Two phone clips 20 km apart in the same window disagree about the
// place, so nothing is proposed.
func TestSuggestionWithDisagreeingClipsIsNotProposed(t *testing.T) {
	e := newEnv(t)
	phoneA := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phoneA, lisbonLat, lisbonLon)
	phoneB := e.capturedNode("phone", ".MOV", 300, 0)
	// Berlin is over 1000 km from Lisbon; 20 km is the rule's threshold.
	e.gps(phoneB, lisbonLat+0.18, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 600, 0)

	if s := e.run(); s.Suggested != 0 {
		t.Fatalf("suggested = %d, want 0", s.Suggested)
	}
	if got := len(e.suggestions(camera)); got != 0 {
		t.Fatalf("suggestions = %d, want 0", got)
	}
}

// Two clips close together, shot by the same person, agree: the camera
// clip gets the point.
func TestSuggestionAgreesWithinTwoKilometres(t *testing.T) {
	e := newEnv(t)
	phoneA := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phoneA, lisbonLat, lisbonLon)
	phoneB := e.capturedNode("phone", ".MOV", 300, 0)
	e.gps(phoneB, lisbonLat+0.005, lisbonLon+0.005)
	camera := e.capturedNode("camera", ".MP4", 600, 0)

	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	sug := e.suggestions(camera)
	if len(sug) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(sug))
	}
	// The closest in time is the clip shot 5 minutes before the camera.
	if sug[0].BasisNodeID != phoneB {
		t.Fatalf("basis node = %d, want %d", sug[0].BasisNodeID, phoneB)
	}
}

// attributionUser creates a user a node can be attributed to (the
// media_nodes.uploaded_by_user_id foreign key).
func (e *env) attributionUser(name string) int64 {
	e.t.Helper()
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		row, err := q.CreateAttributionUser(context.Background(), sqlcgen.CreateAttributionUserParams{
			AuthProvider: "authentik", ExternalUid: "uid:" + name,
			Username: name, Email: sql.NullString{String: name + "@example.com", Valid: true},
		})
		if err != nil {
			return err
		}
		id = row
		return nil
	})
	return id
}

// A shoot by another person does not cross-match: the clips of another
// uploader are ignored when the camera clip has an uploader of its own.
func TestSuggestionPrefersTheSameUploader(t *testing.T) {
	e := newEnv(t)
	alice := e.attributionUser("alice")
	bob := e.attributionUser("bob")
	// Alice's phone clip, on the other side of town.
	alicePhone := e.capturedNode("phone", ".MOV", 0, alice)
	e.gps(alicePhone, lisbonLat, lisbonLon)
	// Bob's phone clip, at the camera's actual place.
	bobPhone := e.capturedNode("phone", ".MOV", 120, bob)
	e.gps(bobPhone, berlinLat, berlinLon)
	camera := e.capturedNode("camera", ".MP4", 600, alice)

	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	sug := e.suggestions(camera)
	if len(sug) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(sug))
	}
	if sug[0].BasisNodeID != alicePhone {
		t.Fatalf("basis node = %d, want %d (the same uploader's clip)", sug[0].BasisNodeID, alicePhone)
	}
	if sug[0].Lat != lisbonLat {
		t.Fatalf("point = %v, want %v", sug[0].Lat, lisbonLat)
	}
}

// A rejected proposal is remembered: the same point is never proposed
// again.
func TestRejectedSuggestionIsNotProposedAgain(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 600, 0)

	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	sug := e.suggestions(camera)
	if len(sug) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(sug))
	}
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectLocationSuggestion(context.Background(), sqlcgen.RejectLocationSuggestionParams{
			ID: sug[0].ID, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	})

	// The next pass must not propose the rejected point again.
	if s := e.run(); s.Suggested != 0 {
		t.Fatalf("suggested after reject = %d, want 0", s.Suggested)
	}
	got := e.suggestions(camera)
	if len(got) != 1 {
		t.Fatalf("suggestions = %d, want 1 (the rejected one)", len(got))
	}
	if got[0].State != "REJECTED" {
		t.Fatalf("state = %q, want REJECTED", got[0].State)
	}
}

// The pass is bounded per Run and resumes where it stopped, so a large
// catalogue is swept over several passes instead of being read in full
// every time. Every candidate is still examined once the sweep completes.
func TestSuggestionPassIsBoundedAndResumes(t *testing.T) {
	e := newEnv(t)
	// Three camera clips, each shot alongside a located phone clip, so
	// three candidates exist. They are far enough apart in time that no
	// camera clip matches more than one phone clip.
	var cameras []int64
	for i, offset := range []int{0, 3600, 7200} {
		phone := e.capturedNode("phone", ".MOV", offset, 0)
		e.gps(phone, lisbonLat, lisbonLon)
		cameras = append(cameras, e.capturedNode("camera", ".MP4", offset+600, 0))
		_ = i
	}

	// A budget of one candidate: the pass examines one, then resumes.
	w := NewWorker(e.db, e.guard, nil, WithSuggestBudget(1))
	seen := map[int64]bool{}
	for pass := 1; pass <= 4; pass++ {
		s, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if s.Candidates > 1 {
			t.Fatalf("pass %d examined %d candidates, want at most 1", pass, s.Candidates)
		}
		for _, c := range cameras {
			if len(e.suggestions(c)) > 0 {
				seen[c] = true
			}
		}
	}
	// Every camera clip was examined and proposed to within a full sweep.
	for _, c := range cameras {
		if !seen[c] {
			t.Fatalf("camera clip %d was never proposed to", c)
		}
	}
}

// An idle pass writes nothing at all.
func TestIdlePassWritesNoSuggestion(t *testing.T) {
	e := newEnv(t)
	s := e.run()
	if s.Suggested != 0 || s.Written != 0 || s.Removed != 0 {
		t.Fatalf("run = %+v, want idle", s)
	}
	if s.Candidates != 0 {
		t.Fatalf("candidates = %d, want 0", s.Candidates)
	}
	total, err := e.db.Reader.CountLocationSuggestions(context.Background(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("suggestions = %d, want 0", total)
	}
}

// A clip with no clip shot alongside it that carries a point of its own is
// not a candidate: no neighbour can be matched for it. The candidate set
// drains this way, so a pass over a catalogue of footage that was never
// shot alongside anything located is one read query, not one per asset.
func TestCandidateWithoutALocatedNeighbourIsNotACandidate(t *testing.T) {
	e := newEnv(t)
	camera := e.capturedNode("camera", ".MP4", 0, 0)

	s := e.run()
	if s.Candidates != 0 {
		t.Fatalf("candidates = %d, want 0 (no clip shot alongside carries a point)", s.Candidates)
	}
	if s.Suggested != 0 {
		t.Fatalf("suggested = %d, want 0", s.Suggested)
	}
	if got := len(e.suggestions(camera)); got != 0 {
		t.Fatalf("suggestions = %d, want 0", got)
	}

	// The clip shot alongside it does carry a point: now it is a
	// candidate, and the proposal is written.
	phone := e.capturedNode("phone", ".MOV", 600, 0)
	e.gps(phone, lisbonLat, lisbonLon)

	s = e.run()
	if s.Candidates != 1 {
		t.Fatalf("candidates = %d, want 1", s.Candidates)
	}
	if s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
}

// Confirming a proposal locates the asset, and its lineage picks the
// location up.
func TestConfirmingASuggestionLocatesTheAssetAndItsLineage(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 600, 0)
	// A proxy of the camera clip: it inherits the location.
	proxy := e.node(".mov")
	e.edge(camera, proxy, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "stem", "{}")

	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	sug := e.suggestions(camera)
	if len(sug) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(sug))
	}

	// Confirm it the way the handler does: the location is written with
	// the reviewer's name on it.
	e.tx(func(q *sqlcgen.Queries) error {
		if err := SetUserLocationTx(context.Background(), q, sug[0].NodeID, sug[0].Lat, sug[0].Lon, e.userID); err != nil {
			return err
		}
		_, err := q.ConfirmLocationSuggestion(context.Background(), sqlcgen.ConfirmLocationSuggestionParams{
			ID: sug[0].ID, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	})

	loc := e.mustLoc(camera, "user", "Lisbon")
	if !loc.SetByUserID.Valid || loc.SetByUserID.Int64 != e.userID {
		t.Fatalf("location = %+v, want the reviewer's name on it", loc)
	}
	// The lineage picks it up on the next pass.
	e.run()
	e.mustLoc(proxy, "lineage", "Lisbon")
	// The confirmed proposal is not proposed again.
	if got := len(e.suggestions(camera)); got != 1 {
		t.Fatalf("suggestions = %d, want 1", got)
	}
}

func (e *env) capturedCameraNode(folder, ext string, captureShiftSeconds int, uploader int64, serial, model string) int64 {
	e.t.Helper()
	e.n++
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		var up sql.NullInt64
		if uploader != 0 {
			up = sql.NullInt64{Int64: uploader, Valid: true}
		}
		var ser, mod sql.NullString
		if serial != "" {
			ser = sql.NullString{String: serial, Valid: true}
		}
		if model != "" {
			mod = sql.NullString{String: model, Valid: true}
		}
		stem := stemFor(e.n)
		path := filepath.Join(e.root, folder, stem+ext)
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "captured-" + stem,
			StorageLocationID: e.locID,
			FilePath:          path,
			FileName:          filepath.Base(path),
			FileExt:           ext,
			FilenameStem:      sql.NullString{String: stem, Valid: true},
			SizeBytes:         1,
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
			CapturedAtUnix:    sql.NullInt64{Int64: baseTime + int64(captureShiftSeconds), Valid: true},
			CameraSerial:      ser,
			CameraModel:       mod,
			UploadedByUserID:  up,
		})
		id = n.ID
		return err
	})
	return id
}

func (e *env) applyCameraClockOffsets(offsets []config.CameraClockOffset) {
	e.t.Helper()
	e.setCameraClockOffsets(offsets)
	if err := captureclock.Process(context.Background(), e.db, nil, func() {}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) setCameraClockOffsets(offsets []config.CameraClockOffset) {
	e.t.Helper()
	ctx := context.Background()
	store, err := settings.NewStore(ctx, e.db, config.Config{}, nil, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := store.Apply(ctx, map[string]any{"cameraClockOffsets": offsets}, nil, "test"); err != nil {
		e.t.Fatal(err)
	}
}

func TestSuggestionCameraClockOffsetBySerial(t *testing.T) {
	e := newEnv(t)
	// Phone at +2h 05m (7500s) with GPS; camera at 0s with no GPS.
	phone := e.capturedNode("phone", ".MOV", 7500, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedCameraNode("camera", ".MP4", 0, 0, "SN-CAM-1", "X100V")

	// Without an offset, the clips are >2h apart and do not match.
	w := NewWorker(e.db, nil, nil)
	s, err := w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run without offset: %v", err)
	}
	if s.Suggested != 0 || s.Candidates != 0 {
		t.Fatalf("without offset: got %+v, want zero", s)
	}

	// With +2h (7200s) offset on the camera's serial, they are 5m apart.
	offsets := []config.CameraClockOffset{{Camera: "SN-CAM-1", OffsetSeconds: 7200}}
	e.applyCameraClockOffsets(offsets)
	s, err = w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run with offset: %v", err)
	}
	if s.Suggested != 1 || s.Candidates != 1 {
		t.Fatalf("with offset: got %+v, want Suggested=1 Candidates=1", s)
	}
	sug := e.suggestions(camera)
	if len(sug) != 1 || sug[0].BasisNodeID != phone {
		t.Fatalf("suggestions = %+v, want 1 with basis %d", sug, phone)
	}
	var ev suggestionEvidence
	if err := json.Unmarshal([]byte(sug[0].EvidenceJson), &ev); err != nil {
		t.Fatalf("unmarshal evidence_json: %v", err)
	}
	if ev.OffsetSeconds != 7200 || ev.BasisOffsetSeconds != 0 {
		t.Fatalf("evidence = %+v, want OffsetSeconds=7200 BasisOffsetSeconds=0", ev)
	}
}

func TestSuggestionCameraClockOffsetFallbackToModel(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 7500, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	// Empty serial falls back to camera_model.
	camNoSerial := e.capturedCameraNode("camera", ".MP4", 0, 0, "", "Sony A7IV")
	// Non-empty serial keys by serial, not model.
	camWithSerial := e.capturedCameraNode("camera", ".MP4", 0, 0, "SN-OTHER", "Sony A7IV")

	offsets := []config.CameraClockOffset{{Camera: "Sony A7IV", OffsetSeconds: 7200}}
	e.applyCameraClockOffsets(offsets)
	w := NewWorker(e.db, nil, nil)
	s, err := w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	if got := len(e.suggestions(camNoSerial)); got != 1 {
		t.Fatalf("camNoSerial suggestions = %d, want 1", got)
	}
	if got := len(e.suggestions(camWithSerial)); got != 0 {
		t.Fatalf("camWithSerial suggestions = %d, want 0 (keyed by serial, not model)", got)
	}
}

func TestSuggestionCameraClockOffsetSymmetricBothSides(t *testing.T) {
	e := newEnv(t)
	// Two clips from the same offset camera (one with user GPS, one without),
	// 5 minutes apart: both get the offset, so they still match each other.
	camLocated := e.capturedCameraNode("camera", ".MP4", 0, 0, "SN-SYM", "FX3")
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, camLocated, lisbonLat, lisbonLon, e.userID)
	})
	camUnlocated := e.capturedCameraNode("camera", ".MP4", 300, 0, "SN-SYM", "FX3")

	// Also a GPS-less phone clip at +2h 05m (7500s) with no offset: it
	// matches camLocated because camLocated's +2h offset is applied on the
	// neighbour side too.
	phoneUnlocated := e.capturedNode("phone", ".MOV", 7500, 0)

	offsets := []config.CameraClockOffset{{Camera: "SN-SYM", OffsetSeconds: 7200}}
	e.applyCameraClockOffsets(offsets)
	w := NewWorker(e.db, nil, nil)
	s, err := w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if s.Suggested != 2 {
		t.Fatalf("suggested = %d, want 2", s.Suggested)
	}

	sugCam := e.suggestions(camUnlocated)
	if len(sugCam) != 1 || sugCam[0].BasisNodeID != camLocated {
		t.Fatalf("camUnlocated suggestions = %+v, want basis %d", sugCam, camLocated)
	}
	var evCam suggestionEvidence
	if err := json.Unmarshal([]byte(sugCam[0].EvidenceJson), &evCam); err != nil {
		t.Fatalf("unmarshal cam evidence: %v", err)
	}
	if evCam.OffsetSeconds != 7200 || evCam.BasisOffsetSeconds != 7200 {
		t.Fatalf("cam evidence = %+v, want both offsets 7200", evCam)
	}

	sugPhone := e.suggestions(phoneUnlocated)
	if len(sugPhone) != 1 || sugPhone[0].BasisNodeID != camLocated {
		t.Fatalf("phoneUnlocated suggestions = %+v, want basis %d", sugPhone, camLocated)
	}
	var evPhone suggestionEvidence
	if err := json.Unmarshal([]byte(sugPhone[0].EvidenceJson), &evPhone); err != nil {
		t.Fatalf("unmarshal phone evidence: %v", err)
	}
	if evPhone.OffsetSeconds != 0 || evPhone.BasisOffsetSeconds != 7200 {
		t.Fatalf("phone evidence = %+v, want OffsetSeconds=0 BasisOffsetSeconds=7200", evPhone)
	}
}

func TestSuggestionCameraClockOffsetTooSmallYieldsNoProposal(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 7500, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedCameraNode("camera", ".MP4", 0, 0, "SN-SMALL", "X100V")

	// +1h (3600s) leaves a 65-minute gap, still outside the 30-minute window.
	offsets := []config.CameraClockOffset{{Camera: "SN-SMALL", OffsetSeconds: 3600}}
	e.applyCameraClockOffsets(offsets)
	w := NewWorker(e.db, nil, nil)
	s, err := w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if s.Suggested != 0 || len(e.suggestions(camera)) != 0 {
		t.Fatalf("expected no proposal when offset is too small, got %+v", s)
	}

	// A sweep already past the camera can propose it on the next pass.
	w.setSuggestResumePoint(camera)
	e.setCameraClockOffsets([]config.CameraClockOffset{{Camera: "SN-SMALL", OffsetSeconds: 7200}})
	if err := captureclock.Process(context.Background(), e.db, nil, w.RewindSuggestions); err != nil {
		t.Fatal(err)
	}
	s, err = w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run after live offset update: %v", err)
	}
	if s.Suggested != 1 || len(e.suggestions(camera)) != 1 {
		t.Fatalf("expected 1 proposal after live offset update, got %+v", s)
	}
}

func TestSuggestionCameraClockOffsetRespectsBudget(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 7200, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	for i := 0; i < 5; i++ {
		e.capturedCameraNode("camera", ".MP4", i*60, 0, "SN-BUDGET", "X100V")
	}

	offsets := []config.CameraClockOffset{{Camera: "SN-BUDGET", OffsetSeconds: 7200}}
	e.applyCameraClockOffsets(offsets)
	w := NewWorker(e.db, nil, nil, WithSuggestBudget(2))
	s1, err := w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run 1: %v", err)
	}
	if s1.Candidates != 2 || s1.Suggested != 2 {
		t.Fatalf("Run 1: got %+v, want Candidates=2 Suggested=2", s1)
	}
	s2, err := w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run 2: %v", err)
	}
	if s2.Candidates != 2 || s2.Suggested != 2 {
		t.Fatalf("Run 2: got %+v, want Candidates=2 Suggested=2", s2)
	}
	s3, err := w.Run(context.Background())
	if err != nil {
		t.Fatalf("Run 3: %v", err)
	}
	if s3.Candidates != 1 || s3.Suggested != 1 {
		t.Fatalf("Run 3: got %+v, want Candidates=1 Suggested=1", s3)
	}
}

func TestSuggestionSkipsSidecarsAndAcceptsPhotosAndVideos(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)

	srt := e.capturedNode("camera", ".SRT", 60, 0)
	xmp := e.capturedNode("camera", ".xmp", 120, 0)
	mp4 := e.capturedNode("camera", ".MP4", 180, 0)
	jpg := e.capturedNode("camera", ".JPG", 240, 0)

	s := e.run()
	if s.Candidates != 2 || s.Suggested != 2 {
		t.Fatalf("got %+v, want Candidates=2 Suggested=2", s)
	}
	if got := len(e.suggestions(srt)); got != 0 {
		t.Errorf(".SRT suggestions = %d, want 0", got)
	}
	if got := len(e.suggestions(xmp)); got != 0 {
		t.Errorf(".xmp suggestions = %d, want 0", got)
	}
	if got := len(e.suggestions(mp4)); got != 1 {
		t.Errorf(".MP4 suggestions = %d, want 1", got)
	}
	if got := len(e.suggestions(jpg)); got != 1 {
		t.Errorf(".JPG suggestions = %d, want 1", got)
	}
}

func TestSuggestionSkipsProxyWithLineageParent(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)

	master := e.capturedNode("camera", ".MOV", 120, 0)
	proxy := e.capturedNode("camera", ".MP4", 120, 0)
	e.edge(master, proxy, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "stem", "")

	s := e.run()
	if s.Candidates != 1 || s.Suggested != 1 {
		t.Fatalf("got %+v, want Candidates=1 Suggested=1", s)
	}
	if got := len(e.suggestions(proxy)); got != 0 {
		t.Errorf("proxy suggestions = %d, want 0", got)
	}
	if got := len(e.suggestions(master)); got != 1 {
		t.Errorf("master suggestions = %d, want 1", got)
	}
}

func TestSuggestionKeepsExportOfProjectFileAsCandidate(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)

	project := e.capturedNode("camera", ".drp", 120, 0)
	export := e.capturedNode("camera", ".MP4", 130, 0)
	e.edge(project, export, "FINAL_EXPORT", "CONFIRMED", 1.0, "manual", "")

	s := e.run()
	if s.Candidates != 1 || s.Suggested != 1 {
		t.Fatalf("got %+v, want Candidates=1 Suggested=1", s)
	}
	if got := len(e.suggestions(project)); got != 0 {
		t.Errorf("project suggestions = %d, want 0", got)
	}
	if got := len(e.suggestions(export)); got != 1 {
		t.Errorf("export suggestions = %d, want 1", got)
	}
}

func TestSuggestionExpiresPendingWhenAssetLocated(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 120, 0)

	s1 := e.run()
	if s1.Suggested != 1 {
		t.Fatalf("Run 1 suggested = %d, want 1", s1.Suggested)
	}
	sug := e.suggestions(camera)
	if len(sug) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(sug))
	}
	sugID := sug[0].ID

	e.tx(func(q *sqlcgen.Queries) error {
		return q.SetUserNodeLocation(context.Background(), sqlcgen.SetUserNodeLocationParams{
			NodeID:          camera,
			Lat:             berlinLat,
			Lon:             berlinLon,
			GeocoderVersion: geo.Version,
			SetByUserID:     sql.NullInt64{Int64: e.userID, Valid: true},
		})
	})

	notified := 0
	s2, err := NewWorker(e.db, e.guard, nil, WithBatchSize(2), WithNotify(func() { notified++ })).Run(context.Background())
	if err != nil {
		t.Fatalf("Run 2: %v", err)
	}
	if s2.Written != 0 || s2.Removed != 0 || s2.Suggested != 0 || s2.Expired != 1 {
		t.Fatalf("Run 2 = %+v, want Written=0 Removed=0 Suggested=0 Expired=1", s2)
	}
	if notified != 1 {
		t.Errorf("notify calls = %d, want 1", notified)
	}
	if got := len(e.suggestions(camera)); got != 0 {
		t.Errorf("ListLocationSuggestions still returned %d rows, want 0", got)
	}
	row, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugID)
	if err != nil {
		t.Fatalf("GetLocationSuggestion: %v", err)
	}
	if !row.ExpiredAt.Valid {
		t.Errorf("expired_at is NULL, want non-NULL")
	}
	if row.State != "NEEDS_REVIEW" {
		t.Errorf("state = %q, want NEEDS_REVIEW", row.State)
	}
}

// A pending suggestion for a node that later becomes a frame of a set (its
// FRAME_OF edge is confirmed) is expired, not left as a second review.
func TestSuggestionExpiresPendingWhenNodeBecomesFrame(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 120, 0)
	anchor := e.capturedNode("anchor", ".JPG", 3000, 0)

	if s := e.run(); s.Suggested < 1 {
		t.Fatalf("Run 1 suggested = %d, want >= 1", s.Suggested)
	}
	if len(e.suggestions(camera)) != 1 {
		t.Fatalf("want one pending suggestion for camera")
	}
	e.edge(anchor, camera, "FRAME_OF", "CONFIRMED", 0.9, "frame_set", "{}")

	s2, err := NewWorker(e.db, e.guard, nil, WithBatchSize(2)).Run(context.Background())
	if err != nil {
		t.Fatalf("Run 2: %v", err)
	}
	if s2.Expired < 1 {
		t.Fatalf("Run 2 expired = %d, want >= 1", s2.Expired)
	}
	if got := len(e.suggestions(camera)); got != 0 {
		t.Errorf("frame still has %d pending suggestions, want 0", got)
	}
}

func TestSuggestionLeavesRejectedWhenAssetLocated(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 120, 0)

	s1 := e.run()
	if s1.Suggested != 1 {
		t.Fatalf("Run 1 suggested = %d, want 1", s1.Suggested)
	}
	sug := e.suggestions(camera)
	if len(sug) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(sug))
	}
	sugID := sug[0].ID

	e.tx(func(q *sqlcgen.Queries) error {
		n, err := q.RejectLocationSuggestion(context.Background(), sqlcgen.RejectLocationSuggestionParams{
			ID:               sugID,
			ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		if err != nil {
			return err
		}
		if n != 1 {
			t.Fatalf("RejectLocationSuggestion affected %d rows, want 1", n)
		}
		return q.SetUserNodeLocation(context.Background(), sqlcgen.SetUserNodeLocationParams{
			NodeID:          camera,
			Lat:             berlinLat,
			Lon:             berlinLon,
			GeocoderVersion: geo.Version,
			SetByUserID:     sql.NullInt64{Int64: e.userID, Valid: true},
		})
	})

	s2 := e.run()
	if s2.Expired != 0 {
		t.Fatalf("Run 2 expired = %d, want 0", s2.Expired)
	}
	row, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugID)
	if err != nil {
		t.Fatalf("GetLocationSuggestion: %v", err)
	}
	if row.ExpiredAt.Valid {
		t.Errorf("rejected proposal expired_at = %v, want NULL", row.ExpiredAt)
	}
	if row.State != "REJECTED" {
		t.Errorf("state = %q, want REJECTED", row.State)
	}

	// Even if the node's location is later removed, the REJECTED row
	// still blocks re-proposing that point.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.DeleteUserNodeLocation(context.Background(), camera)
		return err
	})
	s3 := e.run()
	if s3.Suggested != 0 {
		t.Fatalf("Run 3 suggested = %d, want 0 (rejected point must not be re-proposed)", s3.Suggested)
	}
}

// A frame set gets one proposal, on its first frame: every other frame is
// linked to it by FRAME_OF and takes its location by inheritance.
func TestSuggestionProposesFrameSetOnceNotPerFrame(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)

	anchor := e.capturedNode("timelapse", ".JPG", 60, 0)
	frames := make([]int64, 0, 3)
	for i := 0; i < 3; i++ {
		f := e.capturedNode("timelapse", ".JPG", 70+10*i, 0)
		e.edge(anchor, f, "FRAME_OF", "AUTO_ACCEPTED", 0.9, "frame_set", "{}")
		frames = append(frames, f)
	}

	s := e.run()
	if s.Candidates != 1 || s.Suggested != 1 {
		t.Fatalf("got %+v, want Candidates=1 Suggested=1", s)
	}
	if got := len(e.suggestions(anchor)); got != 1 {
		t.Errorf("anchor suggestions = %d, want 1", got)
	}
	for _, f := range frames {
		if got := len(e.suggestions(f)); got != 0 {
			t.Errorf("frame %d suggestions = %d, want 0", f, got)
		}
	}
}

// Confirming the anchor's suggestion locates every frame through lineage; a
// frame with a GPS fix of its own keeps it.
func TestConfirmingFrameSetAnchorLocatesFrames(t *testing.T) {
	e := newEnv(t)
	phone := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(phone, lisbonLat, lisbonLon)

	anchor := e.capturedNode("timelapse", ".JPG", 60, 0)
	plain := e.capturedNode("timelapse", ".JPG", 70, 0)
	own := e.capturedNode("timelapse", ".JPG", 86400, 0)
	e.edge(anchor, plain, "FRAME_OF", "AUTO_ACCEPTED", 0.9, "frame_set", "{}")
	e.edge(anchor, own, "FRAME_OF", "AUTO_ACCEPTED", 0.9, "frame_set", "{}")
	e.gps(own, berlinLat, berlinLon)

	e.run()
	sug := e.suggestions(anchor)
	if len(sug) != 1 {
		t.Fatalf("anchor suggestions = %d, want 1", len(sug))
	}
	e.tx(func(q *sqlcgen.Queries) error {
		if err := SetUserLocationTx(context.Background(), q, sug[0].NodeID, sug[0].Lat, sug[0].Lon, e.userID); err != nil {
			return err
		}
		_, err := q.ConfirmLocationSuggestion(context.Background(), sqlcgen.ConfirmLocationSuggestionParams{
			ID: sug[0].ID, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	})
	e.run()
	if l := e.mustLoc(plain, "lineage", "Lisbon"); l.SourceNodeID.Int64 != anchor {
		t.Errorf("frame source = %v, want the anchor", l.SourceNodeID)
	}
	e.mustLoc(own, "exif", "Berlin")
}

// onlySuggestion fails unless the node has exactly one proposal.
func (e *env) onlySuggestion(nodeID int64) (sqlcgen.NodeLocationSuggestion, suggestionEvidence) {
	e.t.Helper()
	sug := e.suggestions(nodeID)
	if len(sug) != 1 {
		e.t.Fatalf("suggestions = %d, want 1", len(sug))
	}
	var ev suggestionEvidence
	if err := json.Unmarshal([]byte(sug[0].EvidenceJson), &ev); err != nil {
		e.t.Fatalf("unmarshal evidence: %v", err)
	}
	return sug[0], ev
}

// A clip shot between a located clip before and one after, further apart
// than the agreement allows, gets the point between them.
func TestSuggestionInterpolatesBetweenClipsBeforeAndAfter(t *testing.T) {
	e := newEnv(t)
	before := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(before, 10, 20)
	after := e.capturedNode("phone", ".MOV", 1200, 0)
	e.gps(after, 10, 20.1)
	camera := e.capturedNode("camera", ".MP4", 300, 0)

	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	sug, ev := e.onlySuggestion(camera)
	if math.Abs(sug.Lon-20.025) > 1e-6 || math.Abs(sug.Lat-10) > 1e-6 {
		t.Fatalf("point = %v,%v want 10,20.025", sug.Lat, sug.Lon)
	}
	if sug.BasisNodeID != before || !sug.BasisAfterNodeID.Valid || sug.BasisAfterNodeID.Int64 != after {
		t.Fatalf("basis = %d/%v, want %d/%d", sug.BasisNodeID, sug.BasisAfterNodeID, before, after)
	}
	if ev.Before == nil || ev.After == nil || ev.Before.Lon != 20 || ev.After.Lon != 20.1 {
		t.Fatalf("evidence points = %+v / %+v", ev.Before, ev.After)
	}
	if ev.Mode != "interpolated" || math.Abs(ev.Fraction-0.25) > 1e-9 || ev.SpeedKmh <= 0 {
		t.Fatalf("evidence = %+v", ev)
	}
	// The proposal never writes a location.
	if _, ok := e.loc(camera); ok {
		t.Fatal("suggestion wrote a location")
	}
}

// Clips too far apart for the time between them are not interpolated; the
// nearest-clip rule then finds that they disagree.
func TestSuggestionTooFastToInterpolateFallsBack(t *testing.T) {
	e := newEnv(t)
	before := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(before, 10, 20)
	after := e.capturedNode("phone", ".MOV", 1200, 0)
	// About 500 km in 20 minutes: over 1000 km/h.
	e.gps(after, 10, 24.5)
	camera := e.capturedNode("camera", ".MP4", 300, 0)

	if s := e.run(); s.Suggested != 0 {
		t.Fatalf("suggested = %d, want 0", s.Suggested)
	}
	if got := len(e.suggestions(camera)); got != 0 {
		t.Fatalf("suggestions = %d, want 0", got)
	}
}

// With clips on one side only, the nearest clip is proposed as before.
func TestSuggestionOneSidedIsNearest(t *testing.T) {
	e := newEnv(t)
	a := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(a, lisbonLat, lisbonLon)
	b := e.capturedNode("phone", ".MOV", 300, 0)
	e.gps(b, lisbonLat, lisbonLon)
	camera := e.capturedNode("camera", ".MP4", 600, 0)

	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	sug, ev := e.onlySuggestion(camera)
	if sug.BasisNodeID != b || sug.BasisAfterNodeID.Valid {
		t.Fatalf("basis = %d/%v, want %d/NULL", sug.BasisNodeID, sug.BasisAfterNodeID, b)
	}
	if ev.Mode != "nearest" {
		t.Fatalf("mode = %q, want nearest", ev.Mode)
	}
}

// A rejected interpolated point is not proposed again.
func TestRejectedInterpolatedSuggestionIsNotProposedAgain(t *testing.T) {
	e := newEnv(t)
	before := e.capturedNode("phone", ".MOV", 0, 0)
	e.gps(before, 10, 20)
	after := e.capturedNode("phone", ".MOV", 1200, 0)
	e.gps(after, 10, 20.1)
	camera := e.capturedNode("camera", ".MP4", 300, 0)

	if s := e.run(); s.Suggested != 1 {
		t.Fatalf("suggested = %d, want 1", s.Suggested)
	}
	sug, _ := e.onlySuggestion(camera)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectLocationSuggestion(context.Background(), sqlcgen.RejectLocationSuggestionParams{
			ID: sug.ID, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	})
	if s := e.run(); s.Suggested != 0 {
		t.Fatalf("suggested after reject = %d, want 0", s.Suggested)
	}
	if got := e.suggestions(camera); len(got) != 1 || got[0].State != "REJECTED" {
		t.Fatalf("suggestions = %+v, want the rejected one only", got)
	}
}

// The clock offsets of both clips and the candidate are applied before the
// fraction is computed. Raw times put the candidate after both clips, so
// only the corrected times interpolate.
func TestSuggestionInterpolationAppliesClockOffsets(t *testing.T) {
	e := newEnv(t)
	before := e.capturedCameraNode("a", ".MOV", 0, 0, "SN-A", "A")
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, before, 10, 20, e.userID)
	})
	after := e.capturedCameraNode("b", ".MOV", 1800, 0, "SN-B", "B")
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, after, 10, 20.1, e.userID)
	})
	cand := e.capturedCameraNode("c", ".MP4", 3300, 0, "SN-C", "C")

	e.applyCameraClockOffsets([]config.CameraClockOffset{
		{Camera: "SN-A", OffsetSeconds: 3600},
		{Camera: "SN-B", OffsetSeconds: 3000},
		{Camera: "SN-C", OffsetSeconds: 600},
	})
	// Corrected: before 3600, after 4800, candidate 3900 -> fraction 0.25.
	w := NewWorker(e.db, nil, nil)
	if _, err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	sug, ev := e.onlySuggestion(cand)
	if math.Abs(sug.Lon-20.025) > 1e-6 {
		t.Fatalf("lon = %v, want 20.025", sug.Lon)
	}
	if ev.OffsetSeconds != 600 || ev.BasisOffsetSeconds != 3600 || ev.BasisAfterOffsetSeconds != 3000 {
		t.Fatalf("evidence = %+v", ev)
	}
	if sug.BasisNodeID != before || sug.BasisAfterNodeID.Int64 != after {
		t.Fatalf("basis = %d/%v", sug.BasisNodeID, sug.BasisAfterNodeID)
	}
}

// Interpolation takes the shorter way round the antimeridian.
func TestInterpolateSuggestionAntimeridian(t *testing.T) {
	cand := sqlcgen.ListLocationSuggestionCandidatesRow{
		NodeID: 3, CapturedAtCorrectedUnix: sql.NullInt64{Int64: 300, Valid: true},
	}
	p, ok := interpolateSuggestion(cand, []suggestionNeighbour{
		{nodeID: 1, lat: 0, lon: 179.95, capturedAt: 0},
		{nodeID: 2, lat: 0, lon: -179.95, capturedAt: 600},
	})
	if !ok {
		t.Fatal("not interpolated")
	}
	if math.Abs(math.Abs(p.lon)-180) > 1e-6 {
		t.Fatalf("lon = %v, want 180", p.lon)
	}
}
