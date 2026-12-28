package epub

import (
	"bytes"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// A book's pages as rows of text blocks (paragraphs, headings), for finding
// the chapter headings in them.

type block struct {
	level   int    // 1 to 6 for h1 to h6, else 0
	style   string // element and class: what looks alike
	text    string
	lines   []string // text as <br> breaks it
	id      string   // an id to link to: its own, else its first Kobo sentence
	at      int      // characters of the page before it
	size    int      // its characters
	links   []link
	printed bool // in a list of chapters: a contents page, an advertisement
}

type link struct {
	href, text string
	depth      int // block elements around it
}

type page struct {
	file   string
	blocks []block
	ids    map[string]int // element id: characters of the page before it; nil = not read
	size   int            // characters
	list   bool           // a contents page or an index, see isList
	name   string         // what the markup says it is, for those who cannot see it: "Chapter 3"
	part   bool           // it says that the page is a part
}

// readOutline reads one page. A page that cannot be read has no blocks.
func (b *Book) readOutline(file string) *page {
	p := &page{file: file}
	data, err := b.read(file, maxPageSize)
	if err != nil {
		return p
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return p
	}
	p.ids = map[string]int{}
	if body := findElement(doc, atom.Body); body != nil {
		w := outliner{page: p}
		w.mark(body)
		w.children(body)
		w.flush()
	}
	p.joinNumbers()
	p.list = file == b.navPath || p.isList()
	p.markLists()
	return p
}

// joinNumbers makes one block of "CHAPTER" and the number in the block below.
func (p *page) joinNumbers() {
	var out []block
	for _, b := range p.blocks {
		if n := len(out); n > 0 && readHeading(b.text).kind == kindNumber {
			last := &out[n-1]
			if w := strings.ToLower(last.text); partWords[w] || chapterWords[w] {
				last.text += " " + b.text
				last.lines = []string{last.text}
				last.size += b.size
				last.links = append(last.links, b.links...)
				continue
			}
		}
		out = append(out, b)
	}
	p.blocks = out
}

// lineBreak stands for a <br> in the text being read.
const lineBreak = "\u2028"

type outliner struct {
	page    *page
	cur     *block // being written; nil between blocks
	raw     strings.Builder
	counted counter // of raw
	pending string  // id seen since the last block: "<a id=…/><h2>"
	open    []*html.Node
}

func (w *outliner) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.node(c)
	}
}

func (w *outliner) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		if strings.TrimSpace(n.Data) != "" {
			w.start()
		}
		if w.cur != nil {
			w.raw.WriteString(n.Data)
		}
		return
	case html.ElementNode:
	default:
		return
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Head:
		return
	case atom.Svg:
		w.mark(n)
		return
	case atom.Img:
		w.mark(n)
		w.picture(n)
		return
	case atom.Br:
		if w.cur != nil {
			w.raw.WriteString(lineBreak)
		}
		return
	}
	isBlock := blockTags[n.DataAtom]
	if isBlock {
		w.flush()
		w.open = append(w.open, n)
	}
	w.mark(n)
	if id := attribute(n, "id"); id != "" {
		if w.cur != nil && w.cur.id == "" {
			w.cur.id = id
		} else if w.cur == nil {
			w.pending = id
		}
	}
	if sectionTags[n.DataAtom] && w.page.name == "" && w.page.size == 0 && w.cur == nil {
		w.named(n)
	}
	if n.DataAtom == atom.A {
		if href := attribute(n, "href"); href != "" {
			if text := collapse(textOf(n)); text != "" {
				w.start()
				w.cur.links = append(w.cur.links, link{href, text, len(w.open)})
			}
		}
	}
	w.children(n)
	if isBlock {
		w.flush()
		w.open = w.open[:len(w.open)-1]
	}
}

// mark notes where an element is that a link can lead to: by its id, or by
// the name an <a> has in old books.
func (w *outliner) mark(n *html.Node) {
	ids := []string{attribute(n, "id")}
	if n.DataAtom == atom.A {
		ids = append(ids, attribute(n, "name"))
	}
	for _, id := range ids {
		if _, seen := w.page.ids[id]; !seen && id != "" {
			w.page.ids[id] = w.page.size + w.counted.to(w.raw.String())
		}
	}
}

// counter counts the characters of a growing text as collapse leaves them. A
// paragraph can have thousands of ids.
type counter struct {
	read, chars int
	gap         bool
}

func (c *counter) to(text string) int {
	for _, r := range text[c.read:] {
		if unicode.IsSpace(r) {
			c.gap = c.chars > 0
			continue
		}
		if c.gap {
			c.chars++
			c.gap = false
		}
		c.chars++
	}
	c.read = len(text)
	return c.chars
}

