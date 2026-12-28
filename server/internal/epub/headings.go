package epub

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Finding the chapter headings in the text. A heading is an h1 to h6, or a
// short paragraph that says so ("Chapter 3", "Prologue"), or one in the style
// that chapters open with in this book.

// headings returns the parts and chapters by their headings, in reading order.
func (o *outline) headings() []line {
	text := o.textStyle()
	openers := o.openerStyles(text)
	numbers := o.numberStyles()
	interludes := slices.ContainsFunc(o.pages, func(p *page) bool {
		return slices.ContainsFunc(p.blocks, func(b block) bool { return b.size <= 40 && readHeading(b.text).kind == kindInside })
	})
	names := o.nameStyles(openers)
	isName := func(b block) bool { return names[b.style] && b.level == 0 && looksLikeTitle(b) }
	isInterlude := func(b block, i int) bool {
		return interludes && i < 4 && b.size <= maxHeading && interludeNumber.MatchString(b.text)
	}
	isHeading := func(b block, i int) bool {
		return isHeading(b, i, text, openers, numbers) || isName(b) && !b.printed || isInterlude(b, i)
	}

	var out []line
	for i, p := range o.pages {
		if p.list {
			continue
		}
		before := len(out)
		for j := 0; j < len(p.blocks); {
			n := 0 // blocks of the heading that begins here
			for j+n < len(p.blocks) && isHeading(p.blocks[j+n], j+n) && (n == 0 || !isInterlude(p.blocks[j+n], j+n)) {
				n++
			}
			if n == 0 {
				j++
				continue
			}
			// "PART ONE" and below it "The Harbour", both plain paragraphs.
			if n == 1 && p.blocks[j].level == 0 && j+2 < len(p.blocks) {
				if t := p.blocks[j+1]; t.style == p.blocks[j].style && t.style != text && looksLikeTitle(t) {
					n++
				}
			}
			if j == 0 || !endMark.MatchString(p.blocks[j-1].text) {
				lines := headingLines(p.blocks[j:j+n], i, p.file)
				lines[0].main = isName(p.blocks[j])
				out = append(out, lines...)
			}
			j += n
		}
		if p.name != "" && (len(out) == before || out[before].at > maxHeading) { // the chapter's name is in a picture
			l := newLine(p.name, place{page: i})
			l.File, l.level, l.style = p.file, 1, "name"
			if l.kind == kindTitle && p.part {
				l.kind = kindPart
			}
			out = slices.Insert(out, before, l)
		}
	}
	return o.tidy(o.joinPages(out), numbers)
}

// interludeNumber begins the interludes of a book that counts them: "I-3. Rysn".
var interludeNumber = regexp.MustCompile(`^[I1]-\d{1,2}[.:]?\s*\p{L}`)

// joinPages makes one line of a heading that goes over two pages: a page with
// only the number, and the title at the top of the next one. Converters split
// a chapter there when both are headings. Where most titles have no number
// before them, "I" and "II" are parts and not the numbers of the chapters that
// come next.
func (o *outline) joinPages(list []line) []line {
	onTwo := func(number, title line) bool {
		return number.at == 0 && number.page == title.page-1 && title.at == 0 && o.pages[number.page].size <= maxHeading &&
			(number.kind == kindChapter || number.kind == kindNumber)
	}
	isTitle := func(l line) bool { return l.kind == kindTitle && l.at == 0 && o.pages[l.page].size >= chapterText }
	numbered, bare := 0, 0 // titles
	var divide []int       // the numbers alone before a title
	count := true          // these go up by one
	for i, l := range list {
		if !isTitle(l) {
			continue
		}
		if i > 0 && onTwo(list[i-1], l) {
			numbered++
			if list[i-1].kind == kindNumber {
				if n := len(divide); n > 0 && list[i-1].num != list[divide[n-1]].num+1 {
					count = false
				}
				divide = append(divide, i-1)
			}
		} else {
			bare++
		}
	}
	if len(divide) >= 2 && count && numbered < bare {
		list = slices.Clone(list)
		for _, i := range divide {
			list[i].kind = kindPart
		}
	}
	var out []line
	for _, l := range list {
		if n := len(out); n > 0 {
			last := &out[n-1]
			if onTwo(*last, l) {
				switch {
				case isTitle(l) && (last.kind == kindChapter || numbered >= bare) && !strings.Contains(last.Label, ": ") &&
					len(last.Label)+len(l.Label) < maxHeading:
					last.Label += ": " + l.Label
					last.title = &l.place
					continue
				case l.kind == kindPart && last.kind == kindNumber && l.num == last.num: // "II" and "Part Two"
					l.File, l.ID, l.place = last.File, last.ID, last.place
					*last = l
					continue
				}
			}
		}
		out = append(out, l)
	}
	return out
}

