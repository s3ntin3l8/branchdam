package pipeline

import (
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/metadata"
)

// TestExifRawAllowlistCarriesTheLocationReadKeys pins the scan's
// persistence allowlist against the tags the inheritance plan writes.
//
// The plan writes a location field under one name and reads the same field
// back under exiftool's family-0 name ("XMP-photoshop:City" comes back as
// "XMP:City"). The scan persists the file's OWN tags under those family-0
// names, so the database's view of what a file carries is only as good as
// the allowlist: a read key missing from it is never persisted, the plan
// does not see that the file already names its place, and the resolved
// place is written over it.
//
// The mapping itself is pinned by internal/metadata's TestLocationReadKeys
// (pure, no exiftool). This test is the other half: the pipeline side of
// the same contract, also pure and always run -- the exiftool round trip in
// internal/probe needs exiftool and ffmpeg, so it depends on the host having
// them (CI installs both through .github/ci-probe-tools.sh).
func TestExifRawAllowlistCarriesTheLocationReadKeys(t *testing.T) {
	t.Parallel()
	readKeys := map[string]string{
		"XMP-iptcExt:LocationShownCity": "XMP:LocationShownCity",
		"XMP-photoshop:City":            "XMP:City",
		"XMP-photoshop:State":           "XMP:State",
		"XMP-photoshop:Country":         "XMP:Country",
		"XMP-iptcCore:CountryCode":      "XMP:CountryCode",
	}
	for _, tag := range metadata.LocationTags {
		readKey, ok := readKeys[tag]
		if !ok {
			t.Errorf("no family-0 read key listed for location tag %q", tag)
			continue
		}
		if !exifRawAllowlist[readKey] {
			t.Errorf("exifRawAllowlist does not carry %q (the read key of %q)", readKey, tag)
		}
	}
}
