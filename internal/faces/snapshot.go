package faces

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// maxSnapshotMembers caps how many int8-quantized member exemplars are
// retained per cluster in the worker's in-memory snapshot. Clusters up to
// this size retain every member; larger clusters retain a diverse set (up to
// ExemplarK near-duplicates per look), keeping memory strictly bounded.
const maxSnapshotMembers = 64

// exemplarDupSimilarity is the cosine similarity at or above which two
// retained exemplars represent the same look/pose for diversity capping.
const exemplarDupSimilarity = 0.92

// errClusterGenChanged signals that a concurrent user edit (or uncommitted
// writer detected via CommitSeq) invalidated the snapshot before InTx
// committed, so the worker reloads and retries outside InTx.
var errClusterGenChanged = errors.New("faces: cluster state changed concurrently")

// qVec is an int8-quantized unit face embedding: v[i] ~= scale * q[i].
// Storing a fixed-size array avoids per-vector heap allocations and GC pointer
// scans (516 bytes per exemplar vs 2072 bytes for float32 Vec).
type qVec struct {
	scale float32
	q     [Dim]int8
}

func quantizeVec(v Vec) qVec {
	var maxAbs float32
	for i := 0; i < Dim && i < len(v); i++ {
		if a := float32(math.Abs(float64(v[i]))); a > maxAbs {
			maxAbs = a
		}
	}
	var qv qVec
	if maxAbs == 0 {
		return qv
	}
	qv.scale = maxAbs / 127
	inv := 1 / float64(qv.scale)
	for i := 0; i < Dim && i < len(v); i++ {
		qv.q[i] = int8(math.Round(float64(v[i]) * inv))
	}
	return qv
}

// Dot returns the approximate cosine similarity between qv and w.
func (qv *qVec) Dot(w Vec) float64 {
	if qv.scale == 0 || len(w) < Dim {
		return 0
	}
	w = w[:Dim:Dim]
	q := &qv.q
	var s0, s1, s2, s3 float32
	for i := 0; i < Dim; i += 4 {
		s0 += float32(q[i]) * w[i]
		s1 += float32(q[i+1]) * w[i+1]
		s2 += float32(q[i+2]) * w[i+2]
		s3 += float32(q[i+3]) * w[i+3]
	}
	return float64((s0 + s1 + s2 + s3) * qv.scale)
}

func (qv *qVec) dotQ(other *qVec) float64 {
	if qv.scale == 0 || other.scale == 0 {
		return 0
	}
	a, b := &qv.q, &other.q
	var s0, s1, s2, s3 int32
	for i := 0; i < Dim; i += 4 {
		s0 += int32(a[i]) * int32(b[i])
		s1 += int32(a[i+1]) * int32(b[i+1])
		s2 += int32(a[i+2]) * int32(b[i+2])
		s3 += int32(a[i+3]) * int32(b[i+3])
	}
	return float64(s0+s1+s2+s3) * float64(qv.scale) * float64(other.scale)
}

type memberMeta struct {
	nodeID       int64
	userAssigned bool
}

type snapshotCluster struct {
	cluster Cluster
	meta    []memberMeta
}

