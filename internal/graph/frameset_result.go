package graph

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

const (
	frameSetResultResolver = "frame_set_result"
	finalExportRel         = "FINAL_EXPORT"

	// resultWindowSec is how long after a set's last frame the camera's
	// rendered result may be captured.
	resultWindowSec = 10 * 60
)

// djiCounterRe captures the counter of a DJI camera file name.
var djiCounterRe = regexp.MustCompile(`(?i)^DJI_[0-9]{14}_([0-9]{4})_D\.[A-Za-z0-9]+$`)

// FrameSetResultResolver links a frame set's first frame to the video or
// stitched still the camera rendered from it, with a FINAL_EXPORT edge.
//
// It proposes no candidates: one set has at most one result, so choosing it
// means retiring an earlier choice, and the set only exists once
// FrameSetResolver has written it. Engine runs reconcileFrameSetResults
// instead.
type FrameSetResultResolver struct{}

func (FrameSetResultResolver) Name() string { return frameSetResultResolver }
func (FrameSetResultResolver) Tier() int    { return 3 }

func (FrameSetResultResolver) Resolve(context.Context, Node, Lookup) ([]Candidate, error) {
	return nil, nil
}

type resultReader interface {
	GetMediaNodeByID(ctx context.Context, id int64) (sqlcgen.MediaNode, error)
	GetStorageLocationByID(ctx context.Context, id int64) (sqlcgen.StorageLocation, error)
	ListFrameEdges(ctx context.Context, nodeIds string) ([]sqlcgen.MediaEdge, error)
	ListFrameDirNodes(ctx context.Context, arg sqlcgen.ListFrameDirNodesParams) ([]sqlcgen.ListFrameDirNodesRow, error)
	ListEdgesTouchingNodes(ctx context.Context, nodeIds string) ([]sqlcgen.MediaEdge, error)
	LastCaptureUnix(ctx context.Context, nodeIds string) (int64, error)
	ListTier3Candidates(ctx context.Context, arg sqlcgen.ListTier3CandidatesParams) ([]sqlcgen.MediaNode, error)
}

type resultPlan struct {
	retire []sqlcgen.MediaEdge
	write  []Candidate
}

func (p resultPlan) empty() bool { return len(p.retire) == 0 && len(p.write) == 0 }

// resultCandidateFile reports whether a file of this name can be a camera's
// rendered result: a video or still that is neither a frame nor a proxy.
func resultCandidateFile(fileName, ext string) bool {
	return (mediatype.IsVideo(ext) || mediatype.IsImage(ext)) &&
		!isProxyExt(ext) && !strings.Contains(strings.ToLower(fileName), "_proxy") &&
		!naming.IsFrameName(fileName)
}

// sameSetCamera reports whether candidate was taken by the camera of first:
// the same serial, or the same model when either has no serial.
func sameSetCamera(first, candidate sqlcgen.MediaNode) bool {
	if first.CameraSerial.String != "" && candidate.CameraSerial.String != "" {
		return first.CameraSerial.String == candidate.CameraSerial.String
	}
	return first.CameraModel.String != "" && first.CameraModel.String == candidate.CameraModel.String
}

type scoredResult struct {
	Candidate
	gap float64
}

