package graph

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

const (
	frameOfRel       = "FRAME_OF"
	frameSetResolver = "frame_set"
	// flatFrameResolver names the fallback for frames outside a set folder.
	// Its own name keeps the folder rule and the fallback from retiring each
	// other's edges.
	flatFrameResolver = "frame_set_flat"

	// A fallback set goes to the review queue.
	flatFrameConfidence = 0.85
	flatFrameTier       = 2
	flatFrameMinShots   = 3
	// A new set starts after a pause longer than flatFrameMaxGap seconds, or
	// flatFrameGapFactor times the chain's median gap.
	flatFrameMaxGap    = 10 * 60
	flatFrameGapFactor = 5
)

// FrameSetResolver groups the frames of a timelapse or panorama under the
// set's first frame with FRAME_OF edges.
//
// It proposes no candidates: electing a first frame and retiring the edges of
// a previous one has to read and write in one writer transaction, so Engine
// runs reconcileFrameSets for it instead.
//
// Frames that were ingested without their set folder are grouped by name,
// camera and capture time (planFlatFrames), as suggestions for review.
type FrameSetResolver struct{}

func (FrameSetResolver) Name() string { return frameSetResolver }
func (FrameSetResolver) Tier() int    { return 1 }

func (FrameSetResolver) Resolve(context.Context, Node, Lookup) ([]Candidate, error) {
	return nil, nil
}

// frameReader is what planning reads through: db.Reader for the dry run, the
// writer transaction's queries for the plan that is applied.
type frameReader interface {
	GetMediaNodeByID(ctx context.Context, id int64) (sqlcgen.MediaNode, error)
	GetStorageLocationByID(ctx context.Context, id int64) (sqlcgen.StorageLocation, error)
	ListFrameDirNodes(ctx context.Context, arg sqlcgen.ListFrameDirNodesParams) ([]sqlcgen.ListFrameDirNodesRow, error)
	ListFrameEdges(ctx context.Context, nodeIds string) ([]sqlcgen.MediaEdge, error)
}

type storageRootReader interface {
	GetStorageLocationByID(ctx context.Context, id int64) (sqlcgen.StorageLocation, error)
}

func storageLocationRoot(ctx context.Context, r storageRootReader, locationID int64) string {
	if r == nil || locationID == 0 {
		return ""
	}
	loc, err := r.GetStorageLocationByID(ctx, locationID)
	if err != nil {
		return ""
	}
	return loc.RootPath
}

