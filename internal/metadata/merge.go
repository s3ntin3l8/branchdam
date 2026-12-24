package metadata

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// ErrUnmergeable is returned by MergeSidecar when the existing document is not
// one it can edit without risking another tool's data: not well-formed XML,
// not an XMP packet, a charset it cannot read, or a keyword list it does not
// understand. The caller leaves the file alone.
var ErrUnmergeable = errors.New("metadata: existing sidecar cannot be merged safely")

type nodeKind int

const (
	kindElem nodeKind = iota
	kindText
	kindRaw
)

// xnode is one node of the sidecar parsed at token level. Names keep the
// prefixes the file used (xml.Decoder.RawToken), so serialising writes them
// back as they were; the resolved namespace URIs only drive decisions.
type xnode struct {
	kind    nodeKind
	name    xml.Name // Space is the prefix as written
	uri     string
	attrs   []xml.Attr
	attrURI []string
	kids    []*xnode
	text    string // kindText: unescaped text; kindRaw: verbatim output
}

// parseXMLTree reads doc into a virtual root whose kids are the top-level
// nodes. Everything RawToken reports is kept, so comments, processing
// instructions (the xpacket markers) and whitespace survive a merge.
func parseXMLTree(doc []byte) (*xnode, error) {
	dec := xml.NewDecoder(bytes.NewReader(doc))
	root := &xnode{kind: kindElem}
	type frame struct {
		n     *xnode
		scope map[string]string
	}
	stack := []frame{{root, map[string]string{"xml": nsXML}}}
	for {
		tok, err := dec.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnmergeable, err)
		}
		top := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			scope := make(map[string]string, len(top.scope)+2)
			for k, v := range top.scope {
				scope[k] = v
			}
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "xmlns":
					scope[a.Name.Local] = a.Value
				case a.Name.Space == "" && a.Name.Local == "xmlns":
					scope[""] = a.Value
				}
			}
			n := &xnode{kind: kindElem, name: t.Name, attrs: t.Attr, uri: scope[t.Name.Space]}
			for _, a := range t.Attr {
				uri := ""
				if a.Name.Space != "" && a.Name.Space != "xmlns" {
					uri = scope[a.Name.Space]
				}
				n.attrURI = append(n.attrURI, uri)
			}
			top.n.kids = append(top.n.kids, n)
			stack = append(stack, frame{n, scope})
		case xml.EndElement:
			if len(stack) < 2 || top.n.name != t.Name {
				return nil, fmt.Errorf("%w: mismatched </%s>", ErrUnmergeable, t.Name.Local)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			top.n.kids = append(top.n.kids, &xnode{kind: kindText, text: string(t)})
		case xml.Comment:
			top.n.kids = append(top.n.kids, &xnode{kind: kindRaw, text: "<!--" + string(t) + "-->"})
		case xml.ProcInst:
			raw := "<?" + t.Target
			if len(t.Inst) > 0 {
				raw += " " + string(t.Inst)
			}
			top.n.kids = append(top.n.kids, &xnode{kind: kindRaw, text: raw + "?>"})
		case xml.Directive:
			top.n.kids = append(top.n.kids, &xnode{kind: kindRaw, text: "<!" + string(t) + ">"})
		}
	}
	if len(stack) != 1 {
		return nil, fmt.Errorf("%w: unclosed element", ErrUnmergeable)
	}
	return root, nil
}

func qname(n xml.Name) string {
	if n.Space == "" {
		return n.Local
	}
	return n.Space + ":" + n.Local
}

func (n *xnode) write(b *strings.Builder) {
	switch n.kind {
	case kindText:
		b.WriteString(escape(n.text))
	case kindRaw:
		b.WriteString(n.text)
	default:
		if n.name.Local == "" { // the virtual root
			for _, k := range n.kids {
				k.write(b)
			}
			return
		}
		b.WriteString("<" + qname(n.name))
		for _, a := range n.attrs {
			b.WriteString(" " + qname(a.Name) + `="` + escape(a.Value) + `"`)
		}
		b.WriteString(">")
		for _, k := range n.kids {
			k.write(b)
		}
		b.WriteString("</" + qname(n.name) + ">")
	}
}

func (n *xnode) find(uri, local string) *xnode {
	if n.kind == kindElem && n.uri == uri && n.name.Local == local {
		return n
	}
	for _, k := range n.kids {
		if k.kind == kindElem {
			if f := k.find(uri, local); f != nil {
				return f
			}
		}
	}
	return nil
}

func (n *xnode) is(uri, local string) bool {
	return n.kind == kindElem && n.uri == uri && n.name.Local == local
}

// fieldProps maps the properties the write-back owns to the asset field they
// carry, keyed by namespace URI and local name.
var fieldProps = map[[2]string]string{
	{nsXMP, "Rating"}:     "rating",
	{nsXMP, "Label"}:      "label",
	{nsDC, "title"}:       "title",
	{nsDC, "description"}: "caption",
	{nsDC, "creator"}:     "creator",
	{nsDC, "rights"}:      "copyright",
}

