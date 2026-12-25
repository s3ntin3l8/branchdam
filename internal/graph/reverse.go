package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
)

// ReferenceCandidateCap bounds ListUnlinkedNodesByReferenceBaseName's result
// set per inserted node so a common filename (e.g. "IMG_0001.JPG") cannot
// fan out unboundedly.
const ReferenceCandidateCap = 200

// ResolveDependents looks up live UNLINKED nodes (or NEEDS_REVIEW only
// through CLIP proposals, reverseCandidate) that could resolve against
// a newly committed parent node (stored references naming parent.FileName,
// same-stem siblings, children whose OriginalDocumentID matches
// parent.DocumentID, or files from the same camera and capture time) and
// re-runs ResolveAndCommit for each.
//
// revisited (may be nil) records dependent node IDs already re-resolved in
// the caller's batch so a batch of related files does not repeat the work.
// Human-reviewed edges (CONFIRMED/REJECTED) are never touched by
// ResolveAndCommit (UpsertMediaEdge's WHERE guard).
func (e *Engine) ResolveDependents(ctx context.Context, parent Node, revisited map[int64]struct{}) (int, error) {
	if e == nil || e.db == nil {
		return 0, nil
	}

	var dependents []sqlcgen.MediaNode
	seen := make(map[int64]struct{})
	add := func(n sqlcgen.MediaNode) {
		if n.ID == parent.ID || !e.reverseCandidate(ctx, n) {
			return
		}
		if revisited != nil {
			if _, done := revisited[n.ID]; done {
				return
			}
			revisited[n.ID] = struct{}{}
		}
		if _, ok := seen[n.ID]; ok {
			return
		}
		seen[n.ID] = struct{}{}
		dependents = append(dependents, n)
	}

	if parent.FileName != "" {
		rows, err := e.db.Reader.ListUnlinkedNodesByReferenceBaseName(ctx, sqlcgen.ListUnlinkedNodesByReferenceBaseNameParams{
			RefBaseName: parent.FileName,
			Limit:       ReferenceCandidateCap,
		})
		if err != nil {
			e.log.Warn("graph: reverse reference lookup failed", "node_id", parent.ID, "file_name", parent.FileName, "err", err)
		} else {
			if len(rows) == ReferenceCandidateCap {
				e.log.Warn("graph: reverse reference lookup hit candidate cap",
					"node_id", parent.ID, "file_name", parent.FileName, "cap", ReferenceCandidateCap)
			}
			for _, r := range rows {
				add(r)
			}
		}
	}

	// A film is LINKED as soon as one clip resolves, so reverseCandidate
	// would drop it: a late clip finds it here.
	if parent.FileName != "" {
		rows, err := e.db.Reader.ListFinalsByReferenceBaseName(ctx, sqlcgen.ListFinalsByReferenceBaseNameParams{
			RefBaseName: parent.FileName,
			MaxRows:     ReferenceCandidateCap,
		})
		if err != nil {
			e.log.Warn("graph: reverse final lookup failed", "node_id", parent.ID, "err", err)
		}
		for _, r := range rows {
			n := r.MediaNode
			if _, ok := seen[n.ID]; ok || n.ID == parent.ID {
				continue
			}
			// Not recorded in revisited: every new clip of one batch has to
			// reach its film.
			seen[n.ID] = struct{}{}
			dependents = append(dependents, n)
		}
	}

	if parent.FilenameStem != "" {
		rows, err := e.db.Reader.ListLiveNodesByFilenameStem(ctx, sqlcgen.ListLiveNodesByFilenameStemParams{
			FilenameStem: sql.NullString{String: parent.FilenameStem, Valid: true},
			Limit:        FilenameStemCandidateCap,
		})
		if err != nil {
			e.log.Warn("graph: reverse stem lookup failed", "node_id", parent.ID, "stem", parent.FilenameStem, "err", err)
		} else {
			for _, r := range rows {
				add(r)
			}
		}
	}

	if parent.DocumentID != "" {
		rows, err := e.db.Reader.ListUnlinkedNodesByOriginalDocumentID(ctx, sqlcgen.ListUnlinkedNodesByOriginalDocumentIDParams{
			OriginalDocumentID: sql.NullString{String: parent.DocumentID, Valid: true},
			Limit:              DocumentIDCandidateCap,
		})
		if err != nil {
			e.log.Warn("graph: reverse original_document_id lookup failed", "node_id", parent.ID, "document_id", parent.DocumentID, "err", err)
		} else {
			for _, r := range rows {
				add(r)
			}
		}
	}

	for _, r := range e.spatialTemporalDependents(ctx, parent) {
		add(r)
	}

	created := 0
	for _, dep := range dependents {
		_, n, err := e.ResolveAndCommit(ctx, ToNode(dep))
		if err != nil {
			e.log.Warn("graph: reverse resolve failed", "dependent_id", dep.ID, "parent_id", parent.ID, "err", err)
			continue
		}
		created += n
	}
	return created, nil
}

