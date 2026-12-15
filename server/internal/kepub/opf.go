package kepub

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// Metadata is what the library knows about a book. It is written into the
// package document of the KEPUB, so a reader that looks at the file (a Kobo
// with a sideloaded copy, Calibre, another app) sees the library's metadata,
// not whatever the original EPUB said.
type Metadata struct {
	Title       string
	Authors     []Author
	Series      string
	SeriesIndex *float64
	ISBN        string
	Description string
	Language    string
	Publisher   string
	Date        string // YYYY, YYYY-MM or YYYY-MM-DD
}

type Author struct {
	Name   string
	FileAs string
}

const (
	nsDC  = "http://purl.org/dc/elements/1.1/"
	nsOPF = "http://www.idpf.org/2007/opf"
)

// replaced are the metadata elements PatchOPF takes out and writes anew.
var replacedDC = map[string]bool{
	"title": true, "creator": true, "description": true,
	"publisher": true, "date": true, "language": true,
}

// PatchOPF returns the package document with the book's descriptive
// metadata replaced by md. It edits the raw text: everything it does not
// replace stays byte for byte as it was (manifest, spine, cover meta,
// identifiers, dcterms:modified), so the book keeps working.
//
// Taken out: dc:title, dc:creator, dc:description, dc:publisher, dc:date,
// dc:language, calibre series metas, EPUB 3 belongs-to-collection, and any
// <meta refines="#id"> pointing at a removed element. Then the library's
// values go in at the end of <metadata>. An ISBN identifier is added when no
// identifier carries the ISBN yet.
func PatchOPF(opf []byte, md Metadata) ([]byte, error) {
	var (
		remove      []span
		removedIDs  = map[string]bool{}
		refines     []refine
		identifiers []string
		metaEnd     int64 = -1 // offset of "</metadata>"
		depth       int
		inMeta      bool
		metaDepth   int
	)

	d := xml.NewDecoder(bytes.NewReader(opf))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }

	// childStart tracks the element being read at metadata child level.
	var childStart int64
	var child xml.StartElement
	var childText strings.Builder
	for {
		before := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("package document: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if !inMeta && t.Name.Local == "metadata" {
				inMeta, metaDepth = true, depth
				continue
			}
			if inMeta && depth == metaDepth+1 {
				childStart, child = before, t.Copy()
				childText.Reset()
			}
		case xml.CharData:
			if inMeta && depth >= metaDepth+1 {
				childText.Write(t)
			}
		case xml.EndElement:
			if inMeta && depth == metaDepth {
				metaEnd = before
				inMeta = false
			} else if inMeta && depth == metaDepth+1 {
				sp := span{childStart, d.InputOffset()}
				if drop, id := dropElement(child); drop {
					remove = append(remove, sp)
					if id != "" {
						removedIDs[id] = true
					}
				} else if child.Name.Local == "meta" {
					if r := attr(child, "refines"); strings.HasPrefix(r, "#") {
						refines = append(refines, refine{sp, r[1:]})
					}
				} else if child.Name.Space == nsDC && child.Name.Local == "identifier" {
					identifiers = append(identifiers, childText.String())
				}
			}
			depth--
		}
	}
	if metaEnd < 0 {
		return nil, fmt.Errorf("package document has no <metadata>")
	}
	for _, r := range refines {
		if removedIDs[r.target] {
			remove = append(remove, r.span)
		}
	}

	// Cut the removed spans (they don't overlap; sort by start).
	sort.Slice(remove, func(i, j int) bool { return remove[i].from < remove[j].from })
	var out bytes.Buffer
	pos := int64(0)
	for _, sp := range remove {
		if sp.from < pos {
			continue
		}
		out.Write(opf[pos:sp.from])
		pos = sp.to
	}
	out.Write(opf[pos:metaEnd])
	out.WriteString(newMetadata(md, identifiers))
	out.Write(opf[metaEnd:])
	return out.Bytes(), nil
}

// dropElement reports whether a metadata child is replaced, and its id.
func dropElement(e xml.StartElement) (bool, string) {
	id := attr(e, "id")
	if e.Name.Space == nsDC && replacedDC[e.Name.Local] {
		return true, id
	}
	if e.Name.Local == "meta" {
		name := attr(e, "name")
		if name == "calibre:series" || name == "calibre:series_index" || name == "calibre:title_sort" {
			return true, id
		}
		if attr(e, "property") == "belongs-to-collection" {
			return true, id
		}
	}
	return false, ""
}

func attr(e xml.StartElement, local string) string {
	for _, a := range e.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// span is a byte range of the package document.
type span struct{ from, to int64 }

type refine struct {
	span
	target string // id the meta refines
}

func newMetadata(md Metadata, identifiers []string) string {
	var b strings.Builder
	dc := func(name, value string, attrs ...string) {
		if value == "" {
			return
		}
		b.WriteString("\n    <dc:" + name + ` xmlns:dc="` + nsDC + `"`)
		if len(attrs) > 0 {
			b.WriteString(` xmlns:opf="` + nsOPF + `"`)
			for i := 0; i+1 < len(attrs); i += 2 {
				if attrs[i+1] != "" {
					b.WriteString(" " + attrs[i] + `="` + esc(attrs[i+1]) + `"`)
				}
			}
		}
		b.WriteString(">" + esc(value) + "</dc:" + name + ">")
	}
	meta := func(name, content string) {
		if content != "" {
			b.WriteString("\n    <meta name=\"" + name + "\" content=\"" + esc(content) + "\"/>")
		}
	}

	dc("title", md.Title)
	for _, a := range md.Authors {
		dc("creator", a.Name, "opf:role", "aut", "opf:file-as", a.FileAs)
	}
	dc("language", md.Language)
	dc("publisher", md.Publisher)
	dc("date", md.Date)
	dc("description", md.Description)
	if md.ISBN != "" && !hasISBN(identifiers, md.ISBN) {
		dc("identifier", "urn:isbn:"+md.ISBN)
	}
	if md.Series != "" {
		meta("calibre:series", md.Series)
		if md.SeriesIndex != nil {
			meta("calibre:series_index", strconv.FormatFloat(*md.SeriesIndex, 'f', -1, 64))
		}
	}
	b.WriteString("\n  ")
	return b.String()
}

func hasISBN(ids []string, isbn string) bool {
	for _, id := range ids {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' || r == 'X' || r == 'x' {
				return r
			}
			return -1
		}, id)
		if strings.EqualFold(digits, isbn) {
			return true
		}
	}
	return false
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
