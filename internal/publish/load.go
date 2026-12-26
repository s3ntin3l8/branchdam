package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// MaxGroupNodes bounds the files one LoadGroup reads, the sources of a
// stitched render included.
const MaxGroupNodes = 2000

// frameSetResultResolver is the resolver of a set's rendered result
// (internal/graph): a timelapse video, not the motion half of a photo.
const frameSetResultResolver = "frame_set_result"

var (
	// ErrNodeNotFound means the node does not exist.
	ErrNodeNotFound = errors.New("publish: node not found")
	// ErrGroupTooLarge means a group passed MaxGroupNodes.
	ErrGroupTooLarge = errors.New("publish: group is too large")
)

// Querier is what LoadGroup reads through: db.Reader or a writer
// transaction's queries.
type Querier interface {
	ListPublishNodes(ctx context.Context, nodeIds string) ([]sqlcgen.ListPublishNodesRow, error)
	ListPublishParentEdges(ctx context.Context, nodeIds string) ([]sqlcgen.ListPublishParentEdgesRow, error)
	ListPublishChildIDs(ctx context.Context, arg sqlcgen.ListPublishChildIDsParams) ([]int64, error)
}

// Group is an original and the files derived from it.
type Group struct {
	// Root is the original's id (for a RAW+JPEG pair, the RAW).
	Root int64
	// Members is ordered by id.
	Members []Member
}

// LoadGroup returns the group nodeID belongs to (docs/curation.md 3.1). With
// allStates false only live nodes (ACTIVE or HIDDEN) are members; with it
// true every node that was not superseded is. A node also counts the edges of
// the versions it superseded, so re-saving a file keeps its group. A file that belongs to no group
// (a companion, a published copy, or not live) comes back alone.
func LoadGroup(ctx context.Context, q Querier, nodeID int64, allStates bool) (Group, error) {
	l := &loader{
		q: q, allStates: allStates,
		nodes:   map[int64]sqlcgen.ListPublishNodesRow{},
		parents: map[int64][]sqlcgen.ListPublishParentEdgesRow{},
		anchors: map[int64]int64{},
		walking: map[int64]bool{},
	}
	if err := l.read(ctx, []int64{nodeID}); err != nil {
		return Group{}, err
	}
	self, ok := l.nodes[nodeID]
	if !ok {
		return Group{}, ErrNodeNotFound
	}
	if !l.eligible(self) {
		return Group{Root: nodeID, Members: []Member{toMember(self)}}, nil
	}
	if err := l.ancestors(ctx, []int64{nodeID}); err != nil {
		return Group{}, err
	}
	root := l.anchor(nodeID)

	// Walk down from the root, keeping the nodes that share it.
	members := map[int64]bool{root: true}
	frontier := []int64{root}
	for len(frontier) > 0 {
		ids, err := l.q.ListPublishChildIDs(ctx, sqlcgen.ListPublishChildIDsParams{
			NodeIds: jsonIDs(frontier), Limit: MaxGroupNodes + 1,
		})
		if err != nil {
			return Group{}, fmt.Errorf("list publish children: %w", err)
		}
		if len(ids) > MaxGroupNodes {
			return Group{}, ErrGroupTooLarge
		}
		if err := l.ancestors(ctx, ids); err != nil {
			return Group{}, err
		}
		frontier = frontier[:0]
		for _, id := range ids {
			if n, ok := l.nodes[id]; ok && l.eligible(n) && !members[id] && l.anchor(id) == root {
				members[id] = true
				frontier = append(frontier, id)
			}
		}
	}
	return l.group(root, members), nil
}

type loader struct {
	q         Querier
	allStates bool
	nodes     map[int64]sqlcgen.ListPublishNodesRow
	// versions counts the superseded nodes read, which MaxGroupNodes leaves out.
	versions int
	// parents holds the edges of every eligible node whose ancestry was read.
	parents map[int64][]sqlcgen.ListPublishParentEdgesRow
	anchors map[int64]int64
	walking map[int64]bool
}

func (l *loader) eligible(n sqlcgen.ListPublishNodesRow) bool {
	if n.SuccessorID != 0 || (!l.allStates && n.IsLive == 0) {
		return false
	}
	return n.IsCopy == 0 && !isCompanion(n)
}

func isCompanion(n sqlcgen.ListPublishNodesRow) bool {
	switch strings.ToLower(strings.TrimPrefix(n.FileExt, ".")) {
	case "srt", "lrf", "xmp", "aac":
		return true
	}
	return n.IsFrame != 0
}

