package graph

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/djisrt"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

var exportExts = map[string]bool{
	"jpg": true, "jpeg": true, "mp4": true, "mov": true,
}

// The still RAW set (mediatype.IsRaw), exportExts, and proxyExts must stay
// pairwise disjoint. inferRelationship checks proxy membership before the
// FINAL_EXPORT branch, so an overlap would silently give the proxy role priority.

// proxyExts is the closed, package-level set of "known proxy" filename
// extensions -- a low-resolution companion file that shares its real
// sibling's filename stem (per internal/naming.Stem, which strips only the
// extension) but carries no useful lineage information of its own. Issue
// #228 seeds this with DJI's (and similar drones') ".lrf" low-res proxy.
// Kept as its own named, package-level var (not inlined into
// FilenameStemResolver) specifically so extending it is a one-line change,
// not a rewrite of the gating logic.
//
// ".srt" is deliberately NOT in proxyExts: unlike ".lrf" (DJI-proprietary, no
// collision risk), ".srt" is the universal SubRip subtitle extension.
// FilenameStemResolver gates ".srt" on content sniffing via internal/djisrt
// (#251) so ordinary movie subtitles are never misclassified as proxies.
var proxyExts = map[string]bool{
	"lrf": true,
}

func isExportExt(ext string) bool {
	return exportExts[strings.ToLower(strings.TrimPrefix(ext, "."))]
}

func isVideoPHash(n Node) bool {
	return strings.HasPrefix(n.PHashSource, "video_frame@")
}

func isProxyExt(ext string) bool {
	return proxyExts[strings.ToLower(strings.TrimPrefix(ext, "."))]
}

func isSrtExt(ext string) bool {
	return strings.EqualFold(strings.TrimPrefix(ext, "."), "srt")
}

func isXMPFile(fileName, ext string) bool {
	return strings.EqualFold(strings.TrimPrefix(ext, "."), "xmp") ||
		strings.EqualFold(filepath.Ext(fileName), ".xmp")
}

// isDJITelemetryVideo limits DJI telemetry pairing to MP4 and MOV.
func isDJITelemetryVideo(ext string) bool {
	norm := strings.ToLower(strings.TrimPrefix(ext, "."))
	return norm == "mp4" || norm == "mov"
}

func sniffDjiTelemetry(guard *storage.Guard, filePath string) (pt djisrt.Point, hasFix, ok bool) {
	if guard == nil {
		slog.Warn("filename_stem resolver missing storage guard", "path", filePath)
		return djisrt.Point{}, false, false
	}
	f, err := guard.OpenRead(filePath)
	if err != nil {
		return djisrt.Point{}, false, false
	}
	defer func() { _ = f.Close() }()

	isTel, err := djisrt.IsTelemetry(f)
	if err != nil || !isTel {
		return djisrt.Point{}, false, false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return djisrt.Point{}, false, false
	}
	pt, err = djisrt.ParseFirstPoint(f)
	if err != nil {
		if errors.Is(err, djisrt.ErrNoGPSData) {
			return djisrt.Point{}, false, true
		}
		return djisrt.Point{}, false, false
	}
	return pt, true, true
}

// inferRelationship picks the relationship_type both Tier-2 resolvers use,
// per the build plan's resolver table: PROXY_OF if the child's filename
// says so, or if the child's extension is a known proxy extension
// (proxyExts, #228) and the parent's isn't; FINAL_EXPORT for raw-to-export
// pairs (both exts checked -- a raw parent linked to a non-export child,
// e.g. a project-file sidecar, is not a final export); DERIVED_FROM
// otherwise. Callers that can propose a candidate in either direction for
// an identical-stem, proxy-extension pair (FilenameStemResolver) are
// responsible for always passing the proxy side as childExt/childFileName
// -- this function itself has no notion of "which side was originally the
// resolver's child."
func inferRelationship(childFileName, childExt, parentExt string) string {
	if strings.Contains(strings.ToLower(childFileName), "_proxy") {
		return "PROXY_OF"
	}
	if isProxyExt(childExt) && !isProxyExt(parentExt) {
		return "PROXY_OF"
	}
	if mediatype.IsRaw(parentExt) && isExportExt(childExt) {
		return "FINAL_EXPORT"
	}
	return "DERIVED_FROM"
}

// IsProxyName reports whether child is named or formatted as a proxy of a
// parent with parentExt, so it is that file's proxy and not an edit of it.
func IsProxyName(childFileName, childExt, parentExt string) bool {
	return inferRelationship(childFileName, childExt, parentExt) == "PROXY_OF"
}

// cameraPairWindow is the largest capture-time gap between the RAW and the
// JPEG/HEIC a camera writes for one shutter release.
const cameraPairWindow = time.Second

// cameraPairStillExts are the stills a camera writes next to its RAW.
var cameraPairStillExts = map[string]bool{"jpg": true, "jpeg": true, "heic": true, "heif": true}

// IsCameraPair reports whether parent and child are the two originals of one
// in-camera RAW+JPEG shot: a still RAW and a jpg/jpeg/heic/heif in the same
// directory with no index or role suffix on either name, the same non-empty
// camera model, capture times within a second, and no photo editor named in the child's own tags (an editor's output is an
// export, not a camera original).
func IsCameraPair(child, parent Node) bool {
	if !mediatype.IsRaw(parent.FileExt) ||
		!cameraPairStillExts[strings.ToLower(strings.TrimPrefix(child.FileExt, "."))] {
		return false
	}
	if !sameDirectory(child.FilePath, parent.FilePath) {
		return false
	}
	// A camera names both files alike; an index or role suffix ("_edit",
	// "-2") marks a derivative or a copy.
	if _, kind := naming.Analyze(child.FileName); kind != naming.SuffixNone {
		return false
	}
	if _, kind := naming.Analyze(parent.FileName); kind != naming.SuffixNone {
		return false
	}
	if child.CameraModel == "" || child.CameraModel != parent.CameraModel {
		return false
	}
	if child.CapturedAt == nil || parent.CapturedAt == nil ||
		child.CapturedAt.Sub(*parent.CapturedAt).Abs() > cameraPairWindow {
		return false
	}
	return editorOf(child) == ""
}

