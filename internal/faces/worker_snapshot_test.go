package faces

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestSnapshotReusedAcrossPass(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 6; i++ {
		p := (i % 3) + 1
		e.node(".mp4", e.locID, []int{p})
	}
	w := e.worker(WithBatchSize(2))
	stats, err := w.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 6 {
		t.Fatalf("Done = %d, want 6", stats.Done)
	}
	if got := w.clusterLoads.Load(); got != 1 {
		t.Fatalf("clusterLoads = %d, want 1 (reused across all batches of the pass)", got)
	}
}

type hookDetector struct {
	inner  Detector
	before func(ctx context.Context) error
}

func (d hookDetector) Ping(ctx context.Context) error { return d.inner.Ping(ctx) }
func (d hookDetector) Detect(ctx context.Context, jpeg []byte) ([]Detection, error) {
	if d.before != nil {
		if err := d.before(ctx); err != nil {
			return nil, err
		}
	}
	return d.inner.Detect(ctx, jpeg)
}

func TestSnapshotInvalidatedOnMergeBetweenAssets(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".mp4", e.locID, []int{1})
	b, _ := e.node(".mp4", e.locID, []int{2})
	if stats := e.run(); stats.Done != 2 {
		t.Fatalf("initial run Done = %d, want 2", stats.Done)
	}
	ca := e.clusterOf(a, 0)
	cb := e.clusterOf(b, 0)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, cb, "Alice")
		return err
	})

	// Queue two more assets: c (person 3) and d (person 1).
	// Between c and d in the same pass, merge ca into cb ("Alice").
	// d must see the merge and be assigned to Alice, not the old unnamed ca.
	e.node(".mp4", e.locID, []int{3})
	d, _ := e.node(".mp4", e.locID, []int{1})

	var calls int
	w := e.worker(WithDetector(func(Config) Detector {
		return hookDetector{
			inner: e.world,
			before: func(ctx context.Context) error {
				calls++
				if calls == 2 {
					e.tx(func(q *sqlcgen.Queries) error {
						_, err := MergeClustersTx(ctx, q, ca, cb)
						return err
					})
				}
				return nil
			},
		}
	}))
	stats, err := w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 2 {
		t.Fatalf("Done = %d, want 2", stats.Done)
	}
	if got := w.clusterLoads.Load(); got != 2 {
		t.Fatalf("clusterLoads = %d, want 2 (reloaded after merge)", got)
	}
	apps := e.appearances(d)
	if len(apps) != 1 || apps[0].ClusterID.Int64 != cb || apps[0].State != StateAssigned {
		t.Fatalf("node d appearances = %+v, want 1 ASSIGNED in cluster %d", apps, cb)
	}
}

func TestSnapshotInvalidatedOnRescanRollback(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b, _ := e.node(".mp4", e.locID, []int{2})
	c, _ := e.node(".mp4", e.locID, []int{2})

	w := e.worker()
	w.afterRescanHook = func(nodeID int64) error {
		if nodeID == b {
			return errors.New("simulated rollback")
		}
		return nil
	}
	stats, err := w.Run(ctx)
	if err == nil {
		t.Fatal("expected error from rolled-back rescan")
	}
	if stats.Done != 1 {
		t.Fatalf("Done = %d, want 1 (node c succeeded after node b rolled back)", stats.Done)
	}
	if got := w.clusterLoads.Load(); got != 2 {
		t.Fatalf("clusterLoads = %d, want 2 (reloaded after rollback)", got)
	}
	if apps := e.appearances(b); len(apps) != 0 {
		t.Fatalf("rolled-back node b has %d appearances, want 0", len(apps))
	}
	appsC := e.appearances(c)
	if len(appsC) != 1 {
		t.Fatalf("node c has %d appearances, want 1", len(appsC))
	}
	// If node c had matched the rolled-back snapshot's cluster, GetFaceCluster would fail.
	if _, err := e.db.Reader.GetFaceCluster(ctx, appsC[0].ClusterID.Int64); err != nil {
		t.Fatalf("node c cluster %d missing from DB: %v", appsC[0].ClusterID.Int64, err)
	}
}

