package faces

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// randomVecs returns n random unit vectors.
func randomVecs(n int, seed uint64) []Vec {
	r := rand.New(rand.NewPCG(seed, 1))
	out := make([]Vec, n)
	for i := range out {
		v := make(Vec, Dim)
		for j := range v {
			v[j] = float32(r.NormFloat64())
		}
		out[i] = v.Normalize()
	}
	return out
}

// seedFace stores one face of cluster c on a node of its own.
func seedFace(ctx context.Context, e *env, q *sqlcgen.Queries, c int64, emb Vec, state string) (int64, error) {
	e.n++
	n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
		NodeUuid: fmt.Sprintf("n-%d", e.n), StorageLocationID: e.locID, FilePath: fmt.Sprintf("/archive/f%d.jpg", e.n),
		FileName: fmt.Sprintf("f%d.jpg", e.n), FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000,
		IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
	})
	if err != nil {
		return 0, err
	}
	by := sql.NullString{}
	if state == StateAssigned {
		by = sql.NullString{String: "auto", Valid: true}
	}
	id, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
		NodeID: n.ID, ClusterID: sql.NullInt64{Int64: c, Valid: true}, Embedding: emb.Encode(),
		BestScore: 0.9, X2: 0.3, Y2: 0.3, Frames: 1, State: state, AssignedBy: by, Model: e.cfg.Model,
	})
	if err != nil {
		return 0, err
	}
	return id, adjustCluster(ctx, q, c, emb, +1)
}

// TestRematchEqualsOneAtATime: scoring in parallel blocks decides exactly what
// comparing the faces one after another does, where every assigned face at once
// counts as an example for the next ones, across blocks and within one.
func TestRematchEqualsOneAtATime(t *testing.T) {
	const autoAssign = 0.6
	e := newEnv(t)
	ctx := context.Background()
	r := rand.New(rand.NewPCG(5, 5))
	people := randomVecs(3, 1)
	noise := randomVecs(rematchBlock+200, 2)
	steps := randomVecs(len(noise), 3)
	// drift changes a little with every face, so after a while a face looks
	// like the ones just before it and like nothing the person started with.
	drift := people[0]

	// near returns a unit vector leaning towards base.
	near := func(base, off Vec, lean float64) Vec {
		out := make(Vec, Dim)
		for i := range out {
			out[i] = float32(lean)*base[i] + off[i]
		}
		return out.Normalize()
	}

	type cand struct {
		id       int64
		emb      Vec
		rejected map[int64]bool
	}
	var targets []Cluster
	var cands []cand
	e.tx(func(q *sqlcgen.Queries) error {
		for i, base := range people {
			c, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
				PersonName: sql.NullString{String: fmt.Sprintf("P%d", i), Valid: true}, EmbeddingSum: Zero().Encode(),
			})
			if err != nil {
				return err
			}
			tc := Cluster{ID: c, Named: true, Sum: Zero()}
			for _, off := range randomVecs(i+1, uint64(10+i)) { // 1, 2 and 3 members
				m := near(base, off, 1.5)
				if _, err := seedFace(ctx, e, q, c, m, StateAssigned); err != nil {
					return err
				}
				tc.Sum, tc.N, tc.Members = tc.Sum.Add(m), tc.N+1, append(tc.Members, m)
			}
			targets = append(targets, tc)
		}
		for i, off := range noise {
			// Strangers, faces from unlike to alike, and the drifting look.
			emb := off
			switch i % 3 {
			case 1:
				emb = near(people[r.IntN(len(people))], off, r.Float64()*1.6)
			case 2:
				drift = near(drift, steps[i], 3)
				emb = drift
			}
			c, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: Zero().Encode()})
			if err != nil {
				return err
			}
			id, err := seedFace(ctx, e, q, c, emb, StateUnnamed)
			if err != nil {
				return err
			}
			cd := cand{id: id, emb: emb, rejected: map[int64]bool{}}
			if r.IntN(5) == 0 {
				p := targets[r.IntN(len(targets))].ID
				cd.rejected[p] = true
				if err := q.InsertFaceRejection(ctx, sqlcgen.InsertFaceRejectionParams{AppearanceID: id, ClusterID: p}); err != nil {
					return err
				}
			}
			cands = append(cands, cd)
		}
		return nil
	})

	want := map[int64]Decision{}
	var wantRes RematchResult
	for _, c := range cands {
		d := Match(c.emb, targets, c.rejected, autoAssign)
		want[c.id] = d
		switch d.Outcome {
		case Assign:
			wantRes.Assigned++
			for i := range targets {
				if targets[i].ID == d.ClusterID {
					targets[i].Sum = targets[i].Sum.Add(c.emb)
					targets[i].N++
					targets[i].Members = append(targets[i].Members, c.emb)
				}
			}
		case Review:
			wantRes.Proposed++
		}
	}
	if wantRes.Assigned < 50 || wantRes.Proposed < 20 {
		t.Fatalf("seed gives too few matches to prove anything: %+v", wantRes)
	}

	e.tx(func(q *sqlcgen.Queries) error {
		res, err := RematchTx(ctx, q, nil, autoAssign)
		if err != nil {
			return err
		}
		if res.Assigned != wantRes.Assigned || res.Proposed != wantRes.Proposed {
			t.Errorf("result = %+v, want %+v", res, wantRes)
		}
		for _, c := range cands {
			a, err := q.GetFaceAppearance(ctx, c.id)
			if err != nil {
				return err
			}
			d := want[c.id]
			state := map[Outcome]string{Assign: StateAssigned, Review: StateNeedsReview, NewCluster: StateUnnamed}[d.Outcome]
			if a.State != state {
				t.Errorf("face %d: state %s, want %s", c.id, a.State, state)
				continue
			}
			if d.Outcome != NewCluster && (a.ClusterID.Int64 != d.ClusterID || math.Abs(a.Similarity-d.Similarity) > 1e-6) {
				t.Errorf("face %d: person %d at %v, want %d at %v", c.id, a.ClusterID.Int64, a.Similarity, d.ClusterID, d.Similarity)
			}
		}
		return nil
	})
	e.checkSums()
}

func TestTopSims(t *testing.T) {
	for _, tc := range []struct {
		sims []float64
		want float64
	}{
		{nil, math.Inf(-1)},
		{[]float64{-0.5}, -0.5},
		{[]float64{0.2, 0.4}, 0.3},
		{[]float64{0.9, 0.1, 0.5, 0.7, 0.3}, 0.7},
		{[]float64{0.5, 0.5, 0.5, 0.5}, 0.5},
	} {
		var top topSims
		for _, s := range tc.sims {
			top.add(s)
		}
		if got := top.mean(); got != tc.want && math.Abs(got-tc.want) > 1e-12 {
			t.Errorf("mean of the best of %v = %v, want %v", tc.sims, got, tc.want)
		}
	}
}

func TestDotEqualsPlainLoop(t *testing.T) {
	vecs := randomVecs(20, 4)
	for _, n := range []int{0, 1, 3, 4, 5, 511, Dim} {
		for i := 1; i < len(vecs); i++ {
			v, w := vecs[i-1][:n], vecs[i] // the shorter one decides
			var want float64
			for j := range v {
				want += float64(v[j]) * float64(w[j])
			}
			if a, b := v.Dot(w), w.Dot(v); math.Abs(a-want) > 1e-12 || math.Abs(b-want) > 1e-12 {
				t.Fatalf("length %d: Dot = %v and %v, want %v", n, a, b, want)
			}
		}
	}
}
