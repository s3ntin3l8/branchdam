package graph

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
)

// ReferenceCandidateCap bounds ListUnlinkedNodesByReferenceBaseName's result
// set per inserted node so a common filename (e.g. "IMG_0001.JPG") cannot
// fan out unboundedly.
const ReferenceCandidateCap = 200

// ResolveDependents looks up live UNLINKED nodes that could resolve against
// a newly committed parent node (stored references naming parent.FileName,
// same-stem siblings, or children whose OriginalDocumentID matches
// parent.DocumentID) and re-runs ResolveAndCommit for each.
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
		if n.ID == parent.ID || n.GraphStatus != "UNLINKED" {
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
