package highlights

// Where a highlight's words are in a chapter of the KEPUB, for the web
// reader: a sentence span and an offset in its text, counted as a browser
// counts it (UTF-16 units of textContent).

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"golang.org/x/net/html"

	"bookserver/internal/epub"
	"bookserver/internal/readertype"
)

// maxChapterText keeps a broken book from eating the server's memory.
const maxChapterText = 16 << 20

// chapterText is one chapter as the reader's page has it.
type chapterText struct {
	units []uint16       // the body's text
	spans []textSpan     // the sentence spans, in the order they start
	byID  map[string]int // span id -> index; the first of a doubled id counts
}

// textSpan is a sentence span as a stretch of units.
type textSpan struct {
	id         string
	start, end int
}

func parseChapter(data []byte) *chapterText {
	c := &chapterText{byID: map[string]int{}}
	z := html.NewTokenizer(bytes.NewReader(data))
	var open []int // every <span> not yet closed: its index in spans, -1 without a sentence id
	skip := ""     // inside head, script or style: the element to wait for
	for {
		switch tt := z.Next(); tt {
		case html.ErrorToken: // the end, or broken markup: keep what was read
			for _, i := range open {
				if i >= 0 {
					c.spans[i].end = len(c.units)
				}
			}
			return c
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, more := z.TagName()
			tag := string(name)
			// XHTML: <title/> or <script/> is empty, not the start of raw text.
			if tt == html.SelfClosingTagToken {
				z.NextIsNotRawText()
			}
			if skip != "" {
				if tt == html.EndTagToken && tag == skip {
					skip = ""
				}
				continue
			}
			switch {
			case tt == html.StartTagToken && (tag == "head" || tag == "script" || tag == "style"):
				skip = tag
			case tag == "span" && tt == html.StartTagToken:
				id := ""
				for more {
					var k, v []byte
					k, v, more = z.TagAttr()
					if string(k) == "id" && isSpanID(string(v)) {
						id = string(v)
					}
				}
				i := -1
				if id != "" {
					i = len(c.spans)
					c.spans = append(c.spans, textSpan{id: id, start: len(c.units)})
					if _, doubled := c.byID[id]; !doubled {
						c.byID[id] = i
					}
				}
				open = append(open, i)
			case tag == "span" && tt == html.EndTagToken && len(open) > 0:
				if i := open[len(open)-1]; i >= 0 {
					c.spans[i].end = len(c.units)
				}
				open = open[:len(open)-1]
			}
		case html.TextToken:
			if skip == "" {
				for _, r := range string(z.Text()) {
					c.units = utf16.AppendRune(c.units, r)
				}
			}
		}
	}
}

// isSpanID: an id the KEPUB conversion gives a sentence, "kobo.12.3".
func isSpanID(id string) bool {
	_, _, ok := spanNumbers(id)
	return ok
}

func spanNumbers(id string) (paragraph, sentence int, ok bool) {
	rest, ok := strings.CutPrefix(id, "kobo.")
	if !ok {
		return 0, 0, false
	}
	p, s, ok := strings.Cut(rest, ".")
	paragraph, err1 := strconv.Atoi(p)
	sentence, err2 := strconv.Atoi(s)
	return paragraph, sentence, ok && err1 == nil && err2 == nil && paragraph >= 0 && sentence >= 0
}

// offset is a spot as a unit of the chapter; false when the chapter has no
// such sentence or the sentence is shorter.
func (c *chapterText) offset(s readertype.Spot) (int, bool) {
	i, ok := c.byID[s.Span]
	if !ok || s.Char < 0 || s.Char > c.spans[i].end-c.spans[i].start {
		return 0, false
	}
	return c.spans[i].start + s.Char, true
}

// squash is the text without what may differ between two readings of the
// same words (blanks, line breaks, soft hyphens), and for each of its runes
// the unit it starts at and the one after it.
func squash(units []uint16) (text []rune, from, to []int) {
	for i := 0; i < len(units); {
		r, n := rune(units[i]), 1
		if utf16.IsSurrogate(r) && i+1 < len(units) {
			r, n = utf16.DecodeRune(r, rune(units[i+1])), 2
		}
		if !ignored(r) {
			text, from, to = append(text, r), append(from, i), append(to, i+n)
		}
		i += n
	}
	return text, from, to
}

func ignored(r rune) bool {
	return unicode.IsSpace(r) || r == '\u00ad' || r == '\u200b' || r == '\ufeff'
}

func squashString(s string) string {
	return strings.Map(func(r rune) rune {
		if ignored(r) {
			return -1
		}
		return r
	}, s)
}

