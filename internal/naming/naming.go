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
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// IsCompanion reports whether a filename is a sidecar, DJI proxy, or AAC audio.
func IsCompanion(filename string) bool {
	ext := path.Ext(filename)
	return isSidecarOrProxy(ext) || strings.EqualFold(ext, ".aac")
}

func isSidecarOrProxy(ext string) bool {
	return mediatype.IsSidecar(ext) || strings.EqualFold(ext, ".lrf")
}

// PreferredCompanionMatch marks an explicit XMP master filename or a video
// matching a DJI companion.
const PreferredCompanionMatch = 2

// CompanionMasterPriority returns 0 for no match, 1 for a matching stem,
// or PreferredCompanionMatch for a stronger match.
func CompanionMasterPriority(masterName, companionName string) int {
	companionExt := path.Ext(companionName)
	companionBase := strings.TrimSuffix(companionName, companionExt)
	masterExt := path.Ext(masterName)
	if !strings.EqualFold(companionExt, ".aac") && isSidecarOrProxy(masterExt) {
		return 0
	}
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
	case ".aac":
		if !mediatype.IsVideo(masterExt) {
			return 0
		}
		if !strings.EqualFold(masterExt, ".lrf") {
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
	// SuffixRole means the stripped suffix was a derivation-role marker:
	// "_edit", "_edit_N", "-edit", "_proxy", "_vN", " copy", an editor's
	// "_panorama"/"_pano"/"-pano", "_upscale"/"_upscaled", "_hdr"/"-hdr", or
	// Lightroom's "-enhanced", "-enhanced-nr", "-enhanced-sr", "-enhanced-rd".
	SuffixRole
)

// indexSuffixRe matches a trailing "-N" or Finder " N" marker (1-2 digits)
// or "(N)" (any digit count). The digit bound preserves camera frame numbers
// such as DSC-0001 and names with years such as Photo 2026.
var indexSuffixRe = regexp.MustCompile(`(?i)(-\d{1,2}|\(\d+\)| \d{1,2})$`)

// roleSuffixRe matches a single trailing derivation-role marker: "_edit",
// "_edit_N", "-edit", "_proxy", "_vN", " copy", plus the names editors give a
// new file made from a source (Luminar Neo "_panorama"/"_upscale", Lightroom
// "-Pano"/"-HDR"/"-Enhanced-NR"/"-Enhanced-SR"/"-Enhanced-RD", "_pano",
// "_hdr", "_upscaled"). Stacked markers ("-HDR-Pano") are stripped one at a
// time by Analyze. A marker is only a marker after other characters, so a
// bare "pano.jpg" or "hdr.jpg" keeps its name. The agent's port of Stem and
// docs/contract/fixtures/filename_stems.json must follow any change here.
var roleSuffixRe = regexp.MustCompile(`(?i)(_edit(_\d+)?|-edit|_proxy|_v\d+| copy|_panorama|[_-]pano|_upscaled?|[_-]hdr|-enhanced(-(nr|sr|rd))?)$`)

// pixelRawBurstRe matches the marker a Google Pixel appends to a RAW+JPEG
// pair: ".RAW-NN", optionally followed by ".COVER", ".ORIGINAL", ".MP" or
// ".MP.COVER" ("PXL_x.RAW-01.COVER.jpg", "PXL_x.RAW-02.ORIGINAL.dng"). The
// bare ".RAW-01" is what an uploaded copy is left with.
var pixelRawBurstRe = regexp.MustCompile(`(?i)\.raw-\d{2}(\.(cover|original|mp(\.cover)?))?$`)

// pixelPrefix is the name every Pixel capture starts with.
const pixelPrefix = "pxl_"

// pixelRawBurstStart returns the index where a Pixel RAW-burst marker starts
// in base, or -1 when base is not a Pixel capture name carrying one.
func pixelRawBurstStart(base string) int {
	if len(base) < len(pixelPrefix) || !strings.EqualFold(base[:len(pixelPrefix)], pixelPrefix) {
		return -1
	}
	match := pixelRawBurstRe.FindStringIndex(base)
	if match == nil {
		return -1
	}
	return match[0]
}

// IsPixelRawBurst reports whether fileName carries a Google Pixel RAW+JPEG
// pair marker (".RAW-01.COVER", ".RAW-02.ORIGINAL", ...).
func IsPixelRawBurst(fileName string) bool {
	base, _ := splitBase(fileName)
	return pixelRawBurstStart(strings.TrimSpace(base)) >= 0
}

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
	base = strings.TrimSpace(base)
	// A Pixel's ".RAW-NN" marker names the file's role in a pair, not a
	// duplicate index, so it is dropped without changing the suffix kind.
	if i := pixelRawBurstStart(base); i >= 0 {
		base = base[:i]
	}
	stem := strings.ToLower(base)

	kind := SuffixNone
	spaceIndex := false
	for {
		if match := indexSuffixRe.FindStringIndex(stem); match != nil {
			spaceIndex = spaceIndex || stem[match[0]] == ' '
			stem = stem[:match[0]]
			kind = SuffixIndex
			continue
		}
		if match := roleSuffixRe.FindStringIndex(stem); match != nil && match[0] > 0 {
			stem = stem[:match[0]]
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
		if match == nil || match[0] == 0 {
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

// FrameSet reports whether fileName matches a frame in a raw card folder.
func FrameSet(sourceFolder, fileName string) (kind string, ok bool) {
	return mediatype.FrameSet(sourceFolder, fileName)
}

// IsFrameName reports whether fileName is named like a frame of a set,
// wherever it lies.
func IsFrameName(fileName string) bool {
	_, _, ok := FrameFile(fileName)
	return ok
}

// IsRenderedFrameSetFolder reports whether relDir's base folder is a set
// folder RenderPath produced for the kind of frame fileName is. relDir is a
// slash-separated directory path relative to the storage location root, or a
// bare folder name.
func IsRenderedFrameSetFolder(relDir, fileName string) bool {
	return mediatype.IsRenderedFrameSetFolder(relDir, fileName)
}

// flatFrameRe matches a DJI frame still wherever it sits, including the "_N"
// an ingest appends to a clashing name.
var flatFrameRe = regexp.MustCompile(`(?i)^(TIMELAPSE|PANO)_([0-9]{4})(_[0-9]+)?\.(jpg|jpeg|dng)$`)

// FlatFrame reports whether fileName looks like a timelapse or panorama frame
// still by its name alone, for frames ingested without their set folder.
func FlatFrame(fileName string) (kind string, number int, ok bool) {
	m := flatFrameRe.FindStringSubmatch(fileName)
	if m == nil {
		return "", 0, false
	}
	number, err := strconv.Atoi(m[2])
	if err != nil {
		return "", 0, false
	}
	kind = "timelapse"
	if strings.EqualFold(m[1], "PANO") {
		kind = "panorama"
	}
	return kind, number, true
}

// IsFrameSetFolder reports whether relDir's base folder is a set folder: a
// camera's card folder, or the kept folder an upload renders (prefixed, or
// unprefixed under a matching kind ancestor within the storage location).
func IsFrameSetFolder(relDir string) bool {
	return mediatype.IsFrameSetFolder(relDir)
}

// FrameInfo identifies one frame of a timelapse or panorama set.
type FrameInfo struct {
	Kind string
	// Folder is the card folder ("001_0189"), also when the file sits in a
	// folder RenderPath named after it.
	Folder string
	Number int
}

// FrameSetMember reports whether fileName, found directly in relDir (a
// slash-separated path relative to the storage location root, or a bare folder
// name), is a frame still of a set.
func FrameSetMember(relDir, fileName string) (FrameInfo, bool) {
	switch strings.ToLower(path.Ext(fileName)) {
	case ".jpg", ".jpeg", ".dng":
	default:
		return FrameInfo{}, false
	}
	base := path.Base(relDir)
	kind, ok := FrameSet(base, fileName)
	cardFolder := base
	if !ok {
		if !IsRenderedFrameSetFolder(relDir, fileName) {
			return FrameInfo{}, false
		}
		kind = mediatype.FrameFileKind(fileName)
		// djiSetFolderRe's "NNN_NNNN".
		cardFolder = base[len(base)-8:]
	}
	_, digits, _ := strings.Cut(fileName, "_")
	number, err := strconv.Atoi(digits[:4])
	if err != nil {
		return FrameInfo{}, false
	}
	return FrameInfo{Kind: kind, Folder: cardFolder, Number: number}, true
}

// FrameFile reads a set frame's kind and number from its file name alone, for
// sets whose files do not sit in a card folder. A name renamed on a clash
// ("PANO_0001_1.JPG") still matches.
func FrameFile(fileName string) (kind string, number int, ok bool) {
	return mediatype.FrameFile(fileName)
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
	// SourceFolder is the name of the file's parent folder. It only affects
	// frame-set files.
	SourceFolder string
	// SourceDir is the file's directory path relative to the storage location
	// root (using "/" separators). When empty, SourceFolder is used.
	SourceDir string
}

func splitBase(name string) (stem, ext string) {
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return name, ""
	}
	return name[:dot], name[dot+1:]
}

var segmentReplacer = strings.NewReplacer(
	"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_",
	"\"", "_", "<", "_", ">", "_", "|", "_",
)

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
	out := segmentReplacer.Replace(s)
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

// TemplateToken describes a placeholder available to template editors.
type TemplateToken struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Example string `json:"example"`
}

var pathTokens = []struct {
	name, label string
	value       func(TemplateVars) string
}{
	{"yyyy", "Year", func(v TemplateVars) string { return v.CapturedAt.Format("2006") }},
	{"mm", "Month", func(v TemplateVars) string { return v.CapturedAt.Format("01") }},
	{"dd", "Day", func(v TemplateVars) string { return v.CapturedAt.Format("02") }},
	{"hh", "Hour", func(v TemplateVars) string { return v.CapturedAt.Format("15") }},
	{"min", "Minute", func(v TemplateVars) string { return v.CapturedAt.Format("04") }},
	{"ss", "Second", func(v TemplateVars) string { return v.CapturedAt.Format("05") }},
	{"camera_make", "Camera make", func(v TemplateVars) string { return v.CameraMake }},
	{"camera_model", "Camera model", func(v TemplateVars) string { return v.CameraModel }},
	{"media_type", "Media type (" + strings.Join(mediatype.Kinds(), ", ") + ")", func(v TemplateVars) string {
		dir := v.SourceDir
		if dir == "" {
			dir = v.SourceFolder
		}
		return mediatype.Classify(dir, v.OriginalName)
	}},
	{"lens_model", "Lens model", func(v TemplateVars) string { return v.LensModel }},
	{"original_name", "Original filename", func(v TemplateVars) string { return v.OriginalName }},
	{"stem", "Filename stem", func(v TemplateVars) string { stem, _ := splitBase(v.OriginalName); return stem }},
	{"ext", "Extension", func(v TemplateVars) string { _, ext := splitBase(v.OriginalName); return ext }},
}

func placeholder(name string) string { return "{" + name + "}" }

// ExampleTemplateVars is the sample used for both the palette and the empty-library preview.
func ExampleTemplateVars() TemplateVars {
	return TemplateVars{
		CapturedAt: time.Date(2025, time.June, 15, 14, 30, 45, 0, time.UTC),
		CameraMake: "Sony", CameraModel: "ILCE-7M4", LensModel: "FE 24-70mm F2.8 GM",
		OriginalName: "DSC01234.ARW",
	}
}

// SupportedTokens returns the placeholder catalog in palette order.
func SupportedTokens() []TemplateToken {
	example := ExampleTemplateVars()
	tokens := make([]TemplateToken, 0, len(pathTokens))
	for _, token := range pathTokens {
		tokens = append(tokens, TemplateToken{
			Name: token.name, Label: token.label, Example: sanitizeSegment(token.value(example)),
		})
	}
	return tokens
}

var placeholderPattern = regexp.MustCompile(`\{[^{}]*\}`)

// ExampleFrameSetVars is the sample timelapse frame shown in the preview.
func ExampleFrameSetVars() TemplateVars {
	return TemplateVars{
		CapturedAt: time.Date(2025, time.June, 15, 14, 30, 45, 0, time.UTC),
		CameraMake: "DJI", CameraModel: "DJI-Pocket-3",
		OriginalName: "TIMELAPSE_0001.JPG", SourceFolder: "001_0189",
	}
}

// ValidatePathTemplate reports the errors that prevent saving a template.
// An empty template selects DefaultPathTemplate, as it does in RenderPath.
func ValidatePathTemplate(tpl string) []string {
	problems := []string{}
	if tpl == "" {
		return problems
	}
	if strings.HasPrefix(tpl, "/") {
		problems = append(problems, "The template must not start with /.")
	}
	for segment := range strings.SplitSeq(tpl, "/") {
		if segment == "." || segment == ".." {
			problems = append(problems, "Path segments \".\" and \"..\" are forbidden.")
			break
		}
	}
	last := tpl[strings.LastIndex(tpl, "/")+1:]
	if !strings.Contains(last, "{original_name}") && !strings.Contains(last, "{stem}") {
		problems = append(problems, "The final segment must include {original_name} or {stem}.")
	}
	known := make(map[string]bool, len(pathTokens))
	for _, token := range pathTokens {
		known[placeholder(token.name)] = true
	}
	for _, match := range placeholderPattern.FindAllString(tpl, -1) {
		if !known[match] {
			problems = append(problems, fmt.Sprintf("Unknown token %q.", match))
			known[match] = true // Report each unknown token once.
		}
	}
	return problems
}

func templateHasMediaTypeFolder(tpl string) bool {
	if tpl == "" {
		tpl = DefaultPathTemplate
	}
	slash := strings.LastIndex(tpl, "/")
	if slash < 0 {
		return false
	}
	for seg := range strings.SplitSeq(tpl[:slash], "/") {
		if seg == "{media_type}" {
			return true
		}
	}
	return false
}

// RenderPath renders a relative path using tpl and vars. A frame-set file
// gets its set's folder, "<kind>_<camera model>_<source folder>" (or
// "<camera model>_<source folder>" when the template has a {media_type}
// folder), between the template's directory and the file name.
func RenderPath(tpl string, vars TemplateVars) string {
	if tpl == "" {
		tpl = DefaultPathTemplate
	}
	if vars.CameraMake == "" {
		vars.CameraMake = "unknown_make"
	}
	if vars.CameraModel == "" {
		vars.CameraModel = "unknown_camera"
	}
	vars.LensModel = strings.TrimSpace(vars.LensModel)
	if vars.LensModel == "" {
		vars.LensModel = "unknown_lens"
	}
	vars.CapturedAt = vars.CapturedAt.UTC()

	replacements := make([]string, 0, 2*len(pathTokens))
	for _, token := range pathTokens {
		replacements = append(replacements, placeholder(token.name), sanitizeSegment(token.value(vars)))
	}
	rendered := strings.NewReplacer(replacements...).Replace(tpl)

	kind, ok := FrameSet(vars.SourceFolder, vars.OriginalName)
	if !ok {
		return rendered
	}
	folder := sanitizeSegment(vars.CameraModel) + "_" + vars.SourceFolder
	if !templateHasMediaTypeFolder(tpl) {
		folder = kind + "_" + folder
	}
	name := strings.LastIndex(rendered, "/") + 1
	return rendered[:name] + folder + "/" + rendered[name:]
}

// RenderPathKeepingSetFolder renders tpl for an already-filed file, keeping
// its rendered frame-set folder between the rendered directory and the file
// name when SourceDir (or SourceFolder) is one, adding or dropping the
// "<kind>_" prefix to match tpl. Any caller rendering an existing node's
// target path (such as the path preview or re-path) must use this instead of
// RenderPath so the two cannot drift.
func RenderPathKeepingSetFolder(tpl string, vars TemplateVars) string {
	rendered := RenderPath(tpl, vars)
	dir := vars.SourceDir
	if dir == "" {
		dir = vars.SourceFolder
	}
	if IsRenderedFrameSetFolder(dir, vars.OriginalName) {
		folder := mediatype.StripFrameKindPrefix(path.Base(dir))
		if !templateHasMediaTypeFolder(tpl) {
			folder = mediatype.FrameFileKind(vars.OriginalName) + "_" + folder
		}
		return path.Join(path.Dir(rendered), folder, path.Base(rendered))
	}
	return rendered
}

// filenameDatePatterns are the camera and messenger file names that carry
// their capture date. Each captures year, month, day and, when present, hour,
// minute and second. A name may continue after the match only with a
// non-digit, so a longer digit run is not misread as a date.
var filenameDatePatterns = []*regexp.Regexp{
	// WhatsApp: IMG-20260817-WA0002.jpg, VID-20260817-WA0001.mp4 (date only).
	regexp.MustCompile(`^(?i:IMG|VID)-(\d{4})(\d{2})(\d{2})-WA\d{4,}(?:\D|$)`),
	// Android screenshots: Screenshot_20260817-143005.png
	regexp.MustCompile(`^Screenshot_(\d{4})(\d{2})(\d{2})-(\d{2})(\d{2})(\d{2})(?:\D|$)`),
	// Screenshot_2026-08-17-14-30-05-123_app.jpg
	regexp.MustCompile(`^Screenshot_(\d{4})-(\d{2})-(\d{2})-(\d{2})-(\d{2})-(\d{2})(?:\D|$)`),
	// Pixel: PXL_20260817_143005123.jpg (trailing milliseconds)
	regexp.MustCompile(`^PXL_(\d{4})(\d{2})(\d{2})_(\d{2})(\d{2})(\d{2})\d{3}(?:\D|$)`),
	// Android camera: IMG_20260817_143005.jpg
	regexp.MustCompile(`^IMG_(\d{4})(\d{2})(\d{2})_(\d{2})(\d{2})(\d{2})(?:\D|$)`),
}

// CaptureTimeFromFilename reads a capture date from a known camera or
// messenger file name. A name with only a date yields that day at 12:00. The
// time carries no zone: it is a wall-clock time returned in UTC, like an
// EXIF time without an offset, so the caller resolves the zone. ok is false
// for any other name and for an impossible date such as month 13 or Feb 30.
func CaptureTimeFromFilename(fileName string) (t time.Time, ok bool) {
	base := path.Base(strings.ReplaceAll(fileName, `\`, "/"))
	for _, re := range filenameDatePatterns {
		m := re.FindStringSubmatch(base)
		if m == nil {
			continue
		}
		n := make([]int, 6)
		n[3] = 12 // date-only names land at noon
		for i := 1; i < len(m); i++ {
			n[i-1], _ = strconv.Atoi(m[i])
		}
		if n[0] < 1990 || n[0] > 2099 {
			return time.Time{}, false
		}
		t = time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], n[5], 0, time.UTC)
		// time.Date normalizes overflow (Feb 30 -> Mar 2); reject that.
		if t.Year() != n[0] || int(t.Month()) != n[1] || t.Day() != n[2] ||
			t.Hour() != n[3] || t.Minute() != n[4] || t.Second() != n[5] {
			return time.Time{}, false
		}
		return t, true
	}
	return time.Time{}, false
}
