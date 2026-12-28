package epub

import (
	"bytes"
	"path"
	"sort"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Reading a book's text, page by page in reading order (for searching
// inside books).

const maxPageSize = 16 << 20 // one (X)HTML file of the spine

// Page is one file of the reading order as plain text.
type Page struct {
	Index int    // position in the reading order
	Href  string // zip path
	Title string // its first heading, if any
	Text  string // paragraphs separated by "\n"
}

// TOCEntry is one line of a book's table of contents.
type TOCEntry struct {
	File  string // zip path
	ID    string // element id in that file; "" = its start
	Label string
}

// TOC is the table of contents (all levels), in the order it lists them.
func (b *Book) TOC() []TOCEntry { return b.entries }

func (b *Book) readSpine(pkg *node) {
	ids := map[string]string{}
	var ncx, nav string
	if m := pkg.child("manifest"); m != nil {
		for _, it := range m.findAll("item") {
			ids[it.attr("id")] = it.attr("href")
			if hasWord(it.attr("properties"), "nav") {
				nav = it.attr("href")
			}
			if strings.EqualFold(it.attr("media-type"), "application/x-dtbncx+xml") {
				ncx = it.attr("href")
			}
		}
	}
	if sp := pkg.child("spine"); sp != nil && ncx == "" {
		ncx = ids[sp.attr("toc")]
	}
	b.readTOC(nav, ncx)
	if sp := pkg.child("spine"); sp != nil {
		for _, ref := range sp.findAll("itemref") {
			if h := ids[ref.attr("idref")]; h != "" {
				if p := b.resolve(b.opfDir, h); b.files[p] != nil {
					b.spine = append(b.spine, p)
				}
			}
		}
	}
	if len(b.spine) > 0 {
		return
	}
	// No usable spine: every (X)HTML file in name order.
	for name := range b.files {
		switch strings.ToLower(path.Ext(name)) {
		case ".xhtml", ".html", ".htm":
			b.spine = append(b.spine, name)
		}
	}
	sort.Strings(b.spine)
}

// Spine is the reading order (zip paths).
func (b *Book) Spine() []string { return b.spine }

// Pages returns the text of every page in reading order. Pages without
// text (cover images, blank pages) are left out; a page that cannot be
// read is skipped.
func (b *Book) Pages() []Page {
	var out []Page
	for i := range b.spine {
		pg, err := b.Page(i)
		if err != nil || strings.TrimSpace(pg.Text) == "" {
			continue
		}
		out = append(out, pg)
	}
	return out
}

// Page returns one page of the reading order as text.
func (b *Book) Page(i int) (Page, error) {
	data, err := b.read(b.spine[i], maxPageSize)
	if err != nil {
		return Page{}, err
	}
	title, text := HTMLText(data)
	if t := b.toc[b.spine[i]]; t != "" {
		title = t
	}
	return Page{Index: i, Href: b.spine[i], Title: title, Text: text}, nil
}

// readTOC reads the table of contents (the EPUB 3 nav document, else the
// EPUB 2 NCX) and maps files to their first label in it. Missing or broken:
// no entries.
func (b *Book) readTOC(nav, ncx string) {
	b.toc = map[string]string{}
	add := func(base, href, label string) {
		label = strings.Join(strings.Fields(label), " ")
		if href == "" || label == "" {
			return
		}
		p := b.resolve(base, href)
		_, id, _ := strings.Cut(href, "#")
		b.entries = append(b.entries, TOCEntry{File: p, ID: id, Label: label})
		if _, seen := b.toc[p]; !seen {
			b.toc[p] = label
		}
	}
	if nav != "" {
		p := b.resolve(b.opfDir, nav)
		if data, err := b.read(p, maxXMLSize); err == nil {
			if root, err := parseHTML(data); err == nil {
				var toc *node
				for _, n := range root.findAll("nav") {
					if hasWord(n.attr("type"), "toc") {
						toc = n
						break
					}
				}
				if toc == nil {
					// One that does not say what it is; a page list or
					// landmarks are no table of contents.
					for _, n := range root.findAll("nav") {
						if n.attr("type") == "" {
							toc = n
							break
						}
					}
				}
				if toc != nil {
					for _, a := range toc.findAll("a") {
						add(path.Dir(p), a.attr("href"), a.text())
					}
				}
			}
		}
	}
	if len(b.toc) == 0 && ncx != "" {
		p := b.resolve(b.opfDir, ncx)
		if data, err := b.read(p, maxXMLSize); err == nil {
			if root, err := parseXML(data); err == nil {
				for _, np := range root.findAll("navpoint") {
					label := ""
					if l := np.child("navlabel"); l != nil {
						label = l.text()
					}
					if c := np.child("content"); c != nil {
						add(path.Dir(p), c.attr("src"), label)
					}
				}
			}
		}
	}
}

var blockTags = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Br: true, atom.Li: true, atom.Tr: true, atom.Blockquote: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Section: true, atom.Article: true, atom.Hr: true, atom.Pre: true, atom.Dd: true, atom.Dt: true,
	atom.Td: true, atom.Th: true, atom.Figcaption: true, atom.Header: true, atom.Footer: true, atom.Aside: true,
}