// endMark comes before "Book One" where that book ends.
var endMark = regexp.MustCompile(`(?i)^(the )?end of( the)?$|^(das )?ende( von| des)?$`)

// textStyle is the style most of the book is written in.
func (o *outline) textStyle() string {
	sizes := map[string]int{}
	best := ""
	for _, p := range o.pages {
		for _, b := range p.blocks {
			sizes[b.style] += b.size
			if sizes[b.style] > sizes[best] {
				best = b.style
			}
		}
	}
	return best
}

// isList reports whether the page is a contents page or an index: headings
// with hardly anything between them.
func (p *page) isList() bool {
	n := 0
	for _, b := range p.blocks {
		if b.names() {
			n++
		}
	}
	return n >= 4 && p.size/n < 200
}

// names reports whether the block names a part or chapter.
func (b block) names() bool {
	if b.size > maxHeading {
		return false
	}
	switch readHeading(b.text).kind {
	case kindPart, kindChapter, kindNumber, kindMatter:
		return true
	}
	return false
}

// markLists marks the printed lists of chapters in a page that also has
// chapters: four or more names with next to nothing between them. The
// heading of the first chapter can follow right after the list; its name was
// in the list before.
func (p *page) markLists() {
	var run []int // blocks that name a chapter
	end := func() {
		seen := map[heading]int{}
		for _, i := range run {
			seen[readHeading(p.blocks[i].text)]++
		}
		last := len(run)
		for last > 0 && last > len(run)-3 && seen[readHeading(p.blocks[run[last-1]].text)] > 1 {
			last--
		}
		if last >= 4 {
			for i := run[0]; i <= run[last-1]; i++ {
				p.blocks[i].printed = true
			}
		}
		run = nil
	}
	for i, b := range p.blocks {
		if !b.names() {
			continue
		}
		if len(run) > 0 {
			if before := p.blocks[run[len(run)-1]]; b.at-before.at-before.size > 2*maxHeading {
				end()
			}
		}
		run = append(run, i)
	}
	end()
}

// openerStyles are the styles of short paragraphs that most chapters open
// with. The style of the text itself never counts.
func (o *outline) openerStyles(text string) map[string]bool {
	chapters := 0
	opens := map[string]int{}
	titles := map[string]map[string]bool{}
	for _, p := range o.pages {
		if p.size < chapterText {
			continue
		}
		chapters++
		if b := p.blocks[0]; b.level == 0 && b.style != text && looksLikeTitle(b) {
			opens[b.style]++
			if titles[b.style] == nil {
				titles[b.style] = map[string]bool{}
			}
			titles[b.style][b.text] = true
		}
	}
	out := map[string]bool{}
	for style, n := range opens {
		if n >= 3 && n*2 >= chapters && len(titles[style])*10 >= n*7 {
			out[style] = true
		}
	}
	return out
}

// nameStyles are those of openers that chapters without a number have where
// several of them share a page: they come up again within the pages, each time
// with a new name and a chapter's text.
func (o *outline) nameStyles(openers map[string]bool) map[string]bool {
	type row struct {
		pages, within int // the times it heads a page, and is within one
		last, apart   int // where it was last, and the times a chapter's text is between two
	}
	rows := map[string]*row{}
	texts := map[string]map[string]bool{}
	before := 0 // characters of the pages before
	for _, p := range o.pages {
		for i, b := range p.blocks {
			if i > 0 && i < 4 { // a title that goes with the first line
				continue
			}
			if !openers[b.style] || p.list || b.printed || !looksLikeTitle(b) || readHeading(b.text).kind != kindTitle {
				continue
			}
			r := rows[b.style]
			if r == nil {
				r = &row{last: before + b.at}
				rows[b.style], texts[b.style] = r, map[string]bool{}
			}
			if i == 0 {
				r.pages++
			} else {
				r.within++
			}
			if before+b.at-r.last >= chapterText {
				r.apart++
			}
			r.last = before + b.at
			texts[b.style][b.text] = true
		}
		before += p.size
	}
	out := map[string]bool{}
	for style, r := range rows {
		n := r.pages + r.within
		if r.within > r.pages && len(texts[style])*10 >= n*7 && r.apart*10 >= (n-1)*7 {
			out[style] = true
		}
	}
	return out
}

