package faces

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// clusterGen is bumped by every write path that mutates face_clusters or
// face_appearances outside Worker.rescanWithSnapshotTx, so the worker's
// in-memory snapshot never serves stale clusters or members.
var clusterGen atomic.Int64

func bumpClusterGen() { clusterGen.Add(1) }

// Appearance states (face_appearances.state).
const (
	StateAssigned    = "ASSIGNED"
	StateNeedsReview = "NEEDS_REVIEW"
	StateUnnamed     = "UNNAMED"
)

// counted reports whether an appearance in this state is part of its
// cluster's embedding_sum and n. A proposal (NEEDS_REVIEW) is not: it only
// points at the person it might be.
func counted(state string) bool { return state == StateAssigned || state == StateUnnamed }

// Removed identifies a person a reject or move removed because it took
// their last face (ID 0: nobody was removed). Name is empty for an unnamed
// cluster.
type Removed struct {
	ID   int64
	Name string
}

// Errors the HTTP layer maps to 4xx.
var (
	ErrNotFound     = errors.New("faces: not found")
	ErrNotAProposal = errors.New("faces: appearance is not awaiting review")
	ErrSameCluster  = errors.New("faces: cannot merge a cluster into itself")
	ErrInvalidName  = errors.New("faces: name must be 1 to 128 characters")
	// ErrNamesDiffer: merging two people with different names would
	// silently drop one name; rename one of them first.
	ErrNamesDiffer = errors.New("faces: both people have different names; rename one first")
	// ErrModelMismatch: face data exists from another model. Embeddings
	// of two models are not comparable, so nothing is scanned until the
	// data is wiped (DELETE /api/v1/faces) or the model is changed back.
	ErrModelMismatch = errors.New("faces: face data was made with a different model; wipe it to switch models")
)

// NormalizeName trims a person name and checks its length.
func NormalizeName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || len([]rune(name)) > 128 || strings.ContainsAny(name, "\x00\r\n\t") {
		return "", ErrInvalidName
	}
	return name, nil
}

func appendMemberEmbedding(out []Cluster, index map[int64]int, cid sql.NullInt64, blob []byte) error {
	i, ok := index[cid.Int64]
	if !ok {
		return nil
	}
	emb, err := Decode(blob)
	if err != nil {
		return fmt.Errorf("cluster %d member: %w", cid.Int64, err)
	}
	out[i].Members = append(out[i].Members, emb)
	return nil
}

type memberMeta struct {
	nodeID       int64
	userAssigned bool
}

type snapshotCluster struct {
	cluster Cluster
	meta    []memberMeta
}

type clusterSnapshot struct {
	gen          int64
	clusters     []snapshotCluster
	index        map[int64]int
	nodeClusters map[int64]map[int64]struct{}
}

func loadClusterSnapshot(ctx context.Context, q *sqlcgen.Queries, gen int64) (*clusterSnapshot, error) {
	rows, err := q.ListFaceClusters(ctx)
	if err != nil {
		return nil, err
	}
	snap := &clusterSnapshot{
		gen:          gen,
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
		snap.clusters[i].cluster.Members = append(snap.clusters[i].cluster.Members, emb)
		snap.clusters[i].meta = append(snap.clusters[i].meta, memberMeta{nodeID: m.NodeID, userAssigned: user})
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

func (s *clusterSnapshot) viewForRescan(nodeID int64) []Cluster {
	out := make([]Cluster, len(s.clusters))
	nodeCids := s.nodeClusters[nodeID]
	for i := range s.clusters {
		sc := &s.clusters[i]
		c := sc.cluster
		n := len(c.Members)
		if _, has := nodeCids[c.ID]; !has {
			// Cap at len so saveTracksDetailTx's append never mutates the snapshot's backing array.
			c.Members = c.Members[:n:n]
			out[i] = c
			continue
		}
		members := make([]Vec, 0, n)
		var ownSum Vec
		var ownCount int64
		for k, m := range sc.meta {
			if isOwnAutoMember(nodeID, m.nodeID, m.userAssigned) {
				ownSum = accumulateOwnEmb(ownSum, c.Members[k])
				ownCount++
				continue
			}
			members = append(members, c.Members[k])
		}
		c = excludeOwnMembers(c, ownSum, ownCount)
		c.Members = members[:len(members):len(members)]
		out[i] = c
	}
	return out
}

func (s *clusterSnapshot) applyRescan(nodeID int64, additions []addedMember) {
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
					sc.cluster.N--
					if sc.cluster.N <= 0 {
						sc.cluster.Sum = Zero()
						sc.cluster.N = 0
					} else {
						sc.cluster.Sum = sc.cluster.Sum.Sub(sc.cluster.Members[k])
					}
					continue
				}
				sc.cluster.Members[w] = sc.cluster.Members[k]
				sc.meta[w] = m
				w++
			}
			for j := w; j < len(sc.cluster.Members); j++ {
				sc.cluster.Members[j] = nil
			}
			sc.cluster.Members = sc.cluster.Members[:w]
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
		sc.cluster.Members = append(sc.cluster.Members, a.emb)
		sc.meta = append(sc.meta, memberMeta{nodeID: nodeID, userAssigned: a.user})
		s.recordNodeCluster(nodeID, a.clusterID)
	}
}

