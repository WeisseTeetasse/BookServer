package epub

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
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
	minLinks     = 4    // of a list on a contents page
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
	main   bool   // looks like the chapters do, also in the middle of a page
	holds  bool   // its source lists others below it
	alone  bool   // hardly anything else is on its page
	below  int    // levels under its chapter in the book's own list: a section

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
	listed := b.ListedContents()
	own := o.ownLines(listed)
	found := o.contentsPage()
	if h := o.headings(); countChapters(h)*4 > countChapters(found)*5 {
		found = h
	}
	g := o.gaps(own, found)
	if !g.incomplete(len(listed), found) {
		return nil, false
	}
	ncx := b.NCXContents()
	if hasTarget(b.navContents()) && hasTarget(ncx) {
		lines := o.ownLines(ncx)
		other := o.gaps(lines, found)
		if other.missing == 0 && !slices.ContainsFunc(ncx, o.dead) {
			if len(o.lost(listed, lines)) == 0 {
				return ncx, true
			}
			found = lines
		} else if other.missing < g.missing {
			own = lines
		}
	}
	all := merge(own, o.worthAdding(own, found))
	if len(all) > maxLines || !orderly(all) {
		return nil, false
	}
	for _, list := range [][]ContentsEntry{listed, ncx} {
		all = append(all, o.lost(list, all)...)
	}
	slices.SortStableFunc(all, byPlace)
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

// ownLines are the lines of one of the book's own tables of contents. A
// heading without a link ("Part One") leads to the first line below it.
func (o *outline) ownLines(list []ContentsEntry) []line {
	var out []line
	var depths []int
	var unlinked []ContentsEntry
	back := o.linesBack(list)
	for _, e := range list {
		if noName.MatchString(e.Label) || len(list) == 1 && strings.EqualFold(e.Label, "Start") { // calibre found nothing
			continue
		}
		for n := len(unlinked); n > 0 && unlinked[n-1].Depth >= e.Depth; n-- {
			unlinked = unlinked[:n-1] // nothing is below it
		}
		if e.File == "" {
			unlinked = append(unlinked, e)
			continue
		}
		p, ok := o.placeOf(e.File, e.ID)
		if !ok || back[p.page] || strings.EqualFold(e.Label, "this page") { // a link in the text that calibre took for a chapter
			continue
		}
		for _, h := range append(unlinked, e) {
			l := newLine(h.Label, p)
			l.File, l.ID = e.File, e.ID
			if o.dead(e) {
				l.ID, l.lost = "", true
			}
			l.alone = o.pages[p.page].size <= maxHeading
			if n := len(out); n > 0 && out[n-1].place == p && out[n-1].Label == h.Label {
				continue
			}
			out = append(out, l)
			depths = append(depths, h.Depth)
		}
		unlinked = nil
	}
	o.markContainers(out, depths)
	return out
}

// noName is what converters write for a page whose name they don't know.
var noName = regexp.MustCompile(`(?i)^\(?(unlabell?ed|unlabled|unnamed|untitled)\)?$`)