// place finds the words of a highlight. The stored spots count when the words
// are there. Else (another file of the book, or a device that counts in its
// own way) the same words are looked for in the chapter, the ones nearest to
// the stored start first. False: they cannot be placed.
func (c *chapterText) place(start, end readertype.Spot, words string) (readertype.Spot, readertype.Spot, bool) {
	none := readertype.Spot{}
	want := []rune(squashString(words))
	if len(want) == 0 {
		return none, none, false
	}
	a, aok := c.offset(start)
	b, bok := c.offset(end)
	if aok && bok && a < b {
		if got, _, _ := squash(c.units[a:b]); slices.Equal(got, want) {
			return start, end, true
		}
	}
	text, from, to := squash(c.units)
	best := -1
	for i := 0; i+len(want) <= len(text); i++ {
		if !slices.Equal(text[i:i+len(want)], want) {
			continue
		}
		if best < 0 || aok && abs(from[i]-a) < abs(from[best]-a) {
			best = i
		}
		if !aok {
			break
		}
	}
	if best < 0 {
		return none, none, false
	}
	s, ok1 := c.startSpot(from[best])
	e, ok2 := c.endSpot(to[best+len(want)-1])
	return s, e, ok1 && ok2
}

// startSpot names the unit u as the first of a stretch; text outside every
// sentence moves on to the next one.
func (c *chapterText) startSpot(u int) (readertype.Spot, bool) {
	for i := len(c.spans) - 1; i >= 0; i-- {
		if s := c.spans[i]; s.start <= u && u < s.end {
			return readertype.Spot{Span: s.id, Char: u - s.start}, true
		}
	}
	for _, s := range c.spans {
		if s.start >= u {
			return readertype.Spot{Span: s.id}, true
		}
	}
	return readertype.Spot{}, false
}

// endSpot names the unit v as the one after a stretch; text outside every
// sentence moves back to the end of the one before.
func (c *chapterText) endSpot(v int) (readertype.Spot, bool) {
	for i := len(c.spans) - 1; i >= 0; i-- {
		if s := c.spans[i]; s.start < v && v <= s.end {
			return readertype.Spot{Span: s.id, Char: v - s.start}, true
		}
	}
	for i := len(c.spans) - 1; i >= 0; i-- {
		if s := c.spans[i]; s.end <= v {
			return readertype.Spot{Span: s.id, Char: s.end - s.start}, true
		}
	}
	return readertype.Spot{}, false
}

func abs(n int) int { return max(n, -n) }

// placer places highlights of one book, reading each chapter once.
type placer struct {
	ix       *bookIndex
	pages    int
	book     *epub.Book // nil: the book's file cannot be read
	chapters map[string]*chapterText
}

// placer reads the book's KEPUB. Without a readable one nothing is placed.
// The caller closes it.
func (s *Service) placer(ctx context.Context, bookID int64) *placer {
	p := &placer{chapters: map[string]*chapterText{}}
	p.ix, p.pages = s.index(ctx, bookID)
	path, _, _ := s.bookSource(ctx, bookID)
	if path == "" {
		return p
	}
	b, err := epub.Open(filepath.Join(s.Paths.Root, path))
	if err != nil {
		slog.Warn("Could not read a book to show its highlights in the text", "code", "HIL-205", "book", bookID, "err", err)
		return p
	}
	p.book = b
	return p
}

func (p *placer) close() {
	if p.book != nil {
		p.book.Close()
	}
}

// chapter is the chapter a Kobo's file name means, and its path in the book;
// nil when the book has none such.
func (p *placer) chapter(name string) (string, *chapterText) {
	if p.ix == nil || p.book == nil {
		return "", nil
	}
	file := p.ix.match(name)
	if file == "" {
		return "", nil
	}
	c, seen := p.chapters[file]
	if !seen {
		if data, ok := readEntry(p.book, file); ok {
			c = parseChapter(data)
		}
		p.chapters[file] = c
	}
	return file, c
}

// readEntry reads one file of the book, unless it is missing, broken or huge.
func readEntry(b *epub.Book, file string) ([]byte, bool) {
	e, ok := b.Entry(file)
	if !ok || e.Size > maxChapterText {
		return nil, false
	}
	rc, err := e.Open()
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxChapterText))
	return data, err == nil
}

// find places the words of a highlight made between two spots of the file.
func (p *placer) find(name string, start, end readertype.Spot, words string) *readertype.Range {
	file, c := p.chapter(name)
	if c == nil {
		return nil
	}
	a, b, ok := c.place(start, end, words)
	if !ok {
		return nil
	}
	return &readertype.Range{File: file, Start: a, End: b}
}
