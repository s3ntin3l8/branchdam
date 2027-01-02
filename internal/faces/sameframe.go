package faces

// Two faces visible in the same frame are two people, so only one of them is
// assigned to a named person automatically; the others are proposed, since
// the same person can really be there twice (a mirror, a photo on a wall).
// "Visible in the same frame" means two appearances share a sampled time.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// trackTimes are the sampled times a track was seen at; without sightings,
// its best frame only.
func trackTimes(t *Track) []int64 {
	if len(t.Sightings) == 0 {
		return []int64{t.BestMs}
	}
	out := make([]int64, len(t.Sightings))
	for i, s := range t.Sightings {
		out[i] = s.Ms
	}
	return out
}

func shareTime(a, b []int64) bool {
	return slices.ContainsFunc(a, func(ms int64) bool { return slices.Contains(b, ms) })
}

type nodePerson struct{ node, cluster int64 }

// frameClaims records at which sampled times each person already has an
// assigned face on each node.
type frameClaims map[nodePerson]map[int64]bool

func (c frameClaims) add(node, cluster int64, times ...int64) {
	k := nodePerson{node, cluster}
	if c[k] == nil {
		c[k] = make(map[int64]bool, len(times))
	}
	for _, ms := range times {
		c[k][ms] = true
	}
}

// claim adds the times unless the person already has a face at one of them.
func (c frameClaims) claim(node, cluster int64, times []int64) bool {
	taken := c[nodePerson{node, cluster}]
	if slices.ContainsFunc(times, func(ms int64) bool { return taken[ms] }) {
		return false
	}
	c.add(node, cluster, times...)
	return true
}

// storedFace is a counted appearance with the sampled times it was seen at.
type storedFace struct {
	id, node, cluster int64
	state             string
	by                string
	similarity        float64
	times             []int64
}

// loadStoredFaces returns the counted faces of the nodes, in id order.
func loadStoredFaces(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) ([]storedFace, error) {
	raw, err := json.Marshal(nodeIDs)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListFaceAppearanceTimesForNodes(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	var out []storedFace
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].id != r.ID {
			out = append(out, storedFace{
				id: r.ID, node: r.NodeID, cluster: r.ClusterID.Int64,
				state: r.State, by: r.AssignedBy.String, similarity: r.Similarity,
			})
		}
		out[len(out)-1].times = append(out[len(out)-1].times, r.FrameMs)
	}
	return out, nil
}

// trackDecision is where one scanned track goes.
type trackDecision struct {
	clusterID  int64
	newCluster bool
	state      string
	by         sql.NullString
	similarity float64
}

