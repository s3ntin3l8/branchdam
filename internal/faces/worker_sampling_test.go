package faces

import (
	"context"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// A change of interval or cap rescans the videos, once, with the new number
// of frames; a still image is never listed for it, and a row from before the
// sampling column (empty signature) counts as differing.
func TestSamplingChangeRescansVideosOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip, _ := e.node(".mp4", e.locID, []int{1}, []int{1})
	still, _ := e.node(".jpg", e.locID, []int{1})
	if s := e.run(); s.Done != 2 {
		t.Fatalf("first pass = %+v", s)
	}
	if st := e.scanState(clip); st.Sampling != "2:10:20" || st.Frames != 2 {
		t.Fatalf("clip state = %+v", st)
	}
	if st := e.scanState(still); st.Sampling != "2:10:20" {
		t.Fatalf("still state = %+v", st)
	}
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("idle pass scanned %+v", s)
	}

	e.cfg.FrameIntervalSec = 5
	backlog := func() int64 {
		n, err := e.db.Reader.CountFaceScanBacklog(ctx, sqlcgen.CountFaceScanBacklogParams{Model: e.cfg.Model, Sampling: e.cfg.Sampling()})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := backlog(); n != 1 {
		t.Fatalf("backlog after interval change = %d, want the video", n)
	}
	if s := e.run(); s.Done != 1 {
		t.Fatalf("interval change should rescan only the video: %+v", s)
	}
	if n := backlog(); n != 0 {
		t.Fatalf("backlog after the rescan = %d", n)
	}
	if st := e.scanState(clip); st.Sampling != "2:5:20" || st.Frames != 4 {
		t.Fatalf("clip state after interval change = %+v", st)
	}
	if st := e.scanState(still); st.Sampling != "2:10:20" {
		t.Fatalf("still was rescanned: %+v", st)
	}
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("video queued again after one pass: %+v", s)
	}

	e.cfg.MaxFramesPerClip = 3
	if s := e.run(); s.Done != 1 {
		t.Fatalf("cap change should rescan the video: %+v", s)
	}
	if st := e.scanState(clip); st.Sampling != "2:5:3" || st.Frames != 3 {
		t.Fatalf("clip state after cap change = %+v", st)
	}
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("video queued again after one pass: %+v", s)
	}

	// A row written before the column existed has an empty signature.
	e.tx(func(q *sqlcgen.Queries) error {
		st := e.scanState(clip)
		return q.UpsertFaceScanState(ctx, sqlcgen.UpsertFaceScanStateParams{
			NodeID: clip, State: st.State, Reason: st.Reason, Attempts: st.Attempts,
			Model: st.Model, Stamp: st.Stamp, Sampling: "", Frames: st.Frames,
		})
	})
	if s := e.run(); s.Done != 1 {
		t.Fatalf("legacy row not rescanned: %+v", s)
	}
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("legacy row queued again: %+v", s)
	}
}

// Until a video is rescanned its faces stay; a rescan caused by sampling
// keeps what a person decided: a face moved to a named person stays that
// person's (by user), and a "not this person" still holds.
func TestSamplingRescanKeepsUserDecisions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip, _ := e.node(".mp4", e.locID, []int{1, 2, 3}, []int{1, 2, 3})
	still, _ := e.node(".jpg", e.locID, []int{3})
	e.run()
	before := e.appearances(clip)
	if len(before) != 3 {
		t.Fatalf("appearances = %+v", before)
	}
	anna := before[0].ClusterID.Int64
	cara := e.clusterOf(still, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, anna, "Anna"); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, cara, "Cara"); return err })
	// The person in the second face is moved to Anna by hand; the third
	// face is Cara by name, then said not to be.
	e.tx(func(q *sqlcgen.Queries) error { _, err := MoveTx(ctx, q, before[1].ID, anna); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := RejectTx(ctx, q, before[2].ID); return err })
	e.checkSums()

	// Changing the setting alone leaves the faces as they are.
	e.cfg.FrameIntervalSec = 5
	pre := e.appearances(clip)
	if len(pre) != 3 || pre[0].ID != before[0].ID || pre[1].ID != before[1].ID || pre[2].ID != before[2].ID {
		t.Fatalf("faces changed before the rescan: %+v", pre)
	}

	if s := e.run(); s.Done != 1 {
		t.Fatalf("rescan = %+v", s)
	}
	after := e.appearances(clip)
	if len(after) != 3 {
		t.Fatalf("appearances after rescan = %+v", after)
	}
	for i, a := range after {
		if a.ID == before[i].ID {
			t.Fatalf("face %d not replaced", i)
		}
	}
	for i := 0; i < 2; i++ {
		a := after[i]
		if a.ClusterID.Int64 != anna || a.State != StateAssigned || a.AssignedBy.String != "user" {
			t.Fatalf("face %d lost the person's decision: %+v", i, a)
		}
	}
	third := after[2]
	if third.ClusterID.Int64 == cara || third.State == StateAssigned {
		t.Fatalf("rejected person came back: %+v", third)
	}
	rej, err := e.db.Reader.ListFaceRejectionsForAppearance(ctx, third.ID)
	if err != nil || len(rej) != 1 || rej[0] != cara {
		t.Fatalf("rejection not carried over: %v %v", rej, err)
	}
	if got := e.people(clip); got["Anna"] != "faces" || got["Cara"] != "" {
		t.Fatalf("people after rescan = %v", got)
	}
	if st := e.scanState(clip); st.Sampling != "2:5:20" {
		t.Fatalf("state = %+v", st)
	}
	for _, id := range []int64{anna, cara} {
		if _, err := e.db.Reader.GetFaceCluster(ctx, id); err != nil {
			t.Fatalf("named person %d removed: %v", id, err)
		}
	}
}

// A face a person assigned that the denser scan no longer finds is not kept,
// but its named person is.
func TestSamplingRescanDropsUnmatchedAssignedFace(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip, path := e.node(".mp4", e.locID, []int{1}, []int{1})
	e.run()
	anna := e.clusterOf(clip, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, anna, "Anna"); return err })
	e.world.frames[path] = [][]int{{2}, {2}}
	e.cfg.MaxFramesPerClip = 5
	if s := e.run(); s.Done != 1 {
		t.Fatalf("rescan = %+v", s)
	}
	app := e.appearances(clip)
	if len(app) != 1 || app[0].ClusterID.Int64 == anna || app[0].AssignedBy.String == "user" {
		t.Fatalf("unmatched face kept or misassigned: %+v", app)
	}
	if _, err := e.db.Reader.GetFaceCluster(ctx, anna); err != nil {
		t.Fatalf("named person removed: %v", err)
	}
}
