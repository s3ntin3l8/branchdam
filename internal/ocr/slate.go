package ocr

import (
	"regexp"
	"strings"
)

// Slate patterns are deliberately loose: crews write "Scene 12 Take 3",
// "SZENE 12 TAKE 3", "Scene: 12, Take: 3" and "SCENE #12 - TAKE #3". The
// proposal only fills a value the file itself does not set, so a false
// positive is cheap; a strict pattern would miss real slates.
var (
	scenePattern = regexp.MustCompile(`(?i)\bs[cz]ene\b\s*[:#-]?\s*([[:alnum:]]+)`)
	takePattern  = regexp.MustCompile(`(?i)\btake\b\s*[:#-]?\s*([[:alnum:]]+)`)
)

// SlateSceneTake reads a Scene/Take pair out of the recognised lines of a
// slate. It returns false when either half is absent, so a sign that says
// only "Scene 12" does not invent a take.
func SlateSceneTake(lines []string) (scene, take string, ok bool) {
	if len(lines) == 0 {
		return "", "", false
	}
	text := strings.Join(lines, " ")
	sceneMatch := scenePattern.FindStringSubmatch(text)
	takeMatch := takePattern.FindStringSubmatch(text)
	if len(sceneMatch) < 2 || len(takeMatch) < 2 {
		return "", "", false
	}
	return sceneMatch[1], takeMatch[1], true
}
