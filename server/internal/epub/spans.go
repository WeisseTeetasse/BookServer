package epub

import (
	"regexp"
	"slices"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// A KEPUB page's text together with where every word sits in its sentence
// spans, to turn a place in the plain text (a search match) into one a
// reader can show. The text is HTMLText's, byte for byte: the same walk
// writes both.

// Run is one word of the text, or the part of one inside a single span.
type Run struct {
	Start, End int    // bytes in the text
	Span       string // id of the sentence span, "kobo.12.3"; "" = in none
	Char       int    // UTF-16 offset of the word in the span's text, as a browser counts
}

// SpanText is HTMLText's text of a page and its words' places, in order.
func SpanText(data []byte) (string, []Run) {
	t := &spanTracker{}
	_, text := htmlText(data, t)
	// The text is trimmed at its end; a word never reaches past it.
	for i := range t.runs {
		t.runs[i].End = min(t.runs[i].End, len(text))
	}
	return text, slices.DeleteFunc(t.runs, func(r Run) bool { return r.Start >= r.End })
}

// UTF16Len is the length of s the way a browser counts it.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16Width(r)
	}
	return n
}

func utf16Width(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

var spanName = regexp.MustCompile(`^kobo\.\d+\.\d+$`)

type spanTracker struct {
	open []openSpan // every <span> not yet closed, outermost first
	runs []Run
}

type openSpan struct {
	id    string // "" = a span of the book's own
	chars int    // UTF-16 units of its text so far
}

type wordFrom struct {
	span string
	char int
}

func (t *spanTracker) tag(z *html.Tokenizer, tt html.TokenType) {
	switch tt {
	case html.StartTagToken:
		id := ""
		for {
			k, v, more := z.TagAttr()
			if string(k) == "id" && spanName.Match(v) {
				id = string(v)
			}
			if !more {
				break
			}
		}
		t.open = append(t.open, openSpan{id: id})
	case html.EndTagToken:
		if len(t.open) > 0 {
			t.open = t.open[:len(t.open)-1]
		}
	}
}

// text takes the next piece of the page's text and says where each of its
// words (as strings.Fields splits it) is. Every piece counts, white space
// too: it is part of its span's text.
func (t *spanTracker) text(s string) []wordFrom {
	span, base := "", 0
	for i := len(t.open) - 1; i >= 0; i-- {
		if t.open[i].id != "" {
			span, base = t.open[i].id, t.open[i].chars
			break
		}
	}
	var out []wordFrom
	at, in := 0, false
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		if space := unicode.IsSpace(r); space {
			in = false
		} else if !in {
			in = true
			from := wordFrom{span: span}
			if span != "" {
				from.char = base + at
			}
			out = append(out, from)
		}
		at += utf16Width(r)
	}
	for i := range t.open {
		t.open[i].chars += at
	}
	return out
}

func (t *spanTracker) wrote(at int, word string, from wordFrom) {
	t.runs = append(t.runs, Run{Start: at, End: at + len(word), Span: from.span, Char: from.char})
}