func TestSnapshotMatchesFreshLoadRandomized(t *testing.T) {
	withSim := func(base, other Vec, sim float64) Vec {
		// base and other are orthogonal unit vectors, so sim*base + sqrt(1-sim^2)*other
		// is unit length with dot product sim against base.
		scale := math.Sqrt(1 - sim*sim)
		out := make(Vec, Dim)
		for i := range out {
			out[i] = float32(sim)*base[i] + float32(scale)*other[i]
		}
		return out.Normalize()
	}
	runSequence := func(forceFresh bool) ([]sqlcgen.FaceAppearance, []sqlcgen.ListFaceClustersRow) {
		e := newEnv(t)
		ctx := context.Background()
		rng := rand.New(rand.NewPCG(42, 99))

		// Base embeddings for 5 people, plus an orthogonal direction for perturbations.
		bases := make([]Vec, 5)
		for i := range bases {
			bases[i] = person(i+1, 0)
		}
		orth := person(99, 0)

		// Seed two named people (one visible, one hidden) and one unnamed cluster.
		s1, _ := e.node(".mp4", e.locID, []int{1})
		s2, _ := e.node(".mp4", e.locID, []int{2})
		s3, _ := e.node(".mp4", e.locID, []int{3})
		if stats := e.run(); stats.Done != 3 {
			t.Fatalf("seed run Done = %d, want 3", stats.Done)
		}
		e.tx(func(q *sqlcgen.Queries) error {
			if _, err := NameClusterTx(ctx, q, e.clusterOf(s1, 0), "Alice"); err != nil {
				return err
			}
			if _, err := NameClusterTx(ctx, q, e.clusterOf(s2, 0), "Bob"); err != nil {
				return err
			}
			if _, err := SetHiddenTx(ctx, q, e.clusterOf(s2, 0), true); err != nil {
				return err
			}
			// Mark s3's appearance as user-assigned on Alice to exercise the user-assigned own-face rule on rescan.
			_, err := MoveTx(ctx, q, e.appearances(s3)[0].ID, e.clusterOf(s1, 0))
			return err
		})

		// Build 20 randomised assets, with 1-3 faces each, using perturbed embeddings
		// that exercise Assign, Review, Join, and NewCluster.
		type customWorld struct {
			*world
			vecs map[string][][]Vec
		}
		cw := &customWorld{world: e.world, vecs: map[string][][]Vec{}}
		for i := 0; i < 20; i++ {
			id, path := e.node(".mp4", e.locID, []int{1})
			_ = id
			nFaces := 1 + rng.IntN(3)
			frameVecs := make([]Vec, nFaces)
			for f := 0; f < nFaces; f++ {
				b := bases[rng.IntN(len(bases))]
				// Mix of high similarity (>=0.6), review range (~0.52), and distant (~0.2).
				sims := []float64{0.92, 0.72, 0.52, 0.25}
				sim := sims[rng.IntN(len(sims))]
				frameVecs[f] = withSim(b, orth, sim)
			}
			cw.vecs[path] = [][]Vec{frameVecs}
		}

		// Custom detector that returns cw.vecs[path] and optionally bumps clusterGen
		// before each asset to force a fresh DB load in the baseline run.
		det := &randWorldDetector{
			world:      e.world,
			vecs:       cw.vecs,
			forceFresh: forceFresh,
		}
		w := e.worker(WithDetector(func(Config) Detector { return det }), WithBatchSize(7))
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if !forceFresh && w.clusterLoads.Load() != 1 {
			t.Fatalf("snapshot run clusterLoads = %d, want 1", w.clusterLoads.Load())
		}

		// Also rescan a few existing nodes (including s1 and s3) in a second pass.
		e.tx(func(q *sqlcgen.Queries) error {
			for _, nid := range []int64{s1, s3} {
				if _, err := q.DeleteFaceScanState(ctx, nid); err != nil {
					return err
				}
			}
			return nil
		})
		cw.vecs["/archive/clip1.mp4"] = [][]Vec{{withSim(bases[0], orth, 0.85)}}
		cw.vecs["/archive/clip3.mp4"] = [][]Vec{{withSim(bases[0], orth, 0.85)}}
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}

		var allApps []sqlcgen.FaceAppearance
		var allClusters []sqlcgen.ListFaceClustersRow
		e.tx(func(q *sqlcgen.Queries) error {
			var err error
			allClusters, err = q.ListFaceClusters(ctx)
			if err != nil {
				return err
			}
			nodes, err := q.ListFaceScanCandidates(ctx, sqlcgen.ListFaceScanCandidatesParams{AfterID: 0, Model: "none", Lim: 1000})
			if err != nil {
				return err
			}
			for _, n := range nodes {
				apps, err := q.ListFaceAppearancesForNode(ctx, n.ID)
				if err != nil {
					return err
				}
				for _, app := range apps {
					full, err := q.GetFaceAppearance(ctx, app.ID)
					if err != nil {
						return err
					}
					allApps = append(allApps, full)
				}
			}
			return nil
		})
		return allApps, allClusters
	}

	snapApps, snapClusters := runSequence(false)
	freshApps, freshClusters := runSequence(true)

	if len(snapApps) != len(freshApps) {
		t.Fatalf("appearances count: snapshot=%d, fresh=%d", len(snapApps), len(freshApps))
	}
	for i := range snapApps {
		a, b := snapApps[i], freshApps[i]
		if a.NodeID != b.NodeID || a.ClusterID != b.ClusterID || a.State != b.State ||
			a.AssignedBy != b.AssignedBy || math.Abs(a.Similarity-b.Similarity) > 1e-12 {
			t.Fatalf("appearance[%d] mismatch:\n  snapshot: %+v\n  fresh:    %+v", i, a, b)
		}
	}
	if len(snapClusters) != len(freshClusters) {
		t.Fatalf("clusters count: snapshot=%d, fresh=%d", len(snapClusters), len(freshClusters))
	}
	for i := range snapClusters {
		a, b := snapClusters[i], freshClusters[i]
		if a.ID != b.ID || a.PersonName != b.PersonName || a.Hidden != b.Hidden || a.N != b.N {
			t.Fatalf("cluster[%d] mismatch: snapshot=%+v fresh=%+v", i, a, b)
		}
	}
}