// inferNodeRelationship is inferRelationship plus the in-camera RAW+JPEG case:
// a pair that IsCameraPair is CAMERA_PAIR, not the FINAL_EXPORT or DERIVED_FROM
// the extensions alone give. The bool reports that CAMERA_PAIR applied.
func inferNodeRelationship(child, parent Node) (string, bool) {
	rel := inferRelationship(child.FileName, child.FileExt, parent.FileExt)
	if rel != "PROXY_OF" && IsCameraPair(child, parent) {
		return "CAMERA_PAIR", true
	}
	return rel, false
}

// XMPOriginalDocumentIDResolver matches a child's XMP:OriginalDocumentID
// against a candidate parent's document_id -- Tier 2, confidence 0.95 (the
// build plan's table). This is the strongest deterministic signal short of
// project-file introspection (Tier 1, not yet implemented).
type XMPOriginalDocumentIDResolver struct{}

func (XMPOriginalDocumentIDResolver) Name() string { return "xmp_original_document_id" }
func (XMPOriginalDocumentIDResolver) Tier() int    { return 2 }

func (XMPOriginalDocumentIDResolver) Resolve(ctx context.Context, child Node, lookup Lookup) ([]Candidate, error) {
	if child.OriginalDocumentID == "" {
		return nil, nil
	}
	parents, err := lookup.ByOriginalDocumentID(ctx, child.OriginalDocumentID)
	if err != nil {
		return nil, err
	}

	var candidates []Candidate
	for _, parent := range parents {
		if parent.ID == child.ID {
			continue
		}
		rel, _ := inferNodeRelationship(child, parent)
		candidates = append(candidates, Candidate{
			ParentID:   parent.ID,
			ChildID:    child.ID,
			Rel:        rel,
			Confidence: 0.95,
			Tier:       2,
			Resolver:   "xmp_original_document_id",
			Evidence: map[string]any{
				"child_original_document_id": child.OriginalDocumentID,
				"parent_document_id":         parent.DocumentID,
			},
		})
	}
	return candidates, nil
}

// indexMatchConfidenceCap bounds a filename_stem match that involves an
// stripped index suffix (naming.SuffixIndex) strictly below
// AutoAcceptThresholdForTier(2) (0.90), so such a match can never reach
// AUTO_ACCEPTED on filename alone -- see FilenameStemResolver's doc
// comment and issue #132. mergeCandidates (engine.go) already takes the
// max confidence per (parent, child, rel), so a corroborating
// non-filename_stem resolver (xmp_original_document_id at 0.95,
// project_sidecar at 1.00, heuristic_spatial_temporal up to 0.89 against
// its own 0.85 Tier-3 threshold) still promotes the pair to AUTO_ACCEPTED
// -- no additional merge logic is needed for that.
const indexMatchConfidenceCap = 0.89

// FilenameStemResolver matches candidate parents sharing the child's
// normalized filename stem (stored at index time using
// internal/naming.Stem, so both sides of the comparison are already
// normalized). Base confidence 0.60, +0.15 same capture day, +0.10 same
// camera_model, +0.10 same directory, clamped to 0.90 -- the build plan's
// table. That clamp is exactly AutoAcceptThresholdForTier(2): a stem match
// with all three boosts DOES reach AUTO_ACCEPTED on filename alone.
//
// Issue #132: a shared stem can come from two very different sources --
// naming.Analyze tells them apart. An "index" suffix ("-N", "(N)", " N")
// asserts "I am a duplicate of some other file," which only makes sense
// if that other, bare file actually exists; a shared stem from stripping
// one is therefore gated on two rules before it is even scored:
//
//  1. Anchor rule: the parent's own filename must classify as
//     naming.SuffixNone -- i.e. the parent IS the bare "photo.jpg" a
//     "photo-2.jpg" child implies. A batch of "trip-1.jpg".."trip-45.jpg"
//     with no "trip.jpg" anchor present emits zero candidates among
//     the batch, closing the O(n^2) auto-accepted mesh PR #134 narrowed
//     but did not close. A SuffixRole parent ("trip_edit.jpg") is
//     deliberately NOT an acceptable anchor for an index child either --
//     it is not the bare file the index suffix implies exists.
//  2. Direction rule: only the child may carry the index suffix. A
//     derived duplicate is never treated as a parent.
//
// A pair that survives both rules is still capped at indexMatchConfidenceCap
// (0.89), so it always lands in the audit queue on filename_stem alone --
// see indexMatchConfidenceCap's doc comment for how corroboration still
// reaches AUTO_ACCEPTED.
//
// Pairs that share a Finder-numbered basename retain ordinary matching,
// direction, and scoring. Only the extension and trailing role suffixes
// are removed for this comparison, so the number remains part of the name.
//
// A shared stem from stripping a "role" suffix (_edit, _edit_N, -edit, _proxy,
// _vN, " copy", _panorama, _pano, -pano, _upscale, _upscaled, _hdr, -hdr,
// -enhanced, -enhanced-nr/-sr/-rd) is unaffected by any of this: collapsing role-suffixed
// siblings to a shared stem is the resolver's original intended case, not
// something #132 changes.
//
// Known limitation: when BOTH files carry a role marker and share a format
// (IMG_1-HDR.jpg + IMG_1-Edit.jpg), neither marker is known to be newer, so
// the pair resolves in opposite directions depending on which node is
// resolved first. Both candidates are scored the same and land in review.
//
// Issue #228: a shared stem can also come from two bare, identically-named
// files that differ only by extension, where one extension is a "known
// proxy" (proxyExts, e.g. DJI's .lrf) with no content of its own worth
// treating as authoritative. Neither side carries an index suffix here, so
// #132's gate above never fires for this case -- Engine still calls
// Resolve once per node as "child" (see Engine.ResolveAndCommit), so
// without an explicit rule a DJI_0001.MP4/DJI_0001.LRF pair would propose
// a candidate in BOTH directions, each independently scorable up to the
// 0.90 clamp with no principled tiebreak for which one "wins" as parent.
// Resolve forces the proxy side to always be the child (see the
// childNode/parentNode swap below) and inferRelationship labels such a
// pair PROXY_OF rather than the generic DERIVED_FROM.
//
// An XMP sidecar is excluded at either endpoint. The project sidecar
// resolver links it as a companion. The filename extension also identifies
// XMP when an agent rebase has left file_ext stale.
type FilenameStemResolver struct {
	Guard *storage.Guard
}

