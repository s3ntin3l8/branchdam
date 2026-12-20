package faces

import (
	"context"
	"database/sql"
	"reflect"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestGroupTracksRecordsEverySighting(t *testing.T) {
	// Person 1 is in frames 1, 2 and 5 of 6; person 2 shares frame 2 and 3.
	var frames []Frame
	for i := 0; i < 6; i++ {
		fr := Frame{Ms: int64(i+1) * 1000, Width: 100, Height: 100}
		switch i {
		case 0, 1, 4:
			fr.Faces = append(fr.Faces, det(1, i, 0.8+float64(i)/100))
		}
		if i == 1 || i == 2 {
			fr.Faces = append(fr.Faces, det(2, i, 0.9))
		}
		frames = append(frames, fr)
	}
	tracks := GroupTracks(frames)
	if len(tracks) != 2 {
		t.Fatalf("tracks = %d, want 2", len(tracks))
	}
	ms := func(tr Track) []int64 {
		var out []int64
		for _, s := range tr.Sightings {
			out = append(out, s.Ms)
		}
		return out
	}
	if got := ms(tracks[0]); !reflect.DeepEqual(got, []int64{1000, 2000, 5000}) {
		t.Fatalf("person 1 sightings = %v", got)
	}
	if got := ms(tracks[1]); !reflect.DeepEqual(got, []int64{2000, 3000}) {
		t.Fatalf("person 2 sightings = %v", got)
	}
	if int(tracks[0].Frames) != len(tracks[0].Sightings) {
		t.Fatalf("frames %d != sightings %d", tracks[0].Frames, len(tracks[0].Sightings))
	}
	if s := tracks[0].Sightings[1]; s.Score != 0.81 || s.Box.X1 != 0.1 || s.Box.Y2 != 0.4 {
		t.Fatalf("sighting = %+v", s)
	}

	// Two alike faces in one frame never share a sighting.
	twin := GroupTracks([]Frame{{Ms: 7, Width: 1, Height: 1, Faces: []Detection{det(3, 0, 1), det(3, 1, 1)}}})
	if len(twin) != 2 || len(twin[0].Sightings) != 1 || len(twin[1].Sightings) != 1 {
		t.Fatalf("twin tracks = %+v", twin)
	}
}

func TestSampleStepMs(t *testing.T) {
	at := func(ms ...int64) []Frame {
		var out []Frame
		for _, m := range ms {
			out = append(out, Frame{Ms: m})
		}
		return out
	}
	for _, c := range []struct {
		frames []Frame
		want   int64
	}{
		{nil, 0}, {at(0), 0}, {at(5000, 15000, 25000), 10000},
		{at(5000, 25000, 35000), 10000}, // a frame that did not decode leaves a double gap
	} {
		if got := SampleStepMs(c.frames); got != c.want {
			t.Fatalf("SampleStepMs(%v) = %d, want %d", c.frames, got, c.want)
		}
	}
}

func (e *env) frameRows(nodeID int64) map[int64][]int64 {
	e.t.Helper()
	out := map[int64][]int64{}
	for _, a := range e.appearances(nodeID) {
		rows, err := e.db.Reader.ListFaceAppearanceFrameMs(context.Background(), "["+itoa(a.ID)+"]")
		if err != nil {
			e.t.Fatal(err)
		}
		for _, r := range rows {
			out[a.ID] = append(out[a.ID], r.FrameMs)
		}
	}
	return out
}

func itoa(n int64) string { return string(appendInt(nil, n)) }

func appendInt(b []byte, n int64) []byte {
	if n >= 10 {
		b = appendInt(b, n/10)
	}
	return append(b, byte('0'+n%10))
}

func (e *env) count(query string) int {
	e.t.Helper()
	raw, err := sql.Open("sqlite3", e.path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	var n int
	if err := raw.QueryRow(query).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// orphanFrameRows counts frame rows whose appearance is gone.
func (e *env) orphanFrameRows() int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM face_appearance_frames f LEFT JOIN face_appearances a ON a.id = f.appearance_id WHERE a.id IS NULL`)
}

func (e *env) totalFrameRows() int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM face_appearance_frames`)
}

func TestWorkerStoresOneFrameRowPerSighting(t *testing.T) {
	e := newEnv(t)
	// Person 1 is in frames 0, 1 and 4 of 6 (a gap between), person 2 in frame 2.
	clip, _ := e.node(".mp4", e.locID, []int{1}, []int{1}, []int{2}, nil, []int{1}, nil)
	still, _ := e.node(".jpg", e.locID, []int{3})
	if s := e.run(); s.Done != 2 {
		t.Fatalf("pass = %+v", s)
	}
	rows := e.frameRows(clip)
	var got [][]int64
	for _, a := range e.appearances(clip) {
		got = append(got, rows[a.ID])
	}
	want := [][]int64{{5000, 15000, 45000}, {25000}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frame rows = %v, want %v", got, want)
	}
	if st := e.scanState(clip); st.SampleStepMs != 10000 {
		t.Fatalf("sample step = %d", st.SampleStepMs)
	}
	// A still image stores one frame at 0 ms and has no step.
	sr := e.frameRows(still)
	if a := e.appearances(still); len(a) != 1 || !reflect.DeepEqual(sr[a[0].ID], []int64{0}) {
		t.Fatalf("still frame rows = %v", sr)
	}
	if st := e.scanState(still); st.SampleStepMs != 0 {
		t.Fatalf("still sample step = %d", st.SampleStepMs)
	}

	// A rescan replaces the rows and leaves none behind.
	e.cfg.FrameIntervalSec = 5
	if s := e.run(); s.Done != 1 {
		t.Fatalf("rescan = %+v", s)
	}
	if n := e.orphanFrameRows(); n != 0 {
		t.Fatalf("%d orphan frame rows after rescan", n)
	}
	// At 5 s the 60 s clip has 12 samples (2.5 s, 7.5 s, ...): person 1 is
	// in the first two original frames and the fifth, person 2 in the third.
	rows = e.frameRows(clip)
	got = nil
	for _, a := range e.appearances(clip) {
		got = append(got, rows[a.ID])
	}
	if want := [][]int64{{2500, 7500, 12500, 17500, 42500, 47500}, {22500, 27500}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("frame rows after rescan = %v, want %v", got, want)
	}
	if n := e.totalFrameRows(); n != 6+2+1 { // plus the still's one row
		t.Fatalf("total frame rows = %d, want 9", n)
	}
	if st := e.scanState(clip); st.SampleStepMs != 5000 {
		t.Fatalf("sample step after rescan = %d", st.SampleStepMs)
	}
}

func TestForgetAndWipeWithFrameRows(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".mp4", e.locID, []int{1}, []int{1})
	b, _ := e.node(".mp4", e.locID, []int{2}, []int{2}, []int{2})
	e.run()
	if e.totalFrameRows() != 5 {
		t.Fatalf("frame rows = %d, want 5", e.totalFrameRows())
	}
	c := e.clusterOf(a, 0)
	var ids []int64
	e.tx(func(q *sqlcgen.Queries) (err error) { ids, err = ForgetClusterTx(ctx, q, c); return err })
	if len(ids) != 1 || e.totalFrameRows() != 3 || e.orphanFrameRows() != 0 {
		t.Fatalf("after forget: ids %v rows %d orphans %d", ids, e.totalFrameRows(), e.orphanFrameRows())
	}
	_ = b
	e.tx(func(q *sqlcgen.Queries) error { _, err := WipeTx(ctx, q); return err })
	if e.totalFrameRows() != 0 {
		t.Fatalf("wipe left %d frame rows", e.totalFrameRows())
	}
}

