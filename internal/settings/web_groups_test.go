package settings

import (
	"os"
	"regexp"
	"testing"
)

// Every registry group must have a category in the web settings page
// (web/src/components/settings/settingsPages.ts GROUP_TO_CATEGORY); an
// unmapped group falls back to the Server page and logs a warning on every load.
func TestEveryGroupHasAWebCategory(t *testing.T) {
	src, err := os.ReadFile("../../web/src/components/settings/settingsPages.ts")
	if err != nil {
		t.Skipf("web source not available: %v", err)
	}
	m := regexp.MustCompile(`(?s)GROUP_TO_CATEGORY[^{]*\{(.*?)\n\};`).FindSubmatch(src)
	if m == nil {
		t.Fatal("GROUP_TO_CATEGORY not found in settingsPages.ts")
	}
	// CATEGORIES ids: { id: "server", label: ..., section: ... }.
	cats := regexp.MustCompile(`(?s)CATEGORIES[^\[]*\[(.*?)\n\];`).FindSubmatch(src)
	if cats == nil {
		t.Fatal("CATEGORIES not found in settingsPages.ts")
	}
	validCategory := map[string]bool{}
	for _, c := range regexp.MustCompile(`id:\s*"([^"]+)"`).FindAllSubmatch(cats[1], -1) {
		validCategory[string(c[1])] = true
	}
	mapped := map[string]bool{}
	for _, k := range regexp.MustCompile(`(?m)^\s*(?:"([^"]+)"|([A-Za-z]+))\s*:\s*"([^"]+)"`).FindAllSubmatch(m[1], -1) {
		group, cat := string(k[1])+string(k[2]), string(k[3])
		mapped[group] = true
		// An unknown page id silently falls back to the Server page.
		if !validCategory[cat] {
			t.Errorf("GROUP_TO_CATEGORY maps %q to unknown category %q", group, cat)
		}
	}
	if len(validCategory) == 0 || len(mapped) == 0 {
		t.Fatalf("parsed nothing: categories %v, groups %v", validCategory, mapped)
	}
	for _, f := range Fields() {
		if !mapped[f.Group] {
			t.Errorf("settings group %q (field %s) has no entry in GROUP_TO_CATEGORY", f.Group, f.Key)
		}
	}
}
