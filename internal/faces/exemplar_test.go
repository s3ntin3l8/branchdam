package faces

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// axis is the unit vector along dimension i.
func axis(i int) Vec {
	v := Zero()
	v[i] = 1
	return v
}

// near is a unit vector with cosine similarity sim to axis(i), the rest on
// axis(other).
func near(i, other int, sim float64) Vec {
	v := Zero()
	v[i] = float32(sim)
	v[other] = float32(math.Sqrt(1 - sim*sim))
	return v
}

// exemplars builds a cluster from member groups, keeping Sum and N in step.
func exemplars(id int64, named bool, groups ...[]Vec) Cluster {
	c := Cluster{ID: id, Named: named, Sum: Zero()}
	for _, g := range groups {
		for _, m := range g {
			c.Sum, c.N, c.Members = c.Sum.Add(m), c.N+1, append(c.Members, m)
		}
	}
	return c
}

func repeat(v Vec, n int) []Vec {
	out := make([]Vec, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func TestClusterSimilarity(t *testing.T) {
	// Two looks, A the minority: the average sits near B.
	two := exemplars(1, false, repeat(axis(0), 3), repeat(axis(1), 9))
	face := near(0, 2, 0.9)
	if s := two.Sum.Normalize().Dot(face); s >= JoinSimilarity {
		t.Fatalf("fixture: centroid similarity %v is not below the join threshold", s)
	}
	if s := ClusterSimilarity(two, face); math.Abs(s-0.9) > 1e-6 {
		t.Fatalf("two looks: %v, want 0.9", s)
	}
	if d := Match(face, []Cluster{two}, nil, 0.6); d.Outcome != Join || d.ClusterID != 1 {
		t.Fatalf("two looks: %+v", d)
	}

	// One wrongly assigned face does not make strangers like it match.
	outlier := exemplars(1, true, repeat(axis(0), 8), []Vec{axis(1)})
	if s := ClusterSimilarity(outlier, axis(1)); math.Abs(s-1.0/ExemplarK) > 1e-6 {
		t.Fatalf("outlier: %v, want 1/%d", s, ExemplarK)
	}
	if d := Match(axis(1), []Cluster{outlier}, nil, 0.6); d.Outcome != NewCluster {
		t.Fatalf("outlier: %+v", d)
	}

	// Only the top ExemplarK count, whatever order the members are in.
	mixed := exemplars(1, false)
	for i, sim := range []float64{0.7, 0.1, 0.9, 0.2, 0.8} {
		mixed.Members = append(mixed.Members, near(0, i+1, sim))
	}
	mixed.Sum, mixed.N = axis(9), 5 // a centroid unlike the face
	if s := ClusterSimilarity(mixed, axis(0)); math.Abs(s-0.8) > 1e-6 {
		t.Fatalf("top k: %v, want 0.8", s)
	}
	mixed.Members = mixed.Members[:2]
	if s := ClusterSimilarity(mixed, axis(0)); math.Abs(s-0.4) > 1e-6 {
		t.Fatalf("fewer members than k: %v, want 0.4", s)
	}

	// No members: the centroid score.
	bare := Cluster{ID: 1, Sum: axis(0).Add(axis(1)), N: 2}
	if got, want := ClusterSimilarity(bare, axis(0)), bare.Sum.Normalize().Dot(axis(0)); got != want {
		t.Fatalf("no members: %v, want %v", got, want)
	}

	// A tie goes to the lower id.
	tie := []Cluster{exemplars(1, true, repeat(axis(0), 2)), exemplars(2, true, repeat(axis(0), 5))}
	if d := Match(axis(0), tie, nil, 0.6); d.Outcome != Assign || d.ClusterID != 1 {
		t.Fatalf("tie: %+v", d)
	}
}

// track is a one-frame track of person p, sample s.
func track(p, s int) Track { return Track{Sum: person(p, s), Frames: 1, BestScore: 0.9} }

func (e *env) rescan(tracks ...Track) int64 {
	e.t.Helper()
	id, _ := e.node(".jpg", e.locID)
	e.tx(func(q *sqlcgen.Queries) error {
		_, _, err := RescanTx(context.Background(), q, id, tracks, e.cfg.Model, e.cfg.AutoAssign)
		return err
	})
	e.checkSums()
	return id
}

func (e *env) clusters() []Cluster {
	e.t.Helper()
	var out []Cluster
	e.tx(func(q *sqlcgen.Queries) (err error) {
		out, err = loadClustersForRescan(context.Background(), q, 0)
		return err
	})
	return out
}

func TestRescanMatchesAMergedLook(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	// Anna's usual look (9 faces) and a second one (3 faces) that starts
	// out as its own cluster.
	var usual, second int64
	for s := range 9 {
		usual = e.rescan(track(1, s))
	}
	for s := range 3 {
		second = e.rescan(track(2, s))
	}
	anna, other := e.clusterOf(usual, 0), e.clusterOf(second, 0)
	if anna == other {
		t.Fatal("fixture: both looks landed in one cluster")
	}
	e.tx(func(q *sqlcgen.Queries) error {
		if _, err := NameClusterTx(ctx, q, anna, "Anna"); err != nil {
			return err
		}
		_, err := MergeClustersTx(ctx, q, other, anna)
		return err
	})

	// Before: the average alone puts the new face in a new cluster.
	centroidOnly := e.clusters()
	for i := range centroidOnly {
		centroidOnly[i].Members = nil
	}
	if d := Match(person(2, 20), centroidOnly, nil, e.cfg.AutoAssign); d.Outcome != NewCluster {
		t.Fatalf("fixture: centroid-only outcome %+v, want a new cluster", d)
	}

	// After: it is Anna.
	a := e.appearances(e.rescan(track(2, 20)))
	if len(a) != 1 || a[0].ClusterID.Int64 != anna || a[0].State != StateAssigned {
		t.Fatalf("appearance = %+v, want ASSIGNED to cluster %d", a, anna)
	}
}

type countingDBTX struct {
	*sql.Tx
	memberQueries int
}

func (c *countingDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "name: ListFaceClusterMemberEmbeddings ") {
		c.memberQueries++
	}
	return c.Tx.QueryContext(ctx, query, args...)
}

func TestRescanLoadsMembersOnceAndKeepsThemInStep(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "count.db")
	database, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	e := &env{t: t, db: database, world: newWorld(), cfg: Config{Model: "buffalo_l", AutoAssign: 0.6}}
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "archive", RootPath: "/archive", Tier: "TIER3_MASTER_ARCHIVE"})
		e.locID = loc.ID
		return err
	})

	// Three people; Anna is named, with one face waiting for review.
	first := e.rescan(track(1, 0), track(2, 0), track(3, 0))
	anna := e.clusterOf(first, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, anna, "Anna"); return err })
	strict := e.cfg.AutoAssign
	e.cfg.AutoAssign = 1.1
	proposed := e.appearances(e.rescan(track(1, 1)))
	e.cfg.AutoAssign = strict
	if proposed[0].State != StateNeedsReview {
		t.Fatalf("fixture: %+v, want a proposal", proposed[0])
	}

	clusters := e.clusters()
	for _, c := range clusters {
		if int64(len(c.Members)) != c.N || c.N != 1 {
			t.Fatalf("cluster %d: %d members, n %d, want 1 (no proposals)", c.ID, len(c.Members), c.N)
		}
	}

	// Growth within one rescan, for an existing and a new cluster.
	node, _ := e.node(".jpg", e.locID)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := saveTracksTx(ctx, q, node, []Track{track(2, 1), track(4, 0), track(4, 1)}, e.cfg.Model, e.cfg.AutoAssign, clusters, nil)
		return err
	})
	if got := len(clusters[1].Members); got != 2 || clusters[1].N != 2 {
		t.Fatalf("grown cluster: %d members, n %d, want 2", got, clusters[1].N)
	}
	if a, b := e.clusterOf(node, 1), e.clusterOf(node, 2); a != b {
		t.Fatalf("new cluster: tracks landed in %d and %d", a, b)
	}
	for _, c := range e.clusters() {
		if int64(len(c.Members)) != c.N {
			t.Fatalf("cluster %d: %d members, n %d", c.ID, len(c.Members), c.N)
		}
	}

	tx, err := raw.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	counting := &countingDBTX{Tx: tx}
	node, _ = e.node(".jpg", e.locID)
	if _, _, err := RescanTx(ctx, sqlcgen.New(counting), node, []Track{track(1, 2), track(2, 2), track(5, 0)}, e.cfg.Model, e.cfg.AutoAssign); err != nil {
		t.Fatal(err)
	}
	if counting.memberQueries != 1 {
		t.Fatalf("member queries = %d, want 1", counting.memberQueries)
	}
}