// planFrameSetResult picks the one result of the set under firstID and
// compares it with the FINAL_EXPORT edges the set already has.
func planFrameSetResult(ctx context.Context, r resultReader, firstID int64) (resultPlan, error) {
	var plan resultPlan
	first, err := r.GetMediaNodeByID(ctx, firstID)
	if err != nil {
		return plan, fmt.Errorf("get first frame: %w", err)
	}
	rootPath := storageLocationRoot(ctx, r, first.StorageLocationID)
	info, ok := frameInfoInLocation(rootPath, first.FilePath, first.FileName)
	if !ok || first.SupersededBy.Valid || !first.CapturedAtCorrectedUnix.Valid {
		return plan, nil
	}

	members, headID, err := setMembers(ctx, r, firstID)
	if err != nil {
		return plan, err
	}
	if headID != firstID || len(members) == 1 {
		return plan, nil
	}
	ids, err := idList(slices.Sorted(maps.Keys(members)))
	if err != nil {
		return plan, err
	}
	// Decisions and earlier links are read from every frame file of the set's
	// directory: a former first frame that has gone missing or been replaced
	// by a new version is no longer a member, and its edges still count.
	frames, err := setFrameIDs(ctx, r, first, info.Kind)
	if err != nil {
		return plan, err
	}
	for id := range members {
		frames[id] = true
	}
	frameIDs, err := idList(slices.Sorted(maps.Keys(frames)))
	if err != nil {
		return plan, err
	}
	edges, err := r.ListEdgesTouchingNodes(ctx, frameIDs)
	if err != nil {
		return plan, fmt.Errorf("list set edges: %w", err)
	}

	// Human decisions. A confirmed result settles the set; a rejected pair is
	// not proposed again, nor is a later version of the rejected file.
	settled := false
	rejectedPaths := map[string]bool{}
	var mine []sqlcgen.MediaEdge
	for _, e := range edges {
		other := e.TargetNodeID
		if frames[other] {
			other = e.SourceNodeID
		}
		if frames[other] {
			continue
		}
		switch {
		case e.ReviewState == "REJECTED":
			n, err := r.GetMediaNodeByID(ctx, other)
			if err != nil {
				return plan, fmt.Errorf("get rejected node: %w", err)
			}
			rejectedPaths[n.FilePath] = true
		case e.ReviewState == "CONFIRMED" && e.IsActive == 1 && e.RelationshipType == finalExportRel && frames[e.SourceNodeID]:
			n, err := r.GetMediaNodeByID(ctx, other)
			if err != nil {
				return plan, fmt.Errorf("get confirmed result: %w", err)
			}
			settled = settled || resultOfKind(info.Kind, n.FileExt)
		case e.Resolver == frameSetResultResolver && e.IsActive == 1 && e.ReviewState != "CONFIRMED" && frames[e.SourceNodeID]:
			mine = append(mine, e)
		}
	}
	if settled {
		plan.retire = mine
		return plan, nil
	}

	lastUnix, err := r.LastCaptureUnix(ctx, ids)
	if err != nil {
		return plan, fmt.Errorf("get last capture time: %w", err)
	}
	nodes, err := r.ListTier3Candidates(ctx, sqlcgen.ListTier3CandidatesParams{
		Serial:    sql.NullString{String: first.CameraSerial.String, Valid: first.CameraSerial.String != ""},
		Model:     sql.NullString{String: first.CameraModel.String, Valid: first.CameraModel.String != ""},
		FromUnix:  first.CapturedAtCorrectedUnix,
		ToUnix:    sql.NullInt64{Int64: lastUnix + resultWindowSec, Valid: true},
		ExcludeID: firstID,
	})
	if err != nil {
		return plan, fmt.Errorf("list result candidates: %w", err)
	}

	var found []scoredResult
	for _, n := range nodes {
		if n.SupersededBy.Valid || rejectedPaths[n.FilePath] ||
			!resultOfKind(info.Kind, n.FileExt) || !resultCandidateFile(n.FileName, n.FileExt) ||
			!sameSetCamera(first, n) {
			continue
		}
		found = append(found, scoreResult(first, info, lastUnix, n))
	}
	if len(found) == 0 {
		return plan, nil
	}
	best := slices.MinFunc(found, func(a, b scoredResult) int {
		return cmp.Or(
			cmp.Compare(b.Confidence, a.Confidence),
			cmp.Compare(a.gap, b.gap),
			cmp.Compare(a.ChildID, b.ChildID),
		)
	})

	write := true
	for _, e := range mine {
		if e.SourceNodeID != firstID || e.TargetNodeID != best.ChildID {
			plan.retire = append(plan.retire, e)
		}
	}
	// Leave an edge that already says as much: a rescan must not take the
	// writer for it.
	for _, e := range edges {
		if e.SourceNodeID != firstID || e.TargetNodeID != best.ChildID || e.RelationshipType != finalExportRel {
			continue
		}
		evidence, err := json.Marshal(map[string]any{frameSetResultResolver: best.Evidence})
		if err != nil {
			return plan, fmt.Errorf("marshal result evidence: %w", err)
		}
		write = e.ReviewState != "CONFIRMED" && (e.IsActive == 0 || e.Confidence < best.Confidence ||
			(e.Confidence == best.Confidence && e.EvidenceJson != string(evidence)))
	}
	if write {
		c := best.Candidate
		// Wrapped under the resolver's name, as mergeCandidates does.
		c.Evidence = map[string]any{frameSetResultResolver: c.Evidence}
		plan.write = []Candidate{c}
	}
	return plan, nil
}