func normalizeNodeReferences(nodeID int64, refs []projectfile.Reference) []sqlcgen.InsertNodeReferenceParams {
	type refKey struct {
		base string
		raw  string
	}
	byKey := make(map[refKey]sqlcgen.InsertNodeReferenceParams, len(refs))
	for _, r := range refs {
		if r.RawPath == "" {
			continue
		}
		base := filepath.Base(strings.ReplaceAll(r.RawPath, "\\", "/"))
		if base == "" || base == "." || base == "/" {
			continue
		}
		k := refKey{base: base, raw: r.RawPath}
		if prev, exists := byKey[k]; !exists || (prev.Role == "" && r.Role != "") {
			byKey[k] = sqlcgen.InsertNodeReferenceParams{
				NodeID:       nodeID,
				RefBaseName:  base,
				RawReference: r.RawPath,
				Role:         r.Role,
			}
		}
	}
	out := make([]sqlcgen.InsertNodeReferenceParams, 0, len(byKey))
	for _, v := range byKey {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b sqlcgen.InsertNodeReferenceParams) int {
		if c := strings.Compare(a.RefBaseName, b.RefBaseName); c != 0 {
			return c
		}
		return strings.Compare(a.RawReference, b.RawReference)
	})
	return out
}

func equalNodeReferences(existing []sqlcgen.NodeReference, desired []sqlcgen.InsertNodeReferenceParams) bool {
	if len(existing) != len(desired) {
		return false
	}
	for i := range existing {
		if existing[i].RefBaseName != desired[i].RefBaseName ||
			existing[i].RawReference != desired[i].RawReference ||
			existing[i].Role != desired[i].Role {
			return false
		}
	}
	return true
}

// resolveEvidenceReferences turns stored role="evidence" rows in
// node_references into Tier-1 PROJECT_SIDECAR candidates for virtual/agent
// nodes that have no project file on disk for ProjectSidecarResolver to parse.
func resolveEvidenceReferences(ctx context.Context, child Node, refs []sqlcgen.NodeReference, rewrites []config.PathRewrite, lookup Lookup) []Candidate {
	var candidates []Candidate
	seenParents := make(map[int64]bool)
	for _, ref := range refs {
		if ref.Role != "evidence" || ref.RawReference == "" {
			continue
		}
		target := resolveReferenceTarget(ctx, ref.RawReference, child.FilePath, child.ID, rewrites, lookup, "evidence_reference")
		if target == nil || seenParents[target.ID] {
			continue
		}
		seenParents[target.ID] = true
		candidates = append(candidates, Candidate{
			ParentID:   target.ID,
			ChildID:    child.ID,
			Rel:        "PROJECT_SIDECAR",
			Confidence: 1.00,
			Tier:       1,
			Resolver:   "evidence_reference",
			Evidence: map[string]any{
				"raw_reference": ref.RawReference,
				"ref_base_name": ref.RefBaseName,
				"role":          ref.Role,
			},
		})
	}
	return candidates
}

