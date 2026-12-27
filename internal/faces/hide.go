package faces

// Hiding a person also hides the faces of them that were seen only once and
// ended up as a group of their own (docs/people.md "Hide").

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// SetHiddenTx hides or shows a cluster. A hidden person tags nothing but
// keeps absorbing their faces, so they are not proposed again. Hiding a
// visible cluster also collects the matching faces seen once (see
// collectSinglesTx) and returns how many; unhiding, and hiding a cluster that
// is already hidden, collect none.
func SetHiddenTx(ctx context.Context, q *sqlcgen.Queries, id int64, hidden bool) (int, error) {
	bumpClusterGen()
	before, err := getCluster(ctx, q, id)
	if err != nil {
		return 0, err
	}
	v := int64(0)
	if hidden {
		v = 1
	}
	if _, err := q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: id, Hidden: v}); err != nil {
		return 0, err
	}
	collected := 0
	if hidden && before.Hidden == 0 {
		if collected, err = collectSinglesTx(ctx, q, before); err != nil {
			return 0, err
		}
	}
	return collected, refresh(ctx, q)
}

// single is the only face of a visible, unnamed cluster, with its similarity
// to the cluster being hidden.
type single struct {
	id, node, cluster int64
	emb               Vec
	sim               float64
	rejectedBy        []int64 // faces that are not this one's cluster
}

// collectSinglesTx moves into group every single face that matches it
// (ClusterSimilarity >= JoinSimilarity), is not known to be somebody else (see
// dropSeparate) and is not more similar to a named,
// visible person or to another cluster with two or more faces. Every face is
// compared with the clusters as they were before any was moved, so a collected
// face pulls in no other and the order does not matter. It returns how many
// were moved; their emptied clusters are removed.
//
// It runs on the single writer while a person waits, so the other clusters are
// only read once a face matches at all.
func collectSinglesTx(ctx context.Context, q *sqlcgen.Queries, group sqlcgen.FaceCluster) (int, error) {
	sum, err := Decode(group.EmbeddingSum)
	if err != nil {
		return 0, fmt.Errorf("cluster %d: %w", group.ID, err)
	}
	if group.N <= 0 {
		return 0, nil
	}
	found, err := matchingSingles(ctx, q, group, sum)
	if err != nil || len(found) == 0 {
		return 0, err
	}
	if found, err = dropSeparate(ctx, q, group.ID, found); err != nil || len(found) == 0 {
		return 0, err
	}
	if found, err = dropCloserElsewhere(ctx, q, group.ID, found); err != nil || len(found) == 0 {
		return 0, err
	}

	state, by := StateUnnamed, sql.NullString{}
	if group.PersonName.Valid {
		state, by = StateAssigned, sql.NullString{String: "auto", Valid: true}
	}
	for _, f := range found {
		if err := q.UpdateFaceAppearanceAssignment(ctx, sqlcgen.UpdateFaceAppearanceAssignmentParams{
			ID: f.id, ClusterID: sql.NullInt64{Int64: group.ID, Valid: true}, State: state, AssignedBy: by, Similarity: f.sim,
		}); err != nil {
			return 0, err
		}
		sum = sum.Add(f.emb)
		// "Not this person" said about the emptied cluster now means the
		// one its face is in.
		for _, a := range f.rejectedBy {
			if err := q.InsertFaceRejection(ctx, sqlcgen.InsertFaceRejectionParams{AppearanceID: a, ClusterID: group.ID}); err != nil {
				return 0, err
			}
		}
		if err := q.DeleteFaceRejectionsForCluster(ctx, f.cluster); err != nil {
			return 0, err
		}
		if err := moveDismissalsTx(ctx, q, f.cluster, group.ID); err != nil {
			return 0, err
		}
		if _, err := q.DeleteFaceCluster(ctx, f.cluster); err != nil {
			return 0, err
		}
	}
	err = q.UpdateFaceClusterSum(ctx, sqlcgen.UpdateFaceClusterSumParams{
		ID: group.ID, EmbeddingSum: sum.Encode(), N: group.N + int64(len(found)),
	})
	return len(found), err
}