// speakers are the names that head the chapters again and again, for who tells
// them: several names, or one name several times, with a chapter's text between
// them. In a play or an interview there is less.
func (o *outline) speakers(list []line, labels map[string]int) map[string]bool {
	start := make([]int, len(o.pages)) // characters of the pages before
	for i := 1; i < len(start); i++ {
		start[i] = start[i-1] + o.pages[i-1].size
	}
	names := map[string]bool{}
	n, first, last, opens := 0, 0, 0, false
	for _, l := range list {
		if l.kind != kindTitle || labels[l.Label] <= 3 || strings.ContainsFunc(l.Label, unicode.IsDigit) { // "Day 3"
			continue
		}
		last = start[l.page] + l.at
		if n++; n == 1 {
			first = last
		}
		names[l.Label] = true
		opens = opens || l.at == 0
	}
	if !opens || last-first < (n-1)*2*chapterText {
		return nil
	}
	return names
}

func looksLikeTitle(b block) bool {
	return b.size <= maxHeading && strings.ContainsFunc(b.text, isWordRune) &&
		!strings.ContainsAny(b.text[:1], "\"'") && !strings.HasPrefix(b.text, "“") && !strings.HasPrefix(b.text, "‘") &&
		!strings.HasPrefix(b.text, "»") && !strings.HasPrefix(b.text, "„") &&
		!strings.ContainsAny(b.text[len(b.text)-1:], ".,;:")
}

// numberStyles are the ways bare numbers are set that count chapters: they
// go 1, 2, 3 through the book (or anew in every part) with text between.
// Page numbers and the numbers of scenes do not.
func (o *outline) numberStyles() map[numberStyle]bool {
	type spot struct {
		num int
		at  int // characters of the book before it
	}
	rows := map[numberStyle][]spot{}
	parts, before := 0, 0
	for _, p := range o.pages {
		for _, b := range p.blocks {
			if b.size > maxHeading || p.list || b.printed {
				continue
			}
			switch h := readHeading(b.text); h.kind {
			case kindPart:
				parts++
			case kindNumber:
				for _, s := range stylesOf(b.at, b.level, b.style, h.form) {
					rows[s] = append(rows[s], spot{h.num, before + b.at})
				}
			}
		}
		before += p.size
	}
	out := map[numberStyle]bool{}
	for s, row := range rows {
		steps, anew := 0, 0
		for i, r := range row {
			switch {
			case i > 0 && r.num == row[i-1].num+1:
				steps++
			case i == 0 || r.num <= row[i-1].num:
				anew++
			}
		}
		if len(row) < 3 || row[0].num > 2 || (steps+anew)*10 < len(row)*9 {
			continue
		}
		between := (row[len(row)-1].at - row[0].at) / (len(row) - 1)
		if anew <= parts+2 && between >= 2*chapterText { // one anew for a foretaste of the next book
			out[s] = true
		}
	}
	return out
}

type numberStyle struct {
	style string
	form  numberForm
}

// styleOf takes h1 to h6 as one style: the first chapter of a part is often
// a level below its date or motto.
func styleOf(level int, style string, form numberForm) numberStyle {
	if level > 0 {
		style = "h"
	}
	return numberStyle{style, form}
}

// stylesOf are the styles a number counts for: its own, and as a converter can
// give the numbers several classes that look the same, that of all numbers
// and that of all at the top of a page.
func stylesOf(at, level int, style string, form numberForm) []numberStyle {
	out := []numberStyle{styleOf(level, style, form), {"any", form}}
	if at <= maxHeading {
		out = append(out, numberStyle{"top", form})
	}
	return out
}