// loadClustersForRescan loads every cluster and its counted members. When
// rescanNodeID > 0, that node's own non-user-assigned appearances are
// excluded from Members and subtracted from Sum and N when the cluster has
// other counted members, so a rescanned face cannot match its own old copy;
// when nothing else is left in the cluster, Sum and N stay as stored so
// rescanning the only clip of a named person still keeps that person
// through the centroid.
func loadClustersForRescan(ctx context.Context, q *sqlcgen.Queries, rescanNodeID int64) ([]Cluster, error) {
	rows, err := q.ListFaceClusters(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Cluster, 0, len(rows))
	index := make(map[int64]int, len(rows))
	for _, r := range rows {
		sum, err := Decode(r.EmbeddingSum)
		if err != nil {
			return nil, fmt.Errorf("cluster %d: %w", r.ID, err)
		}
		index[r.ID] = len(out)
		out = append(out, Cluster{ID: r.ID, Named: r.PersonName.Valid, Hidden: r.Hidden == 1, Sum: sum, N: r.N})
	}
	members, err := q.ListFaceClusterMemberEmbeddings(ctx)
	if err != nil {
		return nil, err
	}
	var ownSum []Vec
	var ownCount []int64
	if rescanNodeID > 0 {
		ownSum = make([]Vec, len(out))
		ownCount = make([]int64, len(out))
	}
	for _, m := range members {
		i, ok := index[m.ClusterID.Int64]
		if !ok {
			continue
		}
		emb, err := Decode(m.Embedding)
		if err != nil {
			return nil, fmt.Errorf("cluster %d member: %w", m.ClusterID.Int64, err)
		}
		user := m.AssignedBy.Valid && m.AssignedBy.String == "user"
		if isOwnAutoMember(rescanNodeID, m.NodeID, user) {
			ownSum[i] = accumulateOwnEmb(ownSum[i], emb)
			ownCount[i]++
			continue
		}
		out[i].Members = append(out[i].Members, emb)
	}
	if rescanNodeID > 0 {
		for i := range out {
			out[i] = excludeOwnMembers(out[i], ownSum[i], ownCount[i])
		}
	}
	return out, nil
}

func loadTargetClusters(ctx context.Context, q *sqlcgen.Queries, personIDs []int64) ([]Cluster, map[int64]int, error) {
	rows, err := q.ListFaceClusters(ctx)
	if err != nil {
		return nil, nil, err
	}
	var allow map[int64]bool
	if personIDs != nil {
		allow = make(map[int64]bool, len(personIDs))
		for _, id := range personIDs {
			allow[id] = true
		}
	}
	targets := make([]Cluster, 0, len(rows))
	targetIdx := make(map[int64]int, len(rows))
	targetIDs := make([]int64, 0, len(rows))
	for _, r := range rows {
		if !r.PersonName.Valid || r.Hidden == 1 {
			continue
		}
		if allow != nil && !allow[r.ID] {
			continue
		}
		sum, err := Decode(r.EmbeddingSum)
		if err != nil {
			return nil, nil, fmt.Errorf("cluster %d: %w", r.ID, err)
		}
		targetIdx[r.ID] = len(targets)
		targets = append(targets, Cluster{ID: r.ID, Named: true, Sum: sum, N: r.N})
		targetIDs = append(targetIDs, r.ID)
	}
	if len(targetIDs) == 0 {
		return nil, nil, nil
	}
	rawIDs, err := json.Marshal(targetIDs)
	if err != nil {
		return nil, nil, err
	}
	members, err := q.ListFaceClusterMemberEmbeddingsForClusters(ctx, string(rawIDs))
	if err != nil {
		return nil, nil, err
	}
	for _, m := range members {
		if err := appendMemberEmbedding(targets, targetIdx, m.ClusterID, m.Embedding); err != nil {
			return nil, nil, err
		}
	}
	return targets, targetIdx, nil
}

// adjustCluster adds (sign +1) or removes (sign -1) one member embedding.
func adjustCluster(ctx context.Context, q *sqlcgen.Queries, clusterID int64, emb Vec, sign int) error {
	c, err := q.GetFaceCluster(ctx, clusterID)
	if err != nil {
		return err
	}
	sum, err := Decode(c.EmbeddingSum)
	if err != nil {
		return err
	}
	n := c.N
	if sign > 0 {
		sum, n = sum.Add(emb), n+1
	} else {
		sum, n = sum.Sub(emb), n-1
		if n <= 0 {
			sum, n = Zero(), 0
		}
	}
	return q.UpdateFaceClusterSum(ctx, sqlcgen.UpdateFaceClusterSumParams{ID: clusterID, EmbeddingSum: sum.Encode(), N: n})
}

// removeAppearanceTx deletes one appearance, taking it out of its cluster.
func removeAppearanceTx(ctx context.Context, q *sqlcgen.Queries, id int64, clusterID sql.NullInt64, embBlob []byte, state string) error {
	if clusterID.Valid && counted(state) {
		emb, err := Decode(embBlob)
		if err != nil {
			return err
		}
		if err := adjustCluster(ctx, q, clusterID.Int64, emb, -1); err != nil {
			return err
		}
	}
	if err := q.DeleteFaceRejectionsForAppearance(ctx, id); err != nil {
		return err
	}
	if err := q.DeleteFaceNameSuggestionsForAppearance(ctx, id); err != nil {
		return err
	}
	if err := q.DeleteFaceAppearanceFrames(ctx, id); err != nil {
		return err
	}
	return q.DeleteFaceAppearance(ctx, id)
}

