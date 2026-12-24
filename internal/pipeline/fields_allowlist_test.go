package pipeline

import "testing"

// TestExifAllowlistKeepsLightroomCaptions: the XMP-dc and photoshop keys a
// Lightroom/Bridge caption lives in survive ingest (exiftool -G names them
// under the family-0 group "XMP"), so internal/fields can project them.
func TestExifAllowlistKeepsLightroomCaptions(t *testing.T) {
	t.Parallel()
	raw := map[string]string{
		"XMP:Title":       "Harbour",
		"XMP:Description": "Boats at dawn",
		"XMP:Creator":     "Jane Doe",
		"XMP:Rights":      "CC BY 4.0",
		"XMP:Credit":      "Agency",
		"XMP:Unlisted":    "dropped",
	}
	got := selectExifRaw(raw)
	for k, v := range raw {
		if k == "XMP:Unlisted" {
			if _, ok := got[k]; ok {
				t.Errorf("%s kept", k)
			}
			continue
		}
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}
