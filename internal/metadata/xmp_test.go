package metadata

import (
	"strings"
	"testing"
	"time"
)

func TestSidecarXMPCarriesTheCuratedValues(t *testing.T) {
	sidecar := Sidecar{
		NodeID: 42, NodeUUID: "0198ffff-0000-7000-8000-00000000002a",
		WrittenAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Rating:    "4", Label: "Green",
		Title: "Rowers & <light>", Caption: "Two crews",
		Creator: "Jane Doe", Copyright: "(c) Jane Doe",
		Tags:   []string{"river", "rowing"},
		People: []string{"Anna"},
		City:   "Lisbon", State: "Lisboa", Country: "Portugal",
	}
	doc := string(sidecar.XMP())

	for _, want := range []string{
		`xmp:Rating="4"`,
		`xmp:Label="Green"`,
		`photoshop:City="Lisbon"`,
		`photoshop:State="Lisboa"`,
		`photoshop:Country="Portugal"`,
		`branchdam:nodeId="42"`,
		`branchdam:nodeUuid="0198ffff-0000-7000-8000-00000000002a"`,
		`branchdam:marker="` + WriteMarker + `"`,
		`branchdam:writtenAt="2026-12-01T10:00:00Z"`,
		// Values are XML-escaped rather than breaking the packet.
		`Rowers &amp; &lt;light&gt;`,
		`<rdf:li>river</rdf:li>`,
		`<rdf:li>rowing</rdf:li>`,
		`<Iptc4xmpExt:PersonInImage><rdf:Bag>`,
		`<rdf:li>Anna</rdf:li>`,
		// Empty fields are omitted, not written empty.
		`dc:subject`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("XMP document is missing %q:\n%s", want, doc)
		}
	}
	if !strings.Contains(doc, "dc:rights") {
		t.Errorf("XMP document is missing dc:rights:\n%s", doc)
	}
}

func TestSidecarXMPOmitsEmptyAndNonIntegerValues(t *testing.T) {
	doc := string(Sidecar{NodeID: 1, Rating: "not-a-number", Title: "  "}.XMP())
	if strings.Contains(doc, "xmp:Rating") {
		t.Errorf("a non-integer rating must not be written as xmp:Rating:\n%s", doc)
	}
	if strings.Contains(doc, "dc:title") {
		t.Errorf("a blank title must be omitted:\n%s", doc)
	}
	if strings.Contains(doc, "photoshop:City") || strings.Contains(doc, "Iptc4xmpExt:PersonInImage") {
		t.Errorf("empty place and people must be omitted:\n%s", doc)
	}
	// The marker is unconditional: even an asset with nothing curated is
	// identified as a branchDAM-written document.
	if !strings.Contains(doc, `branchdam:marker="`+WriteMarker+`"`) {
		t.Errorf("the provenance marker is missing:\n%s", doc)
	}
}

func TestSidecarFilename(t *testing.T) {
	cases := []struct {
		name, root, filePath, fileName, want string
	}{
		{"relative to the storage root", "/srv/archive", "/srv/archive/2026/07/IMG_1.CR2", "IMG_1.CR2", "2026/07/IMG_1.CR2.xmp"},
		{"root with a trailing slash", "/srv/exports/", "/srv/exports/render/clip.mov", "clip.mov", "render/clip.mov.xmp"},
		{"at the root", "/srv/archive", "/srv/archive/IMG_1.jpg", "IMG_1.jpg", "IMG_1.jpg.xmp"},
		{"outside the root keeps a safe relative name", "/srv/archive", "/mnt/other/IMG_1.jpg", "IMG_1.jpg", "mnt/other/IMG_1.jpg.xmp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SidecarFilename(tc.root, tc.filePath, tc.fileName); got != tc.want {
				t.Errorf("SidecarFilename(%q, %q) = %q, want %q", tc.root, tc.filePath, got, tc.want)
			}
		})
	}
}
