package faces

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"sync"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// SamePersonPair is two unnamed clusters that are probably one person. A is
// the lower id.
type SamePersonPair struct {
	A, B       int64
	Similarity float64
}

// SamePersonPairs lists the pairs of unnamed clusters, each with at least two
// counted live faces, whose average fingerprints have a cosine of at least
// SamePersonSimilarity, most similar first, then by ids. Left out: two hidden
// clusters, dismissed pairs, and clusters with faces in the same frame of one
// asset (two people). It compares every cluster with every other one, so call
// it on a reader, never inside a writer transaction.
func SamePersonPairs(ctx context.Context, q *sqlcgen.Queries) ([]SamePersonPair, error) {
	rows, err := q.ListFaceSamePersonCandidates(ctx)
	if err != nil {
		return nil, err
	}
	centroids := make([]Vec, len(rows))
	for i, r := range rows {
		sum, err := Decode(r.EmbeddingSum)
		if err != nil {
			return nil, fmt.Errorf("cluster %d: %w", r.ID, err)
		}
		centroids[i] = sum.Normalize()
	}

	// Rows are id-ascending, so i < j gives A < B.
	found := make([][]SamePersonPair, len(rows))
	workers := min(runtime.GOMAXPROCS(0), len(rows))
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := w; i < len(rows) && ctx.Err() == nil; i += workers {
				for j := i + 1; j < len(rows); j++ {
					if rows[i].Hidden == 1 && rows[j].Hidden == 1 {
						continue
					}
					if sim := centroids[i].Dot(centroids[j]); sim >= SamePersonSimilarity {
						found[i] = append(found[i], SamePersonPair{A: rows[i].ID, B: rows[j].ID, Similarity: sim})
					}
				}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	dismissals, err := q.ListFaceSamePersonDismissals(ctx)
	if err != nil {
		return nil, err
	}
	dismissed := make(map[[2]int64]bool, len(dismissals))
	for _, d := range dismissals {
		dismissed[[2]int64{d.ClusterA, d.ClusterB}] = true
	}
	var pairs []SamePersonPair
	var ids [][2]int64
	for _, list := range found {
		for _, p := range list {
			if key := [2]int64{p.A, p.B}; !dismissed[key] {
				pairs = append(pairs, p)
				ids = append(ids, key)
			}
		}
	}
	if len(pairs) == 0 {
		return nil, nil
	}

	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	shared, err := q.ListFaceClustersSharingFrame(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	for _, i := range shared {
		pairs[i].A = 0 // marks the pair for removal; ids start at 1
	}
	pairs = slices.DeleteFunc(pairs, func(p SamePersonPair) bool { return p.A == 0 })
	slices.SortFunc(pairs, func(x, y SamePersonPair) int {
		return cmp.Or(cmp.Compare(y.Similarity, x.Similarity), cmp.Compare(x.A, y.A), cmp.Compare(x.B, y.B))
	})
	return pairs, nil
}

// DismissSamePersonTx remembers that two clusters are different people.
func DismissSamePersonTx(ctx context.Context, q *sqlcgen.Queries, a, b int64) error {
	if a == b {
		return ErrSameCluster
	}
	for _, id := range []int64{a, b} {
		if _, err := getCluster(ctx, q, id); err != nil {
			return err
		}
	}
	return q.InsertFaceSamePersonDismissal(ctx, sqlcgen.InsertFaceSamePersonDismissalParams{
		ClusterA: min(a, b), ClusterB: max(a, b),
	})
}

// moveDismissalsTx hands the dismissals of a merged-away cluster to the
// surviving one: whoever was not from is not into either. A dismissal of the
// two merged clusters themselves is dropped, the merge having overruled it.
func moveDismissalsTx(ctx context.Context, q *sqlcgen.Queries, from, into int64) error {
	rows, err := q.ListFaceSamePersonDismissalsForCluster(ctx, from)
	if err != nil {
		return err
	}
	for _, r := range rows {
		other := r.ClusterA
		if other == from {
			other = r.ClusterB
		}
		if other == into {
			continue
		}
		if err := q.InsertFaceSamePersonDismissal(ctx, sqlcgen.InsertFaceSamePersonDismissalParams{
			ClusterA: min(into, other), ClusterB: max(into, other),
		}); err != nil {
			return err
		}
	}
	return q.DeleteFaceSamePersonDismissalsForCluster(ctx, from)
}
