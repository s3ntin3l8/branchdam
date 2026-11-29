package settings

import (
	"os"
	"regexp"
	"testing"
)

// Every registry group must have a category in the web settings page
// (web/src/pages/SettingsPage.tsx GROUP_TO_CATEGORY); an unmapped group
// renders under the wrong heading and logs a warning on every load.
func TestEveryGroupHasAWebCategory(t *testing.T) {
	src, err := os.ReadFile("../../web/src/pages/SettingsPage.tsx")
	if err != nil {
		t.Skipf("web source not available: %v", err)
	}
	m := regexp.MustCompile(`(?s)GROUP_TO_CATEGORY[^{]*\{(.*?)\n\};`).FindSubmatch(src)
	if m == nil {
		t.Fatal("GROUP_TO_CATEGORY not found in SettingsPage.tsx")
	}
	mapped := map[string]bool{}
	for _, k := range regexp.MustCompile(`(?m)^\s*(?:"([^"]+)"|([A-Za-z]+))\s*:`).FindAllSubmatch(m[1], -1) {
		mapped[string(k[1])+string(k[2])] = true
	}
	for _, f := range Fields() {
		if !mapped[f.Group] {
			t.Errorf("settings group %q (field %s) has no entry in GROUP_TO_CATEGORY", f.Group, f.Key)
		}
	}
}
