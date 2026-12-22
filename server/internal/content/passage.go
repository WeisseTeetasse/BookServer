package content

import (
	"sort"

	"bookserver/internal/epub"
)

// Turning a search match into a place in a KEPUB page, for a reader to show.

// Spot is a point in a page: a sentence span and a UTF-16 offset in its text.
type Spot struct {
	Span string
	Char int
}

// Passage is a stretch of a page's text.
type Passage struct{ Start, End Spot }

// FindPassage finds the n-th match (from 0, in text order) of q in a KEPUB
// page: the same matches a search counts on that page. When there is no n-th
// one, it gives the first. ok is false when the page has none, or has no
// sentence spans to name a place with.
func FindPassage(data []byte, q Query, n int) (p Passage, ok bool) {
	text, runs := epub.SpanText(data)
	ws := words(text)
	ms := q.matches(ws)
	if len(ms) == 0 {
		return Passage{}, false
	}
	if n < 0 || n >= len(ms) {
		n = 0
	}
	m := ms[n]
	start, ok1 := spotAt(text, runs, ws[m.a].start, false)
	end, ok2 := spotAt(text, runs, ws[m.b-1].end, true)
	if !ok1 || !ok2 {
		return Passage{}, false
	}
	return Passage{Start: start, End: end}, true
}

// spotAt names the byte offset at of the text; end says that it is where a
// stretch ends (just past its last byte). Text outside every span (a
// preformatted block) is taken in whole: a start moves back to the end of
// the span before it, an end on to the start of the span after it.
func spotAt(text string, runs []epub.Run, at int, end bool) (Spot, bool) {
	// The run holding the byte: the last starting before it.
	probe := at
	if end {
		probe = at - 1
	}
	i := sort.Search(len(runs), func(i int) bool { return runs[i].Start > probe }) - 1
	if i < 0 {
		return Spot{}, false
	}
	inSpan := func(r epub.Run, at int) Spot {
		return Spot{Span: r.Span, Char: r.Char + epub.UTF16Len(text[r.Start:at])}
	}
	if r := runs[i]; r.Span != "" {
		return inSpan(r, min(at, r.End)), true
	}
	before := func() (Spot, bool) {
		for j := i - 1; j >= 0; j-- {
			if r := runs[j]; r.Span != "" {
				return inSpan(r, r.End), true
			}
		}
		return Spot{}, false
	}
	after := func() (Spot, bool) {
		for j := i + 1; j < len(runs); j++ {
			if r := runs[j]; r.Span != "" {
				return inSpan(r, r.Start), true
			}
		}
		return Spot{}, false
	}
	first, second := before, after
	if end {
		first, second = after, before
	}
	if s, ok := first(); ok {
		return s, true
	}
	return second()
}
