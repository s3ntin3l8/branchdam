package metadata

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// BranchdamNamespace is the XMP namespace branchDAM owns. The metadata export
// writes its provenance attributes under it, and the opt-in sidecar
// write-back (issue #745) reuses the same namespace, so an editor round-trip
// can tell a document branchDAM wrote from one written by Lightroom, Bridge
// or anything else.
const BranchdamNamespace = "https://branchdam.local/ns/1.0/"

// WriteMarker is the value branchdam:marker carries. It is versioned: a
// future document format bump changes it, so a writer can recognise (and
// refuse to overwrite) a marker it does not understand.
const WriteMarker = "branchdam/metadata-v1"

// The other vocabularies the export emits, per XMP's standard prefixes.
const (
	nsRDF         = "http://www.w3.org/1999/02/22-rdf-syntax-ns#"
	nsDC          = "http://purl.org/dc/elements/1.1/"
	nsXMP         = "http://ns.adobe.com/xap/1.0/"
	nsLightroom   = "http://ns.adobe.com/lightroom/1.0/"
	nsPhotoshop   = "http://ns.adobe.com/photoshop/1.0/"
	nsIptc4xmpExt = "http://iptc.org/std/Iptc4xmpExt/2008-02-29/"
	nsXML         = "http://www.w3.org/XML/1998/namespace"
	rdfAbout      = ""
	xDefault      = "x-default"
)

// Sidecar is the curated metadata branchDAM exports for one asset as a
// standalone XMP document. Every field is the effective value (a person's
// edit outranks the file's own): the export never re-derives metadata on its
// own. Empty fields are omitted from the document rather than written as
// empty, so an editor shows no value where branchDAM has none.
type Sidecar struct {
	// NodeID and NodeUUID identify the asset this document describes. The
	// numeric id is the server-local node id; the UUID is the stable
	// identity an editor round-trip (or a re-scan) can match on.
	NodeID   int64
	NodeUUID string
	// WrittenAt is when the document was produced.
	WrittenAt time.Time

	Rating    string // asset_fields rating, an integer when valid
	Label     string // asset_fields label, e.g. "Red"
	Title     string // dc:title
	Caption   string // dc:description
	Creator   string // dc:creator
	Copyright string // dc:rights

	Tags   []string // dc:subject and lr:hierarchicalSubject
	People []string // Iptc4xmpExt:PersonInImage

	City    string // photoshop:City, from node_locations
	State   string // photoshop:State (node_locations.admin1)
	Country string // photoshop:Country
}