// setFrameIDs returns every frame of kind in first's directory, whatever its
// lifecycle state.
func setFrameIDs(ctx context.Context, r resultReader, first sqlcgen.MediaNode, kind string) (map[int64]bool, error) {
	dir := filepath.Dir(first.FilePath)
	prefix := strings.TrimSuffix(dir, "/")
	nodes, err := r.ListFrameDirNodes(ctx, sqlcgen.ListFrameDirNodesParams{
		StorageLocationID: first.StorageLocationID, PathFrom: prefix + "/", PathTo: prefix + "0",
	})
	if err != nil {
		return nil, fmt.Errorf("list frame directory: %w", err)
	}
	rootPath := storageLocationRoot(ctx, r, first.StorageLocationID)
	frames := map[int64]bool{}
	for _, n := range nodes {
		info, ok := frameInfoInLocation(rootPath, n.FilePath, n.FileName)
		if ok && info.Kind == kind && filepath.Dir(n.FilePath) == dir {
			frames[n.ID] = true
		}
	}
	return frames, nil
}

// setMembers loads the active, non-REJECTED FRAME_OF edges touching nodeID.
// If nodeID is a FRAME_OF target, headID is its source node and members is nil;
// otherwise headID is nodeID and members contains nodeID and its outgoing targets.
func setMembers(ctx context.Context, r resultReader, nodeID int64) (members map[int64]bool, headID int64, err error) {
	ids, err := idList([]int64{nodeID})
	if err != nil {
		return nil, 0, err
	}
	frameEdges, err := r.ListFrameEdges(ctx, ids)
	if err != nil {
		return nil, 0, fmt.Errorf("list frame edges: %w", err)
	}
	members = map[int64]bool{nodeID: true}
	for _, e := range frameEdges {
		if e.IsActive != 1 || e.ReviewState == "REJECTED" {
			continue
		}
		// A frame folded under another one heads no set of its own.
		if e.TargetNodeID == nodeID {
			return nil, e.SourceNodeID, nil
		}
		members[e.TargetNodeID] = true
	}
	return members, nodeID, nil
}

// expandSetMembers adds transitive active non-REJECTED FRAME_OF targets under
// headID to members so multi-hop chains are included in the set's capture window.
func expandSetMembers(ctx context.Context, r resultReader, headID int64, members map[int64]bool) error {
	var frontier []int64
	for id := range members {
		if id != headID {
			frontier = append(frontier, id)
		}
	}
	for len(frontier) > 0 {
		slices.Sort(frontier)
		ids, err := idList(frontier)
		if err != nil {
			return err
		}
		edges, err := r.ListFrameEdges(ctx, ids)
		if err != nil {
			return fmt.Errorf("list frame edges: %w", err)
		}
		var next []int64
		for _, e := range edges {
			if e.IsActive != 1 || e.ReviewState == "REJECTED" {
				continue
			}
			if members[e.SourceNodeID] && !members[e.TargetNodeID] {
				members[e.TargetNodeID] = true
				next = append(next, e.TargetNodeID)
			}
		}
		frontier = next
	}
	return nil
}