func (FilenameStemResolver) Name() string { return "filename_stem" }
func (FilenameStemResolver) Tier() int    { return 2 }

func isDifferentFrameSet(aPath string, a naming.FrameInfo, bPath string, b naming.FrameInfo) bool {
	return a.Kind != b.Kind || a.Folder != b.Folder || filepath.Dir(aPath) != filepath.Dir(bPath)
}

func isCrossSetFramePair(aRoot, aPath, aName, bRoot, bPath, bName string) bool {
	aInfo, aOK := frameInfoInLocation(aRoot, aPath, aName)
	if !aOK {
		return false
	}
	bInfo, bOK := frameInfoInLocation(bRoot, bPath, bName)
	return bOK && isDifferentFrameSet(aPath, aInfo, bPath, bInfo)
}

func (r FilenameStemResolver) Resolve(ctx context.Context, child Node, lookup Lookup) ([]Candidate, error) {
	if child.FilenameStem == "" || isXMPFile(child.FileName, child.FileExt) {
		return nil, nil
	}
	parents, err := lookup.ByFilenameStem(ctx, child.FilenameStem)
	if err != nil {
		return nil, err
	}

	rootCache := map[int64]string{}
	childFrame, childIsFrame := frameInfoForNode(ctx, lookup, child, rootCache)
	childSuffix := naming.Kind(child.FileName)
	childSpaceBase, childRole := naming.SpaceIndexedBase(child.FileName)

	var candidates []Candidate
	for _, parent := range parents {
		if parent.ID == child.ID || isXMPFile(parent.FileName, parent.FileExt) {
			continue
		}
		if childIsFrame {
			if parentFrame, parentIsFrame := frameInfoForNode(ctx, lookup, parent, rootCache); parentIsFrame && isDifferentFrameSet(child.FilePath, childFrame, parent.FilePath, parentFrame) {
				continue
			}
		}

		childKind, parentKind := childSuffix, naming.Kind(parent.FileName)
		if childSpaceBase != "" {
			parentSpaceBase, parentRole := naming.SpaceIndexedBase(parent.FileName)
			if strings.EqualFold(childSpaceBase, parentSpaceBase) {
				childKind, parentKind = childRole, parentRole
			}
		}
		indexGated := childKind == naming.SuffixIndex || parentKind == naming.SuffixIndex
		if indexGated && (childKind != naming.SuffixIndex || parentKind != naming.SuffixNone) {
			// Either side stripped an index suffix, but the pair doesn't
			// satisfy the anchor+direction rules above -- e.g. the parent
			// isn't a bare anchor, or the index-suffixed node is the
			// parent rather than the child. Emit nothing rather than a
			// candidate that would otherwise be scored and possibly
			// auto-accepted.
			continue
		}

		// #251: an .srt companion file sharing a stem with a video is ONLY
		// treated as a proxy candidate if both are in the same directory,
		// and the .srt file sniffs as genuine DJI flight telemetry via
		// djisrt.IsTelemetry (with optional GPS fix from ParseFirstPoint).
		// Ordinary subtitle files (.srt alongside movies) are ignored rather
		// than spuriously proposing PROXY_OF edges.
		hasSrt := isSrtExt(child.FileExt) || isSrtExt(parent.FileExt)
		if hasSrt {
			if isSrtExt(child.FileExt) && isSrtExt(parent.FileExt) {
				continue
			}
			var srtNode, videoNode Node
			if isSrtExt(child.FileExt) {
				srtNode, videoNode = child, parent
			} else {
				srtNode, videoNode = parent, child
			}
			if !isDJITelemetryVideo(videoNode.FileExt) || filepath.Dir(srtNode.FilePath) != filepath.Dir(videoNode.FilePath) {
				continue
			}

			pt, hasFix, ok := sniffDjiTelemetry(r.Guard, srtNode.FilePath)
			if !ok {
				continue
			}

			// Force direction: video is parent, .srt is child.
			childNode, parentNode := srtNode, videoNode
			proxySwapped := (child.ID != srtNode.ID)
			if proxySwapped && indexGated {
				continue
			}

			// Same directory, same stem, a telemetry-capable video and
			// content-sniffed DJI telemetry are all gates above, so the pair
			// starts at the Tier-2 auto-accept bar. The .srt has no camera
			// model or capture time of its own, so scoring on those stranded
			// every real pair at 0.85 (NEEDS_REVIEW). They stay as evidence only.
			confidence := AutoAcceptThresholdForTier(2)
			evidence := map[string]any{
				"filename_stem":  childNode.FilenameStem,
				"dji_telemetry":  true,
				"same_directory": true,
			}
			if hasFix {
				evidence["gps_latitude"] = pt.Latitude
				evidence["gps_longitude"] = pt.Longitude
			}
			if sameCaptureDay(childNode.CapturedAt, parentNode.CapturedAt) {
				evidence["same_capture_day"] = true
			}
			if childNode.CameraModel != "" && childNode.CameraModel == parentNode.CameraModel {
				evidence["same_camera_model"] = true
			}
			if indexGated && confidence > indexMatchConfidenceCap {
				confidence = indexMatchConfidenceCap
			}

			candidates = append(candidates, Candidate{
				ParentID:   parentNode.ID,
				ChildID:    childNode.ID,
				Rel:        "PROXY_OF",
				Confidence: confidence,
				Tier:       2,
				Resolver:   "filename_stem",
				Evidence:   evidence,
			})
			continue
		}

		// #228: a bare, identically-stemmed pair where EXACTLY ONE side is
		// a known proxy extension (proxyExts) always resolves with the
		// proxy as the child -- regardless of which node THIS Resolve
		// call is evaluating as "child". (Two proxy-extension siblings
		// sharing a stem, e.g. two .lrf files, are NOT handled by this
		// swap -- isProxyExt is true on both sides so the condition below
		// never fires and they fall through to the resolver's ordinary,
		// direction-ambiguous behavior. Unchanged from before #228, not a
		// regression, just not something this fix covers.) Without this,
		// Engine calls Resolve once
		// per node as "child" (see this type's doc comment on Engine's
		// per-node resolve loop), so a DJI_0001.MP4/DJI_0001.LRF pair --
		// neither side carries an index suffix, so indexGated above never
		// fires for it -- would otherwise propose a candidate in BOTH
		// directions, each scorable up to the 0.90 clamp; worse, whichever
		// direction resolves SECOND (a real scan resolves every committed
		// node in a batch, so both directions do run) would propose the
		// reverse of whatever the first call already committed, and
		// Engine's cycle guard would silently refuse it. childNode/
		// parentNode below are what's actually emitted as ChildID/
		// ParentID and are what evidence below is built from -- NOT the
		// resolver's own pre-swap child/parent pairing, since fields like
		// anchor_file_name are direction-dependent (not every evidence
		// field is symmetric the way the confidence boosts below are).
		//
		// This swap can conflict with #132's own direction invariant
		// (an index-suffixed node may never be the parent): by this point
		// indexGated true guarantees childKind == SuffixIndex and
		// parentKind == SuffixNone (the only combination that survives
		// the gate above), so if THIS swap would additionally promote
		// that already-index-suffixed node (the pre-swap child) into the
		// parent role -- e.g. DJI_0001.LRF (bare anchor, proxy ext) paired
		// with DJI_0001-2.MP4 (index-suffixed, non-proxy real video) --
		// #228 must not silently override #132. Skip emitting any
		// candidate for this pair rather than picking a winner between
		// the two invariants, matching the "emit nothing" pattern used a
		// few lines above for other #132 violations.
		childNode, parentNode := child, parent
		proxySwapped := false
		audioSwapped := false
		audioCompanion := false
		inSameDirectory := sameDirectory(child.FilePath, parent.FilePath)
		childAAC := strings.EqualFold(strings.TrimPrefix(child.FileExt, "."), "aac")
		parentAAC := strings.EqualFold(strings.TrimPrefix(parent.FileExt, "."), "aac")

		isProxy := func(n Node) bool {
			return isProxyExt(n.FileExt) || strings.Contains(strings.ToLower(n.FileName), "_proxy")
		}

		rawSwapped := false
		if inSameDirectory && parentAAC && mediatype.IsVideo(child.FileExt) {
			childNode, parentNode = parent, child
			audioSwapped = true
			audioCompanion = true
		} else if inSameDirectory && childAAC && mediatype.IsVideo(parent.FileExt) {
			audioCompanion = true
		} else if isProxy(parent) && !isProxy(child) {
			childNode, parentNode = parent, child
			proxySwapped = true
		} else if !isProxy(parent) && !isProxy(child) && parentKind == naming.SuffixRole && childKind == naming.SuffixNone {
			childNode, parentNode = parent, child
		} else if !isProxy(parent) && !isProxy(child) && (childKind != naming.SuffixRole || parentKind == naming.SuffixRole) && mediatype.IsRaw(child.FileExt) && (isExportExt(parent.FileExt) || IsCameraPair(parent, child)) {
			childNode, parentNode = parent, child
			rawSwapped = true
		}
		if (proxySwapped || rawSwapped || audioSwapped) && indexGated {
			continue
		}

		confidence := 0.60
		evidence := map[string]any{"filename_stem": childNode.FilenameStem}

		if sameCaptureDay(childNode.CapturedAt, parentNode.CapturedAt) {
			confidence += 0.15
			evidence["same_capture_day"] = true
		}
		if !audioCompanion && childNode.CameraModel != "" && childNode.CameraModel == parentNode.CameraModel {
			confidence += 0.10
			evidence["same_camera_model"] = childNode.CameraModel
		}
		if inSameDirectory {
			confidence += 0.10
			evidence["same_directory"] = true
		}
		if confidence > 0.90 {
			confidence = 0.90
		}
		rel := "DERIVED_FROM"
		if audioCompanion {
			confidence = AutoAcceptThresholdForTier(2)
			evidence["audio_companion"] = true
		} else {
			var cameraPair bool
			rel, cameraPair = inferNodeRelationship(childNode, parentNode)
			if cameraPair {
				evidence["camera_pair"] = true
			}
		}
		if indexGated {
			evidence["index_suffix_gated"] = true
			evidence["anchor_file_name"] = parentNode.FileName
			if confidence > indexMatchConfidenceCap {
				confidence = indexMatchConfidenceCap
			}
		}
		if proxySwapped {
			evidence["proxy_ext_direction_forced"] = true
		}

		candidates = append(candidates, Candidate{
			ParentID:       parentNode.ID,
			ChildID:        childNode.ID,
			Rel:            rel,
			Confidence:     confidence,
			Tier:           2,
			Resolver:       "filename_stem",
			Evidence:       evidence,
			audioCompanion: audioCompanion,
		})
	}
	return candidates, nil
}

