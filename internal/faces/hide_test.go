package faces

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// leaning returns a unit vector with similarity sim to axis(0), the rest of it
// pointing along axis(other).
func leaning(sim float64, other int) Vec {
	a, b := axis(0), axis(other)
	rest := math.Sqrt(1 - sim*sim)
	out := make(Vec, Dim)
	for i := range out {
		out[i] = float32(sim)*a[i] + float32(rest)*b[i]
	}
	return out.Normalize()
}

// seedCluster stores a cluster (named unless name is empty) with one face,
// each on a node of its own, per embedding.
func (e *env) seedCluster(name string, embs ...Vec) (cluster int64, faces []int64) {
	e.t.Helper()
	ctx := context.Background()
	state := StateUnnamed
	if name != "" {
		state = StateAssigned
	}
	e.tx(func(q *sqlcgen.Queries) (err error) {
		cluster, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
			PersonName:   sql.NullString{String: name, Valid: name != ""},
			EmbeddingSum: Zero().Encode(),
		})
		if err != nil {
			return err
		}
		for _, emb := range embs {
			id, err := seedFace(ctx, e, q, cluster, emb, state)
			if err != nil {
				return err
			}
			faces = append(faces, id)
		}
		return nil
	})
	return cluster, faces
}

// seenAt records the sampled times of a face.
func (e *env) seenAt(face int64, ms ...int64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		for _, m := range ms {
			if err := q.InsertFaceAppearanceFrame(context.Background(), sqlcgen.InsertFaceAppearanceFrameParams{
				AppearanceID: face, FrameMs: m, X2: 0.2, Y2: 0.2, Score: 0.9,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// sameNodeFace stores another single face, in a cluster of its own, on the
// node of face.
func (e *env) sameNodeFace(face int64, emb Vec) (cluster, id int64) {
	e.t.Helper()
	ctx := context.Background()
	e.tx(func(q *sqlcgen.Queries) (err error) {
		a, err := q.GetFaceAppearance(ctx, face)
		if err != nil {
			return err
		}
		cluster, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: emb.Encode(), N: 1})
		if err != nil {
			return err
		}
		id, err = q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
			NodeID: a.NodeID, ClusterID: sql.NullInt64{Int64: cluster, Valid: true}, Embedding: emb.Encode(),
			BestScore: 0.9, X2: 0.3, Y2: 0.3, Frames: 1, State: StateUnnamed, Model: e.cfg.Model,
		})
		return err
	})
	return cluster, id
}

func (e *env) setHidden(id int64, hidden bool) int {
	e.t.Helper()
	var n int
	e.tx(func(q *sqlcgen.Queries) (err error) {
		n, err = SetHiddenTx(context.Background(), q, id, hidden)
		return err
	})
	e.checkSums()
	return n
}

func (e *env) face(id int64) sqlcgen.FaceAppearance {
	e.t.Helper()
	a, err := e.db.Reader.GetFaceAppearance(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

// wantIn asserts which cluster a face is in.
func (e *env) wantIn(what string, face, cluster int64) {
	e.t.Helper()
	if got := e.face(face).ClusterID.Int64; got != cluster {
		e.t.Errorf("%s: face %d is in cluster %d, want %d", what, face, got, cluster)
	}
}

func (e *env) wantGone(cluster int64) {
	e.t.Helper()
	if _, err := e.db.Reader.GetFaceCluster(context.Background(), cluster); !errors.Is(err, sql.ErrNoRows) {
		e.t.Errorf("emptied cluster %d is still there: %v", cluster, err)
	}
}

func TestHideCollectsMatchingFacesSeenOnce(t *testing.T) {
	e := newEnv(t)
	group, _ := e.seedCluster("", axis(0), axis(0))
	match, matchFaces := e.seedCluster("", leaning(0.8, 1))
	low, lowFaces := e.seedCluster("", leaning(0.45, 2))
	pair, pairFaces := e.seedCluster("", leaning(0.7, 3), leaning(0.7, 3))

	if n := e.setHidden(group, true); n != 1 {
		t.Fatalf("collected = %d, want 1", n)
	}
	got := e.face(matchFaces[0])
	if got.ClusterID.Int64 != group || got.State != StateUnnamed || got.AssignedBy.Valid || math.Abs(got.Similarity-0.8) > 1e-5 {
		t.Fatalf("collected face = cluster %d %s by %q sim %v", got.ClusterID.Int64, got.State, got.AssignedBy.String, got.Similarity)
	}
	e.wantGone(match)
	e.wantIn("below the threshold", lowFaces[0], low)
	for _, f := range pairFaces {
		e.wantIn("group of two", f, pair)
	}
}

func TestHideLeavesFacesThatAreSomebodyElse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	group, groupFaces := e.seedCluster("", axis(0), axis(0))
	e.seenAt(groupFaces[0], 0, 3000)

	rejected, rejectedFaces := e.seedCluster("", leaning(0.9, 1))
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertFaceRejection(ctx, sqlcgen.InsertFaceRejectionParams{AppearanceID: rejectedFaces[0], ClusterID: group})
	})

	sameFrame, sameFrameFace := e.sameNodeFace(groupFaces[0], leaning(0.9, 2))
	e.seenAt(sameFrameFace, 3000)
	// The same clip, but never at the same time.
	otherTime, otherTimeFace := e.sameNodeFace(groupFaces[0], leaning(0.9, 3))
	e.seenAt(otherTimeFace, 6000)

	// Each is 0.6 like the group and closer to somebody else.
	e.seedCluster("Anna", leaning(0.6, 4))
	likeNamed, likeNamedFaces := e.seedCluster("", leaning(0.6, 4))
	e.seedCluster("", leaning(0.6, 5), leaning(0.6, 5))
	likePair, likePairFaces := e.seedCluster("", leaning(0.6, 5))

	if n := e.setHidden(group, true); n != 1 {
		t.Fatalf("collected = %d, want 1", n)
	}
	e.wantIn("rejected", rejectedFaces[0], rejected)
	e.wantIn("same frame", sameFrameFace, sameFrame)
	e.wantIn("closer to a named person", likeNamedFaces[0], likeNamed)
	e.wantIn("closer to a group of two", likePairFaces[0], likePair)
	e.wantIn("other time", otherTimeFace, group)
	e.wantGone(otherTime)
}