// IsFrameSetResult reports whether target matches FrameSetResultResolver's
// rules for a camera-rendered result of the frame set containing frame: frame
// belongs to a set led by an unsuperseded first frame (frame itself, or the
// head reached by following active non-REJECTED FRAME_OF edges when the set's
// head moved after another resolver linked target), and target is an
// unsuperseded video (timelapse) or non-frame still (panorama) from the same
// camera captured between the head and 10 minutes after the set's last frame.
func IsFrameSetResult(ctx context.Context, q *sqlcgen.Queries, frame, target sqlcgen.MediaNode) (bool, error) {
	if _, ok := frameInfoInLocation(storageLocationRoot(ctx, q, frame.StorageLocationID), frame.FilePath, frame.FileName); !ok ||
		target.SupersededBy.Valid || !target.CapturedAtCorrectedUnix.Valid {
		return false, nil
	}
	head := frame
	seen := map[int64]bool{head.ID: true}
	var members map[int64]bool
	for {
		var headID int64
		var err error
		members, headID, err = setMembers(ctx, q, head.ID)
		if err != nil {
			return false, err
		}
		if headID == head.ID {
			break
		}
		if seen[headID] {
			return false, nil
		}
		seen[headID] = true
		head, err = q.GetMediaNodeByID(ctx, headID)
		if err != nil {
			return false, fmt.Errorf("get frame set head: %w", err)
		}
	}
	if err := expandSetMembers(ctx, q, head.ID, members); err != nil {
		return false, err
	}
	info, ok := frameInfoInLocation(storageLocationRoot(ctx, q, head.StorageLocationID), head.FilePath, head.FileName)
	if !ok || head.SupersededBy.Valid || !head.CapturedAtCorrectedUnix.Valid || len(members) == 1 || !members[frame.ID] {
		return false, nil
	}
	if !resultOfKind(info.Kind, target.FileExt) ||
		!resultCandidateFile(target.FileName, target.FileExt) ||
		!sameSetCamera(head, target) ||
		target.CapturedAtCorrectedUnix.Int64 < head.CapturedAtCorrectedUnix.Int64 {
		return false, nil
	}
	ids, err := idList(slices.Sorted(maps.Keys(members)))
	if err != nil {
		return false, err
	}
	lastUnix, err := q.LastCaptureUnix(ctx, ids)
	if err != nil {
		return false, fmt.Errorf("get last capture time: %w", err)
	}
	return target.CapturedAtCorrectedUnix.Int64 <= lastUnix+resultWindowSec, nil
}

// resultOfKind reports whether ext is the medium a set of kind renders to.
func resultOfKind(kind, ext string) bool {
	if kind == "panorama" {
		return mediatype.IsImage(ext)
	}
	return mediatype.IsVideo(ext)
}

func scoreResult(first sqlcgen.MediaNode, info naming.FrameInfo, lastUnix int64, n sqlcgen.MediaNode) scoredResult {
	delta := n.CapturedAtCorrectedUnix.Int64 - lastUnix
	confidence := 0.70
	evidence := map[string]any{"set_folder": info.Folder, "capture_delta_seconds": delta}
	if n.CameraSerial.String != "" && n.CameraSerial.String == first.CameraSerial.String {
		evidence["camera_serial"] = n.CameraSerial.String
	} else {
		evidence["camera_model"] = n.CameraModel.String
	}
	// A guess about DJI's numbering: the second number of the set's folder is
	// the counter of the rendered file. Without it the set still links, for
	// review.
	_, folderCounter, _ := strings.Cut(info.Folder, "_")
	if m := djiCounterRe.FindStringSubmatch(filepath.Base(n.FileName)); m != nil && m[1] == folderCounter {
		confidence += 0.20
		evidence["counter_match"] = m[1]
	}
	if delta >= 0 && delta <= 60 {
		confidence += 0.05
	}
	return scoredResult{
		Candidate: Candidate{
			ParentID:   first.ID,
			ChildID:    n.ID,
			Rel:        finalExportRel,
			Confidence: math.Round(confidence*100) / 100,
			Tier:       3,
			Resolver:   frameSetResultResolver,
			Evidence:   evidence,
		},
		gap: math.Abs(float64(delta)),
	}
}

