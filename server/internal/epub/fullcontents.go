package epub

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

// Many EPUBs list only some of their chapters: calibre stops at 50 lines, or
// found only the part pages, or nothing. FullContents makes the whole list
// from what else the book has: a contents page with links, or the chapter
// headings in the text.

const (
	maxHeading   = 100  // characters; longer is text
	chapterText  = 1500 // characters: a page with a chapter on it, not a title page
	dividerText  = 600  // characters: at most this on a page that only opens a part
	maxLines     = 600  // of a list made here; more are no chapters
	calibreLimit = 50   // lines calibre's conversion puts into a list it makes itself
)

// line is a contents line in the making.
type line struct {
	ContentsEntry
	heading
	place
	word   string // of a part: "part", "book"
	level  int    // h1 to h6 it was printed in, 0 = none
	style  string // what it was printed in, for its numbers
	inside bool   // a heading within a chapter
	holds  bool   // its source lists others below it
	alone  bool   // hardly anything else is on its page
}

// FullContents returns the book's table of contents with the chapters its
// own one leaves out, nested: chapters under their parts. It starts at depth
// 0 and never goes down more than one level at a time. ok is false when the
// book's own list is fine, or nothing better can be found.
func (b *Book) FullContents() (list []ContentsEntry, ok bool) {
	o := b.outline()
	own := o.ownLines()
	if len(own) == 1 && own[0].page == 0 { // calibre's "Start"
		own = nil
	}
	found := o.contentsPage()
	if h := o.headings(); countChapters(h)*4 > countChapters(found)*5 {
		found = h
	}
	if !o.incomplete(own, found) {
		return nil, false
	}
	all := merge(own, found)
	if len(all) > maxLines {
		return nil, false
	}
	for i, l := range all {
		all[i].alone = o.pages[l.page].size <= dividerText
	}
	return nest(all), true
}

// ContentsFiles are the zip paths of the package document and of the two
// kinds of contents list a book can have (EPUB 3's nav, EPUB 2's NCX); "" =
// it has none.
func (b *Book) ContentsFiles() (opf, nav, ncx string) {
	if b.files[b.navPath] != nil {
		nav = b.navPath
	}
	if b.files[b.ncxPath] != nil {
		ncx = b.ncxPath
	}
	return b.opfPath, nav, ncx
}

// ownLines is the book's own table of contents.
func (o *outline) ownLines() []line {
	list := o.book.ListedContents()
	var out []line
	var depths []int
	for _, e := range list {
		p, ok := o.placeOf(e.File, e.ID)
		if !ok || strings.EqualFold(e.Label, "this page") { // a link in the text that calibre took for a chapter
			continue
		}
		l := newLine(e.Label, p)
		l.File, l.ID = e.File, e.ID
		if n := len(out); n > 0 && out[n-1].place == p && out[n-1].Label == e.Label {
			continue
		}
		out = append(out, l)
		depths = append(depths, e.Depth)
	}
	markContainers(out, depths)
	return out
}

func newLine(label string, p place) line {
	l := line{ContentsEntry: ContentsEntry{Label: label}, heading: readHeading(label), place: p}
	if l.kind == kindPart {
		for _, w := range splitWords(label) {
			if partWords[w] {
				l.word = w
				break
			}
		}
	}
	return l
}

// markContainers makes a part of each title that has others below it.
func markContainers(list []line, depths []int) {
	for i := range list {
		if i+1 < len(list) && depths[i+1] > depths[i] && (list[i].kind == kindTitle || list[i].kind == kindNumber) {
			list[i].kind = kindPart
			list[i].holds = true
		}
	}
}

// isChapter reports whether a list without this line lacks something.
func (l line) isChapter() bool {
	switch l.kind {
	case kindChapter, kindNumber, kindPart, kindTitle:
		return !l.inside
	}
	return false
}

func countChapters(list []line) int {
	n := 0
	for _, l := range list {
		if l.isChapter() {
			n++
		}
	}
	return n
}

// contentsPage reads a contents page printed in the book: mostly links, in
// reading order. It can go over several pages.
func (o *outline) contentsPage() []line {
	var best, run []line
	last := -2
	for i, p := range o.pages {
		lines, ok := o.linkLines(p)
		if !ok {
			continue
		}
		if last == i-1 && run[len(run)-1].place.before(lines[0].place) {
			run = append(run, lines...)
		} else {
			run = lines
		}
		last = i
		if len(run) > len(best) {
			best = slices.Clone(run)
		}
	}
	return best
}

