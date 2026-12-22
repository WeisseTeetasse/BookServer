package content

import (
	"sort"
	"strings"

	"bookserver/internal/epub"
	"bookserver/internal/readertype"
)

// Turning a search match into a place in a KEPUB page, for a reader to show.

// FindPassage finds the n-th match (from 0, in text order) of q in a KEPUB
// page: the same matches a search counts on that page. When there is no n-th
// one, it gives the first. Matches that touch it, with only white space
// between, are part of the range: words typed without quotes that stand
// together are marked together, as a snippet shows them. The range's File is left to the caller. ok is false
// when the page has no match, or no sentence spans to name a place with.
func FindPassage(data []byte, q Query, n int) (p readertype.Range, ok bool) {
	text, runs := epub.SpanText(data)
	ws := words(text)
	ms := q.matches(ws)
	if len(ms) == 0 {
		return readertype.Range{}, false
	}
	if n < 0 || n >= len(ms) {
		n = 0
	}
	a, b := stretch(text, ws, ms, n)
	start, ok1 := spotAt(text, runs, ws[a].start, false)
	end, ok2 := spotAt(text, runs, ws[b-1].end, true)
	if !ok1 || !ok2 {
		return readertype.Range{}, false
	}
	return readertype.Range{Start: start, End: end}, true
}

// stretch is the words [a, b) of match n together with the matches that
// overlap it or follow one another without anything but white space.
func stretch(text string, ws []word, ms []match, n int) (a, b int) {
	touches := func(end, next int) bool { // word end-1 and word next
		return next <= end && (next < end || strings.TrimSpace(text[ws[end-1].end:ws[next].start]) == "")
	}
	a, b = ms[n].a, ms[n].b
	// ms is in the order of where a match starts.
	for _, m := range ms[n+1:] {
		if !touches(b, m.a) {
			break
		}
		b = max(b, m.b)
	}
	for i := n - 1; i >= 0; i-- {
		if m := ms[i]; touches(m.b, a) {
			a, b = m.a, max(b, m.b)
		}
	}
	return a, b
}

// spotAt names the byte offset at of the text; end says that it is where a
// stretch ends (just past its last byte). Text outside every span (a
// preformatted block) is taken in whole: a start moves back to the end of
// the span before it, an end on to the start of the span after it.
func spotAt(text string, runs []epub.Run, at int, end bool) (readertype.Spot, bool) {
	// The run holding the byte: the last starting before it.
	probe := at
	if end {
		probe = at - 1
	}
	i := sort.Search(len(runs), func(i int) bool { return runs[i].Start > probe }) - 1
	if i < 0 {
		return readertype.Spot{}, false
	}
	inSpan := func(r epub.Run, at int) readertype.Spot {
		return readertype.Spot{Span: r.Span, Char: r.Char + epub.UTF16Len(text[r.Start:at])}
	}
	if r := runs[i]; r.Span != "" {
		return inSpan(r, min(at, r.End)), true
	}
	before := func() (readertype.Spot, bool) {
		for j := i - 1; j >= 0; j-- {
			if r := runs[j]; r.Span != "" {
				return inSpan(r, r.End), true
			}
		}
		return readertype.Spot{}, false
	}
	after := func() (readertype.Spot, bool) {
		for j := i + 1; j < len(runs); j++ {
			if r := runs[j]; r.Span != "" {
				return inSpan(r, r.Start), true
			}
		}
		return readertype.Spot{}, false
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