// RemoveNodeAppearancesTx deletes every appearance of a node (before a
// rescan) and returns their ids, whose crops the caller deletes after the
// commit.
func RemoveNodeAppearancesTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) ([]int64, error) {
	bumpClusterGen()
	return removeNodeAppearancesTx(ctx, q, nodeID)
}

func removeNodeAppearancesTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) ([]int64, error) {
	rows, err := q.ListFaceAppearancesForNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		if err := removeAppearanceTx(ctx, q, r.ID, r.ClusterID, r.Embedding, r.State); err != nil {
			return nil, err
		}
		ids = append(ids, r.ID)
	}
	return ids, nil
}

// RescanTx replaces a node's appearances with tracks and returns the
// removed and the new appearance ids (new ones index-aligned with tracks).
// Tracks are matched against clusters with the node's own counted,
// non-user-assigned appearances left out of Members and their sum and count
// subtracted whenever counted members besides them remain; a cluster with
// none to remove or with no other counted members keeps the stored Sum and N,
// which is what keeps the only clip of a named person with them instead of
// emptying the cluster first.
//
// A "not this person" on an old face carries over to the new face that is
// the same person (similarity >= TrackSimilarity on the same node): the
// matcher skips that cluster for it, and the rejection is kept.
//
// A face a person assigned (assigned_by user, which a confirmed proposal
// also is) carries over the same way: the new track that is the same person
// goes into that cluster as ASSIGNED by user, never as auto, a proposal or a
// new unnamed person. An assigned old face no new track matches is not kept.
func RescanTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, model string, autoAssign float64) (removed, added []int64, err error) {
	bumpClusterGen()
	clusters, err := loadClustersForRescan(ctx, q, nodeID)
	if err != nil {
		return nil, nil, err
	}
	rejected, err := carriedRejections(ctx, q, nodeID, tracks)
	if err != nil {
		return nil, nil, err
	}
	assigned, err := carriedAssignments(ctx, q, nodeID, tracks)
	if err != nil {
		return nil, nil, err
	}
	if removed, err = removeNodeAppearancesTx(ctx, q, nodeID); err != nil {
		return nil, nil, err
	}
	added, _, err = saveTracksDetailTx(ctx, q, nodeID, tracks, model, autoAssign, clusters, rejected, assigned)
	return removed, added, err
}

func (w *Worker) rescanWithSnapshotTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, model string, autoAssign float64) (removed, added []int64, err error) {
	history, err := q.HasFrameSetHistory(ctx, nodeID)
	if err != nil {
		return nil, nil, err
	}
	if history == 1 {
		// Bumps clusterGen, so the snapshot is reloaded next time.
		return rescanKeepingDecidedTx(ctx, q, nodeID, tracks, model, autoAssign)
	}
	gen := clusterGen.Load()
	if w.snap == nil || w.snap.gen != gen {
		snap, err := loadClusterSnapshot(ctx, q, gen)
		if err != nil {
			return nil, nil, err
		}
		w.snap = snap
		w.clusterLoads.Add(1)
	}
	clusters := w.snap.viewForRescan(nodeID)
	rejected, err := carriedRejections(ctx, q, nodeID, tracks)
	if err != nil {
		return nil, nil, err
	}
	assigned, err := carriedAssignments(ctx, q, nodeID, tracks)
	if err != nil {
		return nil, nil, err
	}
	if removed, err = removeNodeAppearancesTx(ctx, q, nodeID); err != nil {
		return nil, nil, err
	}
	var additions []addedMember
	added, additions, err = saveTracksDetailTx(ctx, q, nodeID, tracks, model, autoAssign, clusters, rejected, assigned)
	if err != nil {
		return nil, nil, err
	}
	w.snap.applyRescan(nodeID, additions)
	return removed, added, nil
}

// carriedRejections maps each track index to the clusters rejected for an
// old face of the same node that the track matches.
func carriedRejections(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track) ([]map[int64]bool, error) {
	out := make([]map[int64]bool, len(tracks))
	rows, err := q.ListFaceRejectionsForNode(ctx, nodeID)
	if err != nil || len(rows) == 0 {
		return out, err
	}
	old, err := q.ListFaceAppearancesForNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	emb := map[int64]Vec{}
	for _, a := range old {
		if v, err := Decode(a.Embedding); err == nil {
			emb[a.ID] = v
		}
	}
	for i := range tracks {
		t := tracks[i].Embedding()
		for _, r := range rows {
			if v, ok := emb[r.AppearanceID]; ok && v.Dot(t) >= TrackSimilarity {
				if out[i] == nil {
					out[i] = map[int64]bool{}
				}
				out[i][r.ClusterID] = true
			}
		}
	}
	return out, nil
}