// A pass that fails keeps the faces and frame rows of the last completed
// scan, so it keeps that scan's sample step too.
func TestFailedRescanKeepsSampleStep(t *testing.T) {
	e := newEnv(t)
	clip, _ := e.node(".mp4", e.locID, []int{1}, []int{1}, []int{1})
	e.run()
	if st := e.scanState(clip); st.SampleStepMs != 10000 {
		t.Fatalf("sample step = %d", st.SampleStepMs)
	}
	e.cfg.FrameIntervalSec = 5
	e.world.reject = true
	if s := e.run(); s.Failed != 1 {
		t.Fatalf("pass = %+v", s)
	}
	if st := e.scanState(clip); st.SampleStepMs != 10000 {
		t.Fatalf("sample step after a failed rescan = %d, want 10000", st.SampleStepMs)
	}
	if n := e.totalFrameRows(); n != 3 {
		t.Fatalf("frame rows = %d, want the 3 of the last good scan", n)
	}
}

// A face a person decided on, on a node that has been in a frame set, takes
// the sightings of the track it absorbs in the next rescan.
func TestRescanKeepingDecidedFaceRewritesFrames(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	other, _ := e.node(".mp4", e.locID, []int{9})
	clip, _ := e.node(".mp4", e.locID, []int{1}, []int{1}, []int{1}, []int{1}, []int{1}, []int{1})
	e.run()
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, e.clusterOf(clip, 0), "Anna")
		return err
	})
	// The clip joins a frame set and leaves it again: it has a frame set history.
	edge := e.frameEdge(other, clip)
	e.tx(func(q *sqlcgen.Queries) error { return q.DeactivateFrameEdge(ctx, edge.ID) })
	before := e.appearances(clip)
	e.cfg.FrameIntervalSec = 5
	e.run()
	after := e.appearances(clip)
	if len(after) != 1 || after[0].ID != before[0].ID {
		t.Fatalf("faces before %+v after %+v, want the kept face", before, after)
	}
	rows := e.frameRows(clip)[after[0].ID]
	if len(rows) != 12 || rows[0] != 2500 {
		t.Fatalf("kept face frame rows = %v, want 12 at the 5 s spacing", rows)
	}
	if st := e.scanState(clip); st.SampleStepMs != 5000 {
		t.Fatalf("sample step = %d", st.SampleStepMs)
	}
	seen := false
	for _, ms := range rows {
		seen = seen || ms == after[0].BestFrameMs
	}
	if !seen {
		t.Fatalf("best frame %d is not one of the sightings %v", after[0].BestFrameMs, rows)
	}
	if n := e.orphanFrameRows(); n != 0 {
		t.Fatalf("%d orphan rows", n)
	}
}

// A kept face no track matches keeps no sightings: they were sampled at the
// previous spacing, so seenMs is omitted rather than reported against the new step.
func TestRescanKeepingDecidedFaceWithoutTrackDropsFrames(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip, _ := e.node(".mp4", e.locID, []int{1}, []int{1})
	e.run()
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, e.clusterOf(clip, 0), "Anna")
		return err
	})
	if len(e.frameRows(clip)) != 1 {
		t.Fatalf("setup: frame rows %v", e.frameRows(clip))
	}
	e.tx(func(q *sqlcgen.Queries) error {
		_, _, err := rescanKeepingDecidedTx(ctx, q, clip, []Track{track(9, 0)}, e.cfg.Model, e.cfg.AutoAssign)
		return err
	})
	if rows := e.frameRows(clip); len(rows) != 0 {
		t.Fatalf("kept face without a track still has frame rows %v", rows)
	}
	if n := e.orphanFrameRows(); n != 0 {
		t.Fatalf("%d orphan rows", n)
	}
}
