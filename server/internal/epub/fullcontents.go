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

	lost  bool   // its link leads to an element that is not there
	title *place // the title of a heading that goes over two pages, see joinPages
}

// FullContents returns the book's table of contents with the chapters its
// own one leaves out, nested: chapters under their parts. It starts at depth
// 0 and never goes down more than one level at a time. ok is false when the
// book's own list is fine, or nothing better can be found.
//
// A book can have two lists, of which one is whole: that is then the answer
// for the other. If neither is, the better one is filled in.
func (b *Book) FullContents() (list []ContentsEntry, ok bool) {
	o := b.outline()
	own := o.ownLines(b.ListedContents())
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
	if ncx := b.NCXContents(); hasTarget(b.navContents()) && hasTarget(ncx) {
		lines := o.ownLines(ncx)
		g := o.gaps(lines, found)
		if g.numbered == 0 && g.alike == 0 && !o.incomplete(lines, found) && !slices.ContainsFunc(ncx, o.dead) {
			return ncx, true
		}
		if g.missing < o.gaps(own, found).missing {
			own = lines
		}
	}
	all := merge(own, found)
	if len(all) > maxLines || !orderly(all) {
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

// Resolve turns an href of the package document into a zip path.
func (b *Book) Resolve(href string) string { return b.resolve(b.opfDir, href) }

// ownLines are the lines of one of the book's own tables of contents.
func (o *outline) ownLines(list []ContentsEntry) []line {
	var out []line
	var depths []int
	for _, e := range list {
		p, ok := o.placeOf(e.File, e.ID)
		if !ok || strings.EqualFold(e.Label, "this page") { // a link in the text that calibre took for a chapter
			continue
		}
		l := newLine(e.Label, p)
		l.File, l.ID = e.File, e.ID
		if o.dead(e) {
			l.ID, l.lost = "", true
		}
		l.alone = o.pages[p.page].size <= maxHeading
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
// as long as calibre lets it get, one after its end is enough.
func (o *outline) incomplete(own, found []line) bool {
	g := o.gaps(own, found)
	return g.numbered >= 3 || len(own) == calibreLimit && (g.numbered >= 1 || g.after >= 1) ||
		g.missing >= 3 && g.missing*10 >= countChapters(found)
}

// gaps counts the chapters that a list leaves out.
type gaps struct {
	missing  int
	numbered int // of these, parts and chapters with a number
	alike    int // of these, set like most that are in the list
	after    int // of these, after its end
}

func (o *outline) gaps(own, found []line) (g gaps) {
	chapters := 0 // numbered ones in its own list
	for _, l := range own {
		if l.kind == kindChapter || l.kind == kindNumber {
			chapters++
		}
	}
	paired := pair(own, found)
	type look struct {
		level int
		style string // of what is no h1 to h6: a converter gives these many classes
	}
	lookOf := func(l line) look {
		if l.level > 0 {
			return look{level: l.level}
		}
		return look{style: l.style}
	}
	listed := map[look]int{} // what the headings it has are set in
	for i, l := range found {
		if paired[i] >= 0 {
			listed[lookOf(l)]++
		}
	}
	for i, l := range found {
		if !l.isChapter() || paired[i] >= 0 || l.kind == kindTitle && (l.at > maxHeading || o.pages[l.page].size < chapterText) {
			continue
		}
		if l.kind == kindPart && chapters >= 3 { // all the chapters without their parts are a whole list
			continue
		}
		g.missing++
		if l.kind != kindTitle {
			g.numbered++
		}
		if own != nil && listed[lookOf(l)]*2 >= len(own) {
			g.alike++
			if own[len(own)-1].before(l.place) {
				g.after++
			}
		}
	}
	return g
}

// orderly reports whether the numbers of the chapters go up, but for a new
// start in each part. If they don't, something else was taken for chapters.
func orderly(list []line) bool {
	parts, anew, last := 0, 0, -1
	for _, l := range list {
		switch {
		case l.kind == kindPart:
			parts++
		case !l.inside && (l.kind == kindChapter || l.kind == kindNumber):
			if l.num <= last {
				anew++
			}
			last = l.num
		}
	}
	return anew <= parts+2
}

// same reports whether two lines are about one heading: a list may lead to
// the top of the page or to a word of the heading.
func same(a, b line) bool {
	d := a.at - b.at
	return a.page == b.page && d < 2*maxHeading && d > -2*maxHeading
}

// pair finds the line of the book's own list for each line that was found;
// -1 = there is none. "Part One" and "Chapter 1" can stand close together,
// so lines that name the same go first, then those that lead to the very
// same place, then what is near, and last a number and its title on two pages,
// where the one list leads to the first and the other to the second. A line
// whose link is lost can be about any heading of its page: it goes by its name
// or number, or to the only one there.
func pair(own, found []line) []int {
	out := make([]int, len(found))
	for i := range out {
		out[i] = -1
	}
	used := make([]bool, len(own))
	match := func(fits func(o, l line) bool) {
		for i, l := range found {
			for j, o := range own {
				if out[i] < 0 && !used[j] && fits(o, l) {
					out[i], used[j] = j, true
				}
			}
		}
	}
	chapter := func(l line) bool { return l.kind == kindChapter || l.kind == kindNumber }
	apart := func(a, b line) bool { return a.kind == kindPart && chapter(b) || chapter(a) && b.kind == kindPart }
	onPage := map[int]int{} // headings
	for _, l := range found {
		onPage[l.page]++
	}
	near := func(o, l line) bool { return same(o, l) && (!o.lost || onPage[l.page] == 1) }
	match(func(o, l line) bool {
		return (same(o, l) || o.lost && o.page == l.page) && (strings.EqualFold(o.Label, l.Label) || o.kind != kindTitle && o.num == l.num &&
			(o.kind == l.kind || chapter(o) && chapter(l)))
	})
	match(func(o, l line) bool { return o.place == l.place && near(o, l) && !apart(o, l) })
	match(func(o, l line) bool { return near(o, l) && !apart(o, l) })
	match(func(o, l line) bool {
		if l.title != nil {
			return same(o, line{place: *l.title}) && !apart(o, l)
		}
		return o.alone && o.page == l.page-1 && l.at == 0 && l.kind == kindTitle && (o.kind == kindChapter ||
			strings.HasSuffix(strings.ToLower(o.Label), strings.ToLower(l.Label)))
	})
	return out
}

// merge adds the lines the book's own list lacks. Its own lines keep their
// words, unless the heading says more ("PART II: The Harbour").
func merge(own, found []line) []line {
	used := make([]bool, len(own))
	var out []line
	for i, j := range pair(own, found) {
		l := found[i]
		if j >= 0 {
			o := own[j]
			used[j] = true
			if label := pageNumber.ReplaceAllString(o.Label, ""); !strings.EqualFold(label, l.Label) &&
				!strings.HasPrefix(strings.ToLower(l.Label), strings.ToLower(o.Label)) {
				l.Label = o.Label
				if o.kind != kindTitle {
					l.heading, l.word = o.heading, o.word
				}
			}
			if o.page < l.page {
				l.File, l.ID, l.place = o.File, o.ID, o.place
			}
			l.holds = l.holds || o.holds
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
