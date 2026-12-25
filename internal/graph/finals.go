package graph

import (
	"context"
	"fmt"
)

// Finished films (docs/curation.md 5.4). A film's render manifest names its
// clips; those references are stored in node_references on the film itself
// and become clip -> film USED_IN edges. USED_IN is not a version
// relationship: stacking, publish groups, trash cascades, prune authority and
// inheritance all leave it out.

const (
	relUsedIn = "USED_IN"
	// renderManifestResolver is the resolver name of a clip -> film edge.
	renderManifestResolver = "render_manifest"
)

// versionRelationships would make a film a version of another file. A film is
// cut from many clips and is a group of its own, so no resolver may propose
// one of these with a film as the child. A person still can.
var versionRelationships = map[string]bool{
	"DERIVED_FROM": true,
	"FINAL_EXPORT": true,
	"PROXY_OF":     true,
	"DUPLICATE_OF": true,
	"FRAME_OF":     true,
	"CAMERA_PAIR":  true,
}

// finalClipCandidates resolves the clips a finished film's manifest named. It
// returns nothing for a node that is not a film. A clip that is not indexed
// yet stays in node_references; ResolveDependents comes back to it.
func (e *Engine) finalClipCandidates(ctx context.Context, child Node) ([]Candidate, error) {
	if e.db == nil {
		return nil, nil
	}
	final, err := e.db.Reader.IsFinal(ctx, child.ID)
	if err != nil || !final {
		return nil, err
	}
	refs, err := e.db.Reader.ListNodeReferences(ctx, child.ID)
	if err != nil {
		return nil, fmt.Errorf("list clip references: %w", err)
	}
	rewrites := e.pathRewrites()
	var out []Candidate
	seen := map[int64]bool{}
	for _, ref := range refs {
		clip := resolveReferenceTarget(ctx, ref.RawReference, child.FilePath, child.ID, rewrites, e.lookup, renderManifestResolver)
		if clip == nil || seen[clip.ID] {
			continue
		}
		seen[clip.ID] = true
		out = append(out, Candidate{
			ParentID:   clip.ID,
			ChildID:    child.ID,
			Rel:        relUsedIn,
			Confidence: 1.00,
			Tier:       1,
			Resolver:   renderManifestResolver,
			Evidence:   map[string]any{"raw_reference": ref.RawReference, "role": ref.Role},
		})
	}
	return out, nil
}