// countsChapters reports whether a number is one of those in numbers.
func countsChapters(numbers map[numberStyle]bool, at, level int, style string, form numberForm) bool {
	return slices.ContainsFunc(stylesOf(at, level, style, form), func(s numberStyle) bool { return numbers[s] })
}

var footnote = regexp.MustCompile(`^\[\d+\]$`)

func isHeading(b block, i int, text string, openers map[string]bool, numbers map[numberStyle]bool) bool {
	if b.printed || b.size > maxHeading || footnote.MatchString(b.text) || !strings.ContainsFunc(b.text, isWordRune) {
		return false
	}
	if b.level > 0 || i < 4 && openers[b.style] && looksLikeTitle(b) {
		return true
	}
	switch h := readHeading(b.text); h.kind {
	case kindPart, kindChapter:
		if b.style == text && strings.HasSuffix(b.text, ".") && len(strings.Fields(b.text)) >= 4 {
			return false // a sentence: "Chapter 3 is about boats."
		}
		return h.form != formDigits || !startsNumbered(b.text)
	case kindMatter, kindInside:
		return b.size <= 40 && !(b.style == text && strings.HasSuffix(b.text, ".")) // "Maps." is a sentence
	case kindNumber:
		return countsChapters(numbers, b.at, b.level, b.style, h.form)
	}
	return false
}

// headingLines makes contents lines of a heading of one or more blocks: one
// for a part, one for a chapter, each with the title that goes with it.
func headingLines(blocks []block, page int, file string) []line {
	var out []line
	var before []string // titles above the number
	for i, b := range blocks {
		lines := b.lines
		if k := readHeading(b.lines[0]).kind; len(lines) > 1 && k != kindPart && k != kindChapter && k != kindNumber {
			lines = []string{b.text}
		}
		for _, text := range lines {
			l := newLine(text, place{page, b.at})
			l.File, l.ID, l.level, l.style = file, b.id, b.level, b.style
			if l.kind == kindTitle || l.kind == kindSkip && len(out) > 0 {
				if len(out) == 0 {
					before = append(before, text)
				} else if last := &out[len(out)-1]; !strings.Contains(last.Label, ": ") && len(last.Label)+len(text) < maxHeading {
					last.Label += ": " + text
				}
				continue
			}
			if len(out) == 0 && i > 0 { // the heading begins at its first block
				l.at, l.ID = blocks[0].at, blocks[0].id
			}
			out = append(out, l)
		}
	}
	switch {
	case len(out) == 0:
		l := newLine(before[0], place{page, blocks[0].at})
		l.File, l.ID, l.level = file, blocks[0].id, blocks[0].level
		if len(before) > 1 && len(before[0])+len(before[1]) < maxHeading {
			l.Label += ": " + before[1]
		}
		out = append(out, l)
	case len(before) > 0 && len(out) == 1 && !strings.Contains(out[0].Label, ": ") && out[0].kind != kindSkip:
		out[0].Label += ": " + before[len(before)-1]
	}
	for i := range out {
		if out[i].at == 0 {
			out[i].ID = "" // the page itself
		}
	}
	return out
}