// HeuristicSpatialTemporalResolver matches a candidate parent from the same
// camera within a ±2s corrected capture-time window. The score starts at 0.70,
// with boosts for a shared lens and close perceptual hashes. A camera-original
// video can parent a video export or proxy. If one side lacks a serial, the
// video pair needs a shared model and a close pHash and stays in review.
//
// #162: the underlying signals (serial + ±2s window + Hamming <= 10) can't
// distinguish direction on their own -- a continuous-drive burst produces
// near-identical images and near-identical pHashes, so every pair in the
// window would otherwise score identically regardless of which frame is
// "the parent." Ordering by captured_at_unix doesn't resolve this either:
// that column is truncated to whole seconds (internal/pipeline/commit.go),
// so a RAW+export pair from the same shutter release -- this resolver's
// actual target case -- shares one timestamp, same as same-second burst
// frames. Instead, a candidate is only emitted when the parent is a
// camera-native raw format and the child is an export format (mediatype.IsRaw and
// exportExts, the same checks inferRelationship already uses for
// FINAL_EXPORT): direction becomes a function of file role, not resolution
// order, and a same-format burst (all raw, or all export) now produces
// zero edges. Because a fast burst's ±2s window can still contain several
// raw candidates for one export child (or vice versa isn't possible: an
// export is never a parent under this rule), only the single best-scoring
// match is returned -- highest confidence, tie-broken by lowest Hamming
// distance, then smallest time delta, then lowest parent node ID -- so a
// mixed-format burst can't still produce a small cross-linked mesh. The
// final ID tie-break matters in practice, not just in theory: a burst's raw
// siblings can share identical lens, identical (bit-for-bit, after DCT
// quantization) pHash, and -- per the captured_at_unix truncation above --
// identical time delta too, so confidence/Hamming/deltaSec alone are not
// always a total order. Without a final deterministic key, that case would
// fall back to whatever order lookup.BySpatialTemporal's underlying SQL
// happens to return rows in (ListTier3Candidates has no ORDER BY) --
// reintroducing this issue's own "which frame wins is an accident of
// resolution/scan order" problem one layer down, in the tie-break instead
// of in Resolve's caller. Lowest parent ID is an arbitrary but explicit and
// stable choice, not a claim that an older node ID is a more likely parent.
type HeuristicSpatialTemporalResolver struct{}

