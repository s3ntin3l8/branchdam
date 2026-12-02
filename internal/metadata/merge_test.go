package metadata

import (
	"encoding/xml"
	"errors"
	"strings"
	"testing"
)

// lightroomSidecar is what Lightroom or Bridge writes: attribute-form
// xmp:Rating, develop settings in a foreign namespace, a second description,
// its own keywords and a comment.
const lightroomSidecar = `<?xpacket begin="` + "\uFEFF" + `" id="W5M0MpCehiHzreSzNTczkc9d"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/" x:xmptk="Adobe XMP Core 7.0">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <!-- keep me -->
  <rdf:Description rdf:about=""
    xmlns:xmp="http://ns.adobe.com/xap/1.0/"
    xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/"
    xmlns:dc="http://purl.org/dc/elements/1.1/"
    xmp:Rating="2"
    xmp:CreatorTool="Adobe Lightroom"
    crs:Exposure2012="+0.35">
   <dc:subject><rdf:Bag><rdf:li>foreign</rdf:li></rdf:Bag></dc:subject>
   <dc:title><rdf:Alt><rdf:li xml:lang="x-default">Old title</rdf:li></rdf:Alt></dc:title>
  </rdf:Description>
  <rdf:Description rdf:about="" xmlns:custom="urn:example:custom/1.0/" custom:Thing="keep"/>
 </rdf:RDF>
</x:xmpmeta>
<?xpacket end="w"?>
`

func TestParseOwnershipRequiresMarkerAndMatchingHash(t *testing.T) {
	doc := Sidecar{NodeID: 1, Owned: true, Rating: "4", Tags: []string{"river"}}.XMP()
	own, ok := ParseOwnership(doc)
	if !ok {
		t.Fatalf("an untouched write must be recognised:\n%s", doc)
	}
	if strings.Join(own.Fields, ",") != "rating" || strings.Join(own.Tags, ",") != "river" {
		t.Errorf("ownership = %+v", own)
	}

	edited := strings.Replace(string(doc), `xmp:Rating="4"`, `xmp:Rating="1"`, 1)
	if _, ok := ParseOwnership([]byte(edited)); ok {
		t.Error("an externally edited rating must break the hash")
	}
	if _, ok := ParseOwnership([]byte(lightroomSidecar)); ok {
		t.Error("a foreign sidecar has no marker")
	}
	otherVersion := strings.Replace(string(doc), WriteMarker, "branchdam/metadata-v9", 1)
	if _, ok := ParseOwnership([]byte(otherVersion)); ok {
		t.Error("an unknown marker version must not be trusted")
	}
}

func TestXMPHashIsStableAndIgnoresNothingElse(t *testing.T) {
	a := Sidecar{NodeID: 1, Owned: true, Tags: []string{"a"}}.XMP()
	b := Sidecar{NodeID: 1, Owned: true, Tags: []string{"a"}}.XMP()
	if string(a) != string(b) {
		t.Error("the same sidecar must render the same bytes")
	}
	if string(a) == string(Sidecar{NodeID: 1, Owned: true, Tags: []string{"b"}}.XMP()) {
		t.Error("different tags must render different bytes")
	}
}