// decideTracks matches the tracks of a scan of nodeID without writing to the
// database, assigning negative placeholder cluster IDs (-1, -2, ...) for new
// clusters so callers can persist them later inside InTx. When keepExisting is
// true (frame-set rescan), faces already stored on nodeID are loaded into
// frameClaims and clipReviewTracks; when false, all existing appearances of
// nodeID are about to be replaced so they are ignored.
//
// Faces a person assigned (carried in assigned, or still stored on the node)
// always keep the name. Then, as long as the matcher would assign any track to
// a named person, the most similar one is decided next (ties to the earlier
// track), so which of two faces in one frame keeps the name does not depend on
// the track order, even for a face that only matches once another one was
// added. The rest follow in track order. Last, the clip rule
// (clipReviewTracks) looks at the faces that matched nobody.
func decideTracks(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track, autoAssign float64, clusters []Cluster, rejected []map[int64]bool, assigned []int64, keepExisting bool) ([]trackDecision, error) {
	out := make([]trackDecision, len(tracks))
	if len(tracks) == 0 {
		return out, nil
	}
	claims := frameClaims{}
	if keepExisting {
		stored, err := loadStoredFaces(ctx, q, []int64{nodeID})
		if err != nil {
			return nil, err
		}
		for _, f := range stored {
			if f.state == StateAssigned {
				claims.add(nodeID, f.cluster, f.times...)
			}
		}
	}
	embs := make([]Vec, len(tracks))
	// Carried faces come first: they are examples for every other track.
	for i := range tracks {
		embs[i] = tracks[i].Embedding()
		if i >= len(assigned) || assigned[i] <= 0 {
			continue
		}
		if _, err := q.GetFaceCluster(ctx, assigned[i]); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return nil, err
		}
		// A person's own decision outranks the matcher.
		d := trackDecision{clusterID: assigned[i], state: StateAssigned, by: sql.NullString{String: "user", Valid: true}}
		for _, c := range clusters {
			if c.ID == d.clusterID {
				d.similarity = ClusterSimilarity(c, embs[i])
			}
		}
		out[i] = d
		if i < len(rejected) {
			delete(rejected[i], d.clusterID)
		}
		claims.add(nodeID, d.clusterID, trackTimes(&tracks[i])...)
		addMember(clusters, d.clusterID, embs[i])
	}
	match := func(i int) Decision {
		var rej map[int64]bool
		if i < len(rejected) {
			rej = rejected[i]
		}
		return Match(embs[i], clusters, rej, autoAssign)
	}
	next := make([]Decision, len(tracks))
	var pending []int
	for i := range tracks {
		if out[i].state == "" {
			next[i] = match(i)
			pending = append(pending, i)
		}
	}
	var nextTempID int64
	for len(pending) > 0 {
		// The most similar assignable track, else the first one.
		at := 0
		for k, i := range pending {
			if next[i].Outcome == Assign && (next[pending[at]].Outcome != Assign || next[i].Similarity > next[pending[at]].Similarity) {
				at = k
			}
		}
		i := pending[at]
		pending = slices.Delete(pending, at, at+1)
		d := next[i]
		if d.Outcome != Assign {
			d = match(i)
		} else if !claims.claim(nodeID, d.ClusterID, trackTimes(&tracks[i])) {
			d.Outcome = Review
		}
		td := trackDecision{clusterID: d.ClusterID, state: StateUnnamed, similarity: d.Similarity}
		switch d.Outcome {
		case Assign:
			td.state, td.by = StateAssigned, sql.NullString{String: "auto", Valid: true}
		case Review:
			td.state = StateNeedsReview
		case Join:
			// A hidden named person absorbs their face as theirs, so it
			// tags their asset again once they are unhidden.
			for _, c := range clusters {
				if c.ID == d.ClusterID && c.Named {
					td.state, td.by = StateAssigned, sql.NullString{String: "auto", Valid: true}
				}
			}
		case NewCluster:
			nextTempID--
			td.clusterID = nextTempID
			td.newCluster = true
			clusters = append(clusters, Cluster{ID: td.clusterID, Sum: Zero()})
		}
		out[i] = td
		if !counted(td.state) {
			continue
		}
		addMember(clusters, td.clusterID, embs[i])
		if d.Outcome != Assign {
			continue
		}
		// Only this person changed: rematch the tracks it could affect.
		for _, c := range clusters {
			if c.ID != d.ClusterID {
				continue
			}
			for _, k := range pending {
				if next[k].ClusterID == c.ID || ClusterSimilarity(c, embs[k]) >= autoAssign {
					next[k] = match(k)
				}
			}
		}
	}
	if err := clipReviewTracks(ctx, q, nodeID, tracks, embs, clusters, rejected, out, keepExisting); err != nil {
		return nil, err
	}
	return out, nil
}

// addMember adds a counted face to its cluster in the matcher's view.
func addMember(clusters []Cluster, id int64, emb Vec) {
	for j := range clusters {
		if clusters[j].ID == id {
			clusters[j].Sum = clusters[j].Sum.Add(emb)
			clusters[j].N++
			clusters[j].Members = append(clusters[j].Members, emb)
		}
	}
}

// carriedAssignments maps each track index to the cluster of the old face of
// the same node a person assigned (assigned_by user) that the track matches
// best at or above TrackSimilarity, or 0 for none. A track is the same
// person as that old face, so it stays with them. One old face goes to at most
// one of several tracks visible in the same frame, the most similar one. A
// track that loses it may take another old face of the same person only (a
// confirmed mirror), never one of somebody else.
func carriedAssignments(ctx context.Context, q *sqlcgen.Queries, nodeID int64, tracks []Track) ([]int64, error) {
	out := make([]int64, len(tracks))
	old, err := q.ListFaceAppearanceOwnershipForNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	type pair struct {
		track, face int
		cluster     int64
		sim         float64
	}
	embs := make([]Vec, len(tracks))
	times := make([][]int64, len(tracks))
	for i := range tracks {
		embs[i], times[i] = tracks[i].Embedding(), trackTimes(&tracks[i])
	}
	var pairs []pair
	for f, a := range old {
		if a.AssignedBy != (sql.NullString{String: "user", Valid: true}) || a.State != StateAssigned || !a.ClusterID.Valid {
			continue
		}
		v, err := Decode(a.Embedding)
		if err != nil {
			continue
		}
		for i := range tracks {
			if sim := v.Dot(embs[i]); sim >= TrackSimilarity {
				pairs = append(pairs, pair{track: i, face: f, cluster: a.ClusterID.Int64, sim: sim})
			}
		}
	}
	slices.SortStableFunc(pairs, func(a, b pair) int {
		return cmp.Or(cmp.Compare(b.sim, a.sim), cmp.Compare(a.track, b.track), cmp.Compare(a.face, b.face))
	})
	taken := map[int][]int64{}         // old face -> times of the tracks it went to
	best := make([]int64, len(tracks)) // the person of each track's best old face
	for _, p := range pairs {
		if best[p.track] == 0 {
			best[p.track] = p.cluster
		}
		if p.cluster != best[p.track] || out[p.track] != 0 || shareTime(taken[p.face], times[p.track]) {
			continue
		}
		out[p.track] = p.cluster
		taken[p.face] = append(taken[p.face], times[p.track]...)
	}
	return out, nil
}