// HTMLText turns an (X)HTML page into plain text, one line per block, and
// returns its first heading (h1-h3) as the title.
func HTMLText(data []byte) (title, text string) {
	return htmlText(data, nil)
}

// htmlText is HTMLText; with spans it also notes where in the page's
// sentences each word comes from (spans.go).
func htmlText(data []byte, spans *spanTracker) (title, text string) {
	z := html.NewTokenizer(bytes.NewReader(data))
	var b strings.Builder
	skip := 0 // inside head, script, style
	var heading *strings.Builder
	line := false // something on the current line
	newline := func() {
		if line {
			b.WriteByte('\n')
			line = false
		}
	}
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken: // end, or broken markup: keep what was read
			return strings.TrimSpace(title), strings.TrimSpace(b.String())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			a := atom.Lookup(name)
			// XHTML: <title/> or <script/> is empty, not the start of raw text.
			if tt == html.SelfClosingTagToken {
				z.NextIsNotRawText()
			}
			if spans != nil && a == atom.Span {
				spans.tag(z, tt)
			}
			switch a {
			case atom.Head, atom.Script, atom.Style, atom.Title:
				if tt == html.StartTagToken {
					skip++
				} else if tt == html.EndTagToken && skip > 0 {
					skip--
				}
				continue
			case atom.H1, atom.H2, atom.H3:
				if title == "" {
					if tt == html.StartTagToken {
						heading = &strings.Builder{}
					} else if tt == html.EndTagToken && heading != nil {
						title = strings.Join(strings.Fields(heading.String()), " ")
						heading = nil
					}
				}
			}
			if blockTags[a] {
				newline()
			}
		case html.TextToken:
			if skip > 0 {
				continue
			}
			t := string(z.Text())
			var from []wordFrom
			if spans != nil {
				from = spans.text(t)
			}
			if heading != nil {
				heading.WriteString(t + " ")
			}
			f := strings.Fields(t)
			if len(f) == 0 {
				if line && t != "" {
					b.WriteByte(' ')
				}
				continue
			}
			if line && (t[0] == ' ' || t[0] == '\n' || t[0] == '\t' || t[0] == '\r') {
				b.WriteByte(' ')
			}
			for i, w := range f {
				if i > 0 {
					b.WriteByte(' ')
				}
				if spans != nil {
					spans.wrote(b.Len(), w, from[i])
				}
				b.WriteString(w)
			}
			if last := t[len(t)-1]; last == ' ' || last == '\n' || last == '\t' || last == '\r' {
				b.WriteByte(' ')
			}
			line = true
		}
	}
}