// XMP returns s as a standalone XMP packet: an x:xmpmeta wrapper around one
// rdf:Description, which is what Lightroom, Bridge and exiftool read from a
// .xmp file.
func (s Sidecar) XMP() []byte {
	var b strings.Builder
	b.WriteString(`<?xpacket begin="` + "\uFEFF" + `" id="W5M0MpCehiHzreSzNTczkc9d"?>` + "\n")
	b.WriteString(`<x:xmpmeta xmlns:x="adobe:ns:meta/" x:xmptk="branchDAM">` + "\n")
	b.WriteString(` <rdf:RDF xmlns:rdf="` + nsRDF + `">` + "\n")
	b.WriteString(`  <rdf:Description rdf:about="` + rdfAbout + `"` + "\n")
	b.WriteString(`    xmlns:dc="` + nsDC + `"` + "\n")
	b.WriteString(`    xmlns:xmp="` + nsXMP + `"` + "\n")
	b.WriteString(`    xmlns:lr="` + nsLightroom + `"` + "\n")
	b.WriteString(`    xmlns:photoshop="` + nsPhotoshop + `"` + "\n")
	b.WriteString(`    xmlns:Iptc4xmpExt="` + nsIptc4xmpExt + `"` + "\n")
	b.WriteString(`    xmlns:branchdam="` + BranchdamNamespace + `"`)

	if rating, ok := ratingInteger(s.Rating); ok {
		b.WriteString("\n" + `    xmp:Rating="` + rating + `"`)
	}
	if v := strings.TrimSpace(s.Label); v != "" {
		b.WriteString("\n" + `    xmp:Label="` + escape(v) + `"`)
	}
	for _, attr := range []struct{ name, value string }{
		{"photoshop:City", s.City},
		{"photoshop:State", s.State},
		{"photoshop:Country", s.Country},
	} {
		if v := strings.TrimSpace(attr.value); v != "" {
			b.WriteString("\n" + `    ` + attr.name + `="` + escape(v) + `"`)
		}
	}
	// The provenance marker: which branchDAM node this document describes and
	// that branchDAM wrote it (BranchdamNamespace + WriteMarker are the
	// contract the sidecar write-back reuses).
	b.WriteString("\n" + `    branchdam:nodeId="` + strconv.FormatInt(s.NodeID, 10) + `"`)
	if s.NodeUUID != "" {
		b.WriteString("\n" + `    branchdam:nodeUuid="` + escape(s.NodeUUID) + `"`)
	}
	b.WriteString("\n" + `    branchdam:marker="` + WriteMarker + `"`)
	if !s.WrittenAt.IsZero() {
		b.WriteString("\n" + `    branchdam:writtenAt="` + s.WrittenAt.UTC().Format(time.RFC3339) + `"`)
	}
	b.WriteString(">\n")

	writeAlt := func(tag, value string) {
		if v := strings.TrimSpace(value); v != "" {
			b.WriteString("   <" + tag + "><rdf:Alt><rdf:li xml:lang=\"" + xDefault + "\">" + escape(v) + "</rdf:li></rdf:Alt></" + tag + ">\n")
		}
	}
	writeSeq := func(tag, value string) {
		if v := strings.TrimSpace(value); v != "" {
			b.WriteString("   <" + tag + "><rdf:Seq><rdf:li>" + escape(v) + "</rdf:li></rdf:Seq></" + tag + ">\n")
		}
	}
	writeBag := func(tag string, values []string) {
		var items []string
		for _, value := range values {
			if v := strings.TrimSpace(value); v != "" {
				items = append(items, v)
			}
		}
		if len(items) == 0 {
			return
		}
		b.WriteString("   <" + tag + "><rdf:Bag>\n")
		for _, v := range items {
			b.WriteString("    <rdf:li>" + escape(v) + "</rdf:li>\n")
		}
		b.WriteString("   </rdf:Bag></" + tag + ">\n")
	}

	writeAlt("dc:title", s.Title)
	writeSeq("dc:creator", s.Creator)
	writeAlt("dc:description", s.Caption)
	writeAlt("dc:rights", s.Copyright)
	// A flat tag is a one-level keyword, so it belongs in the hierarchical
	// list too: that is the list Lightroom's keyword panel reads.
	writeBag("dc:subject", s.Tags)
	writeBag("lr:hierarchicalSubject", s.Tags)
	writeBag("Iptc4xmpExt:PersonInImage", s.People)

	b.WriteString("  </rdf:Description>\n")
	b.WriteString(" </rdf:RDF>\n")
	b.WriteString("</x:xmpmeta>\n")
	b.WriteString(`<?xpacket end="w"?>` + "\n")
	return []byte(b.String())
}

// ratingInteger returns value as an XMP rating (an integer) when it is one.
// A file can carry anything in XMP:Rating; xmp:Rating must stay an integer,
// so a value that is not one is left out of the document instead of making
// the packet invalid.
func ratingInteger(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return "", false
	}
	return strconv.Itoa(n), true
}

// escape escapes a value for XMP element text and attribute values.
func escape(value string) string {
	var b strings.Builder
	if err := xml.EscapeText(&b, []byte(value)); err != nil {
		// strings.Builder never fails; keep the signature honest anyway.
		return ""
	}
	return b.String()
}

// SidecarFilename is the entry name the export gives a node's XMP document:
// the asset's path relative to its storage-location root, with ".xmp"
// appended. Keeping the directories makes two assets with the same file name
// in different folders distinct entries; "<filename>.xmp" beside the
// original is the naming the repository already ingests as a sidecar
// (e.g. DSC_0001.NEF.xmp).
func SidecarFilename(rootPath, filePath, fileName string) string {
	rel := filePath
	if root := strings.TrimSuffix(rootPath, "/"); root != "" {
		if rest, ok := strings.CutPrefix(filePath, root+"/"); ok {
			rel = rest
		}
	}
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		rel = fileName
	}
	return fmt.Sprintf("%s.xmp", rel)
}