type randWorldDetector struct {
	world      *world
	vecs       map[string][][]Vec
	forceFresh bool
}

func (d *randWorldDetector) Ping(ctx context.Context) error { return d.world.Ping(ctx) }
func (d *randWorldDetector) Detect(ctx context.Context, data []byte) ([]Detection, error) {
	if d.forceFresh {
		bumpClusterGen()
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	path := d.world.byIndex[cfg.Width-100]
	if frames, ok := d.vecs[path]; ok {
		embs := frames[cfg.Height-100]
		out := make([]Detection, 0, len(embs))
		for k, emb := range embs {
			out = append(out, Detection{
				Box:   Box{X1: float64(10 + 20*k), Y1: 10, X2: float64(25 + 20*k), Y2: 40},
				Score: 0.9, Embedding: emb,
			})
		}
		return out, nil
	}
	return d.world.Detect(ctx, data)
}

func TestConcurrentClusterGenBumpDuringScanRetries(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".mp4", e.locID, []int{1})
	b, _ := e.node(".mp4", e.locID, []int{2})
	if stats := e.run(); stats.Done != 2 {
		t.Fatalf("initial run Done = %d, want 2", stats.Done)
	}
	ca := e.clusterOf(a, 0)
	cb := e.clusterOf(b, 0)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, cb, "Alice")
		return err
	})

	d, _ := e.node(".mp4", e.locID, []int{1})
	w := e.worker()
	var hooked atomic.Int64
	w.beforeCommitHook = func(nodeID int64) {
		// Runs after ReadTx snapshot load + decideTracks, before InTx.
		// Acquiring e.tx here also proves InTx is NOT held during matching.
		if nodeID == d && hooked.Add(1) == 1 {
			e.tx(func(q *sqlcgen.Queries) error {
				_, err := MergeClustersTx(ctx, q, ca, cb)
				return err
			})
		}
	}
	stats, err := w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 {
		t.Fatalf("Done = %d, want 1", stats.Done)
	}
	if got := w.commitRetries.Load(); got != 1 {
		t.Fatalf("commitRetries = %d, want 1", got)
	}
	if got := w.clusterLoads.Load(); got != 2 {
		t.Fatalf("clusterLoads = %d, want 2 (initial + reload after retry)", got)
	}
	apps := e.appearances(d)
	if len(apps) != 1 || apps[0].ClusterID.Int64 != cb || apps[0].State != StateAssigned {
		t.Fatalf("node d appearances = %+v, want 1 ASSIGNED in merged cluster %d", apps, cb)
	}
	e.checkSums()
}