// carriedAssignments maps each track index to the cluster of the old face of
// the same node a person assigned (assigned_by user) that the track matches
// best at or above TrackSimilarity, or 0 for none. A track is the same
// person as that old face, so it stays with them.
func carriedAssignments(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track) ([]int64, error) {
	out := make([]int64, len(tracks))
	old, err := q.ListFaceAppearanceOwnershipForNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	type assigned struct {
		cluster int64
		emb     Vec
	}
	var mine []assigned
	for _, a := range old {
		if a.AssignedBy != (sql.NullString{String: "user", Valid: true}) || a.State != StateAssigned || !a.ClusterID.Valid {
			continue
		}
		v, err := Decode(a.Embedding)
		if err != nil {
			continue
		}
		mine = append(mine, assigned{cluster: a.ClusterID.Int64, emb: v})
	}
	if len(mine) == 0 {
		return out, nil
	}
	for i := range tracks {
		t := tracks[i].Embedding()
		best := TrackSimilarity
		for _, m := range mine {
			if sim := m.emb.Dot(t); sim >= best {
				best, out[i] = sim, m.cluster
			}
		}
	}
	return out, nil
}

type addedMember struct {
	clusterID  int64
	newCluster bool
	user       bool
	emb        Vec
}

func saveTracksTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, model string, autoAssign float64, clusters []Cluster, rejected []map[int64]bool) ([]int64, error) {
	ids, _, err := saveTracksDetailTx(ctx, q, nodeID, tracks, model, autoAssign, clusters, rejected, nil)
	return ids, err
}

// saveTracksDetailTx matches each track against clusters (the matcher's view;
// updated in memory as tracks are added) and stores it as an appearance of
// nodeID, in track order. assigned (index-aligned with tracks, or nil) names a
// cluster a person already put that track's face into: the track goes there
// as ASSIGNED by user and skips the matcher, as long as the cluster exists.
func saveTracksDetailTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, model string, autoAssign float64, clusters []Cluster, rejected []map[int64]bool, assigned []int64) ([]int64, []addedMember, error) {
	var err error
	ids := make([]int64, len(tracks))
	var additions []addedMember
	for i := range tracks {
		t := &tracks[i]
		emb := t.Embedding()
		var rej map[int64]bool
		if i < len(rejected) {
			rej = rejected[i]
		}
		var clusterID int64
		var isNewCluster bool
		state, by := StateUnnamed, sql.NullString{}
		keep := int64(0)
		if i < len(assigned) && assigned[i] > 0 {
			if _, err := q.GetFaceCluster(ctx, assigned[i]); err == nil {
				keep = assigned[i]
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, nil, err
			}
		}
		var d Decision
		if keep > 0 {
			// A person's own decision outranks the matcher.
			d = Decision{Outcome: Assign, ClusterID: keep}
			for _, c := range clusters {
				if c.ID == keep {
					d.Similarity = ClusterSimilarity(c, emb)
				}
			}
			clusterID, state, by = keep, StateAssigned, sql.NullString{String: "user", Valid: true}
			delete(rej, keep)
		} else {
			d = Match(emb, clusters, rej, autoAssign)
		}
		if keep == 0 {
			switch d.Outcome {
			case Assign:
				clusterID, state, by = d.ClusterID, StateAssigned, sql.NullString{String: "auto", Valid: true}
			case Review:
				clusterID, state = d.ClusterID, StateNeedsReview
			case Join:
				clusterID = d.ClusterID
				// A hidden named person absorbs their face as theirs, so it
				// tags their asset again once they are unhidden.
				for _, c := range clusters {
					if c.ID == clusterID && c.Named {
						state, by = StateAssigned, sql.NullString{String: "auto", Valid: true}
					}
				}
			case NewCluster:
				clusterID, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
					EmbeddingSum: Zero().Encode(), N: 0,
				})
				if err != nil {
					return nil, nil, err
				}
				isNewCluster = true
				clusters = append(clusters, Cluster{ID: clusterID, Sum: Zero()})
			}
		}
		id, err := q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
			NodeID: nodeID, ClusterID: sql.NullInt64{Int64: clusterID, Valid: true},
			Embedding: emb.Encode(), BestScore: t.BestScore, BestFrameMs: t.BestMs,
			X1: t.BestBox.X1, Y1: t.BestBox.Y1, X2: t.BestBox.X2, Y2: t.BestBox.Y2,
			FirstMs: t.FirstMs, LastMs: t.LastMs, Frames: int64(t.Frames),
			State: state, AssignedBy: by, Similarity: d.Similarity, Model: model,
		})
		if err != nil {
			return nil, nil, err
		}
		ids[i] = id
		for _, sg := range t.Sightings {
			if err := q.InsertFaceAppearanceFrame(ctx, sqlcgen.InsertFaceAppearanceFrameParams{
				AppearanceID: id, FrameMs: sg.Ms,
				X1: sg.Box.X1, Y1: sg.Box.Y1, X2: sg.Box.X2, Y2: sg.Box.Y2, Score: sg.Score,
			}); err != nil {
				return nil, nil, err
			}
		}
		for cid := range rej {
			// Keep the decision for clusters that still exist.
			if _, err := q.GetFaceCluster(ctx, cid); err == nil {
				if err := q.InsertFaceRejection(ctx, sqlcgen.InsertFaceRejectionParams{AppearanceID: id, ClusterID: cid}); err != nil {
					return nil, nil, err
				}
			}
		}
		if counted(state) {
			if err := adjustCluster(ctx, q, clusterID, emb, +1); err != nil {
				return nil, nil, err
			}
			for j := range clusters {
				if clusters[j].ID == clusterID {
					clusters[j].Sum = clusters[j].Sum.Add(emb)
					clusters[j].N++
					clusters[j].Members = append(clusters[j].Members, emb)
				}
			}
			additions = append(additions, addedMember{
				clusterID:  clusterID,
				newCluster: isNewCluster,
				user:       by.Valid && by.String == "user",
				emb:        emb,
			})
		}
	}
	return ids, additions, nil
}