func TestHideKeepsNotThisPersonBetweenFaces(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	group, groupFaces := e.seedCluster("", axis(0), axis(0))
	reject := func(face, cluster int64) {
		e.tx(func(q *sqlcgen.Queries) error {
			return q.InsertFaceRejection(ctx, sqlcgen.InsertFaceRejectionParams{AppearanceID: face, ClusterID: cluster})
		})
	}
	// The second is "not" the first; both match the group.
	first, firstFaces := e.seedCluster("", leaning(0.8, 1))
	second, secondFaces := e.seedCluster("", leaning(0.8, 2))
	reject(secondFaces[0], first)
	// A face of the group is "not" this one.
	third, thirdFaces := e.seedCluster("", leaning(0.8, 3))
	reject(groupFaces[0], third)

	if n := e.setHidden(group, true); n != 1 {
		t.Fatalf("collected = %d, want 1", n)
	}
	e.wantIn("rejected against", firstFaces[0], group)
	e.wantGone(first)
	e.wantIn("rejected a matching face", secondFaces[0], second)
	e.wantIn("rejected by the group", thirdFaces[0], third)
	got, err := e.db.Reader.ListFaceRejectionsForAppearance(ctx, secondFaces[0])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []int64{group}) {
		t.Fatalf("rejection = %v, want it carried to %d", got, group)
	}
}

// A group that shrank to one face keeps its "not the same person" answers.
func TestHideHonoursNotTheSamePerson(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	group, _ := e.seedCluster("", axis(0), axis(0))
	dismiss := func(a, b int64) {
		e.tx(func(q *sqlcgen.Queries) error { return DismissSamePersonTx(ctx, q, a, b) })
	}
	fromGroup, fromGroupFaces := e.seedCluster("", leaning(0.8, 1))
	dismiss(group, fromGroup)
	first, firstFaces := e.seedCluster("", leaning(0.8, 2))
	second, secondFaces := e.seedCluster("", leaning(0.8, 3))
	dismiss(first, second)
	other, _ := e.seedCluster("", axis(4), axis(4))
	collected, collectedFaces := e.seedCluster("", leaning(0.8, 5))
	dismiss(collected, other)

	if n := e.setHidden(group, true); n != 1 {
		t.Fatalf("collected = %d, want 1", n)
	}
	e.wantIn("not the group", fromGroupFaces[0], fromGroup)
	e.wantIn("not the second", firstFaces[0], first)
	e.wantIn("not the first", secondFaces[0], second)
	e.wantIn("not somebody else", collectedFaces[0], group)
	got, err := e.db.Reader.ListFaceSamePersonDismissalsForCluster(ctx, group)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(got, func(d sqlcgen.ListFaceSamePersonDismissalsForClusterRow) bool {
		return d.ClusterA+d.ClusterB == group+other
	}) {
		t.Errorf("dismissals of the group = %v, want the one with %d carried over", got, other)
	}
	left, err := e.db.Reader.ListFaceSamePersonDismissalsForCluster(ctx, collected)
	if err != nil || len(left) != 0 {
		t.Errorf("dismissals of the removed cluster = %v (%v)", left, err)
	}
}