func locationRelDir(rootPath, dir string) string {
	if rootPath != "" {
		if rel, err := filepath.Rel(rootPath, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.Base(dir)
}

func frameInfoInLocation(rootPath, filePath, fileName string) (naming.FrameInfo, bool) {
	return naming.FrameSetMember(locationRelDir(rootPath, filepath.Dir(filePath)), fileName)
}

type frameDir struct {
	location int64
	dir      string
}

type frame struct {
	node sqlcgen.ListFrameDirNodesRow
	info naming.FrameInfo
}

// live reports whether the frame takes part in electing the first frame.
func (f frame) live() bool {
	return f.node.LifecycleState == "ACTIVE" || f.node.LifecycleState == "HIDDEN"
}

// FrameOrder is what places a frame within its set.
type FrameOrder struct {
	Number    int
	Ext, Name string
	ID        int64
}

// CompareFrameOrder orders a set: frame number, then RAW before its JPG, then
// the name without a clash suffix.
func CompareFrameOrder(a, b FrameOrder) int {
	rank := func(f FrameOrder) int {
		if mediatype.IsRaw(f.Ext) {
			return 0
		}
		return 1
	}
	return cmp.Or(
		cmp.Compare(a.Number, b.Number),
		cmp.Compare(rank(a), rank(b)),
		cmp.Compare(len(a.Name), len(b.Name)),
		cmp.Compare(a.Name, b.Name),
		cmp.Compare(a.ID, b.ID),
	)
}

func compareFrames(a, b frame) int {
	order := func(f frame) FrameOrder {
		return FrameOrder{Number: f.info.Number, Ext: f.node.FileExt, Name: f.node.FileName, ID: f.node.ID}
	}
	return CompareFrameOrder(order(a), order(b))
}

type frameWrite struct {
	source, target int64
	evidence       string
	isNew          bool
	// flat marks a fallback edge, which is proposed rather than accepted.
	flat bool
	// repropose is the id of a retired folder-rule row the fallback takes
	// over, or 0.
	repropose int64
}

type framePlan struct {
	retire []sqlcgen.MediaEdge
	write  []frameWrite
	// elsewhere holds the other end of a retired edge that left the
	// directory, whose own set may now need a new first frame.
	elsewhere []int64
}

func (p framePlan) empty() bool { return len(p.retire) == 0 && len(p.write) == 0 }

func frameInfoForNode(ctx context.Context, lookup Lookup, n Node, rootCache map[int64]string) (naming.FrameInfo, bool) {
	if mediatype.FrameFileKind(n.FileName) == "" {
		return naming.FrameInfo{}, false
	}
	dir := filepath.Dir(n.FilePath)
	if info, ok := naming.FrameSetMember(filepath.Base(dir), n.FileName); ok {
		return info, true
	}
	rootPath := ""
	if n.StorageLocationID != 0 {
		if cached, ok := rootCache[n.StorageLocationID]; ok {
			rootPath = cached
		} else if sr, ok := lookup.(storageRootReader); ok {
			rootPath = storageLocationRoot(ctx, sr, n.StorageLocationID)
			rootCache[n.StorageLocationID] = rootPath
		}
	}
	return frameInfoInLocation(rootPath, n.FilePath, n.FileName)
}

func idList(ids []int64) (string, error) {
	b, err := json.Marshal(ids)
	return string(b), err
}

// isFrameCandidate reports whether the node can belong to a set, by the folder
// rule or by the fallback.
func isFrameCandidate(ctx context.Context, r storageRootReader, locationID int64, filePath, fileName string) bool {
	if mediatype.FrameFileKind(fileName) == "" {
		return false
	}
	dir := filepath.Dir(filePath)
	if _, ok := naming.FrameSetMember(filepath.Base(dir), fileName); ok {
		return true
	}
	rootPath := storageLocationRoot(ctx, r, locationID)
	relDir := locationRelDir(rootPath, dir)
	if _, ok := naming.FrameSetMember(relDir, fileName); ok {
		return true
	}
	_, _, ok := naming.FlatFrame(fileName)
	return ok && !naming.IsFrameSetFolder(relDir)
}

// planFrameSets compares the FRAME_OF edges around one directory with the
// sets its files form now. anchor is the node that caused the look.
func planFrameSets(ctx context.Context, r frameReader, at frameDir, anchor int64) (framePlan, error) {
	var plan framePlan
	prefix := strings.TrimSuffix(at.dir, "/")
	nodes, err := r.ListFrameDirNodes(ctx, sqlcgen.ListFrameDirNodesParams{
		StorageLocationID: at.location, PathFrom: prefix + "/", PathTo: prefix + "0",
	})
	if err != nil {
		return plan, fmt.Errorf("list frame directory: %w", err)
	}
	rootPath := storageLocationRoot(ctx, r, at.location)
	relDir := locationRelDir(rootPath, at.dir)
	inDir := map[int64]bool{anchor: true}
	frames := map[int64]frame{}
	for _, n := range nodes {
		if filepath.Dir(n.FilePath) != at.dir {
			continue
		}
		inDir[n.ID] = true
		if n.SupersededBy.Valid || n.LifecycleState == "ARCHIVED" {
			continue
		}
		if info, ok := frameInfoInLocation(rootPath, n.FilePath, n.FileName); ok {
			frames[n.ID] = frame{node: n, info: info}
		}
	}

	ids, err := idList(slices.Sorted(maps.Keys(inDir)))
	if err != nil {
		return plan, err
	}
	edges, err := r.ListFrameEdges(ctx, ids)
	if err != nil {
		return plan, fmt.Errorf("list frame edges: %w", err)
	}

	sameSet := func(e sqlcgen.MediaEdge) (string, bool) {
		s, sok := frames[e.SourceNodeID]
		t, tok := frames[e.TargetNodeID]
		return t.info.Kind, sok && tok && s.info.Kind == t.info.Kind
	}
	// Human decisions. A rejected frame stays out of its set whatever became
	// of the frame it was rejected under. A confirmed one is already placed, so
	// it is not elected first; confirmedUnder holds its sources in this set.
	rejected := rejectedFrames(nodes, edges)
	confirmedUnder := map[int64][]int64{}
	for _, e := range edges {
		if _, ok := sameSet(e); ok && e.ReviewState == "CONFIRMED" && e.IsActive == 1 {
			confirmedUnder[e.TargetNodeID] = append(confirmedUnder[e.TargetNodeID], e.SourceNodeID)
		}
	}

	auto := func(e sqlcgen.MediaEdge) bool {
		return e.IsActive == 1 && e.Resolver == frameSetResolver &&
			(e.ReviewState == "AUTO_ACCEPTED" || e.ReviewState == "NEEDS_REVIEW")
	}

	type key struct{ source, target int64 }
	wanted := map[key]bool{}
	existing := map[key]sqlcgen.MediaEdge{}
	for _, e := range edges {
		existing[key{e.SourceNodeID, e.TargetNodeID}] = e
	}
	// Kinds with no frame to elect keep their edges: a trashed or missing set
	// stays grouped until a live frame shows up.
	elected := map[string]bool{}

	kinds := map[string]bool{}
	for _, f := range frames {
		kinds[f.info.Kind] = true
	}
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		var eligible []frame
		for _, f := range frames {
			if f.info.Kind == kind && f.live() && !rejected[f.node.ID] && confirmedUnder[f.node.ID] == nil {
				eligible = append(eligible, f)
			}
		}
		if len(eligible) == 0 {
			continue
		}
		elected[kind] = true
		first := slices.MinFunc(eligible, compareFrames)

		targets := map[int64]bool{}
		for _, f := range eligible {
			targets[f.node.ID] = true
		}
		// A frame confirmed under a former first frame also joins the new one,
		// so that it follows the set through trash and restore.
		for id := range confirmedUnder {
			if frames[id].info.Kind == kind && !rejected[id] {
				targets[id] = true
			}
		}
		// A MISSING or TRASHED frame that is grouped moves with the set.
		for _, e := range edges {
			if k, ok := sameSet(e); !ok || k != kind || !auto(e) {
				continue
			}
			if t := frames[e.TargetNodeID]; !t.live() && !rejected[t.node.ID] {
				targets[t.node.ID] = true
			}
		}
		delete(targets, first.node.ID)
		if len(targets) == 0 {
			continue
		}

		members := 1 + len(targets)
		for _, target := range slices.Sorted(maps.Keys(targets)) {
			k := key{first.node.ID, target}
			wanted[k] = true
			// Stored under the resolver's name, as mergeCandidates does.
			evidence, err := json.Marshal(map[string]any{frameSetResolver: map[string]any{
				"kind": kind, "folder": frames[target].info.Folder, "frames": members,
			}})
			if err != nil {
				return plan, fmt.Errorf("marshal frame evidence: %w", err)
			}
			old, ok := existing[k]
			if ok && (old.ReviewState == "CONFIRMED" || old.ReviewState == "REJECTED") {
				continue
			}
			if ok && auto(old) && old.ReviewState == "AUTO_ACCEPTED" && old.EvidenceJson == string(evidence) {
				continue
			}
			plan.write = append(plan.write, frameWrite{
				source: k.source, target: k.target, evidence: string(evidence),
				isNew: !ok || old.IsActive == 0,
			})
		}
	}

	for _, e := range edges {
		if !auto(e) || wanted[key{e.SourceNodeID, e.TargetNodeID}] {
			continue
		}
		if kind, ok := sameSet(e); ok && !elected[kind] {
			continue
		}
		plan.retire = append(plan.retire, e)
		for _, id := range []int64{e.SourceNodeID, e.TargetNodeID} {
			if !inDir[id] {
				plan.elsewhere = append(plan.elsewhere, id)
			}
		}
	}
	planFlatFrames(&plan, at, relDir, nodes, edges, rejected, inDir)
	return plan, nil
}

type flatFrame struct {
	frame
	captured int64
}

func compareFlatFrames(a, b flatFrame) int {
	return cmp.Or(cmp.Compare(a.captured, b.captured), compareFrames(a.frame, b.frame))
}

// splitFlatChain cuts one camera's frames of one kind into sets. A set ends
// where the numbering drops back to 1 or the camera paused.
func splitFlatChain(chain []flatFrame) [][]flatFrame {
	slices.SortFunc(chain, compareFlatFrames)
	// Gaps of zero are left out of the median: a DNG and its JPG, or shots
	// within one second, would otherwise drag it to nothing.
	var gaps []int64
	for i := 1; i < len(chain); i++ {
		if gap := chain[i].captured - chain[i-1].captured; gap > 0 {
			gaps = append(gaps, gap)
		}
	}
	slices.Sort(gaps)
	var median float64
	if n := len(gaps); n > 0 {
		median = float64(gaps[(n-1)/2]+gaps[n/2]) / 2
	}

	var sets [][]flatFrame
	start := 0
	for i := 1; i < len(chain); i++ {
		prev, next := chain[i-1], chain[i]
		gap := next.captured - prev.captured
		// A later 0001 of a type the set already holds is another start, not
		// the RAW or JPG twin of its first shot.
		restarted := next.info.Number == 1 && (prev.info.Number != 1 || gap > 0 &&
			slices.ContainsFunc(chain[start:i], func(f flatFrame) bool {
				return strings.EqualFold(f.node.FileExt, next.node.FileExt)
			}))
		if restarted || gap > flatFrameMaxGap ||
			(median > 0 && float64(gap) > flatFrameGapFactor*median) {
			sets = append(sets, chain[start:i])
			start = i
		}
	}
	if len(chain) > 0 {
		sets = append(sets, chain[start:])
	}
	return sets
}

// flatFrameSets returns the sets the directory's loose frames form. A set
// folder has none: the folder rule owns it.
func flatFrameSets(at frameDir, relDir string, nodes []sqlcgen.ListFrameDirNodesRow) [][]flatFrame {
	if naming.IsFrameSetFolder(relDir) {
		return nil
	}
	type chainKey struct{ kind, serial, model string }
	chains := map[chainKey][]flatFrame{}
	for _, n := range nodes {
		if filepath.Dir(n.FilePath) != at.dir || n.SupersededBy.Valid || n.LifecycleState == "ARCHIVED" {
			continue
		}
		kind, number, ok := naming.FlatFrame(n.FileName)
		if !ok || !n.CapturedAtCorrectedUnix.Valid {
			continue
		}
		key := chainKey{kind: kind, serial: n.CameraSerial.String}
		if key.serial == "" {
			key.model = n.CameraModel.String
		}
		if key.serial == "" && key.model == "" {
			continue
		}
		chains[key] = append(chains[key], flatFrame{
			frame:    frame{node: n, info: naming.FrameInfo{Kind: kind, Number: number}},
			captured: n.CapturedAtCorrectedUnix.Int64,
		})
	}

	keys := slices.SortedFunc(maps.Keys(chains), func(a, b chainKey) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.serial, b.serial), cmp.Compare(a.model, b.model))
	})
	var sets [][]flatFrame
	for _, key := range keys {
		for _, set := range splitFlatChain(chains[key]) {
			// A DNG and its JPG are one shot.
			shots := map[int]bool{}
			for _, f := range set {
				shots[f.info.Number] = true
			}
			if len(shots) >= flatFrameMinShots {
				sets = append(sets, set)
			}
		}
	}
	return sets
}