// read loads the nodes that are not loaded yet.
func (l *loader) read(ctx context.Context, ids []int64) error {
	var missing []int64
	for _, id := range ids {
		if _, ok := l.nodes[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	rows, err := l.q.ListPublishNodes(ctx, jsonIDs(missing))
	if err != nil {
		return fmt.Errorf("list publish nodes: %w", err)
	}
	for _, r := range rows {
		l.nodes[r.ID] = r
		if r.SuccessorID != 0 {
			l.versions++
		}
	}
	if len(l.nodes)-l.versions > MaxGroupNodes {
		return ErrGroupTooLarge
	}
	return nil
}

// current replaces each superseded id with its latest successor, and returns
// the ids sorted and without repeats.
func (l *loader) current(ctx context.Context, ids []int64) ([]int64, error) {
	if err := l.read(ctx, ids); err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		seen := map[int64]bool{}
		for n := l.nodes[id]; n.SuccessorID != 0 && !seen[id]; n = l.nodes[id] {
			seen[id] = true
			id = n.SuccessorID
			if err := l.read(ctx, []int64{id}); err != nil {
				return nil, err
			}
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// overruled reports whether a person's rejection of the same relationship
// between the same two files, given on another version of them, drops the
// accepted edge e: it always drops a resolver's link, and a confirmation older
// than the rejection. An edge is unique per versions and type, so a matching
// rejection is never on e's own versions.
func (l *loader) overruled(e sqlcgen.ListPublishParentEdgesRow, source int64, all []sqlcgen.ListPublishParentEdgesRow, current map[int64]int64) bool {
	for _, r := range all {
		if r.ReviewState != "REJECTED" || r.RelationshipType != e.RelationshipType ||
			r.TargetNodeID != e.TargetNodeID || current[r.SourceNodeID] != source {
			continue
		}
		if e.ReviewState == "AUTO_ACCEPTED" || r.Reviewed > e.Reviewed {
			return true
		}
	}
	return false
}

// ancestors reads every eligible ancestor of ids. A node is expanded once, so
// a cycle ends the walk.
func (l *loader) ancestors(ctx context.Context, ids []int64) error {
	frontier := ids
	for len(frontier) > 0 {
		if err := l.read(ctx, frontier); err != nil {
			return err
		}
		var expand []int64
		for _, id := range frontier {
			n, ok := l.nodes[id]
			if _, done := l.parents[id]; ok && !done && l.eligible(n) {
				l.parents[id] = nil
				expand = append(expand, id)
			}
		}
		if len(expand) == 0 {
			return nil
		}
		edges, err := l.q.ListPublishParentEdges(ctx, jsonIDs(expand))
		if err != nil {
			return fmt.Errorf("list publish parents: %w", err)
		}
		// current maps each edge's source to the version that exists now.
		current := make(map[int64]int64, len(edges))
		for _, e := range edges {
			ids, err := l.current(ctx, []int64{e.SourceNodeID})
			if err != nil {
				return err
			}
			current[e.SourceNodeID] = ids[0]
		}
		// Only a parent is walked further; a dropped edge's source is not.
		var sources []int64
		for _, e := range edges {
			source := current[e.SourceNodeID]
			if e.ReviewState == "REJECTED" || source == e.TargetNodeID || l.overruled(e, source, edges, current) {
				continue
			}
			if p, ok := l.nodes[source]; ok && l.eligible(p) {
				e.SourceNodeID = source
				l.parents[e.TargetNodeID] = append(l.parents[e.TargetNodeID], e)
				sources = append(sources, source)
			}
		}
		slices.Sort(sources)
		frontier = slices.Compact(sources)
	}
	return nil
}

// anchor is the original whose group id belongs to: the one root its parents
// share, or id itself when it has no parent or more than one root (a stitched
// panorama). ancestors must have read id.
func (l *loader) anchor(id int64) int64 {
	if a, ok := l.anchors[id]; ok {
		return a
	}
	if l.walking[id] {
		return 0 // a cycle contributes no root
	}
	l.walking[id] = true
	defer delete(l.walking, id)
	var root int64
	for _, e := range l.parents[id] {
		a := l.anchor(e.SourceNodeID)
		if a == 0 {
			continue
		}
		if root != 0 && a != root {
			root = id
			break
		}
		root = a
	}
	if root == 0 {
		root = id
	}
	l.anchors[id] = root
	return root
}

func (l *loader) group(root int64, members map[int64]bool) Group {
	ids := make([]int64, 0, len(members))
	for id := range members {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	g := Group{Root: root, Members: make([]Member, 0, len(ids))}
	for _, id := range ids {
		n := l.nodes[id]
		m := toMember(n)
		m.Original = id == root
		for _, e := range l.parents[id] {
			if e.SourceNodeID == root && e.RelationshipType == "CAMERA_PAIR" {
				m.Original = true
			}
		}
		if !m.Original && mediatype.IsVideo(n.FileExt) {
			m.MotionOf = l.still(id, members)
		}
		g.Members = append(g.Members, m)
	}
	return g
}

// still is the member photo a video was derived from, a camera JPEG before
// its RAW, or 0.
func (l *loader) still(video int64, members map[int64]bool) int64 {
	var raw int64
	for _, e := range l.parents[video] {
		if !members[e.SourceNodeID] || e.Resolver == frameSetResultResolver {
			continue
		}
		ext := l.nodes[e.SourceNodeID].FileExt
		switch {
		case mediatype.IsRaw(ext):
			if raw == 0 {
				raw = e.SourceNodeID
			}
		case mediatype.IsImage(ext):
			return e.SourceNodeID
		}
	}
	return raw
}

func toMember(n sqlcgen.ListPublishNodesRow) Member {
	return Member{
		ID:        n.ID,
		Original:  true,
		Raw:       mediatype.IsRaw(n.FileExt),
		Active:    n.IsActive != 0,
		Live:      n.IsLive != 0,
		EditOf:    n.EditOf,
		EditName:  n.EditName,
		Sequence:  n.EditSequence,
		Companion: isCompanion(n),
		Copy:      n.IsCopy != 0,
		Action:    Action(n.Choice),
		Pinned:    n.Pinned != 0,
		Rejected:  n.Rejected != 0,
		Adopted:   n.Adopted != 0,
		InReview:  n.InReview != 0,
		Trashed:   n.IsTrashed != 0,

		DeviceDeleted: n.DeviceDeleted != 0,
	}
}

func jsonIDs(ids []int64) string {
	b, _ := json.Marshal(ids) // a slice of int64 cannot fail
	return string(b)
}