func TestSnapshotBoundedExemplarsAndQuantizationAccuracy(t *testing.T) {
	sc := snapshotCluster{cluster: Cluster{ID: 1, Named: true, Sum: Zero()}}
	lookA := axis(0)
	lookB := axis(1)
	for i := 0; i < maxSnapshotMembers+50; i++ {
		sc.cluster.Sum = sc.cluster.Sum.Add(lookA)
		sc.cluster.N++
		sc.addMember(lookA, quantizeVec(lookA), memberMeta{nodeID: int64(i + 1)})
	}
	for i := 0; i < ExemplarK; i++ {
		sc.cluster.Sum = sc.cluster.Sum.Add(lookB)
		sc.cluster.N++
		sc.addMember(lookB, quantizeVec(lookB), memberMeta{nodeID: int64(1000 + i)})
	}
	if got := len(sc.cluster.QMembers); got != maxSnapshotMembers {
		t.Fatalf("QMembers len = %d, want capped at %d", got, maxSnapshotMembers)
	}
	// Minority look B appended after the cap must still match via retained exemplars.
	if sim := ClusterSimilarity(sc.cluster, lookB); sim < 0.99 {
		t.Fatalf("ClusterSimilarity(lookB) = %v, want >= 0.99", sim)
	}
	if sim := ClusterSimilarity(sc.cluster, axis(2)); sim > 0.01 {
		t.Fatalf("ClusterSimilarity(stranger) = %v, want <= 0.01", sim)
	}

	// Verify int8 quantization dot-product error stays small on random unit vectors.
	rng := rand.New(rand.NewPCG(7, 13))
	randUnit := func() Vec {
		v := make(Vec, Dim)
		for i := range v {
			v[i] = float32(rng.NormFloat64())
		}
		return v.Normalize()
	}
	var maxErr float64
	for range 200 {
		a, b := randUnit(), randUnit()
		exact := a.Dot(b)
		qv := quantizeVec(a)
		approx := qv.Dot(b)
		if diff := math.Abs(exact - approx); diff > maxErr {
			maxErr = diff
		}
	}
	if maxErr > 0.015 {
		t.Fatalf("max int8 dot product error = %v, want <= 0.015", maxErr)
	}
}

func TestSnapshotReleasedWhenIdle(t *testing.T) {
	e := newEnv(t)
	e.node(".mp4", e.locID, []int{1})
	e.node(".mp4", e.locID, []int{2})
	w := e.worker()
	stats, err := w.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 2 {
		t.Fatalf("Done = %d, want 2", stats.Done)
	}
	w.snapMu.Lock()
	snap := w.snap
	w.snapMu.Unlock()
	if snap != nil {
		t.Fatalf("w.snap = %p after idle Run completion, want nil", snap)
	}
}

func TestSweepCropsBulkDeletesOrphans(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	crops := NewCrops(t.TempDir())
	e.crops = crops

	a, _ := e.node(".mp4", e.locID, []int{1})
	b, _ := e.node(".mp4", e.locID, []int{2})
	if stats := e.run(); stats.Done != 2 {
		t.Fatalf("initial run Done = %d, want 2", stats.Done)
	}
	liveA := e.appearances(a)[0].ID
	liveB := e.appearances(b)[0].ID

	// Write live crops plus > sweepCropsBatchSize orphans to exercise multi-batch lookup.
	for _, id := range []int64{liveA, liveB} {
		if err := crops.Write(id, []byte("live")); err != nil {
			t.Fatal(err)
		}
	}
	orphanCount := sweepCropsBatchSize + 25
	for i := 0; i < orphanCount; i++ {
		if err := crops.Write(int64(100000+i), []byte("orphan")); err != nil {
			t.Fatal(err)
		}
	}

	w := e.worker()
	w.sweepCrops(ctx)

	remaining, err := crops.List()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(remaining)
	want := []int64{liveA, liveB}
	slices.Sort(want)
	if !slices.Equal(remaining, want) {
		t.Fatalf("remaining crops = %v, want %v", remaining, want)
	}
}

func TestConcurrentPoolScanAndUserEditsRaceFree(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	seed, _ := e.node(".mp4", e.locID, []int{1})
	if stats := e.run(); stats.Done != 1 {
		t.Fatalf("seed run Done = %d, want 1", stats.Done)
	}
	seedCluster := e.clusterOf(seed, 0)

	for i := 0; i < 12; i++ {
		e.node(".mp4", e.locID, []int{(i % 3) + 1})
	}
	w := NewWorker(e.db, nil, nil, nil, e.crops, func() Config { return e.cfg }, 4, nil,
		WithDetector(func(Config) Detector { return e.world }),
		WithFrameSource(e.world),
		WithBatchSize(4),
	)
	runCtx, cancel := context.WithCancel(ctx)
	w.pool.Run(runCtx)
	w.pooled = true
	defer func() {
		cancel()
		w.pool.Drain()
	}()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 3 {
			name := "Alice"
			if i%2 == 1 {
				name = "Alice Renamed"
			}
			_ = e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				_, err := NameClusterTx(ctx, q, seedCluster, name)
				return err
			})
		}
	}()
	stats, err := w.Run(ctx)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 12 {
		t.Fatalf("Done = %d, want 12", stats.Done)
	}
	e.checkSums()
}