func TestRescanDropsOwnAutoMember(t *testing.T) {
	for _, otherFaces := range []int{1, 2, 8} {
		t.Run(fmt.Sprintf("%d_other_faces", otherFaces), func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			var annaNode int64
			for range otherFaces {
				annaNode = e.rescan(Track{Sum: axis(0), Frames: 1, BestScore: 0.9})
			}
			anna := e.clusterOf(annaNode, 0)
			e.tx(func(q *sqlcgen.Queries) error {
				_, err := NameClusterTx(ctx, q, anna, "Anna")
				return err
			})

			// A stranger's face (similarity 0.2 to Anna) was wrongly auto-assigned
			// and never rejected.
			stranger := near(0, 1, 0.2)
			strangerNode, _ := e.node(".jpg", e.locID)
			e.tx(func(q *sqlcgen.Queries) error {
				_, _, err := RescanTx(ctx, q, strangerNode, []Track{{Sum: stranger, Frames: 1, BestScore: 0.9}}, e.cfg.Model, 0.1)
				return err
			})
			before := e.appearances(strangerNode)
			if len(before) != 1 || before[0].ClusterID.Int64 != anna || before[0].State != StateAssigned || before[0].AssignedBy.String != "auto" {
				t.Fatalf("fixture: %+v, want auto-assigned to cluster %d", before, anna)
			}

			// On rescan, the stranger's own old auto-assigned face must not pull it
			// back into Anna's cluster (neither assigned nor proposed).
			e.tx(func(q *sqlcgen.Queries) error {
				_, _, err := RescanTx(ctx, q, strangerNode, []Track{{Sum: stranger, Frames: 1, BestScore: 0.9}}, e.cfg.Model, e.cfg.AutoAssign)
				return err
			})
			e.checkSums()
			after := e.appearances(strangerNode)
			if len(after) != 1 || after[0].ClusterID.Int64 == anna || after[0].State != StateUnnamed {
				t.Fatalf("after rescan = %+v, want UNNAMED in a new cluster (not %d)", after, anna)
			}
		})
	}
}

