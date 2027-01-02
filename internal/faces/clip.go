package faces

// The clip rule: a face that matches no named person is proposed as a named
// person already assigned in the same clip, when it is similar enough to one
// of their faces there and they are not visible in the same frame. It only
// ever proposes (NEEDS_REVIEW), for a scan and for a re-match alike.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// clipPersonFace is a face of one clip that is a named, visible person's:
// assigned, or (proposed) awaiting review. Only an assigned one is compared
// with; both take up the frames they are seen in.
type clipPersonFace struct {
	person   int64
	proposed bool
	emb      Vec
	times    []int64 // sampled times; nil when none are stored
}

// clipOpenFace is a face of the clip the rule may propose a person for.
type clipOpenFace struct {
	emb      Vec
	times    []int64
	rejected map[int64]bool
}

// clipProposals applies the clip rule to one clip and returns the proposal for
// each open face that gets one, by index into open. The most similar pair of
// face and person is decided first (ties to the earlier face, then the lower
// person id), so of two faces in one frame only the more similar one is
// proposed for a person, and the other may still get somebody else. A face
// without stored times is left alone, and so is a person with such a face in
// the clip: whether they share a frame is unknown.
func clipProposals(person []clipPersonFace, open []clipOpenFace) map[int]Decision {
	busy := frameClaims{} // the node is the same for all: 0
	untimed := map[int64]bool{}
	for _, f := range person {
		busy.add(0, f.person, f.times...)
		if len(f.times) == 0 {
			untimed[f.person] = true
		}
	}
	type pair struct {
		face   int
		person int64
		sim    float64
	}
	var pairs []pair
	for i, o := range open {
		if len(o.times) == 0 {
			continue
		}
		best := map[int64]float64{}
		for _, f := range person {
			if f.proposed || untimed[f.person] || o.rejected[f.person] {
				continue
			}
			if sim := f.emb.Dot(o.emb); sim >= ClipReviewSimilarity {
				best[f.person] = max(best[f.person], sim)
			}
		}
		for p, sim := range best {
			pairs = append(pairs, pair{face: i, person: p, sim: sim})
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		return cmp.Or(cmp.Compare(b.sim, a.sim), cmp.Compare(a.face, b.face), cmp.Compare(a.person, b.person))
	})
	out := map[int]Decision{}
	for _, p := range pairs {
		if _, done := out[p.face]; done || !busy.claim(0, p.person, open[p.face].times) {
			continue
		}
		out[p.face] = Decision{Outcome: Review, ClusterID: p.person, Similarity: p.sim}
	}
	return out
}