// InsertEvidenceReferences extracts any file paths or filenames from an
// agent virtual-node or Resolve snapshot evidence_json payload and indexes
// their base names in node_references so late-arriving masters can re-resolve
// the node. It returns true when the stored reference set for nodeID changed.
func InsertEvidenceReferences(ctx context.Context, q *sqlcgen.Queries, nodeID int64, raw json.RawMessage) (bool, error) {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return false, nil //nolint:nilerr // unparseable evidence has no references to index
	}
	var rawRefs []projectfile.Reference
	var collect func(v any, key string)
	collect = func(v any, key string) {
		switch val := v.(type) {
		case map[string]any:
			for k, sub := range val {
				collect(sub, k)
			}
		case []any:
			for _, sub := range val {
				collect(sub, key)
			}
		case string:
			if val == "" {
				return
			}
			isRefKey := false
			switch strings.ToLower(key) {
			case "raw_reference", "rawreference", "raw_path", "rawpath",
				"media_file_path", "mediafilepath", "mediafilepaths",
				"file_path", "filepath", "filepaths",
				"source_path", "sourcepath", "file_name", "filename",
				"clip", "clips", "references", "sources", "paths":
				isRefKey = true
			}
			if !isRefKey && !strings.ContainsAny(val, `/\`) {
				return
			}
			rawRefs = append(rawRefs, projectfile.Reference{
				RawPath: val,
				Role:    "evidence",
			})
		}
	}
	collect(parsed, "")
	desired := normalizeNodeReferences(nodeID, rawRefs)
	existing, err := q.ListNodeReferences(ctx, nodeID)
	if err != nil {
		return false, err
	}
	if equalNodeReferences(existing, desired) {
		return false, nil
	}
	if err := q.DeleteNodeReferencesByNode(ctx, nodeID); err != nil {
		return false, err
	}
	for _, ref := range desired {
		if err := q.InsertNodeReference(ctx, ref); err != nil {
			return false, err
		}
	}
	return true, nil
}

// ResolveCaptureTimeChange revisits the changed node and potential Tier-3
// children near its new time. All writes still go through ResolveAndCommit,
// including the cycle check and the human-review guard.
func (e *Engine) ResolveCaptureTimeChange(ctx context.Context, id int64) error {
	row, err := e.db.Reader.GetMediaNodeByID(ctx, id)
	if err != nil {
		return err
	}
	if row.LifecycleState == "ARCHIVED" || row.LifecycleState == "TRASHED" || row.SupersededBy.Valid {
		return nil
	}
	node := ToNode(row)
	if _, _, err := e.ResolveAndCommit(ctx, node); err != nil {
		return err
	}
	if node.CapturedAt == nil || (!mediatype.IsRaw(node.FileExt) && !mediatype.IsCameraRawVideo(node.FileExt)) {
		return nil
	}
	model := ""
	if mediatype.IsCameraRawVideo(node.FileExt) {
		model = node.CameraModel
	}
	peers, err := e.lookup.BySpatialTemporal(ctx, node.CameraSerial, model, *node.CapturedAt, spatialTemporalWindow, id)
	if err != nil {
		return err
	}
	for _, peer := range peers {
		if tier3FilePair(node.FileExt, peer.FileExt) {
			if _, _, err := e.ResolveAndCommit(ctx, peer); err != nil {
				return err
			}
		}
	}
	return nil
}

// reverseCandidate reports whether n is still open to a later-arriving
// parent: UNLINKED, or NEEDS_REVIEW only through CLIP proposals (clip.go),
// which are review-only guesses that must not hide a node from the
// deterministic match its real master brings.
func (e *Engine) reverseCandidate(ctx context.Context, n sqlcgen.MediaNode) bool {
	switch n.GraphStatus {
	case "UNLINKED":
		return true
	case "NEEDS_REVIEW":
		only, err := e.db.Reader.NodeOnlyHasClipProposals(ctx, n.ID)
		return err == nil && only
	}
	return false
}