func TestRescanKeepsOwnUserMember(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	var usual int64
	for range 9 {
		usual = e.rescan(Track{Sum: axis(0), Frames: 1, BestScore: 0.9})
	}
	anna := e.clusterOf(usual, 0)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, anna, "Anna")
		return err
	})

	// A second look that exists only on one clip (similarity 0.42 to Anna's
	// usual look, so it starts in its own cluster), merged in by a user.
	secondLook := near(0, 1, 0.42)
	second := e.rescan(Track{Sum: secondLook, Frames: 1, BestScore: 0.9})
	other := e.clusterOf(second, 0)
	if other == anna {
		t.Fatal("fixture: second look landed in Anna's cluster")
	}
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := MergeClustersTx(ctx, q, other, anna)
		return err
	})
	before := e.appearances(second)
	if len(before) != 1 || before[0].AssignedBy.String != "user" {
		t.Fatalf("fixture: %+v, want assigned_by=user", before)
	}

	// Rescanning that clip keeps it assigned to Anna via its own user-assigned member.
	e.tx(func(q *sqlcgen.Queries) error {
		_, _, err := RescanTx(ctx, q, second, []Track{{Sum: secondLook, Frames: 1, BestScore: 0.9}}, e.cfg.Model, e.cfg.AutoAssign)
		return err
	})
	e.checkSums()
	after := e.appearances(second)
	if len(after) != 1 || after[0].ClusterID.Int64 != anna || after[0].State != StateAssigned {
		t.Fatalf("after rescan = %+v, want ASSIGNED to cluster %d", after, anna)
	}
}

func TestRescanOnlyClipAutoUsesCentroid(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	first := e.rescan(track(1, 0))
	anna := e.clusterOf(first, 0)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, anna, "Anna")
		return err
	})
	only := e.rescan(track(1, 1))
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := RemoveNodeAppearancesTx(ctx, q, first)
		return err
	})
	before := e.appearances(only)
	if len(before) != 1 || before[0].ClusterID.Int64 != anna || before[0].AssignedBy.String != "auto" {
		t.Fatalf("fixture: %+v, want auto-assigned to cluster %d", before, anna)
	}

	// Rescanning the only clip of a named person (with assigned_by='auto')
	// still matches that person through the cluster centroid.
	e.tx(func(q *sqlcgen.Queries) error {
		_, _, err := RescanTx(ctx, q, only, []Track{track(1, 1)}, e.cfg.Model, e.cfg.AutoAssign)
		return err
	})
	e.checkSums()
	after := e.appearances(only)
	if len(after) != 1 || after[0].ClusterID.Int64 != anna || after[0].State != StateAssigned {
		t.Fatalf("after rescan = %+v, want ASSIGNED to cluster %d", after, anna)
	}
}