func tier3FilePair(parentExt, childExt string) bool {
	if mediatype.IsRaw(parentExt) {
		return isExportExt(childExt)
	}
	return mediatype.IsCameraRawVideo(parentExt) && mediatype.IsVideo(childExt) &&
		(isExportExt(childExt) || isProxyExt(childExt))
}

func (HeuristicSpatialTemporalResolver) Name() string { return "heuristic_spatial_temporal" }
func (HeuristicSpatialTemporalResolver) Tier() int    { return 3 }

func (HeuristicSpatialTemporalResolver) Resolve(ctx context.Context, child Node, lookup Lookup) ([]Candidate, error) {
	if child.CapturedAt == nil || isXMPFile(child.FileName, child.FileExt) {
		return nil, nil
	}

	model := ""
	if mediatype.IsVideo(child.FileExt) {
		model = child.CameraModel
	}
	// An editor-export still needs the camera model in the lookup too. One
	// read serves both paths: the serial/lens path below needs a matching
	// serial for a still, so the extra model matches drop out there, and the
	// editor path re-checks its own, narrower window.
	editorPath := editorExportEligible(child)
	if editorPath {
		model = child.CameraModel
	}
	parents, err := lookup.BySpatialTemporal(ctx, child.CameraSerial, model, *child.CapturedAt, spatialTemporalWindow, child.ID)
	if err != nil {
		return nil, err
	}

	var best *Candidate
	bestHamming := math.MaxInt
	bestDeltaSec := math.MaxFloat64
	for _, parent := range parents {
		if parent.ID == child.ID || parent.CapturedAt == nil || isXMPFile(parent.FileName, parent.FileExt) {
			continue
		}
		if !tier3FilePair(parent.FileExt, child.FileExt) {
			continue
		}

		sameSerial := child.CameraSerial != "" && child.CameraSerial == parent.CameraSerial
		// Some proxies omit the camera serial. For video only, a shared
		// model can substitute when one serial is missing, with a matching
		// pHash required to corroborate it.
		if !sameSerial && (!mediatype.IsCameraRawVideo(parent.FileExt) ||
			child.PHash == nil || parent.PHash == nil ||
			hashing.HammingDistance(*child.PHash, *parent.PHash) > 10) {
			continue
		}

		confidence := 0.70
		deltaSec := math.Abs(child.CapturedAt.Sub(*parent.CapturedAt).Seconds())
		evidence := map[string]any{
			"capture_delta_seconds": deltaSec,
		}

		if sameSerial {
			evidence["camera_serial"] = child.CameraSerial
		} else {
			evidence["camera_model"] = model
		}

		if child.LensModel != "" && child.LensModel == parent.LensModel {
			confidence += 0.10
			evidence["lens_model"] = child.LensModel
		}

		hamming := math.MaxInt
		videoPHash := isVideoPHash(child) || isVideoPHash(parent)
		if child.PHash != nil && parent.PHash != nil {
			dist := hashing.HammingDistance(*child.PHash, *parent.PHash)
			evidence["hamming_distance"] = dist
			if dist <= 10 {
				hamming = dist
				confidence += 0.09
			} else if !videoPHash {
				continue
			} else {
				// A video's pHash is sampled from a frame inside the clip
				// rather than the start, so it commonly differs from a paired
				// still RAW; keep the spatial-temporal candidate in review
				// instead of dropping it.
				if confidence > 0.79 {
					confidence = 0.79
				}
			}
		} else {
			evidence["phash_missing"] = true
			if confidence > 0.79 {
				confidence = 0.79
			}
		}

		// A model can identify many cameras. Keep the fallback in review.
		if !sameSerial {
			confidence = min(confidence, 0.84)
		}
		confidence = math.Round(confidence*100) / 100
		if confidence > 0.89 {
			confidence = 0.89
		}

		// The same in-camera pair the stem resolver types CAMERA_PAIR must not
		// come back here as a FINAL_EXPORT of the RAW.
		heuristicRel, _ := inferNodeRelationship(child, parent)
		candidate := Candidate{
			ParentID:          parent.ID,
			ChildID:           child.ID,
			Rel:               heuristicRel,
			Confidence:        confidence,
			Tier:              3,
			Resolver:          "heuristic_spatial_temporal",
			Evidence:          evidence,
			checkCaptureTimes: true,
		}

		betterThanBest := best == nil ||
			confidence > best.Confidence ||
			(confidence == best.Confidence && hamming < bestHamming) ||
			(confidence == best.Confidence && hamming == bestHamming && deltaSec < bestDeltaSec) ||
			(confidence == best.Confidence && hamming == bestHamming && deltaSec == bestDeltaSec && parent.ID < best.ParentID)
		if betterThanBest {
			best = &candidate
			bestHamming = hamming
			bestDeltaSec = deltaSec
		}
	}

	var editor *Candidate
	var editorHamming int
	var editorDelta float64
	if editorPath {
		editor, editorHamming, editorDelta = bestEditorExportParent(child, parents)
	}
	if editor != nil {
		if best == nil ||
			editor.Confidence > best.Confidence ||
			(editor.Confidence == best.Confidence && editorHamming < bestHamming) ||
			(editor.Confidence == best.Confidence && editorHamming == bestHamming && editorDelta < bestDeltaSec) ||
			(editor.Confidence == best.Confidence && editorHamming == bestHamming && editorDelta == bestDeltaSec && editor.ParentID < best.ParentID) {
			best = editor
		}
	}
	if best == nil {
		return nil, nil
	}
	return []Candidate{*best}, nil
}