// RefreshPeopleTx brings every node_people faces and faces_proxy row in
// line with the appearances, clusters, proxy edges and hidden names, and
// reports whether any row changed. Library-wide: run it once per request
// or pass, not per item (RefreshNodePeopleTx is the per-scan variant).
func RefreshPeopleTx(ctx context.Context, q *sqlcgen.Queries) (bool, error) {
	reaped, err := reapEmptyClusters(ctx, q)
	if err != nil {
		return false, err
	}
	if reaped > 0 {
		bumpClusterGen()
	}
	var total int64
	for _, step := range []func(context.Context) (int64, error){
		q.DeleteStaleFacePeople, q.InsertMissingFacePeople,
		q.DeleteStaleFacesProxyPeople, q.InsertMissingFacesProxyPeople,
	} {
		n, err := step(ctx)
		if err != nil {
			return false, err
		}
		total += n
	}
	return total > 0, nil
}

// RefreshNodePeopleTx is RefreshPeopleTx for one scanned node and its
// proxies.
func RefreshNodePeopleTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) error {
	if _, err := reapEmptyClusters(ctx, q); err != nil {
		return err
	}
	if _, err := q.DeleteStaleFacePeopleForNode(ctx, nodeID); err != nil {
		return err
	}
	if _, err := q.InsertMissingFacePeopleForNode(ctx, nodeID); err != nil {
		return err
	}
	if _, err := q.DeleteStaleFacesProxyPeopleForMaster(ctx, sql.NullInt64{Int64: nodeID, Valid: true}); err != nil {
		return err
	}
	_, err := q.InsertMissingFacesProxyPeopleForMaster(ctx, nodeID)
	return err
}

// reapEmptyClusters removes clusters left without a face, named ones
// included (see DeleteEmptyFaceClusters), with their rejections.
func reapEmptyClusters(ctx context.Context, q *sqlcgen.Queries) (int64, error) {
	if err := q.DeleteRejectionsOfEmptyFaceClusters(ctx); err != nil {
		return 0, err
	}
	return q.DeleteEmptyFaceClusters(ctx)
}

// RematchResult summarizes how many existing unnamed faces a rematch
// assigned or proposed, and how many empty unnamed clusters it removed.
type RematchResult struct {
	Assigned        int `json:"assigned"`
	Proposed        int `json:"proposed"`
	RemovedClusters int `json:"removedClusters"`
}

// rematchBlock is how many faces RematchTx scores at a time at most: enough to
// keep every core busy. With many people a block is smaller, so that it holds
// at most rematchScores scores (2 MB).
const (
	rematchBlock  = 512
	rematchScores = 1 << 16
)

// scoreMembers compares every face with every target's members, on all cores:
// for a person with many faces this is nearly all of a rematch, which holds
// the writer while a person waits for their click. tops[i*len(targets)+t]
// covers the first scored[t] members of targets[t] for embs[i].
func scoreMembers(embs []Vec, targets []Cluster) (scored []int, tops []topSims) {
	scored = make([]int, len(targets))
	for t := range targets {
		scored[t] = len(targets[t].Members)
	}
	tops = make([]topSims, len(embs)*len(targets))
	workers := min(runtime.GOMAXPROCS(0), len(embs))
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := w; i < len(embs); i += workers {
				for t := range targets {
					tops[i*len(targets)+t] = closest(topSims{}, targets[t].Members, embs[i])
				}
			}
		})
	}
	wg.Wait()
	return scored, tops
}