// planFlatFrames adds the fallback's changes to plan, which already holds the
// folder rule's. It only ever retires its own unreviewed edges, and writes its
// own or takes over an unreviewed folder-rule edge that is retired: the frames
// left their set folder, and would otherwise stay ungrouped.
func planFlatFrames(plan *framePlan, at frameDir, relDir string, nodes []sqlcgen.ListFrameDirNodesRow,
	edges []sqlcgen.MediaEdge, rejected, inDir map[int64]bool,
) {
	auto := func(e sqlcgen.MediaEdge) bool {
		return e.IsActive == 1 && e.Resolver == flatFrameResolver &&
			(e.ReviewState == "AUTO_ACCEPTED" || e.ReviewState == "NEEDS_REVIEW")
	}
	type key struct{ source, target int64 }
	existing := map[key]sqlcgen.MediaEdge{}
	confirmedUnder := map[int64][]int64{}
	for _, e := range edges {
		existing[key{e.SourceNodeID, e.TargetNodeID}] = e
		if e.ReviewState == "CONFIRMED" && e.IsActive == 1 {
			confirmedUnder[e.TargetNodeID] = append(confirmedUnder[e.TargetNodeID], e.SourceNodeID)
		}
	}

	// Folder-rule rows this same plan retires, before it writes.
	retiring := map[int64]bool{}
	for _, e := range plan.retire {
		retiring[e.ID] = true
	}

	wanted := map[key]bool{}
	setOf := map[int64]int{} // 0 means "in no set"
	// Sets with no frame to elect keep their edges, as in the folder rule.
	unelected := map[int]bool{}
	for i, set := range flatFrameSets(at, relDir, nodes) {
		id := i + 1
		var eligible []flatFrame
		live := map[int64]bool{}
		for _, f := range set {
			setOf[f.node.ID] = id
			live[f.node.ID] = f.live()
			// A frame a person placed is never elected first.
			if f.live() && !rejected[f.node.ID] && confirmedUnder[f.node.ID] == nil {
				eligible = append(eligible, f)
			}
		}
		if len(eligible) == 0 {
			unelected[id] = true
			continue
		}
		first := slices.MinFunc(eligible, compareFlatFrames)

		targets := map[int64]bool{}
		for _, f := range eligible {
			targets[f.node.ID] = true
		}
		for _, f := range set {
			// Confirmed under a former first frame: join the new one too.
			inSet := func(source int64) bool { return setOf[source] == id }
			if !rejected[f.node.ID] && slices.ContainsFunc(confirmedUnder[f.node.ID], inSet) {
				targets[f.node.ID] = true
			}
		}
		// A MISSING or TRASHED frame that is grouped moves with the set.
		for _, e := range edges {
			if auto(e) && setOf[e.SourceNodeID] == id && setOf[e.TargetNodeID] == id &&
				!live[e.TargetNodeID] && !rejected[e.TargetNodeID] {
				targets[e.TargetNodeID] = true
			}
		}
		delete(targets, first.node.ID)

		for _, target := range slices.Sorted(maps.Keys(targets)) {
			k := key{first.node.ID, target}
			wanted[k] = true
			// A string and an int always marshal.
			evidence, _ := json.Marshal(map[string]any{flatFrameResolver: map[string]any{
				"kind": first.info.Kind, "frames": 1 + len(targets),
			}})
			old, ok := existing[k]
			// Only the fallback's own unreviewed rows and the folder rule's
			// retired ones are rewritten.
			if ok && (old.ReviewState == "CONFIRMED" || old.ReviewState == "REJECTED") {
				continue
			}
			var repropose int64
			if ok && old.Resolver == frameSetResolver && (old.IsActive == 0 || retiring[old.ID]) {
				repropose = old.ID
			} else if ok && old.Resolver != flatFrameResolver {
				continue
			}
			if ok && auto(old) && old.EvidenceJson == string(evidence) {
				continue
			}
			plan.write = append(plan.write, frameWrite{
				source: k.source, target: k.target, evidence: string(evidence),
				isNew: !ok || old.IsActive == 0 || repropose != 0, flat: true,
				repropose: repropose,
			})
		}
	}

	for _, e := range edges {
		if !auto(e) || wanted[key{e.SourceNodeID, e.TargetNodeID}] {
			continue
		}
		if set := setOf[e.SourceNodeID]; unelected[set] && setOf[e.TargetNodeID] == set {
			continue
		}
		plan.retire = append(plan.retire, e)
		for _, id := range []int64{e.SourceNodeID, e.TargetNodeID} {
			if !inDir[id] {
				plan.elsewhere = append(plan.elsewhere, id)
			}
		}
	}
}