// editorSoftware lists the photo editors whose name in EXIF:Software or
// XMP:CreatorTool marks a file as an export. Matched case-insensitively, by
// substring.
var editorSoftware = []string{
	"luminar", "lightroom", "photoshop", "capture one", "affinity photo",
	"pixelmator", "darktable", "rawtherapee", "dxo", "on1", "snapseed", "vsco",
}

// editorStillExts are the still formats an editor export can have.
var editorStillExts = map[string]bool{
	"jpg": true, "jpeg": true, "tif": true, "tiff": true, "png": true,
	"heic": true, "heif": true,
}

// editorOf returns the Software or CreatorTool string of n that names a known
// photo editor, or "" when neither does.
func editorOf(n Node) string {
	for _, tool := range []string{n.Software, n.CreatorTool} {
		lower := strings.ToLower(tool)
		for _, name := range editorSoftware {
			if strings.Contains(lower, name) {
				return tool
			}
		}
	}
	return ""
}

const (
	editorExportWindow     = time.Second
	editorExportMaxHamming = 12
	editorExportConfidence = 0.75
	editorExportCap        = 0.84
)

// editorExportEligible reports whether child can be an export made in a photo
// editor: a still with a capture time, a pHash, a camera model and an editor
// named in its own tags.
func editorExportEligible(child Node) bool {
	return child.CapturedAt != nil && child.PHash != nil && child.CameraModel != "" &&
		editorStillExts[strings.ToLower(strings.TrimPrefix(child.FileExt, "."))] &&
		editorOf(child) != ""
}

// bestEditorExportParent is the still-image path for an export made in a photo
// editor (#1332): a phone original has no RAW format and usually no serial, so
// the camera model, the same capture second and a near pHash stand in. The
// direction is fixed by the editor tag: the child names an editor, the parent
// does not, so an export never becomes a parent. The confidence is capped
// below the auto-accept line; the candidate stays in the audit queue unless a
// stem or document-id match corroborates it. Returns the single best parent by
// confidence, Hamming distance, time delta, then lowest id, with the last two.
//
// parents are the candidates of a lookup that includes the child's camera model
// over a window at least editorExportWindow wide; the one in Resolve is shared
// with the serial path. Candidates outside editorExportWindow are skipped here.
func bestEditorExportParent(child Node, parents []Node) (*Candidate, int, float64) {
	editor := editorOf(child)

	var best *Candidate
	bestHamming := math.MaxInt
	bestDelta := math.MaxFloat64
	for _, parent := range parents {
		if parent.ID == child.ID || parent.CapturedAt == nil || parent.PHash == nil ||
			!mediatype.IsImage(parent.FileExt) || isXMPFile(parent.FileName, parent.FileExt) || editorOf(parent) != "" ||
			parent.CameraModel == "" || parent.CameraModel != child.CameraModel {
			continue
		}
		if child.CameraSerial != "" && parent.CameraSerial != "" && child.CameraSerial != parent.CameraSerial {
			continue
		}
		// A RAW parent that shares the export's serial belongs to the
		// existing serial/lens/pHash path, which this one must not replace.
		if child.CameraSerial != "" && child.CameraSerial == parent.CameraSerial && mediatype.IsRaw(parent.FileExt) {
			continue
		}
		deltaSec := math.Abs(child.CapturedAt.Sub(*parent.CapturedAt).Seconds())
		if deltaSec > editorExportWindow.Seconds() {
			continue
		}
		dist := hashing.HammingDistance(*child.PHash, *parent.PHash)
		if dist > editorExportMaxHamming {
			continue
		}

		confidence := editorExportConfidence
		evidence := map[string]any{
			"editor":                editor,
			"camera_model":          child.CameraModel,
			"capture_delta_seconds": deltaSec,
			"hamming_distance":      dist,
			"match":                 "editor_export_still",
		}
		if dist <= 6 {
			confidence += 0.05
		}
		if child.LensModel != "" && child.LensModel == parent.LensModel {
			confidence += 0.04
			evidence["lens_model"] = child.LensModel
		}
		confidence = math.Round(math.Min(confidence, editorExportCap)*100) / 100

		better := best == nil ||
			confidence > best.Confidence ||
			(confidence == best.Confidence && dist < bestHamming) ||
			(confidence == best.Confidence && dist == bestHamming && deltaSec < bestDelta) ||
			(confidence == best.Confidence && dist == bestHamming && deltaSec == bestDelta && parent.ID < best.ParentID)
		if better {
			best = &Candidate{
				ParentID:          parent.ID,
				ChildID:           child.ID,
				Rel:               inferRelationship(child.FileName, child.FileExt, parent.FileExt),
				Confidence:        confidence,
				Tier:              3,
				Resolver:          "heuristic_spatial_temporal",
				Evidence:          evidence,
				checkCaptureTimes: true,
			}
			bestHamming = dist
			bestDelta = deltaSec
		}
	}
	return best, bestHamming, bestDelta
}

