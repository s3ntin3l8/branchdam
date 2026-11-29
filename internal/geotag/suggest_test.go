package geotag

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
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
		Lim: 100, Off: 0,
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
			BasisNodeID: row.BasisNodeID, State: row.State, EvidenceJson: row.EvidenceJson,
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
	total, err := e.db.Reader.CountLocationSuggestions(context.Background())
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