func TestMergeSidecarPreservesForeignFields(t *testing.T) {
	merged, err := MergeSidecar([]byte(lightroomSidecar), Sidecar{
		NodeID: 7, Owned: true, Rating: "5", Tags: []string{"river"},
	})
	if err != nil {
		t.Fatal(err)
	}
	doc := string(merged)
	for _, keep := range []string{
		`xmp:CreatorTool="Adobe Lightroom"`,
		`crs:Exposure2012="+0.35"`,
		`custom:Thing="keep"`,
		`<!-- keep me -->`,
		`<rdf:li>foreign</rdf:li>`,
		`<rdf:li>river</rdf:li>`,
		`Old title`, // the title is not owned: nobody set one in branchDAM
		`xmpmeta`, `<?xpacket end="w"?>`,
	} {
		if !strings.Contains(doc, keep) {
			t.Errorf("merge dropped %q:\n%s", keep, doc)
		}
	}
	if strings.Contains(doc, `xmp:Rating="2"`) || !strings.Contains(doc, `xmp:Rating="5"`) {
		t.Errorf("the owned rating must be replaced:\n%s", doc)
	}
	if _, ok := ParseOwnership(merged); !ok {
		t.Errorf("a merged document must verify:\n%s", doc)
	}

	// Merging again with a changed tag set drops the previous owned tag and
	// keeps the foreign one.
	again, err := MergeSidecar(merged, Sidecar{NodeID: 7, Owned: true, Rating: "5", Tags: []string{"harbour"}})
	if err != nil {
		t.Fatal(err)
	}
	doc = string(again)
	if strings.Contains(doc, `<rdf:li>river</rdf:li>`) {
		t.Errorf("a tag the person removed must leave the sidecar:\n%s", doc)
	}
	for _, keep := range []string{`<rdf:li>foreign</rdf:li>`, `<rdf:li>harbour</rdf:li>`, `crs:Exposure2012`} {
		if !strings.Contains(doc, keep) {
			t.Errorf("second merge dropped %q:\n%s", keep, doc)
		}
	}

	// A field the DAM owned and the person has since cleared is removed.
	cleared, err := MergeSidecar(again, Sidecar{NodeID: 7, Owned: true, Tags: []string{"harbour"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cleared), "xmp:Rating") {
		t.Errorf("a cleared owned rating must be removed:\n%s", cleared)
	}
	if again2, err := MergeSidecar(cleared, Sidecar{NodeID: 7, Owned: true, Tags: []string{"harbour"}}); err != nil || string(again2) != string(cleared) {
		t.Errorf("a merge with nothing new must be byte-stable (err %v)", err)
	}
}

func TestMergeSidecarRefusesWhatItCannotRead(t *testing.T) {
	for name, doc := range map[string]string{
		"not xml":       "this is not xml <",
		"no rdf":        `<?xml version="1.0"?><root/>`,
		"other charset": `<?xml version="1.0" encoding="UTF-16"?><x:xmpmeta xmlns:x="adobe:ns:meta/"/>`,
		"odd keywords":  `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:subject><rdf:Bag><rdf:li rdf:resource="x"><b/></rdf:li></rdf:Bag></dc:subject></rdf:Description></rdf:RDF></x:xmpmeta>`,
	} {
		if _, err := MergeSidecar([]byte(doc), Sidecar{NodeID: 1, Owned: true, Tags: []string{"a"}}); !errors.Is(err, ErrUnmergeable) {
			t.Errorf("%s: err = %v, want ErrUnmergeable", name, err)
		}
	}
}

func TestMergeSidecarOnEmptyFileWritesAFreshDocument(t *testing.T) {
	doc, err := MergeSidecar([]byte("  \n"), Sidecar{NodeID: 1, Owned: true, Tags: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ParseOwnership(doc); !ok {
		t.Error("a fresh document must verify")
	}
}

func TestOwnedTagsWithAmpersandStayWellFormed(t *testing.T) {
	doc := []byte(Sidecar{NodeID: 1, Owned: true, Tags: []string{"B&W", "R&D", "river"}}.XMP())
	if err := xml.Unmarshal(doc, new(struct{ XMLName xml.Name })); err != nil {
		t.Fatalf("sidecar is not well-formed XML: %v", err)
	}
	own, ok := ParseOwnership(doc)
	if !ok {
		t.Fatal("document should be recognised as branchDAM's own")
	}
	if got, want := strings.Join(own.Tags, "|"), "B&W|R&D|river"; got != want {
		t.Fatalf("owned tags = %q, want %q", got, want)
	}
	if _, err := MergeSidecar(doc, Sidecar{NodeID: 1, Owned: true, Tags: []string{"B&W"}}); err != nil {
		t.Fatalf("merge of own document: %v", err)
	}
}
