package epub

import (
	"mime"
	"path"
	"slices"
	"strings"
)

// What the package document's manifest says, as a reader needs it: each
// file's media type, where the two tables of contents are, and the book's
// identifiers (font scrambling is keyed by them).

func (b *Book) readManifest(pkg *node) {
	b.mediaTypes = map[string]string{}
	var ncxByID string
	if m := pkg.child("manifest"); m != nil {
		toc := ""
		if sp := pkg.child("spine"); sp != nil {
			toc = sp.attr("toc")
		}
		for _, it := range m.findAll("item") {
			href := it.attr("href")
			if href == "" {
				continue
			}
			p := b.resolve(b.opfDir, href)
			mt := strings.ToLower(it.attr("media-type"))
			if _, seen := b.mediaTypes[p]; !seen {
				b.mediaTypes[p] = mt
			}
			if hasWord(it.attr("properties"), "nav") {
				b.navPath = p
			}
			if mt == "application/x-dtbncx+xml" {
				b.ncxPath = p
			}
			if toc != "" && it.attr("id") == toc {
				ncxByID = p
			}
		}
	}
	// Some books name one of their pages here, which is no NCX.
	if slices.Contains(b.spine, b.ncxPath) && !strings.EqualFold(path.Ext(b.ncxPath), ".ncx") {
		b.ncxPath = ""
	}
	if b.ncxPath == "" && !slices.Contains(b.spine, ncxByID) {
		b.ncxPath = ncxByID
	}
	if b.ncxPath == b.navPath {
		b.ncxPath = ""
	}
	uid := pkg.attr("unique-identifier")
	if meta := pkg.child("metadata"); meta != nil {
		for _, id := range meta.findAll("identifier") {
			v := id.text()
			if uid != "" && id.attr("id") == uid && b.uniqueID == "" {
				b.uniqueID = v
			}
			b.identifiers = append(b.identifiers, v)
		}
	}
}

// MediaType is the type of a file of the book: what the manifest declares
// (a chapter may well be called .xml), else what its name says.
func (b *Book) MediaType(name string) string {
	if mt := b.mediaTypes[name]; mt != "" {
		if t, _, err := mime.ParseMediaType(mt); err == nil && strings.Contains(t, "/") {
			return t
		}
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".xhtml", ".html", ".htm":
		return "application/xhtml+xml"
	case ".css":
		return "text/css"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".xml", ".opf", ".ncx":
		return "application/xml"
	case ".txt":
		return "text/plain"
	case ".js", ".mjs":
		return "text/javascript"
	}
	return "application/octet-stream"
}

// Chapter is one file of the reading order.
type Chapter struct {
	File      string // zip path: what a chapter is known by
	MediaType string
	Size      int64   // unpacked bytes
	Start     float64 // 0..1: where it begins in the book
	Share     float64 // 0..1: how much of the book it is
}

// Chapters is the reading order, each file once, with its share of the book
// counted like a Kobo does (by unpacked size, see KoboPlace).
func (b *Book) Chapters() []Chapter {
	out := make([]Chapter, 0, len(b.spine))
	seen := map[string]bool{}
	var total int64
	for _, p := range b.spine {
		if seen[p] {
			continue
		}
		seen[p] = true
		size := int64(b.files[p].UncompressedSize64)
		total += size
		out = append(out, Chapter{File: p, MediaType: b.MediaType(p), Size: size})
	}
	if total == 0 {
		return out
	}
	var before int64
	for i := range out {
		out[i].Start = float64(before) / float64(total)
		out[i].Share = float64(out[i].Size) / float64(total)
		before += out[i].Size
	}
	return out
}