// affectedFrameSets returns the first frames of the sets whose result the
// ingest of childID may change. frameEdges are the edges this pass committed.
func (e *Engine) affectedFrameSets(ctx context.Context, childID int64, committed []sqlcgen.MediaEdge) ([]int64, error) {
	firsts := map[int64]bool{}
	// A set that was just formed or has grown.
	for _, edge := range committed {
		if edge.RelationshipType == frameOfRel && edge.ReviewState != "REJECTED" {
			firsts[edge.SourceNodeID] = true
		}
	}
	child, err := e.db.Reader.GetMediaNodeByID(ctx, childID)
	if err != nil {
		return nil, fmt.Errorf("get node: %w", err)
	}
	switch {
	case naming.IsFrameName(child.FileName):
		// A rescanned first frame. The other frames of a settled set leave
		// its result alone, so that a scan looks at each set once.
		ids, err := idList([]int64{childID})
		if err != nil {
			return nil, err
		}
		edges, err := e.db.Reader.ListFrameEdges(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("list frame edges: %w", err)
		}
		for _, edge := range edges {
			if edge.SourceNodeID == childID && edge.IsActive == 1 {
				firsts[childID] = true
			}
		}
	case resultCandidateFile(child.FileName, child.FileExt) && child.CapturedAtCorrectedUnix.Valid:
		at := child.CapturedAtCorrectedUnix.Int64
		sources, err := e.db.Reader.ListFrameSetSourcesInWindow(ctx, sqlcgen.ListFrameSetSourcesInWindowParams{
			FromUnix: sql.NullInt64{Int64: at - resultWindowSec, Valid: true},
			ToUnix:   sql.NullInt64{Int64: at + resultWindowSec, Valid: true},
		})
		if err != nil {
			return nil, fmt.Errorf("list frame sets near: %w", err)
		}
		for _, id := range sources {
			firsts[id] = true
		}
	}
	out := make([]int64, 0, len(firsts))
	for id := range firsts {
		out = append(out, id)
	}
	slices.Sort(out)
	return out, nil
}

// reconcileFrameSetResults brings the result edge of every set childID bears
// on up to date.
func (e *Engine) reconcileFrameSetResults(ctx context.Context, childID int64, frameEdges []sqlcgen.MediaEdge) ([]sqlcgen.MediaEdge, int, error) {
	firsts, err := e.affectedFrameSets(ctx, childID, frameEdges)
	if err != nil {
		return nil, 0, err
	}
	var committed []sqlcgen.MediaEdge
	var created int
	for _, firstID := range firsts {
		// A dry run first, as reconcileFrameSets does.
		plan, err := planFrameSetResult(ctx, e.db.Reader, firstID)
		if err != nil {
			return nil, 0, err
		}
		if plan.empty() {
			continue
		}
		err = e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			plan, err := planFrameSetResult(ctx, q, firstID)
			if err != nil {
				return err
			}
			for _, edge := range plan.retire {
				if err := q.DeactivateFrameSetResultEdge(ctx, edge.ID); err != nil {
					return fmt.Errorf("retire result edge %d: %w", edge.ID, err)
				}
				if err := RecomputeStatusFromPersistedEdges(ctx, q, edge.TargetNodeID); err != nil {
					return fmt.Errorf("update graph_status: %w", err)
				}
			}
			edges, n, err := e.upsertCandidates(ctx, q, plan.write)
			committed = append(committed, edges...)
			created += n
			return err
		})
		if err != nil {
			return nil, 0, err
		}
	}
	return committed, created, nil
}