// linesBack finds the printed contents pages that lines of a list lead back
// to, instead of to the chapters. One line is about the page itself.
func (o *outline) linesBack(list []ContentsEntry) map[int]bool {
	lines := map[int]int{}
	for _, e := range list {
		if p, ok := o.placeOf(e.File, e.ID); ok {
			lines[p.page]++
		}
	}
	out := map[int]bool{}
	for i, n := range lines {
		if n >= 3 && o.pages[i].list {
			_, out[i] = o.linkLines(o.pages[i])
		}
	}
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

// markContainers makes a part of each title that has chapters below it. What
// is below a chapter is a section of it.
func (o *outline) markContainers(list []line, depths []int) {
	var up []int // the lines above the next one
	for i := range list {
		for len(up) > 0 && depths[up[len(up)-1]] >= depths[i] {
			up = up[:len(up)-1]
		}
		if len(up) > 0 {
			if above := list[up[len(up)-1]]; above.kind != kindPart {
				list[i].below, list[i].inside = above.below+1, true
			}
		}
		up = append(up, i)
		end := i + 1
		for end < len(list) && depths[end] > depths[i] {
			end++
		}
		if l := &list[i]; end > i+1 && (l.kind == kindTitle || l.kind == kindNumber) && !l.inside &&
			(slices.ContainsFunc(list[i+1:end], line.numbered) || o.pages[l.page].size <= dividerText || same(*l, list[i+1])) {
			l.kind, l.holds = kindPart, true
		}
	}
}

// numbered reports whether the line is a chapter with a number.
func (l line) numbered() bool {
	return !l.inside && (l.kind == kindChapter || l.kind == kindNumber)
}

// isChapter reports whether a list without this line lacks something.
func (l line) isChapter() bool {
	switch l.kind {
	case kindChapter, kindNumber, kindPart, kindTitle:
		return !l.inside
	}
	return false
}

// isStory reports whether the line is something to read, chapter or not:
// a prologue is, the copyright is not.
func (l line) isStory() bool {
	if l.kind == kindMatter {
		f := splitWords(l.Label)
		return storyWords[f[0]]
	}
	return l.isChapter() || l.kind == kindInside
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
// reading order. It can go over several pages, and each novel of an omnibus
// can have its own.
func (o *outline) contentsPage() []line {
	var runs [][]line
	last := -2
	for i, p := range o.pages {
		lines, ok := o.linkLines(p)
		if !ok {
			continue
		}
		if n := len(runs) - 1; last == i-1 && runs[n][len(runs[n])-1].before(lines[0].place) {
			runs[n] = append(runs[n], lines...)
		} else {
			runs = append(runs, lines)
		}
		last = i
	}
	if len(runs) == 0 {
		return nil
	}
	best := 0
	for i, r := range runs {
		if len(r) > len(runs[best]) {
			best = i
		}
	}
	out := runs[best]
	for _, r := range runs[best+1:] {
		if out[len(out)-1].before(r[0].place) {
			out = append(slices.Clip(out), r...)
		}
	}
	for _, r := range slices.Backward(runs[:best]) {
		if r[len(r)-1].before(out[0].place) {
			out = append(slices.Clip(r), out...)
		}
	}
	return out
}

// linkLines reads the links of one page. ok is false when it is no contents
// page. A second list on it, of the maps and pictures, is left out.
func (o *outline) linkLines(p *page) (out []line, ok bool) {
	var list, second linkList // second goes back in the book
	links, back, linked := 0, 0, 0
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
			links++
			if n := len(list.lines); (len(second.lines) == 0 || list.lines[n-1].place != to) && list.add(l, k.depth) {
				continue
			}
			back++
			if !second.add(l, k.depth) { // a stray link, or a third list
				second = linkList{}
				second.add(l, k.depth)
			}
			if len(second.lines) == minLinks { // it is a list
				back -= second.links
			} else if len(second.lines) > minLinks {
				back--
			}
		}
	}
	out = list.lines
	o.markContainers(out, list.depths)
	dropPageNumbers(out)
	return out, len(out) >= minLinks && back*10 <= len(out) && list.links*2 >= links && linked*2 >= p.size
}

// linkList is one list on a contents page.
type linkList struct {
	lines  []line
	depths []int
	links  int
}

