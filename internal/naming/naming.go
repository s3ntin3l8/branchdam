// Package naming is the single owner of filename-stem normalization --
// shared by internal/pipeline (which computes and stores media_nodes.
// filename_stem at insert time) and internal/graph (whose FilenameStemResolver
// both compares stems and needs to know WHY a stem is shorter than the
// filename it came from). A leaf package is required here because
// internal/pipeline already imports internal/graph, so internal/graph
// cannot import back -- see hashing/probe/projectfile/prune for the same
// leaf-package idiom elsewhere in this repo.
package naming

import (
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// IsCompanion reports whether a filename is a sidecar or DJI proxy.
func IsCompanion(filename string) bool {
	ext := path.Ext(filename)
	return mediatype.IsSidecar(ext) || strings.EqualFold(ext, ".lrf")
}

// PreferredCompanionMatch marks an explicit XMP master filename or a video
// matching a DJI companion.
const PreferredCompanionMatch = 2

// CompanionMasterPriority returns 0 for no match, 1 for a matching stem,
// or PreferredCompanionMatch for a stronger match.
func CompanionMasterPriority(masterName, companionName string) int {
	if IsCompanion(masterName) {
		return 0
	}
	companionExt := path.Ext(companionName)
	companionBase := strings.TrimSuffix(companionName, companionExt)
	masterExt := path.Ext(masterName)
	if strings.EqualFold(companionExt, ".xmp") && strings.EqualFold(masterName, companionBase) {
		return PreferredCompanionMatch
	}
	if !strings.EqualFold(strings.TrimSuffix(masterName, masterExt), companionBase) {
		return 0
	}
	switch strings.ToLower(companionExt) {
	case ".srt", ".lrf":
		if mediatype.IsVideo(masterExt) {
			return PreferredCompanionMatch
		}
	}
	return 1
}

// SuffixKind classifies the suffix Analyze stripped off a filename, if any.
// This is what internal/graph's FilenameStemResolver gates on: an "index"
// suffix asserts "I am a duplicate of some other file," which only makes
// sense if that other (bare) file actually exists; a "role" suffix asserts
// "I am a specific derivation of some other file" and carries no such
// requirement -- collapsing role-suffixed siblings to a shared stem is the
// resolver's whole point.
type SuffixKind int

const (
	// SuffixNone means fileName's stem is the filename itself (after
	// extension/case/whitespace normalization) -- nothing was stripped.
	SuffixNone SuffixKind = iota
	// SuffixIndex means the stripped suffix was a "-N", "(N)", or " N" duplicate
	// index (OS auto-rename, or an unpadded camera/human counter).
	SuffixIndex
	// SuffixRole means the stripped suffix was an "_edit", "_edit_N",
	// "_proxy", "_vN", or " copy" derivation-role marker.
	SuffixRole
)

// indexSuffixRe matches a trailing "-N" or Finder " N" marker (1-2 digits)
// or "(N)" (any digit count). The digit bound preserves camera frame numbers
// such as DSC-0001 and names with years such as Photo 2026.
var indexSuffixRe = regexp.MustCompile(`(?i)(-\d{1,2}|\(\d+\)| \d{1,2})$`)

// roleSuffixRe matches a single trailing derivation-role marker.
var roleSuffixRe = regexp.MustCompile(`(?i)(_edit(_\d+)?|_proxy|_v\d+| copy)$`)

// Analyze strips the extension, lowercases, trims whitespace, and repeatedly
// strips one trailing index or role marker at a time. When it strips markers of
// both kinds ("photo-2_edit.jpg"), the returned SuffixKind is SuffixIndex:
// index ambiguity (does an anchor exist?) dominates over role ambiguity,
// since index is the one that changes resolver behavior.
func Analyze(fileName string) (string, SuffixKind) {
	stem, kind, _ := analyze(fileName)
	return stem, kind
}

func analyze(fileName string) (string, SuffixKind, bool) {
	base, _ := splitBase(fileName)
	stem := strings.ToLower(strings.TrimSpace(base))

	kind := SuffixNone
	spaceIndex := false
	for {
		if match := indexSuffixRe.FindStringIndex(stem); match != nil {
			spaceIndex = spaceIndex || stem[match[0]] == ' '
			stem = stem[:match[0]]
			kind = SuffixIndex
			continue
		}
		if stripped := roleSuffixRe.ReplaceAllString(stem, ""); stripped != stem {
			stem = stripped
			if kind == SuffixNone {
				kind = SuffixRole
			}
			continue
		}
		break
	}
	return stem, kind, spaceIndex
}

// Stem returns fileName's normalized filename stem.
func Stem(fileName string) string {
	stem, _ := Analyze(fileName)
	return stem
}

// Kind returns the SuffixKind Analyze classified fileName's stripped
// suffix as (SuffixNone if nothing was stripped).
func Kind(fileName string) SuffixKind {
	_, kind := Analyze(fileName)
	return kind
}

// SpaceIndexedBase returns the basename through its Finder duplicate marker
// and the kind of any trailing role suffix, for comparisons that keep the
// number as part of the name. An empty base means there is no such match.
func SpaceIndexedBase(fileName string) (string, SuffixKind) {
	base, _ := splitBase(fileName)
	roleBase := strings.TrimRightFunc(base, unicode.IsSpace)
	kind := SuffixNone
	for {
		match := roleSuffixRe.FindStringIndex(roleBase)
		if match == nil {
			break
		}
		base = roleBase[:match[0]]
		roleBase = base
		kind = SuffixRole
	}
	if strings.HasPrefix(indexSuffixRe.FindString(strings.TrimSpace(base)), " ") {
		return base, kind
	}
	return "", SuffixNone
}

// HasSpaceIndex reports whether normalization stripped a Finder duplicate
// marker, including one followed by another recognized suffix.
func HasSpaceIndex(fileName string) bool {
	_, _, spaceIndex := analyze(fileName)
	return spaceIndex
}

// DefaultPathTemplate is the canonical folder and file naming template.
const DefaultPathTemplate = "{yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original_name}"

// TemplateVars holds placeholder values for RenderPath.
type TemplateVars struct {
	CapturedAt   time.Time
	CameraMake   string
	CameraModel  string
	LensModel    string
	OriginalName string
}

func splitBase(name string) (stem, ext string) {
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return name, ""
	}
	return name[:dot], name[dot+1:]
}