func TestHideSkipsFacesOnTrashedAssets(t *testing.T) {
	e := newEnv(t)
	group, _ := e.seedCluster("", axis(0), axis(0))
	trashed, faces := e.seedCluster("", leaning(0.8, 1))
	e.tx(func(q *sqlcgen.Queries) error {
		return q.MarkNodeTrashed(context.Background(), e.face(faces[0]).NodeID)
	})
	if n := e.setHidden(group, true); n != 0 {
		t.Fatalf("collected = %d, want 0", n)
	}
	e.wantIn("trashed", faces[0], trashed)
}

func TestHideCollectedFacesPullInNoOthers(t *testing.T) {
	near := leaning(0.8, 1)
	// Like near, not like the group.
	far := leaning(0.4, 1)
	if near.Dot(far) < JoinSimilarity {
		t.Fatalf("bad fixture: near.far = %v", near.Dot(far))
	}
	for _, order := range [][]Vec{{near, far}, {far, near}} {
		e := newEnv(t)
		group, _ := e.seedCluster("", axis(0), axis(0))
		var faces []int64
		var clusters []int64
		for _, v := range order {
			c, f := e.seedCluster("", v)
			clusters, faces = append(clusters, c), append(faces, f[0])
		}
		if n := e.setHidden(group, true); n != 1 {
			t.Fatalf("collected = %d, want 1", n)
		}
		for i, v := range order {
			want := clusters[i]
			if slices.Equal(v, near) {
				want = group
			}
			e.wantIn("chain", faces[i], want)
		}
	}
}

func TestHideNamedPersonAndUnhide(t *testing.T) {
	e := newEnv(t)
	anna, annaFaces := e.seedCluster("Anna", axis(0), axis(0))
	// Proposals and tags aside, a stray is below the auto-assign threshold.
	stray, strayFaces := e.seedCluster("", leaning(0.55, 1))
	node := e.face(strayFaces[0]).NodeID

	if n := e.setHidden(anna, true); n != 1 {
		t.Fatalf("collected = %d, want 1", n)
	}
	got := e.face(strayFaces[0])
	if got.State != StateAssigned || got.AssignedBy.String != "auto" {
		t.Fatalf("collected face = %s by %q, want ASSIGNED by auto", got.State, got.AssignedBy.String)
	}
	e.wantGone(stray)
	if p := e.people(node); len(p) != 0 {
		t.Fatalf("hidden person tags: %v", p)
	}

	// Hiding a hidden person collects nothing.
	late, lateFaces := e.seedCluster("", leaning(0.8, 2))
	if n := e.setHidden(anna, true); n != 0 {
		t.Fatalf("hiding again collected %d, want 0", n)
	}
	e.wantIn("already hidden", lateFaces[0], late)

	if n := e.setHidden(anna, false); n != 0 {
		t.Fatalf("unhiding collected %d, want 0", n)
	}
	e.wantIn("unhide", lateFaces[0], late)
	e.wantIn("unhide keeps the collected face", strayFaces[0], anna)
	for _, f := range append(annaFaces, strayFaces[0]) {
		if p := e.people(e.face(f).NodeID); p["Anna"] != "faces" {
			t.Fatalf("face %d not tagged after unhiding: %v", f, p)
		}
	}
}

func TestHideASecondTimeAfterUnhidingCollectsNothing(t *testing.T) {
	e := newEnv(t)
	group, _ := e.seedCluster("Anna", axis(0), axis(0))
	e.seedCluster("", leaning(0.8, 1))
	if n := e.setHidden(group, true); n != 1 {
		t.Fatalf("collected = %d, want 1", n)
	}
	e.setHidden(group, false)
	if n := e.setHidden(group, true); n != 0 {
		t.Fatalf("second hide collected %d, want 0", n)
	}
}

func TestHideCollectKeepsSnapshotFresh(t *testing.T) {
	s := newSameFrame(t)
	stray, _ := s.seedCluster("", leaning(0.55, 1))
	bumpClusterGen()
	// The worker's snapshot now holds the stray's cluster.
	s.rescanNew(trackAt(leaning(0, 2), 0))

	if n := s.setHidden(s.anna, true); n != 1 {
		t.Fatalf("collected = %d, want 1", n)
	}
	s.wantGone(stray)
	if s.w.snap.gen == clusterGen.Load() {
		t.Fatal("the hide did not invalidate the worker's snapshot")
	}
	// The next scan reloads; rescanNew compares it with a fresh load.
	s.rescanNew(trackAt(axis(0), 0))
	if s.w.snap.gen != clusterGen.Load() {
		t.Fatal("snapshot not reloaded")
	}
}
