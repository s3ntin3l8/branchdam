package mediatype

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// frameNames lists the numbered stills that form a camera frame set.
var frameNames = []struct {
	kind string
	file *regexp.Regexp
}{
	{"timelapse", regexp.MustCompile(`(?i)^TIMELAPSE_[0-9]{4}\.[A-Za-z0-9]+$`)},
	{"panorama", regexp.MustCompile(`(?i)^PANO_[0-9]{4}\.[A-Za-z0-9]+$`)},
}

var djiSetFolderRe = regexp.MustCompile(`^[0-9]{3}_[0-9]{4}$`)

// collisionSuffixRe matches the "_N" an upload or scan appends to a clashing
// name.
var collisionSuffixRe = regexp.MustCompile(`_[0-9]+(\.[A-Za-z0-9]+)$`)

// FrameSet reports whether fileName matches a frame in the raw card folder.
func FrameSet(sourceFolder, fileName string) (kind string, ok bool) {
	if !djiSetFolderRe.MatchString(sourceFolder) {
		return "", false
	}
	kind = frameNameKind(fileName, false)
	return kind, kind != ""
}

// IsRenderedFrameSetFolder reports whether relDir's base folder is a kept set
// folder ("<kind>_<model>_<source folder>", or "<model>_<source folder>" when
// an ancestor folder within the storage location is named <kind>) of the
// frame's kind. relDir is a slash-separated directory path relative to the
// storage location root, or a bare folder name.
func IsRenderedFrameSetFolder(relDir, fileName string) bool {
	base := path.Base(relDir)
	if kind := renderedFrameSetKind(base); kind != "" {
		return frameNameKind(fileName, true) == kind
	}
	if !hasModelAndCardSuffix(base) {
		return false
	}
	kind := frameNameKind(fileName, true)
	return kind != "" && hasAncestorFolder(relDir, kind)
}

// IsFrameSetFolder reports whether relDir's base folder names a raw or kept
// camera frame set (including an unprefixed "<model>_<card>" folder under a
// "timelapse" or "panorama" ancestor within the storage location).
func IsFrameSetFolder(relDir string) bool {
	base := path.Base(relDir)
	if djiSetFolderRe.MatchString(base) || renderedFrameSetKind(base) != "" {
		return true
	}
	if !hasModelAndCardSuffix(base) {
		return false
	}
	for _, frame := range frameNames {
		if hasAncestorFolder(relDir, frame.kind) {
			return true
		}
	}
	return false
}

// StripFrameKindPrefix removes the "<kind>_" prefix from a prefixed set folder
// name, returning "<model>_<card>" unchanged if folder is already unprefixed.
func StripFrameKindPrefix(folder string) string {
	if renderedFrameSetKind(folder) != "" {
		_, rest, _ := strings.Cut(folder, "_")
		return rest
	}
	return folder
}

func hasModelAndCardSuffix(folder string) bool {
	start := len(folder) - len("000_0000")
	return start > 1 && folder[start-1] == '_' && djiSetFolderRe.MatchString(folder[start:])
}

func hasAncestorFolder(relDir, name string) bool {
	parent := path.Dir(path.Clean(relDir))
	if parent == "." || parent == "/" || parent == "" {
		return false
	}
	for seg := range strings.SplitSeq(parent, "/") {
		if seg == name {
			return true
		}
	}
	return false
}

func renderedFrameSetKind(folder string) string {
	kind, rest, ok := strings.Cut(folder, "_")
	// The model may contain underscores. The card folder is the last 8 bytes.
	start := len(rest) - len("000_0000")
	if !ok || start <= 0 || rest[start-1] != '_' || !djiSetFolderRe.MatchString(rest[start:]) {
		return ""
	}
	for _, frame := range frameNames {
		if frame.kind == kind {
			return kind
		}
	}
	return ""
}

// FrameFile returns the kind and number of a frame by its name alone,
// including names with a collision suffix.
func FrameFile(fileName string) (kind string, number int, ok bool) {
	kind = frameNameKind(fileName, true)
	if kind == "" {
		return "", 0, false
	}
	_, digits, _ := strings.Cut(fileName, "_")
	number, err := strconv.Atoi(digits[:4])
	return kind, number, err == nil
}

// FrameFileKind returns the kind of a frame still by filename alone, or "".
// The asset filter uses it after identifying set membership through FRAME_OF.
func FrameFileKind(fileName string) string {
	if !isFrameStill(fileName) {
		return ""
	}
	return frameNameKind(fileName, true)
}

func frameNameKind(fileName string, allowCollisionSuffix bool) string {
	for _, frame := range frameNames {
		if frame.file.MatchString(fileName) {
			return frame.kind
		}
	}
	if allowCollisionSuffix {
		return frameNameKind(collisionSuffixRe.ReplaceAllString(fileName, "$1"), false)
	}
	return ""
}

func isFrameStill(fileName string) bool {
	switch strings.ToLower(path.Ext(fileName)) {
	case ".jpg", ".jpeg", ".dng":
		return true
	default:
		return false
	}
}