// sanitizeSegment makes s safe to use as a single path segment.
//
// Separators and the characters Windows forbids in a filename are
// replaced with "_". A segment that is nothing but dots is replaced too:
// "." and ".." are relative-path segments, so a segment that is one of
// them walks out of the directory it was meant to name.
//
// That is not hypothetical here. The camera model comes from EXIF
// metadata, which whoever wrote the file controls, and the naming
// template is operator-configurable (ingest.namingTemplate): a template
// of "{camera_model}/{original_name}" with a camera model of ".."
// renders "../IMG.jpg". The upload engine's filepath.IsLocal check
// catches the escape today -- this is the layer that stops the bad
// segment from ever being rendered in the first place.
func sanitizeSegment(s string) string {
	if s == "" {
		return s
	}
	replacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_",
		"\"", "_", "<", "_", ">", "_", "|", "_",
	)
	out := replacer.Replace(s)
	// "." and ".." (and "..." and so on) are relative path segments.
	//
	// Trailing SPACES count too. Win32 strips trailing dots AND trailing
	// spaces from a path segment before it resolves it, so ".. " is ".." to
	// the filesystem -- while filepath.IsLocal compares a segment to ".."
	// exactly and lets ".. " through. Trimming both characters catches the
	// trailing-byte variant here, where it can still be replaced, instead of
	// leaving it to the upload engine's IsLocal check.
	if strings.Trim(out, ". ") == "" {
		return strings.Repeat("_", len(out))
	}
	return out
}

// RenderPath renders a relative path using tpl and vars.
func RenderPath(tpl string, vars TemplateVars) string {
	if tpl == "" {
		tpl = DefaultPathTemplate
	}
	cameraMake := vars.CameraMake
	if cameraMake == "" {
		cameraMake = "unknown_make"
	}
	cameraModel := vars.CameraModel
	if cameraModel == "" {
		cameraModel = "unknown_camera"
	}
	lensModel := strings.TrimSpace(vars.LensModel)
	if lensModel == "" {
		lensModel = "unknown_lens"
	}
	stem, ext := splitBase(vars.OriginalName)
	mediaType := "other"
	switch {
	case mediatype.IsVideo(ext):
		mediaType = "video"
	case mediatype.IsImage(ext):
		mediaType = "photo"
	}
	capturedAt := vars.CapturedAt.UTC()

	replacer := strings.NewReplacer(
		"{yyyy}", capturedAt.Format("2006"),
		"{mm}", capturedAt.Format("01"),
		"{dd}", capturedAt.Format("02"),
		"{hh}", capturedAt.Format("15"),
		"{min}", capturedAt.Format("04"),
		"{ss}", capturedAt.Format("05"),
		"{camera_make}", sanitizeSegment(cameraMake),
		"{camera_model}", sanitizeSegment(cameraModel),
		"{media_type}", mediaType,
		"{lens_model}", sanitizeSegment(lensModel),
		"{original_name}", sanitizeSegment(vars.OriginalName),
		"{stem}", sanitizeSegment(stem),
		"{ext}", sanitizeSegment(ext),
	)
	return replacer.Replace(tpl)
}