// RematchTx re-runs matching for existing UNNAMED appearances in unnamed,
// unhidden clusters against the named, visible clusters in personIDs (or
// every named, visible person when personIDs is nil).
func RematchTx(ctx context.Context, q *sqlcgen.Queries, personIDs []int64, autoAssign float64) (RematchResult, error) {
	bumpClusterGen()
	var res RematchResult
	if personIDs != nil && len(personIDs) == 0 {
		return res, nil
	}
	targets, targetIdx, err := loadTargetClusters(ctx, q, personIDs)
	if err != nil {
		return res, err
	}
	if len(targets) == 0 {
		return res, nil
	}
	candidates, err := q.ListUnnamedUnhiddenFaceAppearances(ctx)
	if err != nil {
		return res, err
	}
	centroids := make([]Vec, len(targets))
	for i := range targets {
		centroids[i] = targets[i].Sum.Normalize()
	}
	blockSize := max(1, min(rematchBlock, rematchScores/len(targets)))
	for block := range slices.Chunk(candidates, blockSize) {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		embs := make([]Vec, len(block))
		for i := range block {
			if embs[i], err = Decode(block[i].Embedding); err != nil {
				return res, err
			}
		}
		scored, tops := scoreMembers(embs, targets)
		for i, cand := range block {
			emb := embs[i]
			// Members assigned earlier in this block are not in tops yet.
			sim := func(t int) float64 {
				top := closest(tops[i*len(targets)+t], targets[t].Members[scored[t]:], emb)
				return max(centroids[t].Dot(emb), top.mean())
			}
			// A rejection can only rule a target out, so a face that matches
			// nobody needs no lookup. That is nearly every face.
			if matchBy(targets, nil, autoAssign, sim).Outcome == NewCluster {
				continue
			}
			rejRows, err := q.ListFaceRejectionsForAppearance(ctx, cand.ID)
			if err != nil {
				return res, err
			}
			rejected := make(map[int64]bool, len(rejRows))
			for _, cid := range rejRows {
				rejected[cid] = true
			}
			d := matchBy(targets, rejected, autoAssign, sim)
			switch d.Outcome {
			case Assign:
				if cand.ClusterID.Valid {
					if err := adjustCluster(ctx, q, cand.ClusterID.Int64, emb, -1); err != nil {
						return res, err
					}
				}
				if err := q.UpdateFaceAppearanceAssignment(ctx, sqlcgen.UpdateFaceAppearanceAssignmentParams{
					ID:         cand.ID,
					ClusterID:  sql.NullInt64{Int64: d.ClusterID, Valid: true},
					State:      StateAssigned,
					AssignedBy: sql.NullString{String: "auto", Valid: true},
					Similarity: d.Similarity,
				}); err != nil {
					return res, err
				}
				if err := adjustCluster(ctx, q, d.ClusterID, emb, +1); err != nil {
					return res, err
				}
				j := targetIdx[d.ClusterID]
				targets[j].Sum = targets[j].Sum.Add(emb)
				targets[j].N++
				targets[j].Members = append(targets[j].Members, emb)
				centroids[j] = targets[j].Sum.Normalize()
				res.Assigned++
			case Review:
				if cand.ClusterID.Valid {
					if err := adjustCluster(ctx, q, cand.ClusterID.Int64, emb, -1); err != nil {
						return res, err
					}
				}
				if err := q.UpdateFaceAppearanceAssignment(ctx, sqlcgen.UpdateFaceAppearanceAssignmentParams{
					ID:         cand.ID,
					ClusterID:  sql.NullInt64{Int64: d.ClusterID, Valid: true},
					State:      StateNeedsReview,
					AssignedBy: sql.NullString{},
					Similarity: d.Similarity,
				}); err != nil {
					return res, err
				}
				res.Proposed++
			}
		}
	}
	removed, err := reapEmptyClusters(ctx, q)
	if err != nil {
		return res, err
	}
	res.RemovedClusters = int(removed)
	if _, err := RefreshPeopleTx(ctx, q); err != nil {
		return res, err
	}
	return res, nil
}

func refresh(ctx context.Context, q *sqlcgen.Queries) error {
	_, err := RefreshPeopleTx(ctx, q)
	return err
}