// proposeRepeatedAssignments turns existing automatic assignments that put one
// person on two faces of a frame into proposals, keeping the most similar one
// (the older on a tie). Faces a person assigned are never changed. It returns
// how many faces were proposed.
func proposeRepeatedAssignments(ctx context.Context, q *sqlcgen.Queries) (int, error) {
	repeated, err := q.ListFaceRepeatedAssignments(ctx)
	if err != nil || len(repeated) == 0 {
		return 0, err
	}
	var nodes []int64
	groups := make(map[nodePerson][]storedFace, len(repeated))
	for _, r := range repeated {
		groups[nodePerson{r.NodeID, r.ClusterID.Int64}] = nil
		if len(nodes) == 0 || nodes[len(nodes)-1] != r.NodeID {
			nodes = append(nodes, r.NodeID)
		}
	}
	stored, err := loadStoredFaces(ctx, q, nodes)
	if err != nil {
		return 0, err
	}
	for _, f := range stored {
		k := nodePerson{f.node, f.cluster}
		if g, ok := groups[k]; ok && f.state == StateAssigned {
			groups[k] = append(g, f)
		}
	}
	proposed := 0
	claims := frameClaims{}
	for _, r := range repeated {
		group := groups[nodePerson{r.NodeID, r.ClusterID.Int64}]
		var auto []storedFace
		for _, f := range group {
			if f.by == "auto" {
				auto = append(auto, f)
			} else {
				claims.add(f.node, f.cluster, f.times...)
			}
		}
		slices.SortStableFunc(auto, func(a, b storedFace) int { return cmp.Compare(b.similarity, a.similarity) })
		for _, f := range auto {
			if claims.claim(f.node, f.cluster, f.times) {
				continue
			}
			if err := proposeFaceTx(ctx, q, f.id); err != nil {
				return 0, err
			}
			proposed++
		}
	}
	return proposed, nil
}

// proposeFaceTx moves an assigned face to review for the same person, out of
// their examples.
func proposeFaceTx(ctx context.Context, q *sqlcgen.Queries, id int64) error {
	a, err := getAppearance(ctx, q, id)
	if err != nil {
		return err
	}
	emb, err := Decode(a.Embedding)
	if err != nil {
		return err
	}
	if err := adjustCluster(ctx, q, a.ClusterID.Int64, emb, -1); err != nil {
		return err
	}
	return q.UpdateFaceAppearanceAssignment(ctx, sqlcgen.UpdateFaceAppearanceAssignmentParams{
		ID: id, ClusterID: a.ClusterID, State: StateNeedsReview, Similarity: a.Similarity,
	})
}

// loadNodeFrames returns the frames each person is already assigned in on a
// node, and the times of each of its faces.
func loadNodeFrames(ctx context.Context, q *sqlcgen.Queries, node int64) (frameClaims, map[int64][]int64, error) {
	stored, err := loadStoredFaces(ctx, q, []int64{node})
	if err != nil {
		return nil, nil, err
	}
	claims := frameClaims{}
	times := make(map[int64][]int64, len(stored))
	for _, f := range stored {
		times[f.id] = f.times
		if f.state == StateAssigned {
			claims.add(node, f.cluster, f.times...)
		}
	}
	return claims, times, nil
}

// groupByNode makes the candidates of each node adjacent, nodes in the order
// of their first candidate.
func groupByNode(candidates []sqlcgen.ListUnnamedUnhiddenFaceAppearancesRow) {
	first := make(map[int64]int, len(candidates))
	for i, c := range candidates {
		if _, ok := first[c.NodeID]; !ok {
			first[c.NodeID] = i
		}
	}
	slices.SortStableFunc(candidates, func(a, b sqlcgen.ListUnnamedUnhiddenFaceAppearancesRow) int {
		return cmp.Compare(first[a.NodeID], first[b.NodeID])
	})
}

// bestFirst orders the faces from..to (of one node) by how similar they are to
// the person they match, so that of two in one frame the more similar one is
// assigned.
func bestFirst(from, to int, decide func(int) (Decision, error)) ([]int, error) {
	order := make([]int, to-from)
	for k := range order {
		order[k] = from + k
	}
	if len(order) < 2 {
		return order, nil
	}
	sims := make(map[int]float64, len(order))
	for _, i := range order {
		d, err := decide(i)
		if err != nil {
			return nil, err
		}
		sims[i] = -2
		if d.Outcome != NewCluster {
			sims[i] = d.Similarity
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(sims[b], sims[a]) })
	return order, nil
}