// keywordItems returns the rdf:li texts of a keyword property, or ok=false
// when the property holds anything but a plain list of text items.
func keywordItems(n *xnode) ([]string, bool) {
	var items []string
	for _, k := range n.kids {
		switch {
		case k.kind == kindText:
			if strings.TrimSpace(k.text) != "" {
				return nil, false
			}
		case k.kind == kindRaw:
		case k.kind == kindElem && k.uri == nsRDF && (k.name.Local == "Bag" || k.name.Local == "Seq" || k.name.Local == "Alt"):
			for _, li := range k.kids {
				switch {
				case li.kind == kindText:
					if strings.TrimSpace(li.text) != "" {
						return nil, false
					}
				case li.kind == kindRaw:
				case li.kind == kindElem && li.uri == nsRDF && li.name.Local == "li":
					var text strings.Builder
					for _, c := range li.kids {
						if c.kind != kindText {
							return nil, false
						}
						text.WriteString(c.text)
					}
					if v := strings.TrimSpace(text.String()); v != "" {
						items = append(items, v)
					}
				default:
					return nil, false
				}
			}
		default:
			return nil, false
		}
	}
	return items, true
}

// MergeSidecar returns existing with the properties branchDAM owns replaced by
// the ones in s, and every other property left exactly as the other tool
// wrote it: other namespaces (Lightroom develop settings, darktable history),
// other rdf:Description blocks, comments and the packet wrapper.
//
// The owned properties are the asset fields s carries, any field the existing
// document says branchDAM owned before (so one a person cleared is removed
// too) and branchdam:* itself. Keywords are merged item by item: those the
// previous write named as owned are dropped, the others stay, and s.Tags are
// added. The result gets a fresh branchdam:contentHash.
//
// A document that is not a well-formed XMP packet returns ErrUnmergeable
// rather than being rewritten.
func MergeSidecar(existing []byte, s Sidecar) ([]byte, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return s.XMP(), nil
	}
	root, err := parseXMLTree(existing)
	if err != nil {
		return nil, err
	}
	rdf := root.find(nsRDF, "RDF")
	if rdf == nil {
		return nil, fmt.Errorf("%w: no rdf:RDF element", ErrUnmergeable)
	}

	old := declaredOwnership(existing)
	managed := map[string]bool{}
	for _, f := range s.ownedFieldNames() {
		managed[f] = true
	}
	for _, f := range old.Fields {
		managed[f] = true
	}
	ownTags := cleanList(s.Tags)
	var keptSubject, keptHier []string
	keepForeign := func(items []string) []string {
		var out []string
		for _, it := range items {
			if !slices.Contains(old.Tags, it) && !slices.Contains(ownTags, it) {
				out = append(out, it)
			}
		}
		return out
	}

	var kids []*xnode
	for _, k := range rdf.kids {
		if !k.is(nsRDF, "Description") {
			kids = append(kids, k)
			continue
		}
		changed := false
		var attrs []xml.Attr
		var attrURI []string
		for i, a := range k.attrs {
			field := fieldProps[[2]string{k.attrURI[i], a.Name.Local}]
			if k.attrURI[i] == BranchdamNamespace || (field != "" && managed[field]) {
				changed = true
				continue
			}
			attrs = append(attrs, a)
			attrURI = append(attrURI, k.attrURI[i])
		}
		k.attrs, k.attrURI = attrs, attrURI
		var props []*xnode
		for _, p := range k.kids {
			if p.kind != kindElem {
				props = append(props, p)
				continue
			}
			if field := fieldProps[[2]string{p.uri, p.name.Local}]; field != "" && managed[field] {
				changed = true
				continue
			}
			switch {
			case p.is(nsDC, "subject"):
				items, ok := keywordItems(p)
				if !ok {
					return nil, fmt.Errorf("%w: unreadable dc:subject", ErrUnmergeable)
				}
				keptSubject = append(keptSubject, keepForeign(items)...)
				changed = true
				continue
			case p.is(nsLightroom, "hierarchicalSubject"):
				items, ok := keywordItems(p)
				if !ok {
					return nil, fmt.Errorf("%w: unreadable lr:hierarchicalSubject", ErrUnmergeable)
				}
				keptHier = append(keptHier, keepForeign(items)...)
				changed = true
				continue
			}
			props = append(props, p)
		}
		k.kids = props
		// A description this merge emptied (only rdf:about and xmlns
		// declarations, whitespace) goes; one that never held anything of
		// ours is none of our business.
		if changed && descriptionEmpty(k) {
			continue
		}
		kids = append(kids, k)
	}

	s.extraSubject, s.extraHier = cleanList(keptSubject), cleanList(keptHier)
	// Trailing whitespace goes before the new block is appended, so a
	// merge of a merge does not grow the document by a blank line.
	for len(kids) > 0 && kids[len(kids)-1].kind == kindText && strings.TrimSpace(kids[len(kids)-1].text) == "" {
		kids = kids[:len(kids)-1]
	}
	block := &xnode{kind: kindRaw}
	rdf.kids = append(kids, &xnode{kind: kindRaw, text: "\n"}, block, &xnode{kind: kindRaw, text: " "})
	render := func(hash string) string {
		block.text = s.description(hash)
		var b strings.Builder
		root.write(&b)
		return b.String()
	}
	hash := hashLine(contentHash([]byte(render(""))))
	return []byte(render(hash)), nil
}

func descriptionEmpty(d *xnode) bool {
	for i, a := range d.attrs {
		if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
			continue
		}
		if d.attrURI[i] == nsRDF && a.Name.Local == "about" {
			continue
		}
		return false
	}
	for _, k := range d.kids {
		if k.kind == kindElem || (k.kind == kindText && strings.TrimSpace(k.text) != "") {
			return false
		}
	}
	return true
}