// loadClipFaces returns the assigned and proposed faces of named, visible
// people on the nodes, by node, and the stored sampled times of every face of
// the nodes that have one, by appearance.
func loadClipFaces(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (map[int64][]clipPersonFace, map[int64][]int64, error) {
	raw, err := json.Marshal(nodeIDs)
	if err != nil {
		return nil, nil, err
	}
	rows, err := q.ListFaceClipPersonAppearances(ctx, string(raw))
	if err != nil || len(rows) == 0 {
		return nil, nil, err
	}
	with := make([]int64, len(rows))
	for i, r := range rows {
		with[i] = r.NodeID
	}
	slices.Sort(with)
	rawWith, err := json.Marshal(slices.Compact(with))
	if err != nil {
		return nil, nil, err
	}
	frames, err := q.ListFaceAppearanceFrameTimesForNodes(ctx, string(rawWith))
	if err != nil {
		return nil, nil, err
	}
	times := map[int64][]int64{}
	for _, f := range frames {
		times[f.AppearanceID] = append(times[f.AppearanceID], f.FrameMs)
	}
	out := map[int64][]clipPersonFace{}
	for _, r := range rows {
		emb, err := Decode(r.Embedding)
		if err != nil {
			return nil, nil, fmt.Errorf("face %d: %w", r.ID, err)
		}
		out[r.NodeID] = append(out[r.NodeID], clipPersonFace{
			person: r.ClusterID.Int64, proposed: r.State == StateNeedsReview, emb: emb, times: times[r.ID],
		})
	}
	return out, times, nil
}

// clusterNodes returns the first and last node with a stored face of each
// cluster. A cluster without faces is not in the map.
func clusterNodes(ctx context.Context, q *sqlcgen.Queries, clusterIDs []int64) (map[int64]sqlcgen.ListFaceClusterNodeSpansRow, error) {
	raw, err := json.Marshal(clusterIDs)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListFaceClusterNodeSpans(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	out := make(map[int64]sqlcgen.ListFaceClusterNodeSpansRow, len(rows))
	for _, r := range rows {
		out[r.ClusterID.Int64] = r
	}
	return out, nil
}

// onlyOn reports whether every stored face of the cluster is on node.
func onlyOn(spans map[int64]sqlcgen.ListFaceClusterNodeSpansRow, cluster, node int64) bool {
	s, ok := spans[cluster]
	return !ok || (s.FirstNode == node && s.LastNode == node)
}

// clipReviewTracks applies the clip rule to the decided tracks of a scan of
// nodeID, after all of them have their normal result, so that a person
// recognised late in the clip helps earlier faces too. New clusters use
// negative placeholder IDs and have not been inserted into the DB yet, so
// emptying one needs no delete.
func clipReviewTracks(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, embs []Vec, clusters []Cluster, rejected []map[int64]bool, out []trackDecision, keepExisting bool) error {
	byID := make(map[int64]Cluster, len(clusters))
	for _, c := range clusters {
		byID[c.ID] = c
	}
	var openAt []int
	var openClusters []int64
	for i, d := range out {
		if c := byID[d.clusterID]; d.state == StateUnnamed && !c.Named && !c.Hidden && len(tracks[i].Sightings) > 0 {
			openAt = append(openAt, i)
			if d.clusterID > 0 {
				openClusters = append(openClusters, d.clusterID)
			}
		}
	}
	if len(openAt) == 0 {
		return nil
	}
	var person []clipPersonFace
	if keepExisting {
		// Faces already stored on the node (kept through a frame set rescan).
		stored, _, err := loadClipFaces(ctx, q, []int64{nodeID})
		if err != nil {
			return err
		}
		person = stored[nodeID]
	}
	for i, d := range out {
		c := byID[d.clusterID]
		if !c.Named || c.Hidden || (d.state != StateAssigned && d.state != StateNeedsReview) {
			continue
		}
		f := clipPersonFace{person: c.ID, proposed: d.state == StateNeedsReview, emb: embs[i]}
		if len(tracks[i].Sightings) > 0 {
			f.times = trackTimes(&tracks[i])
		}
		person = append(person, f)
	}
	if len(person) == 0 {
		return nil
	}
	var spans map[int64]sqlcgen.ListFaceClusterNodeSpansRow
	if len(openClusters) > 0 {
		var err error
		spans, err = clusterNodes(ctx, q, openClusters)
		if err != nil {
			return err
		}
	}
	var open []clipOpenFace
	var at []int
	for _, i := range openAt {
		if !onlyOn(spans, out[i].clusterID, nodeID) {
			continue
		}
		o := clipOpenFace{emb: embs[i], times: trackTimes(&tracks[i])}
		if i < len(rejected) {
			o.rejected = rejected[i]
		}
		open, at = append(open, o), append(at, i)
	}
	proposals := clipProposals(person, open)
	if len(proposals) == 0 {
		return nil
	}
	var created []int64
	for _, d := range out {
		if d.newCluster {
			created = append(created, d.clusterID)
		}
	}
	for k, d := range proposals {
		out[at[k]] = trackDecision{clusterID: d.ClusterID, state: StateNeedsReview, similarity: d.Similarity}
	}
	for _, id := range created {
		// The first track left in the cluster now introduces it.
		if i := slices.IndexFunc(out, func(d trackDecision) bool { return d.clusterID == id }); i >= 0 {
			out[i].newCluster = true
		}
	}
	return nil
}

// clipReviewRematch applies the clip rule after the normal pass of a re-match,
// to the candidates that pass did not move, with the re-matched people
// (targets) as candidates. Everything is read in bulk: the caller holds the
// writer. It returns how many faces were proposed.
func clipReviewRematch(ctx context.Context, q *sqlcgen.Queries, candidates []sqlcgen.ListUnnamedUnhiddenFaceAppearancesRow, moved map[int64]bool, targets map[int64]int) (int, error) {
	var left []sqlcgen.ListUnnamedUnhiddenFaceAppearancesRow
	var nodes []int64
	for _, c := range candidates {
		if moved[c.ID] {
			continue
		}
		// Candidates of one node are adjacent (groupByNode).
		if len(nodes) == 0 || nodes[len(nodes)-1] != c.NodeID {
			nodes = append(nodes, c.NodeID)
		}
		left = append(left, c)
	}
	if len(left) == 0 {
		return 0, nil
	}
	person, times, err := loadClipFaces(ctx, q, nodes)
	if err != nil {
		return 0, err
	}
	for node, faces := range person {
		person[node] = slices.DeleteFunc(faces, func(f clipPersonFace) bool {
			_, ok := targets[f.person]
			return !ok
		})
	}
	left = slices.DeleteFunc(left, func(c sqlcgen.ListUnnamedUnhiddenFaceAppearancesRow) bool {
		return len(person[c.NodeID]) == 0
	})
	if len(left) == 0 {
		return 0, nil
	}
	clusterIDs := make([]int64, len(left))
	nodes = nodes[:0]
	for i, c := range left {
		clusterIDs[i] = c.ClusterID.Int64
		if len(nodes) == 0 || nodes[len(nodes)-1] != c.NodeID {
			nodes = append(nodes, c.NodeID)
		}
	}
	// Judged before any face moves, so the order of the nodes does not matter.
	spans, err := clusterNodes(ctx, q, clusterIDs)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(nodes)
	if err != nil {
		return 0, err
	}
	rows, err := q.ListFaceRejectionsForNodes(ctx, string(raw))
	if err != nil {
		return 0, err
	}
	rejected := map[int64]map[int64]bool{}
	for _, r := range rows {
		if rejected[r.AppearanceID] == nil {
			rejected[r.AppearanceID] = map[int64]bool{}
		}
		rejected[r.AppearanceID][r.ClusterID] = true
	}
	proposed := 0
	for from, to := 0, 0; from < len(left); from = to {
		node := left[from].NodeID
		for to = from + 1; to < len(left) && left[to].NodeID == node; to++ {
		}
		var open []clipOpenFace
		var at []sqlcgen.ListUnnamedUnhiddenFaceAppearancesRow
		for _, c := range left[from:to] {
			if !onlyOn(spans, c.ClusterID.Int64, node) {
				continue
			}
			emb, err := Decode(c.Embedding)
			if err != nil {
				return 0, err
			}
			open = append(open, clipOpenFace{emb: emb, times: times[c.ID], rejected: rejected[c.ID]})
			at = append(at, c)
		}
		proposals := clipProposals(person[node], open)
		for i, c := range at {
			d, ok := proposals[i]
			if !ok {
				continue
			}
			if err := adjustCluster(ctx, q, c.ClusterID.Int64, open[i].emb, -1); err != nil {
				return 0, err
			}
			if err := q.UpdateFaceAppearanceAssignment(ctx, sqlcgen.UpdateFaceAppearanceAssignmentParams{
				ID: c.ID, ClusterID: sql.NullInt64{Int64: d.ClusterID, Valid: true},
				State: StateNeedsReview, Similarity: d.Similarity,
			}); err != nil {
				return 0, err
			}
			proposed++
		}
	}
	return proposed, nil
}