func sameCaptureDay(a, b *time.Time) bool {
	if a == nil || b == nil {
		return false
	}
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

func sameDirectory(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Dir(a) == filepath.Dir(b)
}

// ProjectSidecarResolver parses project sidecar files (.dam.json, .drp, .fcpxml, .edl)
// and emits Tier-1 PROJECT_SIDECAR edges at confidence 1.00.
type ProjectSidecarResolver struct {
	mu       sync.RWMutex
	rewrites []config.PathRewrite
	guard    *storage.Guard
}

// NewProjectSidecarResolver creates a new Tier-1 ProjectSidecarResolver.
func NewProjectSidecarResolver(rewrites []config.PathRewrite, guard *storage.Guard) *ProjectSidecarResolver {
	return &ProjectSidecarResolver{rewrites: rewrites, guard: guard}
}

// SetRewrites dynamically updates the operator prefix rewrites used for resolving paths.
func (r *ProjectSidecarResolver) SetRewrites(rewrites []config.PathRewrite) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rewrites = rewrites
}

// Rewrites returns a snapshot of the configured operator prefix rewrites.
func (r *ProjectSidecarResolver) Rewrites() []config.PathRewrite {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]config.PathRewrite, len(r.rewrites))
	copy(out, r.rewrites)
	return out
}

func (r *ProjectSidecarResolver) Name() string { return "project_sidecar" }
func (r *ProjectSidecarResolver) Tier() int    { return 1 }

func (r *ProjectSidecarResolver) Resolve(ctx context.Context, child Node, lookup Lookup) ([]Candidate, error) {
	candidates, _, err := r.ResolveWithReferences(ctx, child, lookup)
	return candidates, err
}

// ResolveWithReferences parses the project file once and returns both
// resolved lineage candidates and the raw parsed references (non-nil when
// child is a supported project/sidecar file that parsed cleanly).
func (r *ProjectSidecarResolver) ResolveWithReferences(ctx context.Context, child Node, lookup Lookup) ([]Candidate, []projectfile.Reference, error) {
	parser, ok := projectfile.GetParser(child.FilePath)
	if !ok {
		return nil, nil, nil
	}

	if r.guard == nil {
		slog.Warn("project_sidecar resolver missing storage guard", "path", child.FilePath)
		return nil, nil, nil
	}
	f, err := r.guard.OpenRead(child.FilePath)
	if err != nil {
		slog.Warn("project_sidecar resolver unable to open file", "path", child.FilePath, "err", err)
		return nil, nil, nil
	}
	defer func() { _ = f.Close() }()

	refs, err := parser.Parse(ctx, f)
	if err != nil {
		slog.Warn("project_sidecar resolver failed to parse project file", "path", child.FilePath, "err", err)
		return nil, nil, nil
	}

	parsedRefs := make([]projectfile.Reference, len(refs))
	copy(parsedRefs, refs)

	var candidates []Candidate
	seenParents := make(map[int64]bool)

	for _, ref := range refs {
		if ref.RawPath == "" {
			continue
		}

		targetNode := r.resolveReference(ctx, ref.RawPath, child.FilePath, lookup)
		if targetNode == nil || targetNode.ID == child.ID || seenParents[targetNode.ID] {
			continue
		}

		seenParents[targetNode.ID] = true
		candidates = append(candidates, Candidate{
			ParentID:   targetNode.ID,
			ChildID:    child.ID,
			Rel:        "PROJECT_SIDECAR",
			Confidence: 1.00,
			Tier:       1,
			Resolver:   "project_sidecar",
			Evidence: map[string]any{
				"project_file_path": child.FilePath,
				"raw_reference":     ref.RawPath,
				"role":              ref.Role,
			},
		})
	}

	// For .xmp sidecars without explicit internal references (or where references didn't match),
	// link to sibling media sharing the same stem in the same directory (#249).
	if isXMPFile(child.FileName, child.FileExt) {
		stem := child.FilenameStem
		if stem == "" {
			stem = naming.Stem(child.FileName)
		}
		stemsToTry := []string{stem}
		nameWithoutXmp := strings.TrimSuffix(strings.ToLower(child.FileName), ".xmp")
		finderIndex := naming.HasSpaceIndex(child.FileName)
		finderDoubleExt := filepath.Ext(nameWithoutXmp) != "" && naming.HasSpaceIndex(nameWithoutXmp)
		if altStem := naming.Stem(nameWithoutXmp); altStem != "" && altStem != stem {
			stemsToTry = append(stemsToTry, altStem)
		}

		childDir := filepath.Dir(child.FilePath)
		for _, s := range stemsToTry {
			nodes, err := lookup.ByFilenameStem(ctx, s)
			if err != nil {
				continue
			}
			for _, n := range nodes {
				if n.ID == child.ID || seenParents[n.ID] {
					continue
				}
				if isXMPFile(n.FileName, n.FileExt) {
					continue
				}
				if filepath.Dir(n.FilePath) != childDir {
					continue
				}
				// Keep the full numbered name for automatic sidecar links. A
				// Finder-numbered XMP can otherwise pick up the bare sibling
				// through its newly shortened stem (x 2.xmp -> x.dng).
				if finderIndex || finderDoubleExt || naming.Kind(n.FileName) == naming.SuffixIndex {
					rawName := strings.ToLower(n.FileName)
					rawBase := strings.TrimSuffix(rawName, "."+strings.ToLower(n.FileExt))
					matchesFullName := finderDoubleExt && rawName == nameWithoutXmp
					if rawBase != nameWithoutXmp && !matchesFullName {
						continue
					}
				}

				seenParents[n.ID] = true
				candidates = append(candidates, Candidate{
					ParentID:   n.ID,
					ChildID:    child.ID,
					Rel:        "PROJECT_SIDECAR",
					Confidence: 1.00,
					Tier:       1,
					Resolver:   "project_sidecar",
					Evidence: map[string]any{
						"project_file_path": child.FilePath,
						"raw_reference":     n.FileName,
						"role":              "sidecar",
						"match_type":        "same_stem_sibling",
					},
				})
			}
		}
	}

	return candidates, parsedRefs, nil
}