func getCluster(ctx context.Context, q *sqlcgen.Queries, id int64) (sqlcgen.FaceCluster, error) {
	c, err := q.GetFaceCluster(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// NameClusterTx names (or renames) a cluster. If another cluster already has
// that name (case-insensitively) this one is merged into it, and the
// surviving cluster's id is returned. Naming an unnamed cluster makes its
// members that person's (assigned by a user).
func NameClusterTx(ctx context.Context, q *sqlcgen.Queries, id int64, raw string) (int64, error) {
	bumpClusterGen()
	name, err := NormalizeName(raw)
	if err != nil {
		return 0, err
	}
	if _, err := getCluster(ctx, q, id); err != nil {
		return 0, err
	}
	other, err := q.GetFaceClusterByName(ctx, sql.NullString{String: name, Valid: true})
	switch {
	case err == nil && other.ID != id:
		// Renaming to a name someone already has says they are one
		// person: merge, even if this cluster had another name.
		return mergeTx(ctx, q, id, other.ID, true)
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}
	if err := q.SetFaceClusterName(ctx, sqlcgen.SetFaceClusterNameParams{ID: id, PersonName: sql.NullString{String: name, Valid: true}}); err != nil {
		return 0, err
	}
	if err := q.AssignUnnamedAppearancesInCluster(ctx, sql.NullInt64{Int64: id, Valid: true}); err != nil {
		return 0, err
	}
	return id, refresh(ctx, q)
}

// MergeClustersTx says two clusters are one person: every appearance of
// one moves into the other, which survives and is returned. Normally from
// merges into into; merging a named person into an unnamed one goes the
// other way, so the name is never lost.
func MergeClustersTx(ctx context.Context, q *sqlcgen.Queries, from, into int64) (int64, error) {
	return mergeTx(ctx, q, from, into, false)
}

// mergeTx is MergeClustersTx; renaming (NameClusterTx) may merge two
// differently named clusters, a plain merge may not.
func mergeTx(ctx context.Context, q *sqlcgen.Queries, from, into int64, renaming bool) (int64, error) {
	bumpClusterGen()
	if from == into {
		return 0, ErrSameCluster
	}
	src, err := getCluster(ctx, q, from)
	if err != nil {
		return 0, err
	}
	dst, err := getCluster(ctx, q, into)
	if err != nil {
		return 0, err
	}
	if !renaming && src.PersonName.Valid && dst.PersonName.Valid && !strings.EqualFold(src.PersonName.String, dst.PersonName.String) {
		return 0, ErrNamesDiffer
	}
	if src.PersonName.Valid && !dst.PersonName.Valid {
		src, dst, from, into = dst, src, into, from
	}
	srcSum, err := Decode(src.EmbeddingSum)
	if err != nil {
		return 0, err
	}
	dstSum, err := Decode(dst.EmbeddingSum)
	if err != nil {
		return 0, err
	}
	named := int64(0)
	if dst.PersonName.Valid {
		named = 1
	}
	if err := q.MoveFaceAppearancesToCluster(ctx, sqlcgen.MoveFaceAppearancesToClusterParams{IntoID: into, IntoNamed: named, FromID: from}); err != nil {
		return 0, err
	}
	if err := q.UpdateFaceClusterSum(ctx, sqlcgen.UpdateFaceClusterSumParams{ID: into, EmbeddingSum: dstSum.Add(srcSum).Encode(), N: dst.N + src.N}); err != nil {
		return 0, err
	}
	// A rejection of the merged-away cluster no longer names anyone.
	if err := q.DeleteFaceRejectionsForCluster(ctx, from); err != nil {
		return 0, err
	}
	if _, err := q.DeleteFaceCluster(ctx, from); err != nil {
		return 0, err
	}
	return into, refresh(ctx, q)
}

// SetHiddenTx hides or shows a cluster. A hidden person tags nothing but
// keeps absorbing their faces, so they are not proposed again.
func SetHiddenTx(ctx context.Context, q *sqlcgen.Queries, id int64, hidden bool) error {
	bumpClusterGen()
	v := int64(0)
	if hidden {
		v = 1
	}
	n, err := q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: id, Hidden: v})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return refresh(ctx, q)
}

// ForgetClusterTx deletes a cluster with its members, their embeddings and
// its tags. It returns the deleted appearance ids, whose crops the caller
// removes after commit. Open proposals for this person are faces that may
// be someone else: they are kept, each as its own unnamed person. The
// forgotten person may be found again later, as a new unnamed cluster.
func ForgetClusterTx(ctx context.Context, q *sqlcgen.Queries, id int64) ([]int64, error) {
	bumpClusterGen()
	if _, err := getCluster(ctx, q, id); err != nil {
		return nil, err
	}
	cid := sql.NullInt64{Int64: id, Valid: true}
	proposals, err := q.ListFaceProposalsForCluster(ctx, cid)
	if err != nil {
		return nil, err
	}
	for _, pid := range proposals {
		a, err := getAppearance(ctx, q, pid)
		if err != nil {
			return nil, err
		}
		newID, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: Zero().Encode(), N: 0})
		if err != nil {
			return nil, err
		}
		if _, err := moveTx(ctx, q, a, newID); err != nil {
			return nil, err
		}
	}
	if err := q.DeleteFaceRejectionsForClusterMembers(ctx, cid); err != nil {
		return nil, err
	}
	if err := q.DeleteFaceRejectionsForCluster(ctx, id); err != nil {
		return nil, err
	}
	if err := q.DeleteFaceNameSuggestionsForClusterMembers(ctx, cid); err != nil {
		return nil, err
	}
	if err := q.DeleteFaceAppearanceFramesForCluster(ctx, cid); err != nil {
		return nil, err
	}
	ids, err := q.DeleteFaceAppearancesForCluster(ctx, cid)
	if err != nil {
		return nil, err
	}
	if _, err := q.DeleteFaceCluster(ctx, id); err != nil {
		return nil, err
	}
	return ids, refresh(ctx, q)
}