// rejectedFrames returns the nodes a person has rejected from a set: the
// targets of REJECTED edges and every later version of those files.
func rejectedFrames(nodes []sqlcgen.ListFrameDirNodesRow, edges []sqlcgen.MediaEdge) map[int64]bool {
	rejected := map[int64]bool{}
	for _, e := range edges {
		if e.ReviewState == "REJECTED" {
			rejected[e.TargetNodeID] = true
		}
	}
	successor := map[int64]int64{}
	for _, n := range nodes {
		if n.SupersededBy.Valid {
			successor[n.ID] = n.SupersededBy.Int64
		}
	}
	for _, id := range slices.Sorted(maps.Keys(rejected)) {
		for next, ok := successor[id]; ok && !rejected[next]; next, ok = successor[next] {
			rejected[next] = true
		}
	}
	return rejected
}

// applyFrameSetsTx plans and writes one directory's frame edges inside the
// caller's writer transaction.
func (e *Engine) applyFrameSetsTx(ctx context.Context, q *sqlcgen.Queries, at frameDir, anchor int64) (committed []sqlcgen.MediaEdge, created int, elsewhere []int64, err error) {
	plan, err := planFrameSets(ctx, q, at, anchor)
	if err != nil {
		return nil, 0, nil, err
	}
	touched := map[int64]bool{}
	// Retire first, so the old first frame cannot close a cycle with the new.
	for _, edge := range plan.retire {
		if err := q.DeactivateFrameEdge(ctx, edge.ID); err != nil {
			return nil, 0, nil, fmt.Errorf("retire frame edge %d: %w", edge.ID, err)
		}
		touched[edge.TargetNodeID] = true
		if err := dirty.MarkTx(ctx, q, edge.SourceNodeID, edge.TargetNodeID); err != nil {
			return nil, 0, nil, err
		}
	}
	for _, w := range plan.write {
		cycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{ChildNodeID: w.target, ParentNodeID: w.source})
		if err != nil {
			return nil, 0, nil, fmt.Errorf("cycle check %d->%d: %w", w.source, w.target, err)
		}
		if cycle {
			e.log.Warn("graph: frame edge would close a cycle, skipping", "parent", w.source, "child", w.target)
			continue
		}
		// Unlike other resolver edges this one is not held back by an existing
		// FINAL_EXPORT on the pair: the first frame's DNG and JPG share a stem,
		// and the JPG still has to fold under the set.
		params := sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID: w.source, TargetNodeID: w.target, RelationshipType: frameOfRel,
			Confidence: 1.0, Tier: 1, Resolver: frameSetResolver,
			EvidenceJson: w.evidence, ReviewState: "AUTO_ACCEPTED",
		}
		if w.flat {
			params.Confidence, params.Tier = flatFrameConfidence, flatFrameTier
			params.Resolver, params.ReviewState = flatFrameResolver, "NEEDS_REVIEW"
		}
		prior, priorErr := q.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID: w.source, TargetNodeID: w.target, RelationshipType: frameOfRel,
		})
		if priorErr != nil && !errors.Is(priorErr, sql.ErrNoRows) {
			return nil, 0, nil, fmt.Errorf("get frame edge %d->%d: %w", w.source, w.target, priorErr)
		}
		var edge sqlcgen.MediaEdge
		if w.repropose != 0 {
			edge, err = q.ReproposeRetiredFrameEdge(ctx, sqlcgen.ReproposeRetiredFrameEdgeParams{
				ID: w.repropose, Confidence: params.Confidence, Tier: params.Tier,
				Resolver: params.Resolver, EvidenceJson: params.EvidenceJson,
			})
		} else {
			edge, err = q.UpsertMediaEdge(ctx, params)
		}
		if err != nil {
			return nil, 0, nil, fmt.Errorf("upsert frame edge %d->%d: %w", w.source, w.target, err)
		}
		committed = append(committed, edge)
		if priorErr != nil || edge.ReviewState != prior.ReviewState || edge.IsActive != prior.IsActive {
			if err := dirty.MarkTx(ctx, q, w.source, w.target); err != nil {
				return nil, 0, nil, err
			}
		}
		if w.isNew {
			created++
			touched[w.target] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(touched)) {
		if err := RecomputeStatusFromPersistedEdges(ctx, q, id); err != nil {
			return nil, 0, nil, fmt.Errorf("update graph_status: %w", err)
		}
	}
	return committed, created, plan.elsewhere, nil
}