func (r *ProjectSidecarResolver) resolveReference(ctx context.Context, rawPath, childPath string, lookup Lookup) *Node {
	r.mu.RLock()
	rewrites := r.rewrites
	r.mu.RUnlock()
	return resolveReferenceTarget(ctx, rawPath, childPath, 0, rewrites, lookup, "project_sidecar")
}

// resolveReferenceTarget finds the file a stored or parsed reference names.
//
// A published copy usually has its source's file name. A render manifest
// names the clips a film was cut from, so a copy is never a candidate there.
// A project file or evidence payload may really use a copy: an exact path
// reaches it, and a name does when only copies match.
func resolveReferenceTarget(ctx context.Context, rawPath, childPath string, childID int64, rewrites []config.PathRewrite, lookup Lookup, logName string) *Node {
	node, _ := resolveReference(ctx, rawPath, childPath, childID, rewrites, lookup, logName, referenceOptions{})
	return node
}

// referenceOptions narrows resolveReference for ResolveMediaPath. The zero
// value is resolveReferenceTarget's behaviour.
type referenceOptions struct {
	noName   bool
	eligible func(Node) bool
}

// resolveReference is resolveReferenceTarget that also reports whether only
// the file name matched.
func resolveReference(ctx context.Context, rawPath, childPath string, childID int64, rewrites []config.PathRewrite, lookup Lookup, logName string, opts referenceOptions) (*Node, bool) {
	// rawPath may be device input; keep it on one log line.
	oneLine := strings.NewReplacer("\n", "", "\r", "").Replace
	eligible := func(n Node) bool { return opts.eligible == nil || opts.eligible(n) }
	isCopy := func(id int64) bool {
		copied, err := lookup.IsPublishedCopy(ctx, id)
		if err != nil {
			// It stays a candidate, so same-named files stay ambiguous.
			slog.Warn(logName+" published copy check failed", "node_id", id, "err", err)
		}
		return copied
	}
	named := func(node *Node) bool {
		return node != nil && node.ID != childID && eligible(*node) && (logName != renderManifestResolver || !isCopy(node.ID))
	}

	// candidates drops the referring node, and copies as described above.
	candidates := func(nodes []Node) []Node {
		var originals, copies []Node
		for _, n := range nodes {
			switch {
			case n.ID == childID || !eligible(n):
			case isCopy(n.ID):
				copies = append(copies, n)
			default:
				originals = append(originals, n)
			}
		}
		if len(originals) == 0 && logName != renderManifestResolver {
			return copies
		}
		return originals
	}

	// 1. Try exact container path match
	if node, err := lookup.ByPath(ctx, rawPath); err == nil && named(node) {
		return node, false
	}

	// 2. Try operator prefix rewrites
	rewritten := applyPathRewrite(rawPath, rewrites)
	if rewritten != rawPath {
		if node, err := lookup.ByPath(ctx, rewritten); err == nil && named(node) {
			return node, false
		}
	}

	// 3. Try previous paths recorded in node_path_history (rewritten first, then raw)
	var historyPaths []string
	if rewritten != rawPath {
		historyPaths = append(historyPaths, rewritten)
	}
	historyPaths = append(historyPaths, rawPath)
	sawAmbiguous := false
	for _, p := range historyPaths {
		nodes, err := lookup.ByPreviousPath(ctx, p)
		if err != nil {
			continue
		}
		matches := candidates(nodes)
		// A lookup cut off at its cap may hide another match.
		truncated := len(nodes) >= previousPathCandidateCap
		if len(matches) == 1 && !truncated {
			return &matches[0], false
		}
		if len(matches) > 1 || truncated {
			slog.Warn(logName+" ambiguous previous-path reference match skipped",
				"project_file", childPath,
				"raw_reference", oneLine(rawPath),
				"previous_path", oneLine(p),
				"candidate_count", len(matches),
			)
			sawAmbiguous = true
			continue
		}
	}
	if sawAmbiguous || opts.noName {
		return nil, false
	}

	// 4. Fallback matching by filename (basename)
	base := filepath.Base(strings.ReplaceAll(rawPath, "\\", "/"))
	if base != "" && base != "." && base != "/" {
		nodes, err := lookup.ByFileName(ctx, base)
		if err == nil {
			matches := candidates(nodes)
			// As above: a truncated group is not a single match.
			if len(matches) == 1 && len(nodes) < FileNameCandidateCap {
				return &matches[0], true
			}
			if len(matches) > 1 {
				slog.Warn(logName+" ambiguous reference match skipped",
					"project_file", childPath,
					"raw_reference", oneLine(rawPath),
					"candidate_count", len(matches),
				)
			}
		}
	}

	return nil, false
}

func applyPathRewrite(rawPath string, rewrites []config.PathRewrite) string {
	normRaw := strings.ReplaceAll(rawPath, "\\", "/")
	for _, rw := range rewrites {
		normFrom := strings.ReplaceAll(rw.From, "\\", "/")
		if normFrom == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(normRaw), strings.ToLower(normFrom)) {
			rel := normRaw[len(normFrom):]
			to := strings.ReplaceAll(rw.To, "\\", "/")
			if !strings.HasSuffix(to, "/") && !strings.HasPrefix(rel, "/") {
				to += "/"
			}
			return filepath.Clean(to + rel)
		}
	}
	return filepath.Clean(normRaw)
}
