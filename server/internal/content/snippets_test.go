package content

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fill is n numbered filler words from f<first> on, so that an expected
// snippet names exactly which words it holds.
func fill(first, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = fmt.Sprintf("f%d", first+i)
	}
	return strings.Join(w, " ")
}

// Which passages are cut when a page has several: a passage is up to 14
// words before a match and 24 after it, and is ranked by how many of the
// query's words it holds (each counted once, however often it occurs).
func TestSnippetsChooses(t *testing.T) {
	// "sea" alone, then "sea ship" further down.
	two := fill(1, 30) + " sea " + fill(31, 50) + " sea ship " + fill(81, 30)
	best := "… " + fill(67, 14) + " [sea ship] " + fill(81, 23) + " …"
	alone := "… " + fill(17, 14) + " [sea] " + fill(31, 24) + " …"
	// Every passage that holds both, among one that holds only one.
	several := fill(1, 20) + " sea ship " + fill(21, 40) + " sea " + fill(61, 40) + " ship sea " + fill(101, 10)
	first := "… " + fill(7, 14) + " [sea ship] " + fill(21, 23) + " …"
	last := "… " + fill(87, 14) + " [ship sea] " + fill(101, 10)

	cases := []struct {
		name    string
		text    string
		inOrder bool
		max     int
		count   int
		want    []string
	}{
		{"the most words first, then the next one that does not overlap", two, false, 5, 3, []string{best, alone}},
		{"no more than asked for", two, false, 1, 3, []string{best}},
		{"one word three times is worth less than both words", "sea sea sea " + fill(1, 60) + " sea ship", false, 1, 5,
			[]string{"… " + fill(47, 14) + " [sea ship]"}},
		{"in order: all passages with both words, counted as passages", several, true, 10, 2, []string{first, last}},
		{"in order: the count keeps those left out", several, true, 1, 2, []string{first}},
		{"a word 24 on is still in the passage", "sea " + fill(1, 23) + " ship", true, 10, 1,
			[]string{"[sea] " + fill(1, 23) + " [ship]"}},
		{"a word 25 on is not: the best single passage", "sea " + fill(1, 24) + " ship", true, 10, 1,
			[]string{"[sea] " + fill(1, 24) + " …"}},
	}
	q := ParseQuery("sea ship ")
	for _, c := range cases {
		ss, n := q.snippetsIn(c.text, c.max, c.inOrder)
		var got []string
		for _, s := range ss {
			got = append(got, render(s.parts))
		}
		if n != c.count || !slices.Equal(got, c.want) {
			t.Errorf("%s: count %d, want %d\n got %q\nwant %q", c.name, n, c.count, got, c.want)
		}
	}
}

// The reviewer's case: 5,000 hits of one word in one chapter.
func BenchmarkSnippetsManyHits(b *testing.B) {
	text := strings.Repeat("the sea was calm and grey, ", 5000)
	for _, c := range []struct {
		q       string
		inOrder bool
	}{{"sea", false}, {"sea", true}, {"sea calm", false}, {"sea calm", true}} {
		b.Run(fmt.Sprintf("%s/inOrder=%v", strings.ReplaceAll(c.q, " ", "+"), c.inOrder), func(b *testing.B) {
			q := ParseQuery(c.q)
			for i := 0; i < b.N; i++ {
				q.snippetsIn(text, 5, c.inOrder)
			}
		})
	}
}