// add adds a line, unless it goes back.
func (c *linkList) add(l line, depth int) bool {
	var last line
	n := len(c.lines)
	if n > 0 {
		last = c.lines[n-1]
	}
	switch {
	case n == 0 || last.before(l.place),
		last.place == l.place && (l.kind == kindPart || l.kind == kindChapter) && !sameName(last, l): // "Part Two" and "Chapter 5"
		c.lines, c.depths = append(c.lines, l), append(c.depths, depth)
	case last.place != l.place:
		return false
	case last.kind != kindTitle && len(last.Label)+len(l.Label)+2 <= maxHeading: // "1" and "The Harbour" as two links
		c.lines[n-1].Label += ": " + l.Label
	}
	c.links++
	return true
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

// gaps counts the chapters that a list leaves out.
type gaps struct {
	missing  int
	numbered int // of these, parts and chapters with a number
	after    int // of these, after the end of the list and set like most in it
}

// incomplete reports whether a list of so many lines clearly leaves out
// chapters: three numbered ones, or a tenth of all. Of a list that is as long
// as calibre lets it get, one after its end is enough.
func (g gaps) incomplete(lines int, found []line) bool {
	return g.numbered >= 3 || lines == calibreLimit && (g.numbered >= 1 || g.after >= 1) ||
		g.missing >= 3 && g.missing*10 >= countChapters(found)
}

// gaps compares the book's own list with what was found. Headings that are
// not in it are no chapters where the list itself says so: scenes, sections,
// who speaks, an excerpt from another book. What nobody reads for the story,
// like the copyright, is not missed.
func (o *outline) gaps(own, found []line) (g gaps) {
	paired := pair(own, found)
	numbered, named := 0, 0 // chapters of its own
	for _, l := range own {
		if l.numbered() {
			numbered++
		} else if o.named(l) {
			named++
		}
	}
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
	usual := look{}
	for i, l := range found {
		if paired[i] >= 0 && l.isChapter() {
			listed[lookOf(l)]++
			if listed[lookOf(l)] > listed[usual] {
				usual = lookOf(l)
			}
		}
	}

	preview, inPreview := o.preview(own, found)
	counted := o.newCount(own, found, paired)
	scenes := named >= 3 && !o.goesOn(counted)
	for i, l := range found {
		if !l.isStory() || paired[i] >= 0 || inPreview && !l.before(preview) {
			continue
		}
		afterAll := own != nil && own[len(own)-1].before(l.place)
		switch {
		case l.kind == kindMatter && afterAll && strings.HasPrefix(strings.ToLower(l.Label), "pro"): // of another book
			continue
		case l.kind == kindMatter || l.kind == kindInside:
		case l.kind == kindPart:
			if o.opened(own, found[i:]) { // all the chapters without their parts are a whole list
				continue
			}
		case numbered >= 3 && numbered >= named:
			if !l.numbered() || !counted.gap[i] {
				continue
			}
		case l.numbered():
			if scenes {
				continue
			}
		case l.main:
		case l.at > maxHeading || o.pages[l.page].size < chapterText ||
			named >= 3 && usual.level > 0 && l.level > usual.level: // a section
			continue
		}
		g.missing++
		if l.kind == kindPart || l.numbered() {
			g.numbered++
		}
		if afterAll && listed[lookOf(l)]*2 >= len(own) {
			g.after++
		}
	}
	return g
}

// preview finds where a taste of another book begins: at its heading, when no
// chapter of the list comes after it.
func (o *outline) preview(own, found []line) (at place, ok bool) {
	last := -1
	for i, l := range own {
		if l.numbered() || o.named(l) {
			last = i
		}
	}
	if last < 0 {
		return place{}, false
	}
	for _, l := range slices.Concat(own, found) {
		if isPreview(l.Label) && own[last].before(l.place) && (!ok || l.before(at)) {
			at, ok = l.place, true
		}
	}
	return at, ok
}

// opened reports whether a list has a chapter of the part that found begins
// with.
func (o *outline) opened(own, found []line) bool {
	next := slices.IndexFunc(found[1:], func(l line) bool { return l.kind == kindPart })
	return slices.ContainsFunc(own, func(l line) bool {
		return !l.before(found[0].place) && (next < 0 || l.before(found[1+next].place)) && (l.numbered() || o.named(l))
	})
}

// named reports whether the line is a chapter with a name only.
func (o *outline) named(l line) bool {
	return l.kind == kindTitle && !l.inside && o.pages[l.page].size >= chapterText
}

// count follows the numbers of the chapters through the book.
type count struct {
	gap    []bool // by line found: a number the book's own list lacks where it is
	pages  []int  // of the unlisted numbers
	starts int    // the times these begin anew in a listed chapter
}

func (o *outline) newCount(own, found []line, paired []int) count {
	c := count{gap: make([]bool, len(found))}
	number := func(i int) int { // of a chapter in both lists; -1 = it is none
		if paired[i] < 0 || !own[paired[i]].numbered() {
			return -1
		}
		return own[paired[i]].num
	}
	// By line: the next number in both lists, and whether a part comes first.
	next, anew := make([]int, len(found)), make([]bool, len(found))
	for i, n, part := len(found)-1, -1, false; i >= 0; i-- {
		next[i], anew[i] = n, part
		if m := number(i); m >= 0 {
			n, part = m, false
		} else if found[i].kind == kindPart {
			part = true
		}
	}
	last, part := -1, true
	var before *line // the unlisted number before
	for i, l := range found {
		if n := number(i); n >= 0 {
			last, part = n, false
			continue
		}
		if l.kind == kindPart {
			part = true
		}
		if !l.numbered() || paired[i] >= 0 {
			continue
		}
		if n := len(c.pages); n == 0 || c.pages[n-1] != l.page {
			c.pages = append(c.pages, l.page)
		}
		if before != nil && l.num <= before.num && slices.ContainsFunc(own, func(w line) bool {
			return o.named(w) && before.before(w.place) && !l.before(w.place)
		}) {
			c.starts++
		}
		before = &found[i]
		next := next[i]
		switch {
		case next >= 0 && (next == last+1 || last < 0 && next <= 1 && !anew[i]): // nothing is missing here
		case l.num > last && (next <= last || l.num < next), l.num <= 1 && part:
			c.gap[i] = true
			last, part = l.num, false
		}
	}
	return c
}

// goesOn reports whether the unlisted numbers go through the book, as those
// of chapters do. Scenes begin anew in each chapter, or only one chapter has
// them.
func (o *outline) goesOn(c count) bool {
	if len(c.pages) == 1 {
		size := 0
		for _, p := range o.pages {
			size += p.size
		}
		return o.pages[c.pages[0]].size*2 >= size
	}
	return c.starts < 2
}

// orderly reports whether the numbers of the chapters go up, but for a new
// start in each part. If they don't, something else was taken for chapters.
func orderly(list []line) bool {
	parts, anew, last := 0, 0, -1
	for _, l := range list {
		switch {
		case l.kind == kindPart:
			parts++
		case l.numbered():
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

// sameName reports whether two lines name the same part or chapter.
func sameName(a, b line) bool {
	chapter := func(l line) bool { return l.kind == kindChapter || l.kind == kindNumber }
	return strings.EqualFold(a.Label, b.Label) ||
		a.form != formNone && b.form != formNone && a.num == b.num && (a.kind == b.kind || chapter(a) && chapter(b))
}

// pair finds the line of the book's own list for each line that was found;
// -1 = there is none. "Part One" and "Chapter 1" can stand close together, so
// lines that name the same go first, and what is near before what is not.
func pair(own, found []line) []int {
	out := make([]int, len(found))
	first := map[int]int{}  // heading of a page
	onPage := map[int]int{} // headings
	for i, l := range found {
		out[i] = -1
		if onPage[l.page]++; onPage[l.page] == 1 {
			first[l.page] = i
		}
	}
	byPage := map[int][]int{}
	for j, o := range own {
		byPage[o.page] = append(byPage[o.page], j)
	}
	used := make([]bool, len(own))
	match := func(page func(l line) int, fits func(o, l line, i int) bool) {
		for i, l := range found {
			if out[i] >= 0 {
				continue
			}
			for _, j := range byPage[page(l)] {
				if !used[j] && fits(own[j], l, i) {
					out[i], used[j] = j, true
					break
				}
			}
		}
	}
	apart := func(a, b line) bool { // one is a part, a prologue
		beside := func(l line) bool { return l.kind == kindPart || l.kind == kindMatter }
		return beside(a) && b.numbered() || a.numbered() && beside(b)
	}
	unlike := func(a, b line) bool { // part "I", chapter "One"
		return a.kind == kindNumber && b.kind == kindNumber && a.form != b.form
	}
	near := func(o, l line) bool { return same(o, l) && !apart(o, l) && (!o.lost || onPage[l.page] == 1) }
	here := func(l line) int { return l.page }
	match(here, func(o, l line, _ int) bool { return same(o, l) && sameName(o, l) })
	match(here, func(o, l line, _ int) bool { return sameName(o, l) && !unlike(o, l) })
	match(here, func(o, l line, _ int) bool { return o.place == l.place && near(o, l) })
	match(here, func(o, l line, _ int) bool { return near(o, l) })
	// A line to the top of the page, and a motto above the heading.
	match(here, func(o, l line, i int) bool {
		return o.at == 0 && !o.lost && first[l.page] == i && l.at < chapterText && !apart(o, l) && !unlike(o, l)
	})
	// A number and its title on two pages: one list leads to the first, the
	// other to the second.
	match(func(l line) int {
		if l.title != nil {
			return l.title.page
		}
		return l.page - 1
	}, func(o, l line, _ int) bool {
		if l.title != nil {
			return same(o, line{place: *l.title}) && !apart(o, l)
		}
		if l.kind == kindMatter || l.kind == kindInside { // "Epilogue", and the same again above the text
			return o.alone && l.at == 0 && strings.EqualFold(o.Label, l.Label)
		}
		return o.alone && l.at == 0 && l.kind == kindTitle && (o.kind == kindChapter ||
			strings.HasSuffix(letters(o.Label), letters(l.Label)))
	})
	return out
}

// worthAdding leaves out what is found but no chapter, unless the book's own
// list has it: the numbers of scenes, the sections of a chapter, and after the
// last chapter the names of pictures or of other books.
func (o *outline) worthAdding(own, found []line) []line {
	paired := pair(own, found)
	end, numbered := place{-1, 0}, 0
	for _, l := range slices.Concat(own, found) {
		if l.numbered() {
			numbered++
		}
		if (l.numbered() || l.kind == kindMatter && l.isStory()) && end.before(l.place) {
			end = l.place
		}
	}
	sections := slices.ContainsFunc(own, func(l line) bool { return l.numbered() || o.named(l) })
	var out []line
	for i, l := range found {
		if paired[i] < 0 && (l.inside && (l.kind == kindNumber || sections && l.at > maxHeading) ||
			l.kind == kindTitle && numbered >= 3 && end.before(l.place) && o.pages[l.page].size < chapterText) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// letters leaves only the letters and digits of a label.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if !isWordRune(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// beginning is a line for the place where the text begins, whatever is there.
var beginning = regexp.MustCompile(`(?i)^(start|start reading|begin reading|beginning|text)$`)

// printedPage is a page number after dots: "CHAPTER ONE . 3", but not
// "Winter 1990".
var printedPage = regexp.MustCompile(`\s*[.…][\s.…]*\d+$`)

// saysMore reports whether a label goes on where the other one ends: "Chapter
// 1: The Harbour", but not "Chapter 10", after "Chapter 1".
func saysMore(label, short string) bool {
	rest, ok := strings.CutPrefix(strings.ToLower(label), strings.ToLower(short))
	return ok && (rest == "" || !unicode.IsDigit([]rune(rest)[0]))
}

// byPlace sorts lines as they are in the book. A part opens before what else
// is at its place.
func byPlace(a, b line) int {
	part := func(l line) int {
		if l.kind == kindPart {
			return 0
		}
		return 1
	}
	return cmp.Or(cmp.Compare(a.page, b.page), cmp.Compare(a.at, b.at), cmp.Compare(part(a), part(b)))
}

// lost returns the lines of one of the book's own lists that lead to a place
// which no line of the new list is near. A line without a name gets one from
// the text of its page; it is not lost where the page has other lines, as
// converters name none of the pieces they cut a long page into.
func (o *outline) lost(list []ContentsEntry, all []line) []line {
	onPage := map[int][]line{}
	for _, l := range all {
		onPage[l.page] = append(onPage[l.page], l)
		if l.title != nil {
			onPage[l.title.page] = append(onPage[l.title.page], line{place: *l.title})
		}
	}
	back := o.linesBack(list)
	var out []line
	for _, e := range list {
		p, ok := o.placeOf(e.File, e.ID)
		if !ok || back[p.page] || o.dead(e) || strings.EqualFold(e.Label, "this page") {
			continue
		}
		label, here := e.Label, onPage[p.page]
		start := len(list) == 1 && strings.EqualFold(e.Label, "Start")
		if noName.MatchString(e.Label) || start {
			if label = o.pages[p.page].firstWords(); label == "" || len(here) > 0 || start && o.pages[p.page].size < chapterText {
				continue
			}
		} else if slices.ContainsFunc(here, func(l line) bool { return same(l, line{place: p}) || p.at == 0 && l.at < chapterText }) {
			continue
		}
		l := newLine(label, p)
		if l.kind == kindSkip && label == e.Label { // the cover
			continue
		}
		l.File, l.ID = e.File, e.ID
		l.inside = p.at > 0
		out = append(out, l)
		onPage[p.page] = append(here, l)
	}
	return out
}

// firstWords are the title a page begins with, or the beginning of its text.
func (p *page) firstWords() string {
	const most = 40
	if len(p.blocks) == 0 {
		return ""
	}
	b := p.blocks[0]
	r := []rune(b.text)
	if len(r) <= most || looksLikeTitle(b) {
		return b.text
	}
	short := string(r[:most])
	if i := strings.LastIndexByte(short, ' '); i > 0 {
		short = short[:i]
	}
	return strings.TrimRight(short, " ,.;:-–—") + "…"
}

// merge adds the lines the book's own list lacks. Its own lines keep their
// words and links, unless the heading says more ("PART II: The Harbour").
func merge(own, found []line) []line {
	used := make([]bool, len(own))
	var out []line
	for i, j := range pair(own, found) {
		l := found[i]
		if j >= 0 {
			o := own[j]
			used[j] = true
			if short := printedPage.ReplaceAllString(o.Label, ""); strings.EqualFold(l.Label, short) {
				l.Label = short
			} else if strings.EqualFold(l.Label, o.Label) {
				l.Label = o.Label
			} else if !saysMore(l.Label, o.Label) && !beginning.MatchString(o.Label) {
				l.Label = o.Label
				if o.kind != kindTitle {
					l.heading, l.word = o.heading, o.word
				}
			}
			if !o.lost && o.place.before(l.place) {
				l.File, l.ID, l.place = o.File, o.ID, o.place
			}
			l.holds = l.holds || o.holds
			l.below, l.inside = o.below, o.inside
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
	slices.SortStableFunc(out, byPlace)
	return slices.CompactFunc(out, func(a, b line) bool { return same(a, b) && strings.EqualFold(a.Label, b.Label) })
}
