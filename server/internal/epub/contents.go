package epub

import (
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
)

// The table of contents with its levels, for showing it (TOC() is the flat
// list of its targets).

// ContentsEntry is one line of the table of contents.
type ContentsEntry struct {
	Label string
	File  string // zip path; "" = a heading that leads nowhere
	ID    string // element id in that file; "" = its start
	Depth int    // 0 = top level
}

// Contents is the EPUB 3 nav document's table of contents, else the EPUB 2
// NCX's. A book with neither lists each chapter once, by its first heading
// (chapterContents).
func (b *Book) Contents() []ContentsEntry {
	if out := b.ListedContents(); hasTarget(out) {
		return out
	}
	return b.chapterContents()
}

// ListedContents is Contents, but empty for a book without a list.
func (b *Book) ListedContents() []ContentsEntry {
	if out := b.navContents(); hasTarget(out) {
		return out
	}
	return b.NCXContents()
}

// chapterContents is one line per chapter. A page without any words (a
// cover, or the blank page a KEPUB conversion adds) is no chapter, unless no
// page has words.
func (b *Book) chapterContents() []ContentsEntry {
	chapters := b.Chapters()
	headings := make([]string, len(chapters))
	written := make([]bool, len(chapters))
	for i, c := range chapters {
		if data, err := b.read(c.File, maxPageSize); err == nil {
			title, text := HTMLText(data)
			headings[i], written[i] = title, text != ""
		}
	}
	all := !slices.Contains(written, true)
	var out []ContentsEntry
	for i, c := range chapters {
		if !written[i] && !all {
			continue
		}
		label := headings[i]
		if label == "" {
			label = "Chapter " + strconv.Itoa(len(out)+1)
		}
		out = append(out, ContentsEntry{Label: label, File: c.File})
	}
	return out
}

func hasTarget(list []ContentsEntry) bool {
	for _, e := range list {
		if e.File != "" {
			return true
		}
	}
	return false
}

// entry is a line for a link from the document doc. A target that is not in
// the book is no target.
func (b *Book) entry(doc, href, label string, depth int) ContentsEntry {
	e := ContentsEntry{Label: collapse(label), Depth: depth}
	if href == "" || strings.Contains(href, "://") {
		return e
	}
	file, id, _ := strings.Cut(href, "#")
	p := doc // "#part1" is in the document itself
	if file != "" {
		p = b.resolve(path.Dir(doc), file)
	}
	if b.files[p] != nil {
		if u, err := url.PathUnescape(id); err == nil {
			id = u
		}
		e.File, e.ID = p, id
	}
	return e
}

func (b *Book) navContents() []ContentsEntry {
	if b.navPath == "" {
		return nil
	}
	data, err := b.read(b.navPath, maxXMLSize)
	if err != nil {
		return nil
	}
	root, err := parseHTML(data)
	if err != nil {
		return nil
	}
	toc := tocNav(root)
	if toc == nil {
		return nil
	}
	var out []ContentsEntry
	var list func(ol *node, depth int)
	list = func(ol *node, depth int) {
		for _, li := range ol.children {
			if li.name != "li" {
				continue
			}
			label, sub := itemParts(li)
			if label != nil {
				if e := b.entry(b.navPath, label.attr("href"), label.text(), depth); e.Label != "" {
					out = append(out, e)
				}
			}
			for _, s := range sub {
				list(s, depth+1)
			}
		}
	}
	for _, ol := range toc.findAll("ol") {
		list(ol, 0)
		break // the first is the outermost
	}
	return out
}

// tocNav is the nav element holding the table of contents: the one that
// says so, else one that does not say what it is (a page list or landmarks
// are no table of contents).
func tocNav(root *node) *node {
	for _, n := range root.findAll("nav") {
		if hasWord(n.attr("type"), "toc") {
			return n
		}
	}
	for _, n := range root.findAll("nav") {
		if n.attr("type") == "" {
			return n
		}
	}
	return nil
}

// itemParts is a list item's own label (a link, or a span for a heading)
// and the lists below it, however they are wrapped.
func itemParts(li *node) (label *node, sub []*node) {
	var walk func(n *node)
	walk = func(n *node) {
		for _, c := range n.children {
			switch c.name {
			case "ol", "ul":
				sub = append(sub, c)
			case "a", "span":
				if label == nil {
					label = c
				} else if label.name == "span" && c.name == "a" {
					label = c
				}
			default:
				walk(c)
			}
		}
	}
	walk(li)
	return label, sub
}

// NCXContents is the EPUB 2 NCX's table of contents.
func (b *Book) NCXContents() []ContentsEntry {
	if b.ncxPath == "" {
		return nil
	}
	data, err := b.read(b.ncxPath, maxXMLSize)
	if err != nil {
		return nil
	}
	root, err := parseXML(data)
	if err != nil {
		return nil
	}
	navMap := root.child("navmap")
	if navMap == nil {
		return nil
	}
	var out []ContentsEntry
	var walk func(n *node, depth int)
	walk = func(n *node, depth int) {
		for _, np := range n.children {
			if np.name != "navpoint" {
				continue
			}
			label, src := "", ""
			if l := np.child("navlabel"); l != nil {
				label = l.text()
			}
			if c := np.child("content"); c != nil {
				src = c.attr("src")
			}
			below := depth
			if e := b.entry(b.ncxPath, src, label, depth); e.Label != "" {
				out = append(out, e)
				below = depth + 1
			}
			walk(np, below)
		}
	}
	walk(navMap, 0)
	return out
}
