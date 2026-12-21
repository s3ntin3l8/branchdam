package graph

import (
	"context"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

const (
	// panoramaFramesResolver is the name stored on the edges and in the audit
	// queue.
	panoramaFramesResolver = "panorama_frames"

	// panoramaFrameConfidence is the confidence of every proposed frame edge.
	// It is deliberately below AutoAcceptThresholdForTier(3) (0.85): a run of
	// look-alike shots is a guess, so every frame edge must land in the audit
	// queue and never be auto-accepted. Raising it past the threshold would let
	// a burst of unrelated shots link itself to a panorama.
	panoramaFrameConfidence = 0.80

	// panoramaFrameMaxGap is the largest capture-time step between two
	// neighbouring frames of one run.
	panoramaFrameMaxGap = 15 * time.Second
	// panoramaFrameMaxSpan is the largest capture-time distance between the
	// first and the last frame of a run.
	panoramaFrameMaxSpan = 3 * time.Minute
	// panoramaFrameMaxRun caps the frames of one run, anchor included.
	panoramaFrameMaxRun = 40
)

// panoramaMarkers are the name endings that make a still export a panorama
// (matched case-insensitively against the file name without its extension).
// This is the single list: the child check, the name anchor and the "another
// output" frame exclusion all use it.
var panoramaMarkers = []string{"_panorama", "-pano", " panorama", "_pano"}

// panoramaBase returns the lower-cased file name without its extension.
func panoramaBase(fileName string) string {
	return strings.ToLower(strings.TrimSuffix(fileName, filepath.Ext(fileName)))
}

// stripPanoramaMarker returns base without its panorama marker, and whether
// it had one.
func stripPanoramaMarker(base string) (string, bool) {
	for _, m := range panoramaMarkers {
		if strings.HasSuffix(base, m) {
			return strings.TrimSpace(strings.TrimSuffix(base, m)), true
		}
	}
	return "", false
}

// IsPanoramaName reports whether a still image file name carries a panorama
// marker. Callers that re-resolve a child after an edge change use it to
// decide whether PanoramaFramesResolver has anything to add.
func IsPanoramaName(fileName, fileExt string) bool {
	if !mediatype.IsImage(fileExt) || mediatype.IsRaw(fileExt) || isXMPFile(fileName, fileExt) {
		return false
	}
	_, ok := stripPanoramaMarker(panoramaBase(fileName))
	return ok
}

// PanoramaFramesResolver proposes DERIVED_FROM edges from a stitched panorama
// to the rest of the shots it was made from. A stitcher names the panorama
// after one frame (and a catalog or sidecar links only that one), but the
// other frames were shot seconds apart by the same camera in the same folder.
//
// It starts from the frames the panorama already points at (its live,
// non-rejected DERIVED_FROM parents), or else the one frame whose stem is the
// panorama's name without the marker, and walks outwards in capture-time
// order. Every proposal is below the auto-accept threshold.
type PanoramaFramesResolver struct{}

func (PanoramaFramesResolver) Name() string { return panoramaFramesResolver }
func (PanoramaFramesResolver) Tier() int    { return 3 }

func (PanoramaFramesResolver) Resolve(ctx context.Context, child Node, lookup Lookup) ([]Candidate, error) {
	if !IsPanoramaName(child.FileName, child.FileExt) {
		return nil, nil
	}
	anchors, err := panoramaAnchors(ctx, child, lookup)
	if err != nil || len(anchors) == 0 {
		return nil, err
	}
	anchorIDs := make(map[int64]struct{}, len(anchors))
	for _, a := range anchors {
		anchorIDs[a.ID] = struct{}{}
	}

	var out []Candidate
	seen := map[int64]struct{}{}
	for _, anchor := range anchors {
		if anchor.CapturedAt == nil {
			continue
		}
		near, err := lookup.BySpatialTemporal(ctx, anchor.CameraSerial, anchor.CameraModel, *anchor.CapturedAt, panoramaFrameMaxSpan, anchor.ID)
		if err != nil {
			return nil, err
		}
		run := panoramaRun(child, anchor, near)
		for i, f := range run {
			if f.ID == anchor.ID {
				continue
			}
			if _, isAnchor := anchorIDs[f.ID]; isAnchor {
				continue
			}
			if _, dup := seen[f.ID]; dup {
				continue
			}
			seen[f.ID] = struct{}{}
			out = append(out, Candidate{
				ParentID:   f.ID,
				ChildID:    child.ID,
				Rel:        "DERIVED_FROM",
				Confidence: panoramaFrameConfidence,
				Tier:       3,
				Resolver:   panoramaFramesResolver,
				Evidence: map[string]any{
					"match":                 panoramaFramesResolver,
					"anchor_node_id":        anchor.ID,
					"capture_delta_seconds": math.Abs(f.CapturedAt.Sub(*anchor.CapturedAt).Seconds()),
					"sequence_index":        i,
					"run_length":            len(run),
				},
			})
		}
	}
	return out, nil
}

// panoramaAnchors returns the frames a panorama is already tied to, ordered
// by id: the parents of its live, non-rejected DERIVED_FROM edges (whichever
// resolver made them), or else the single frame its name points at.
func panoramaAnchors(ctx context.Context, child Node, lookup Lookup) ([]Node, error) {
	parents, err := lookup.DerivedParents(ctx, child.ID)
	if err != nil {
		return nil, err
	}
	var anchors []Node
	for _, p := range parents {
		if p.ID != child.ID && mediatype.IsImage(p.FileExt) && !isXMPFile(p.FileName, p.FileExt) {
			anchors = append(anchors, p)
		}
	}
	if len(anchors) == 0 {
		stem, _ := stripPanoramaMarker(panoramaBase(child.FileName))
		if stem == "" {
			return nil, nil
		}
		matches, err := lookup.ByFilenameStem(ctx, stem)
		if err != nil {
			return nil, err
		}
		matches = slices.DeleteFunc(slices.Clone(matches), func(n Node) bool {
			return n.ID == child.ID || !mediatype.IsImage(n.FileExt) || isXMPFile(n.FileName, n.FileExt)
		})
		if len(matches) != 1 {
			return nil, nil
		}
		anchors = matches
	}
	slices.SortFunc(anchors, func(a, b Node) int { return int(a.ID - b.ID) })
	return anchors, nil
}

// panoramaRun walks outwards from anchor through the eligible neighbours in
// capture-time order and returns the collected run, anchor included, in
// capture-time order. Each step is taken towards the nearer side and must
// stay within the gap, span and size bounds.
func panoramaRun(child, anchor Node, near []Node) []Node {
	eligible := []Node{anchor}
	for _, n := range near {
		if n.ID == child.ID || n.ID == anchor.ID || n.CapturedAt == nil {
			continue
		}
		if n.StorageLocationID != anchor.StorageLocationID || !sameDirectory(n.FilePath, anchor.FilePath) {
			continue
		}
		if !mediatype.IsImage(n.FileExt) || isXMPFile(n.FileName, n.FileExt) || !sameCamera(anchor, n) {
			continue
		}
		if _, isPano := stripPanoramaMarker(panoramaBase(n.FileName)); isPano {
			continue
		}
		eligible = append(eligible, n)
	}
	slices.SortFunc(eligible, func(a, b Node) int {
		if c := a.CapturedAt.Compare(*b.CapturedAt); c != 0 {
			return c
		}
		return int(a.ID - b.ID)
	})
	ai := slices.IndexFunc(eligible, func(n Node) bool { return n.ID == anchor.ID })

	lo, hi := ai, ai
	for hi-lo+1 < panoramaFrameMaxRun {
		leftGap, rightGap := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
		if lo > 0 && eligible[hi].CapturedAt.Sub(*eligible[lo-1].CapturedAt) <= panoramaFrameMaxSpan {
			leftGap = eligible[lo].CapturedAt.Sub(*eligible[lo-1].CapturedAt)
		}
		if hi < len(eligible)-1 && eligible[hi+1].CapturedAt.Sub(*eligible[lo].CapturedAt) <= panoramaFrameMaxSpan {
			rightGap = eligible[hi+1].CapturedAt.Sub(*eligible[hi].CapturedAt)
		}
		switch {
		case leftGap <= panoramaFrameMaxGap && leftGap <= rightGap:
			lo--
		case rightGap <= panoramaFrameMaxGap:
			hi++
		default:
			return eligible[lo : hi+1]
		}
	}
	return eligible[lo : hi+1]
}

// sameCamera compares the serial when both frames have one, else the (non-empty)
// model.
func sameCamera(a, b Node) bool {
	if a.CameraSerial != "" && b.CameraSerial != "" {
		return a.CameraSerial == b.CameraSerial
	}
	return a.CameraModel != "" && a.CameraModel == b.CameraModel
}