// reconcileFrameSets brings the frame edges around child's directory up to
// date, and those of any directory a retired edge led to.
func (e *Engine) reconcileFrameSets(ctx context.Context, childID int64) ([]sqlcgen.MediaEdge, int, error) {
	var committed []sqlcgen.MediaEdge
	var created int
	seen := map[frameDir]bool{}
	for queue := []int64{childID}; len(queue) > 0; queue = queue[1:] {
		node, err := e.db.Reader.GetMediaNodeByID(ctx, queue[0])
		if err != nil {
			return nil, 0, fmt.Errorf("get frame node: %w", err)
		}
		at := frameDir{location: node.StorageLocationID, dir: filepath.Dir(node.FilePath)}
		if seen[at] {
			continue
		}
		// Most nodes are not frames and never were: don't list their directory.
		if !isFrameCandidate(ctx, e.db.Reader, node.StorageLocationID, node.FilePath, node.FileName) {
			ids, err := idList([]int64{node.ID})
			if err != nil {
				return nil, 0, err
			}
			edges, err := e.db.Reader.ListFrameEdges(ctx, ids)
			if err != nil {
				return nil, 0, fmt.Errorf("list frame edges: %w", err)
			}
			if len(edges) == 0 {
				continue
			}
		}
		seen[at] = true
		// A dry run first: a full scan visits every frame of a settled set,
		// which must not take the writer each time.
		plan, err := planFrameSets(ctx, e.db.Reader, at, node.ID)
		if err != nil {
			return nil, 0, err
		}
		if plan.empty() {
			continue
		}
		err = e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			edges, n, elsewhere, err := e.applyFrameSetsTx(ctx, q, at, node.ID)
			committed = append(committed, edges...)
			created += n
			queue = append(queue, elsewhere...)
			return err
		})
		if err != nil {
			return nil, 0, err
		}
	}
	return committed, created, nil
}