func getAppearance(ctx context.Context, q *sqlcgen.Queries, id int64) (sqlcgen.FaceAppearance, error) {
	a, err := q.GetFaceAppearance(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// ConfirmTx accepts a proposal: the face is that person's.
func ConfirmTx(ctx context.Context, q *sqlcgen.Queries, appearanceID int64) error {
	if err := ConfirmNoRefreshTx(ctx, q, appearanceID); err != nil {
		return err
	}
	return refresh(ctx, q)
}

// ConfirmNoRefreshTx is ConfirmTx without the node_people refresh, for
// batches that refresh once at the end.
func ConfirmNoRefreshTx(ctx context.Context, q *sqlcgen.Queries, appearanceID int64) error {
	bumpClusterGen()
	a, err := getAppearance(ctx, q, appearanceID)
	if err != nil {
		return err
	}
	if a.State != StateNeedsReview || !a.ClusterID.Valid {
		return ErrNotAProposal
	}
	_, err = moveTx(ctx, q, a, a.ClusterID.Int64)
	return err
}

// RejectTx says "not this person" for an assigned face or a proposal: the
// pair is remembered and the face becomes its own unnamed cluster. If that
// was the person's last face they are removed, and their name is returned
// for the audit log (the zero Removed otherwise).
func RejectTx(ctx context.Context, q *sqlcgen.Queries, appearanceID int64) (Removed, error) {
	removed, err := RejectNoRefreshTx(ctx, q, appearanceID)
	if err != nil {
		return Removed{}, err
	}
	return removed, refresh(ctx, q)
}

// RejectNoRefreshTx is RejectTx without the node_people refresh.
func RejectNoRefreshTx(ctx context.Context, q *sqlcgen.Queries, appearanceID int64) (Removed, error) {
	bumpClusterGen()
	a, err := getAppearance(ctx, q, appearanceID)
	if err != nil {
		return Removed{}, err
	}
	if !a.ClusterID.Valid {
		return Removed{}, ErrNotFound
	}
	if err := q.InsertFaceRejection(ctx, sqlcgen.InsertFaceRejectionParams{AppearanceID: a.ID, ClusterID: a.ClusterID.Int64}); err != nil {
		return Removed{}, err
	}
	newID, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: Zero().Encode(), N: 0})
	if err != nil {
		return Removed{}, err
	}
	return moveTx(ctx, q, a, newID)
}

// MoveTx puts a face into another cluster (the person a user says it is).
// Like RejectTx it returns the name of a person left with no face (and
// therefore removed), or the zero Removed.
func MoveTx(ctx context.Context, q *sqlcgen.Queries, appearanceID, clusterID int64) (Removed, error) {
	bumpClusterGen()
	a, err := getAppearance(ctx, q, appearanceID)
	if err != nil {
		return Removed{}, err
	}
	if _, err := getCluster(ctx, q, clusterID); err != nil {
		return Removed{}, err
	}
	removed, err := moveTx(ctx, q, a, clusterID)
	if err != nil {
		return Removed{}, err
	}
	return removed, refresh(ctx, q)
}

// moveTx moves appearance a into cluster to. Putting a face into a cluster
// clears any earlier "not this person" for that pair (a carried rejection
// must not undo the correction on the next rescan). If the move took the
// last face of the source cluster, the source is removed (an empty cluster
// can never match again) and returned.
func moveTx(ctx context.Context, q *sqlcgen.Queries, a sqlcgen.FaceAppearance, to int64) (Removed, error) {
	emb, err := Decode(a.Embedding)
	if err != nil {
		return Removed{}, err
	}
	if a.ClusterID.Valid && counted(a.State) {
		if err := adjustCluster(ctx, q, a.ClusterID.Int64, emb, -1); err != nil {
			return Removed{}, err
		}
	}
	if err := q.DeleteFaceRejection(ctx, sqlcgen.DeleteFaceRejectionParams{AppearanceID: a.ID, ClusterID: to}); err != nil {
		return Removed{}, err
	}
	dst, err := q.GetFaceCluster(ctx, to)
	if err != nil {
		return Removed{}, err
	}
	state, by := StateUnnamed, sql.NullString{}
	if dst.PersonName.Valid {
		state, by = StateAssigned, sql.NullString{String: "user", Valid: true}
	}
	if err := q.UpdateFaceAppearanceAssignment(ctx, sqlcgen.UpdateFaceAppearanceAssignmentParams{
		ID: a.ID, ClusterID: sql.NullInt64{Int64: to, Valid: true}, State: state, AssignedBy: by, Similarity: a.Similarity,
	}); err != nil {
		return Removed{}, err
	}
	if err := adjustCluster(ctx, q, to, emb, +1); err != nil {
		return Removed{}, err
	}
	if !a.ClusterID.Valid || a.ClusterID.Int64 == to {
		return Removed{}, nil
	}
	from := a.ClusterID.Int64
	if err := q.DeleteRejectionsOfClusterIfEmpty(ctx, from); err != nil {
		return Removed{}, err
	}
	row, err := q.DeleteFaceClusterIfEmpty(ctx, from)
	if errors.Is(err, sql.ErrNoRows) {
		return Removed{}, nil // still has faces
	}
	if err != nil {
		return Removed{}, err
	}
	return Removed{ID: row.ID, Name: row.PersonName.String}, nil
}

// WipeTx deletes all face data: appearances, clusters, rejections, scan
// state and the face-derived tags. Returns the appearance ids for crop
// cleanup (the caller may also just remove the whole crop directory).
func WipeTx(ctx context.Context, q *sqlcgen.Queries) ([]int64, error) {
	bumpClusterGen()
	if err := q.DeleteAllFaceRejections(ctx); err != nil {
		return nil, err
	}
	if err := q.DeleteAllFaceNameSuggestions(ctx); err != nil {
		return nil, err
	}
	if err := q.DeleteAllFaceAppearanceFrames(ctx); err != nil {
		return nil, err
	}
	ids, err := q.DeleteAllFaceAppearances(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := q.DeleteAllFaceClusters(ctx); err != nil {
		return nil, err
	}
	if _, err := q.DeleteAllFaceScanStates(ctx); err != nil {
		return nil, err
	}
	if _, err := q.DeleteAllFacePeople(ctx); err != nil {
		return nil, err
	}
	return ids, nil
}
