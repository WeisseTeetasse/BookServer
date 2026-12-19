package content

import (
	"context"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"bookserver/internal/epub"
	"bookserver/internal/search"
)

// CountMatches counts the pages matching a typed query (for measuring).
func (ix *Index) CountMatches(ctx context.Context, q string) (int, error) {
	m := MatchExpr(q)
	if m == "" {
		return 0, nil
	}
	var n int
	err := ix.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM text_fts WHERE text_fts MATCH ?`, m).Scan(&n)
	return n, err
}

// PageHit is a page that matched.
type PageHit struct {
	Index int
	Title string
	Rank  float64 // bm25: lower is better
}

// BookHit is one book with matching pages, best page first.
type BookHit struct {
	BookID int64
	Score  float64
	Pages  []PageHit
}

// Books returns every book with pages matching the query, best first.
// A book ranks by its three best pages, so a book that is about the
// words beats one that mentions them once.
func (ix *Index) Books(ctx context.Context, q Query) ([]BookHit, error) {
	expr := q.Expr()
	if expr == "" {
		return nil, nil
	}
	rows, err := ix.r.QueryContext(ctx, `SELECT p.book_id, p.idx, p.title, bm25(text_fts)
		FROM text_fts JOIN pages p ON p.id = text_fts.rowid
		WHERE text_fts MATCH ? ORDER BY bm25(text_fts)`, expr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byBook := map[int64]*BookHit{}
	var order []*BookHit
	for rows.Next() {
		var id int64
		var p PageHit
		if err := rows.Scan(&id, &p.Index, &p.Title, &p.Rank); err != nil {
			return nil, err
		}
		b := byBook[id]
		if b == nil {
			b = &BookHit{BookID: id}
			byBook[id] = b
			order = append(order, b)
		}
		if len(b.Pages) < 3 {
			b.Score += -p.Rank
		}
		b.Pages = append(b.Pages, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]BookHit, len(order))
	for i, b := range order {
		out[i] = *b
	}
	slices.SortStableFunc(out, func(a, b BookHit) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return 0
	})
	return out, nil
}

// BookPages returns one book's pages that match, in reading order.
func (ix *Index) BookPages(ctx context.Context, bookID int64, q Query) ([]PageHit, error) {
	expr := q.Expr()
	if expr == "" {
		return nil, nil
	}
	rows, err := ix.r.QueryContext(ctx, `SELECT p.idx, p.title, bm25(text_fts)
		FROM text_fts JOIN pages p ON p.id = text_fts.rowid
		WHERE text_fts MATCH ? AND text_fts.rowid IN (SELECT id FROM pages WHERE book_id = ?)
		ORDER BY p.idx`, expr, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PageHit{}
	for rows.Next() {
		var p PageHit
		if err := rows.Scan(&p.Index, &p.Title, &p.Rank); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- snippets ----

// Part is a piece of a snippet; Hit marks the words that matched.
type Part struct {
	Text string
	Hit  bool
}

// Snippet is a passage around a match.
type Snippet struct {
	Page  int
	Title string
	Parts []Part
}

type word struct {
	start, end int // byte offsets in the text
	norm       string
}

func words(text string) []word {
	out := make([]word, 0, len(text)/6+1)
	start := -1
	for i, r := range text {
		in := unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)
		if in && start < 0 {
			start = i
		} else if !in && start >= 0 {
			out = append(out, word{start, i, search.Normalize(text[start:i])})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, word{start, len(text), search.Normalize(text[start:])})
	}
	return out
}

type match struct{ a, b, phrase int } // words [a, b) match phrase

// matches returns where the phrases of q match, in text order.
func (q Query) matches(ws []word) []match {
	var out []match
	for pi, ph := range q.Phrases {
		prefix := q.Prefix && pi == len(q.Phrases)-1 && len(ph) == 1
		for i := 0; i+len(ph) <= len(ws); i++ {
			ok := true
			for k, w := range ph {
				got := ws[i+k].norm
				if !(got == w || prefix && strings.HasPrefix(got, w) || matchSplit(got, w)) {
					ok = false
					break
				}
			}
			if ok {
				out = append(out, match{i, i + len(ph), pi})
			}
		}
	}
	slices.SortFunc(out, func(x, y match) int { return x.a - y.a })
	return out
}

// matchSplit: a word the index split further (e.g. "o'clock" -> "o clock")
// still matches on its first part.
func matchSplit(got, w string) bool {
	first, _, split := strings.Cut(strings.TrimSpace(got), " ")
	return split && first == w
}

const (
	before = 14 // words of context before a match
	after  = 24 // and after
)

// snippetsIn cuts up to max snippets out of a page's text and returns
// the number of matches on it. A snippet is the words around a match; the
// best ones hold the most of the query's words. inOrder: every passage
// that holds all of them, in text order (or the best one when none does);
// otherwise the best passages first.
func (q Query) snippetsIn(text string, max int, inOrder bool) (out [][]Part, count int) {
	ws := words(text)
	ms := q.matches(ws)
	count = len(ms)
	if len(ms) == 0 {
		return nil, 0
	}
	type window struct{ from, to, score int }
	wins := make([]window, len(ms))
	all := len(q.Phrases)
	seen := make([]int, all) // seen[p] == i+1: phrase p is in window i
	for i, m := range ms {
		from, to := m.a-before, m.b+after
		if from < 0 {
			from = 0
		}
		if to > len(ws) {
			to = len(ws)
		}
		score := 1
		if all > 1 {
			// ms is in text order: only matches starting inside the window can lie in it.
			score = 0
			for j := sort.Search(len(ms), func(j int) bool { return ms[j].a >= from }); j < len(ms) && ms[j].a < to; j++ {
				if o := ms[j]; o.b <= to && seen[o.phrase] != i+1 {
					seen[o.phrase] = i + 1
					score++
				}
			}
		}
		wins[i] = window{from, to, score}
	}
	var pick []window
	if inOrder {
		for _, w := range wins {
			if w.score == all {
				pick = append(pick, w)
			}
		}
	}
	if len(pick) == 0 {
		pick = slices.Clone(wins)
		slices.SortStableFunc(pick, func(x, y window) int { return y.score - x.score })
		if inOrder {
			pick = pick[:1]
		}
	}
	var taken []window
	if inOrder {
		// pick is in text order, so a window overlaps a taken one exactly
		// when it starts before the furthest end taken so far.
		far := -1
		for _, w := range pick {
			if w.from < far {
				continue
			}
			taken = append(taken, w)
			if w.to > far {
				far = w.to
			}
		}
		// Count passages, not single words: "she said" is one match.
		count = len(taken)
		taken = taken[:min(max, len(taken))]
	} else {
		for _, w := range pick {
			if len(taken) >= max {
				break
			}
			if slices.ContainsFunc(taken, func(t window) bool { return w.from < t.to && t.from < w.to }) {
				continue
			}
			taken = append(taken, w)
		}
	}
	for _, w := range taken {
		out = append(out, cut(text, ws, ms, w.from, w.to))
	}
	return out, count
}

// cut builds the parts of words [from, to), marking matches.
func cut(text string, ws []word, ms []match, from, to int) []Part {
	var parts []Part
	add := func(s string, hit bool) {
		s = squash(s)
		if s == "" {
			return
		}
		if n := len(parts); n > 0 && parts[n-1].Hit == hit {
			parts[n-1].Text += s
			return
		}
		parts = append(parts, Part{Text: s, Hit: hit})
	}
	start := ws[from].start
	end := ws[to-1].end
	// Take trailing punctuation of the last word along.
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if !unicode.IsPunct(r) {
			break
		}
		end += size
	}
	pos := start
	for _, m := range ms { // in text order
		if m.a >= to {
			break
		}
		if m.b <= from {
			continue
		}
		hs, he := ws[max(m.a, from)].start, ws[min(m.b, to)-1].end
		if hs < pos {
			continue
		}
		gap := text[pos:hs]
		add(gap, strings.TrimSpace(gap) == "" && len(parts) > 0 && parts[len(parts)-1].Hit) // "[she said]", not "[she] [said]"
		add(text[hs:he], true)
		pos = he
	}
	add(text[pos:end], false)
	if from > 0 && len(parts) > 0 {
		parts = slices.Insert(parts, 0, Part{Text: "… "})
	}
	if to < len(ws) && len(parts) > 0 {
		parts = append(parts, Part{Text: " …"})
	}
	return parts
}

// squash turns every run of white space (newlines too) into one space.
func squash(s string) string {
	var b strings.Builder
	sp := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !sp {
				b.WriteByte(' ')
			}
			sp = true
			continue
		}
		sp = false
		b.WriteRune(r)
	}
	return b.String()
}

// Snippets reads the given pages of a book and cuts up to max snippets,
// taking at most perPage from each page, in the order of pages given.
// It also returns the matches on those pages. inOrder: see snippetsIn.
func Snippets(epubPath string, q Query, pages []PageHit, limit, perPage int, inOrder bool) ([]Snippet, int, error) {
	b, err := epub.Open(epubPath)
	if err != nil {
		return nil, 0, err
	}
	defer b.Close()
	var out []Snippet
	total := 0
	for _, p := range pages {
		if p.Index >= len(b.Spine()) {
			continue
		}
		pg, err := b.Page(p.Index)
		if err != nil {
			continue
		}
		room := max(0, min(perPage, limit-len(out)))
		parts, n := q.snippetsIn(pg.Text, room, inOrder)
		total += n
		for _, ps := range parts {
			out = append(out, Snippet{Page: p.Index, Title: p.Title, Parts: ps})
		}
	}
	return out, total, nil
}