// linkLines reads the links of one page. ok is false when it is no contents
// page.
func (o *outline) linkLines(p *page) (out []line, ok bool) {
	var depths []int
	linked, back := 0, 0
	for _, b := range p.blocks {
		for _, k := range b.links {
			e := o.book.entry(p.file, k.href, "", 0)
			to, ok := o.placeOf(e.File, e.ID)
			if !ok {
				continue
			}
			linked += len([]rune(k.text))
			l := newLine(k.text, to)
			if l.kind == kindSkip || strings.EqualFold(k.text, "this page") || e.File == p.file {
				continue
			}
			l.File, l.ID = e.File, e.ID
			if to.at == 0 {
				l.ID = "" // the page itself
			}
			if n := len(out); n > 0 && !out[n-1].place.before(to) {
				if out[n-1].place != to {
					back++
				} else if long := out[n-1].Label + ": " + k.text; out[n-1].kind != kindTitle && len(long) <= maxHeading {
					out[n-1].Label = long // "1" and "The Harbour" as two links
				}
				continue
			}
			out = append(out, l)
			depths = append(depths, k.depth)
		}
	}
	markContainers(out, depths)
	dropPageNumbers(out)
	return out, len(out) >= 4 && back*10 <= len(out) && linked*2 >= p.size
}

var pageNumber = regexp.MustCompile(`[\s.…]+\d+$`)

// dropPageNumbers takes the printed page numbers off the lines of a contents
// page: "CHAPTER TWO.. 15".
func dropPageNumbers(list []line) {
	short := make([]string, len(list))
	n := 0
	for i, l := range list {
		short[i] = pageNumber.ReplaceAllString(l.Label, "")
		if h := readHeading(short[i]); short[i] != l.Label && h.kind == l.kind && h.num == l.num { // not "Chapter 15"
			n++
		} else {
			short[i] = l.Label
		}
	}
	if n*10 < len(list)*8 {
		return
	}
	for i := range list {
		list[i].Label = short[i]
	}
}

// incomplete reports whether the book's own list clearly leaves out chapters
// that were found: three numbered ones, or a tenth of all. Of a list that is
// as long as calibre lets it get, one is enough.
func (o *outline) incomplete(own, found []line) bool {
	missing, numbered := 0, 0
	for _, l := range found {
		if !l.isChapter() || listed(own, l) || l.kind == kindTitle && (l.at > maxHeading || o.pages[l.page].size < chapterText) {
			continue
		}
		missing++
		if l.kind != kindTitle {
			numbered++
		}
	}
	return numbered >= 3 || numbered >= 1 && len(own) == calibreLimit ||
		missing >= 3 && missing*10 >= countChapters(found)
}

// listed reports whether a list has a line for the place of l.
func listed(list []line, l line) bool {
	return slices.ContainsFunc(list, func(o line) bool { return same(o, l) })
}

// same reports whether two lines are about one heading: a list may lead to
// the top of the page or to a word of the heading.
func same(a, b line) bool {
	d := a.at - b.at
	return a.page == b.page && d < 2*maxHeading && d > -2*maxHeading
}

// merge adds the lines the book's own list lacks. Its own lines keep their
// words, unless the heading says more ("PART II: The Harbour").
func merge(own, found []line) []line {
	used := make([]bool, len(own))
	var out []line
	for _, l := range found {
		for i, o := range own {
			if used[i] || !same(o, l) {
				continue
			}
			used[i] = true
			if label := pageNumber.ReplaceAllString(o.Label, ""); !strings.EqualFold(label, l.Label) &&
				!strings.HasPrefix(strings.ToLower(l.Label), strings.ToLower(o.Label)) {
				l.Label = o.Label
				if o.kind != kindTitle {
					l.heading, l.word = o.heading, o.word
				}
			}
			l.holds = l.holds || o.holds
			break
		}
		out = append(out, l)
	}
	for i, o := range own {
		if used[i] {
			continue
		}
		// "I" to "IV" in a book whose chapters are "One" to "Thirty".
		if o.kind == kindNumber && !slices.ContainsFunc(found, func(l line) bool { return l.form == o.form }) {
			o.kind = kindPart
		}
		out = append(out, o)
	}
	slices.SortStableFunc(out, func(a, b line) int {
		return cmp.Or(cmp.Compare(a.page, b.page), cmp.Compare(a.at, b.at))
	})
	return slices.CompactFunc(out, func(a, b line) bool { return same(a, b) && strings.EqualFold(a.Label, b.Label) })
}