// picture takes a chapter's picture for its heading when its alt text says
// so: "Chapter 3".
func (w *outliner) picture(n *html.Node) {
	alt := collapse(attribute(n, "alt"))
	if h := readHeading(alt); w.cur != nil || h.kind != kindPart && h.kind != kindChapter || len([]rune(alt)) > maxHeading { // it describes a drawing
		return
	}
	w.page.blocks = append(w.page.blocks, block{level: 1, style: "img", text: alt, lines: []string{alt}, id: w.pending, at: w.page.size})
	w.pending = ""
}

var sectionTags = map[atom.Atom]bool{atom.Body: true, atom.Section: true, atom.Article: true, atom.Div: true}

// named notes the name that the page's section has in the markup, when that is
// a part or a chapter.
func (w *outliner) named(n *html.Node) {
	name := collapse(attribute(n, "aria-label"))
	if name == "" || len([]rune(name)) > maxHeading {
		return
	}
	role := strings.Fields(attribute(n, "role") + " " + attribute(n, "epub:type"))
	part := slices.Contains(role, "doc-part") || slices.Contains(role, "part")
	ok := false
	switch readHeading(name).kind {
	case kindPart, kindChapter, kindInside:
		ok = true
	case kindMatter:
		ok = storyWords[splitWords(name)[0]]
	case kindTitle:
		word := strings.ToLower(name)
		ok = (part || slices.Contains(role, "doc-chapter") || slices.Contains(role, "chapter")) && !partWords[word] && !chapterWords[word]
	}
	if ok {
		w.page.name, w.page.part = name, part
	}
}

// start begins a block in the innermost open block element.
func (w *outliner) start() {
	if w.cur != nil {
		return
	}
	w.cur = &block{at: w.page.size, id: w.pending, style: "body"}
	w.pending = ""
	if len(w.open) == 0 {
		return
	}
	n := w.open[len(w.open)-1]
	w.cur.style = n.Data + "." + attribute(n, "class")
	for i := len(w.open) - 1; i >= 0; i-- { // "<h2><div>One</div></h2>"
		if l := headingLevel(w.open[i].DataAtom); l > 0 {
			w.cur.level = l
			w.cur.style = w.open[i].Data + "." + attribute(w.open[i], "class")
			break
		}
	}
}

func (w *outliner) flush() {
	if w.cur == nil {
		return
	}
	for l := range strings.SplitSeq(w.raw.String(), lineBreak) {
		if l = closeUp(l); l != "" {
			w.cur.lines = append(w.cur.lines, l)
		}
	}
	w.cur.text = strings.Join(w.cur.lines, " ")
	w.cur.size = len([]rune(w.cur.text))
	w.raw.Reset()
	w.counted = counter{}
	if w.cur.size > 0 {
		w.page.size += w.cur.size
		w.page.blocks = append(w.page.blocks, *w.cur)
	}
	w.cur = nil
}

func headingLevel(a atom.Atom) int {
	switch a {
	case atom.H1:
		return 1
	case atom.H2:
		return 2
	case atom.H3:
		return 3
	case atom.H4:
		return 4
	case atom.H5:
		return 5
	case atom.H6:
		return 6
	}
	return 0
}

func attribute(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key && a.Namespace == "" {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

func findElement(n *html.Node, a atom.Atom) *html.Node {
	for d := range n.Descendants() {
		if d.Type == html.ElementNode && d.DataAtom == a {
			return d
		}
	}
	return nil
}

func textOf(n *html.Node) string {
	var b strings.Builder
	for d := range n.Descendants() {
		if d.Type == html.TextNode {
			b.WriteString(d.Data)
		} else if d.DataAtom == atom.Br {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// place is a spot in the book: a page of the reading order and the
// characters before it there.
type place struct{ page, at int }

func (a place) before(b place) bool {
	return a.page < b.page || a.page == b.page && a.at < b.at
}

// outline is the whole book.
type outline struct {
	book  *Book
	pages []*page
	index map[string]int // page by file
}

func (b *Book) outline() *outline {
	o := &outline{book: b, index: map[string]int{}}
	for _, c := range b.Chapters() {
		o.index[c.File] = len(o.pages)
		o.pages = append(o.pages, b.readOutline(c.File))
	}
	return o
}

// dead reports whether a line leads to an element that its page lacks.
// Readers then show the start of the page.
func (o *outline) dead(e ContentsEntry) bool {
	i, ok := o.index[e.File]
	if !ok || e.ID == "" || o.pages[i].ids == nil {
		return false
	}
	_, ok = o.pages[i].ids[e.ID]
	return !ok
}

func (o *outline) placeOf(file, id string) (place, bool) {
	i, ok := o.index[file]
	if !ok {
		return place{}, false
	}
	return place{i, o.pages[i].ids[id]}, true // an id that is not there: the start
}