// addMember appends a quantized exemplar to sc while keeping len(QMembers)
// bounded at maxSnapshotMembers. When at capacity, a new look with fewer than
// ExemplarK near-duplicates replaces the most redundant existing exemplar (one
// that has more than ExemplarK near-duplicates of its own).
func (sc *snapshotCluster) addMember(emb Vec, qv qVec, meta memberMeta) {
	if len(sc.cluster.QMembers) < maxSnapshotMembers {
		sc.cluster.QMembers = append(sc.cluster.QMembers, qv)
		sc.meta = append(sc.meta, meta)
		return
	}
	near := 0
	for i := range sc.cluster.QMembers {
		if sc.cluster.QMembers[i].Dot(emb) >= exemplarDupSimilarity {
			near++
			if near >= ExemplarK {
				return
			}
		}
	}
	// Find the most over-represented retained exemplar (> ExemplarK copies).
	bestIdx, bestCount := -1, ExemplarK
	for i := range sc.cluster.QMembers {
		dups := 1 // itself
		for j := range sc.cluster.QMembers {
			if i != j && sc.cluster.QMembers[i].dotQ(&sc.cluster.QMembers[j]) >= exemplarDupSimilarity {
				dups++
			}
		}
		if dups > bestCount {
			bestCount = dups
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		sc.cluster.QMembers[bestIdx] = qv
		sc.meta[bestIdx] = meta
	}
}

type clusterSnapshot struct {
	gen          int64
	loadedAtSeq  int64
	verified     bool
	clusters     []snapshotCluster
	index        map[int64]int
	nodeClusters map[int64]map[int64]struct{}
}

func loadClusterSnapshot(ctx context.Context, q *sqlcgen.Queries, gen, commitSeq int64) (*clusterSnapshot, error) {
	rows, err := q.ListFaceClusters(ctx)
	if err != nil {
		return nil, err
	}
	snap := &clusterSnapshot{
		gen:          gen,
		loadedAtSeq:  commitSeq,
		clusters:     make([]snapshotCluster, 0, len(rows)),
		index:        make(map[int64]int, len(rows)),
		nodeClusters: make(map[int64]map[int64]struct{}),
	}
	for _, r := range rows {
		sum, err := Decode(r.EmbeddingSum)
		if err != nil {
			return nil, fmt.Errorf("cluster %d: %w", r.ID, err)
		}
		snap.index[r.ID] = len(snap.clusters)
		snap.clusters = append(snap.clusters, snapshotCluster{
			cluster: Cluster{ID: r.ID, Named: r.PersonName.Valid, Hidden: r.Hidden == 1, Sum: sum, N: r.N},
		})
	}
	members, err := q.ListFaceClusterMemberEmbeddings(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		i, ok := snap.index[m.ClusterID.Int64]
		if !ok {
			continue
		}
		emb, err := Decode(m.Embedding)
		if err != nil {
			return nil, fmt.Errorf("cluster %d member: %w", m.ClusterID.Int64, err)
		}
		user := m.AssignedBy.Valid && m.AssignedBy.String == "user"
		snap.clusters[i].addMember(emb, quantizeVec(emb), memberMeta{nodeID: m.NodeID, userAssigned: user})
		snap.recordNodeCluster(m.NodeID, m.ClusterID.Int64)
	}
	return snap, nil
}

func (s *clusterSnapshot) recordNodeCluster(nodeID, clusterID int64) {
	cids := s.nodeClusters[nodeID]
	if cids == nil {
		cids = make(map[int64]struct{})
		s.nodeClusters[nodeID] = cids
	}
	cids[clusterID] = struct{}{}
}

func isOwnAutoMember(rescanNodeID, memberNodeID int64, userAssigned bool) bool {
	return rescanNodeID > 0 && memberNodeID == rescanNodeID && !userAssigned
}

func accumulateOwnEmb(ownSum, emb Vec) Vec {
	if ownSum == nil {
		return emb.Add(nil)
	}
	return ownSum.Add(emb)
}

// excludeOwnMembers subtracts a rescanned node's own non-user-assigned
// appearances from c.Sum and c.N when the cluster has other counted members;
// when nothing else is left, Sum and N stay as stored so rescanning the only
// clip of a named person still keeps that person through the centroid.
func excludeOwnMembers(c Cluster, ownSum Vec, ownCount int64) Cluster {
	if ownCount > 0 && c.N > ownCount {
		c.Sum = c.Sum.Sub(ownSum)
		c.N -= ownCount
	}
	return c
}

// ownAutoMembers loads the exact embedding sum and count of nodeID's own
// counted, non-user-assigned appearances per cluster, so viewForRescan can
// subtract them from cluster Sums without quantization drift.
func ownAutoMembers(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (map[int64]Vec, map[int64]int64, error) {
	rows, err := q.ListFaceAppearanceOwnershipForNode(ctx, nodeID)
	if err != nil {
		return nil, nil, err
	}
	var sums map[int64]Vec
	var counts map[int64]int64
	for _, r := range rows {
		if !r.ClusterID.Valid || !counted(r.State) {
			continue
		}
		if r.AssignedBy.Valid && r.AssignedBy.String == "user" {
			continue
		}
		emb, err := Decode(r.Embedding)
		if err != nil {
			return nil, nil, err
		}
		cid := r.ClusterID.Int64
		if sums == nil {
			sums = make(map[int64]Vec)
			counts = make(map[int64]int64)
		}
		sums[cid] = accumulateOwnEmb(sums[cid], emb)
		counts[cid]++
	}
	return sums, counts, nil
}

func (s *clusterSnapshot) viewForRescan(nodeID int64, ownSums map[int64]Vec, ownCounts map[int64]int64) []Cluster {
	out := make([]Cluster, len(s.clusters))
	nodeCids := s.nodeClusters[nodeID]
	for i := range s.clusters {
		sc := &s.clusters[i]
		c := sc.cluster
		n := len(c.QMembers)
		if _, has := nodeCids[c.ID]; !has {
			// Cap at len so any append never mutates the snapshot's backing array.
			c.QMembers = c.QMembers[:n:n]
			out[i] = c
			continue
		}
		qmembers := make([]qVec, 0, n)
		for k, m := range sc.meta {
			if isOwnAutoMember(nodeID, m.nodeID, m.userAssigned) {
				continue
			}
			qmembers = append(qmembers, c.QMembers[k])
		}
		c = excludeOwnMembers(c, ownSums[c.ID], ownCounts[c.ID])
		c.QMembers = qmembers[:len(qmembers):len(qmembers)]
		out[i] = c
	}
	return out
}

type removedMember struct {
	clusterID int64
	emb       Vec
}

func (s *clusterSnapshot) applyRescan(nodeID int64, removed []removedMember, additions []addedMember) {
	for _, r := range removed {
		i, ok := s.index[r.clusterID]
		if !ok {
			continue
		}
		sc := &s.clusters[i]
		sc.cluster.N--
		if sc.cluster.N <= 0 {
			sc.cluster.Sum = Zero()
			sc.cluster.N = 0
		} else {
			sc.cluster.Sum = sc.cluster.Sum.Sub(r.emb)
		}
	}
	if nodeCids := s.nodeClusters[nodeID]; len(nodeCids) > 0 {
		for cid := range nodeCids {
			i, ok := s.index[cid]
			if !ok {
				continue
			}
			sc := &s.clusters[i]
			w := 0
			for k, m := range sc.meta {
				if m.nodeID == nodeID {
					continue
				}
				sc.cluster.QMembers[w] = sc.cluster.QMembers[k]
				sc.meta[w] = m
				w++
			}
			sc.cluster.QMembers = sc.cluster.QMembers[:w]
			sc.meta = sc.meta[:w]
		}
		delete(s.nodeClusters, nodeID)
	}
	for _, a := range additions {
		if a.newCluster {
			s.index[a.clusterID] = len(s.clusters)
			s.clusters = append(s.clusters, snapshotCluster{
				cluster: Cluster{ID: a.clusterID, Sum: Zero()},
			})
		}
		i := s.index[a.clusterID]
		sc := &s.clusters[i]
		sc.cluster.Sum = sc.cluster.Sum.Add(a.emb)
		sc.cluster.N++
		sc.addMember(a.emb, quantizeVec(a.emb), memberMeta{nodeID: nodeID, userAssigned: a.user})
		s.recordNodeCluster(nodeID, a.clusterID)
	}
	// The clip rule can leave a later track to introduce an older new cluster.
	// Keep id order, which a fresh load has and ties are decided by.
	byID := func(a, b snapshotCluster) int { return cmp.Compare(a.cluster.ID, b.cluster.ID) }
	if !slices.IsSortedFunc(s.clusters, byID) {
		slices.SortStableFunc(s.clusters, byID)
		for i := range s.clusters {
			s.index[s.clusters[i].cluster.ID] = i
		}
	}
}