// tidy drops what is no chapter, and finds the parts that do not say they
// are one.
func (o *outline) tidy(list []line, numbers map[numberStyle]bool) []line {
	parts, numbered := 0, 0
	levels := map[int]bool{} // h1 to h6 that chapters are in
	labels := map[string]int{}
	for i, l := range list {
		if l.kind == kindNumber && romanName(l.Label) && !countsChapters(numbers, l.at, l.level, l.style, l.form) {
			l.heading = heading{}
			list[i] = l
		}
		labels[l.Label]++
		switch l.kind {
		case kindPart:
			parts++
		case kindNumber:
			if l.level > 0 && !countsChapters(numbers, l.at, l.level, l.style, l.form) {
				list[i].inside = true // scenes: 1, 2, 3 anew in each chapter
				continue
			}
			numbered++
			levels[l.level] = true
		case kindChapter:
			numbered++
			levels[l.level] = true
		case kindTitle:
			if l.at == 0 && o.pages[l.page].size >= chapterText {
				levels[l.level] = true
			}
		}
	}
	title := strings.ToLower(o.book.Metadata.Title)
	running := 0 // times the book's title heads a page: a scan with the page heads left in
	for _, l := range list {
		if l.at == 0 && strings.ToLower(l.Label) == title {
			running++
		}
	}
	var names map[string]bool
	if numbered == 0 {
		names = o.speakers(list, labels)
	}
	named := map[int]bool{} // pages
	for i, l := range list {
		if names[l.Label] {
			list[i].main, named[l.page] = true, true
		}
	}
	var out []line
	skip := -1 // page that opens with "Also by the author"
	for i, l := range list {
		if l.kind == kindSkip && l.at <= maxHeading {
			skip = l.page
		}
		if l.kind == kindTitle && l.page == skip {
			end := o.pages[l.page].size
			if i+1 < len(list) && list[i+1].page == l.page {
				end = list[i+1].at
			}
			if end-l.at < chapterText { // a series of other books
				continue
			}
		}
		switch l.kind {
		case kindSkip:
			continue
		case kindPart:
			if parts == 1 { // "Book One" of a series
				continue
			}
		case kindTitle:
			if strings.ToLower(l.Label) == title || !strings.ContainsFunc(l.Label, unicode.IsLetter) || // a year
				running > 3 ||
				labels[l.Label] > 3 && (numbered > 0 || l.at > 0) && !names[l.Label] || // who speaks
				l.at > 0 && named[l.page] && !names[l.Label] { // scenes
				continue
			}
			l.inside = l.at > 0 && numbered > 0 && !levels[l.level]
		}
		if n := len(out); n > 0 && strings.EqualFold(out[n-1].Label, l.Label) && l.kind != kindNumber &&
			(l.kind != kindTitle || same(out[n-1], l) || o.pages[out[n-1].page].size <= dividerText) { // a half title before it
			continue
		}
		out = append(out, l)
	}
	out = o.partTitles(o.unnamedParts(out))
	return slices.DeleteFunc(out, func(l line) bool { // a dedication, an advertisement
		return l.kind == kindTitle && l.level == 0 && o.pages[l.page].size < chapterText
	})
}

// partTitles moves a part's title to it where the page ends after "Part One"
// and the next one opens with the titles of the part and of its chapter.
func (o *outline) partTitles(list []line) []line {
	for i := range list {
		if i == 0 || list[i-1].kind != kindPart || list[i].kind != kindTitle || list[i].at > 0 ||
			strings.Contains(list[i-1].Label, ": ") || o.pages[list[i-1].page].size-list[i-1].at > maxHeading {
			continue
		}
		if part, chapter, ok := strings.Cut(list[i].Label, ": "); ok {
			list[i-1].Label += ": " + part
			list[i].Label = chapter
		}
	}
	return list
}

// unnamedParts finds part pages that only have a title.
func (o *outline) unnamedParts(list []line) []line {
	first := slices.IndexFunc(list, line.numbered)
	if first < 0 {
		return list
	}
	// Titles alone on their page, with a chapter after it.
	var alone []int
	for i, l := range list {
		if l.kind == kindTitle && l.at == 0 && o.pages[l.page].size <= dividerText && i+1 < len(list) && list[i+1].numbered() {
			alone = append(alone, i)
		}
	}
	if len(alone) >= 2 && alone[len(alone)-1] > first {
		for _, i := range alone {
			list[i].kind = kindPart
		}
	}
	// The parts are counted from II: part I is the page before chapter 1.
	i := slices.IndexFunc(list, func(l line) bool { return l.kind == kindPart })
	if i < first || list[i].num != 2 || list[first].at > 0 || list[first].page < 2 {
		return list
	}
	at := list[first].page - 1
	p := o.pages[at]
	if len(p.blocks) == 0 || p.size > maxHeading || strings.EqualFold(p.blocks[0].text, o.book.Metadata.Title) {
		return list
	}
	if first > 0 && list[first-1].page == at {
		list[first-1].kind = kindPart
		return list
	}
	l := newLine(p.blocks[0].text, place{at, 0})
	l.kind, l.File = kindPart, p.file
	return slices.Insert(list, first, l)
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