// matchingSingles returns the single faces that match group.
func matchingSingles(ctx context.Context, q *sqlcgen.Queries, group sqlcgen.FaceCluster, sum Vec) ([]single, error) {
	rows, err := q.ListFaceSingles(ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	targets := []Cluster{{ID: group.ID, Sum: sum, N: group.N}}
	if err := loadMembers(ctx, q, targets, map[int64]int{group.ID: 0}); err != nil {
		return nil, err
	}
	all := make([]single, 0, len(rows))
	embs := make([]Vec, 0, len(rows))
	for _, r := range rows {
		if r.ClusterID.Int64 == group.ID {
			continue
		}
		emb, err := Decode(r.Embedding)
		if err != nil {
			return nil, fmt.Errorf("cluster %d member: %w", r.ClusterID.Int64, err)
		}
		all = append(all, single{id: r.ID, node: r.NodeID, cluster: r.ClusterID.Int64, emb: emb})
		embs = append(embs, emb)
	}
	_, tops := scoreMembers(embs, targets)
	centroid := sum.Normalize()
	var out []single
	for i, f := range all {
		f.sim = max(centroid.Dot(f.emb), tops[i].mean())
		if f.sim >= JoinSimilarity {
			out = append(out, f)
		}
	}
	return out, nil
}

// dropSeparate drops the faces that are known to be somebody else: rejected
// for this cluster or for another matching face's, in a cluster one of its
// faces was rejected for, or visible in the same frame as one of its faces.
func dropSeparate(ctx context.Context, q *sqlcgen.Queries, groupID int64, found []single) ([]single, error) {
	nodes := make([]int64, len(found))
	for i, f := range found {
		nodes[i] = f.node
	}
	stored, err := loadStoredFaces(ctx, q, nodes)
	if err != nil {
		return nil, err
	}
	times := make(map[int64][]int64, len(stored))
	theirs := map[int64][]int64{} // node -> times of the hidden cluster's faces
	for _, f := range stored {
		times[f.id] = f.times
		if f.cluster == groupID {
			theirs[f.node] = append(theirs[f.node], f.times...)
		}
	}
	// apart holds the faces a "not this person" keeps out.
	apart := map[int64]bool{}
	matching := make(map[int64]bool, len(found))
	clusters := make(map[int64]bool, len(found)) // the matching faces' own
	for _, f := range found {
		matching[f.id], clusters[f.cluster] = true, true
	}
	for i := range found {
		f := &found[i]
		// "Not the same person" keeps apart too; it has no direction, so
		// two matching faces both stay.
		dismissals, err := q.ListFaceSamePersonDismissalsForCluster(ctx, f.cluster)
		if err != nil {
			return nil, err
		}
		for _, d := range dismissals {
			other := d.ClusterA + d.ClusterB - f.cluster
			if other == groupID || clusters[other] {
				apart[f.id] = true
			}
		}
		if f.rejectedBy, err = q.ListFaceAppearancesRejectingCluster(ctx, f.cluster); err != nil {
			return nil, err
		}
		for _, id := range f.rejectedBy {
			if matching[id] {
				apart[id] = true
				continue
			}
			a, err := getAppearance(ctx, q, id)
			if err != nil {
				return nil, err
			}
			if a.ClusterID.Int64 == groupID && counted(a.State) {
				apart[f.id] = true
			}
		}
	}
	out := found[:0]
	for _, f := range found {
		if apart[f.id] || shareTime(times[f.id], theirs[f.node]) {
			continue
		}
		rejected, err := q.ListFaceRejectionsForAppearance(ctx, f.id)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(rejected, groupID) {
			out = append(out, f)
		}
	}
	return out, nil
}

// dropCloserElsewhere drops the faces that are more similar to a named,
// visible person, or to another cluster with two or more faces, than to the
// one being hidden.
func dropCloserElsewhere(ctx context.Context, q *sqlcgen.Queries, groupID int64, found []single) ([]single, error) {
	rows, err := q.ListFaceClusters(ctx)
	if err != nil {
		return nil, err
	}
	var others []Cluster
	index := map[int64]int{}
	for _, r := range rows {
		named := r.PersonName.Valid && r.Hidden == 0
		if r.ID == groupID || r.N <= 0 || (!named && r.N < 2) {
			continue
		}
		sum, err := Decode(r.EmbeddingSum)
		if err != nil {
			return nil, fmt.Errorf("cluster %d: %w", r.ID, err)
		}
		index[r.ID] = len(others)
		others = append(others, Cluster{ID: r.ID, Sum: sum, N: r.N})
	}
	if len(others) == 0 {
		return found, nil
	}
	if err := loadMembers(ctx, q, others, index); err != nil {
		return nil, err
	}
	embs := make([]Vec, len(found))
	for i, f := range found {
		embs[i] = f.emb
	}
	_, tops := scoreMembers(embs, others)
	centroids := make([]Vec, len(others))
	for t := range others {
		centroids[t] = others[t].Sum.Normalize()
	}
	out := found[:0]
	for i, f := range found {
		closer := false
		for t := range others {
			if max(centroids[t].Dot(f.emb), tops[i*len(others)+t].mean()) > f.sim {
				closer = true
				break
			}
		}
		if !closer {
			out = append(out, f)
		}
	}
	return out, nil
}

// loadMembers fills in the members of clusters; index maps their ids to their
// positions.
func loadMembers(ctx context.Context, q *sqlcgen.Queries, clusters []Cluster, index map[int64]int) error {
	ids := make([]int64, len(clusters))
	for i, c := range clusters {
		ids[i] = c.ID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	members, err := q.ListFaceClusterMemberEmbeddingsForClusters(ctx, string(raw))
	if err != nil {
		return err
	}
	for _, m := range members {
		if err := appendMemberEmbedding(clusters, index, m.ClusterID, m.Embedding); err != nil {
			return err
		}
	}
	return nil
}
