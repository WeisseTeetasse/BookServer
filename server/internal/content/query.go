package content

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"strings"
	"time"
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
	Title string  // empty in a BookHit; see Titles
	Rank  float64 // bm25: lower is better; 0 when the search was not ranked
	id    int64   // row in pages and text_fts
	chars int
}

// BookHit is one book with matching pages.
type BookHit struct {
	BookID int64
	Score  float64   // higher is better; 0 when the search was not ranked
	Count  int       // pages that match
	Pages  []PageHit // its best matching pages (at most bestPages), best first
}

// bestPages is how many of a book's pages a BookHit keeps: enough for the
// two passages a search shows, when a page yields none.
const bestPages = 4

// Books returns every book with pages matching the query, best first.
//
// A book ranks by its three best pages (bm25), so a book that is about the
// words beats one that mentions them once. When the query matches more than
// half of all pages, it is not ranked: each of its words is then on more
// than half the pages, where bm25 gives a word next to no weight (FTS5
// clamps such a word's IDF to 1e-6), yet scoring would cost more than
// finding. Books then come with the most matching pages first, and their
// longest matching pages stand for their best.
//
// The list is kept for a short while, so asking for the next books of the
// same query does not search again; the result is shared and read-only.
func (ix *Index) Books(ctx context.Context, q Query) ([]BookHit, error) {
	expr := q.Expr()
	if expr == "" {
		return nil, nil
	}
	gen := ix.gen.Load()
	if hits, ok := ix.cache.get(expr, gen, time.Now()); ok {
		return hits, nil
	}
	hits, err := ix.books(ctx, expr)
	if err != nil {
		return nil, err
	}
	ix.cache.put(expr, gen, time.Now(), hits)
	return hits, nil
}

func (ix *Index) books(ctx context.Context, expr string) ([]BookHit, error) {
	all, err := ix.pageCount(ctx)
	if err != nil {
		return nil, err
	}
	type row struct {
		book int64
		p    PageHit
	}
	var found []row
	rows, err := ix.r.QueryContext(ctx, `SELECT text_fts.rowid, p.book_id, p.idx, p.chars
		FROM text_fts JOIN pages p ON p.id = text_fts.rowid WHERE text_fts MATCH ?`, expr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.p.id, &r.book, &r.p.Index, &r.p.chars); err != nil {
			return nil, err
		}
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	ranked := 2*len(found) <= all
	if ranked && len(found) > 0 {
		// Scores, in a second pass over the same pages: both lists in rowid order.
		cmp := func(a, b row) int { return cmpInt(a.p.id, b.p.id) }
		if !slices.IsSortedFunc(found, cmp) {
			slices.SortFunc(found, cmp)
		}
		rows, err := ix.r.QueryContext(ctx, `SELECT rowid, bm25(text_fts) FROM text_fts WHERE text_fts MATCH ? ORDER BY rowid`, expr)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		i := 0
		for rows.Next() {
			var id int64
			var rank float64
			if err := rows.Scan(&id, &rank); err != nil {
				return nil, err
			}
			for i < len(found) && found[i].p.id < id {
				i++
			}
			if i < len(found) && found[i].p.id == id {
				found[i].p.Rank = rank
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	// Group by book.
	byBook := map[int64]int{}
	var out []BookHit
	var pages [][]PageHit
	for _, r := range found {
		i, ok := byBook[r.book]
		if !ok {
			i = len(out)
			byBook[r.book] = i
			out = append(out, BookHit{BookID: r.book})
			pages = append(pages, nil)
		}
		out[i].Count++
		pages[i] = append(pages[i], r.p)
	}
	best := func(a, b PageHit) int { // best first
		if ranked {
			if c := cmpFloat(a.Rank, b.Rank); c != 0 {
				return c
			}
		} else if c := cmpInt(b.chars, a.chars); c != 0 {
			return c
		}
		return cmpInt(a.Index, b.Index)
	}
	for i := range out {
		ps := pages[i]
		slices.SortFunc(ps, best)
		if ranked {
			for _, p := range ps[:min(3, len(ps))] {
				out[i].Score += -p.Rank
			}
		}
		out[i].Pages = slices.Clip(ps[:min(bestPages, len(ps))])
	}
	slices.SortFunc(out, func(a, b BookHit) int {
		if ranked {
			if c := cmpFloat(b.Score, a.Score); c != 0 {
				return c
			}
			if c := cmpFloat(a.Pages[0].Rank, b.Pages[0].Rank); c != 0 {
				return c
			}
		} else if c := cmpInt(b.Count, a.Count); c != 0 {
			return c
		}
		return cmpInt(a.BookID, b.BookID)
	})
	return out, nil
}

func cmpInt[T int | int64](a, b T) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Titles fills in the titles of the given pages (as Books leaves them
// out), in place.
func (ix *Index) Titles(ctx context.Context, pages []PageHit) error {
	if len(pages) == 0 {
		return nil
	}
	args := make([]any, len(pages))
	for i, p := range pages {
		args[i] = p.id
	}
	titles := map[int64]string{}
	for start := 0; start < len(args); start += 500 {
		chunk := args[start:min(start+500, len(args))]
		ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		rows, err := ix.r.QueryContext(ctx, `SELECT id, title FROM pages WHERE id IN (`+ph+`)`, chunk...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var t string
			if err := rows.Scan(&id, &t); err != nil {
				rows.Close()
				return err
			}
			titles[id] = t
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for i := range pages {
		pages[i].Title = titles[pages[i].id]
	}
	return nil
}

// Settle reads a query being typed for searching: a last word that is on
// more than half of all pages is taken as a whole word, not as a prefix.
// Such a word ("the") would otherwise be widened to every word it starts
// ("then", "there", "their", ...), which is slow and finds nothing more
// useful. A finished query (no prefix) is returned as it is.
func (ix *Index) Settle(ctx context.Context, q Query) (Query, error) {
	if !q.Prefix || len(q.Phrases) == 0 {
		return q, nil
	}
	last := q.Phrases[len(q.Phrases)-1]
	if len(last) != 1 {
		return q, nil
	}
	n, err := ix.pagesWith(ctx, Query{Phrases: [][]string{last}}.Expr())
	if err != nil {
		return q, err
	}
	all, err := ix.pageCount(ctx)
	if err != nil {
		return q, err
	}
	if 2*n > all {
		q.Prefix = false
	}
	return q, nil
}

// pagesWith counts the pages matching an expression.
func (ix *Index) pagesWith(ctx context.Context, expr string) (int, error) {
	var n int
	err := ix.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM text_fts WHERE text_fts MATCH ?`, expr).Scan(&n)
	return n, err
}

// BookPages returns one book's pages that match, in reading order.
func (ix *Index) BookPages(ctx context.Context, bookID int64, q Query) ([]PageHit, error) {
	expr := q.Expr()
	if expr == "" {
		return nil, nil
	}
	// A book's pages are written together, so their rows are one run: the
	// range lets FTS5 skip to it. (Asking for "rowid IN (the book's pages)"
	// instead makes it run the whole match once per page.) The book_id test
	// keeps it right even if a run were ever broken.
	var lo, hi sql.NullInt64
	if err := ix.r.QueryRowContext(ctx, `SELECT MIN(id), MAX(id) FROM pages WHERE book_id = ?`, bookID).Scan(&lo, &hi); err != nil {
		return nil, err
	}
	out := []PageHit{}
	if !lo.Valid {
		return out, nil
	}
	rows, err := ix.r.QueryContext(ctx, `SELECT text_fts.rowid, p.idx, p.title, p.chars, bm25(text_fts)
		FROM text_fts JOIN pages p ON p.id = text_fts.rowid
		WHERE text_fts MATCH ? AND text_fts.rowid BETWEEN ? AND ? AND p.book_id = ?
		ORDER BY p.idx`, expr, lo.Int64, hi.Int64, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p PageHit
		if err := rows.Scan(&p.id, &p.Index, &p.Title, &p.chars, &p.Rank); err != nil {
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
	// File is the chapter in the KEPUB and Match which match there this shows
	// (from 0), so the web reader can open it; File "" when not known.
	File  string
	Match int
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

// passage is one snippet's text and the match it was cut around: its number
// among the page's matches, from 0, as FindPassage counts them.
type passage struct {
	parts []Part
	match int
}

// snippetsIn cuts up to max snippets out of a page's text and returns
// the number of matches on it. A snippet is the words around a match; the
// best ones hold the most of the query's words. inOrder: every passage
// that holds all of them, in text order (or the best one when none does);
// otherwise the best passages first.
func (q Query) snippetsIn(text string, max int, inOrder bool) (out []passage, count int) {
	ws := words(text)
	ms := q.matches(ws)
	count = len(ms)
	if len(ms) == 0 {
		return nil, 0
	}
	type window struct{ from, to, score, match int }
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
		wins[i] = window{from, to, score, i}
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
		match := w.match
		if all > 1 {
			match = together(ms, w.from, w.to, all, match)
		}
		out = append(out, passage{cut(text, ws, ms, w.from, w.to), match})
	}
	return out, count
}

// together is the match at which a reader opens a passage of the words
// [from, to): the start of the shortest stretch in it that holds the most of
// the query's phrases. The match the window was cut around can be far from
// there.
func together(ms []match, from, to, phrases, fallback int) int {
	best, most, length := fallback, 0, 0
	seen := make([]int, phrases) // seen[p] == j+1: phrase p is in the stretch from j
	for j := sort.Search(len(ms), func(j int) bool { return ms[j].a >= from }); j < len(ms) && ms[j].a < to; j++ {
		n, end := 0, 0
		for _, m := range ms[j:] {
			if m.a >= to {
				break
			}
			if m.b > to {
				continue
			}
			end = max(end, m.b)
			if seen[m.phrase] == j+1 {
				continue
			}
			seen[m.phrase] = j + 1
			n++
			if l := end - ms[j].a; n > most || n == most && l < length {
				best, most, length = j, n, l
			}
		}
	}
	return best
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

// SnippetOpts says how many snippets Snippets cuts.
type SnippetOpts struct {
	Limit   int  // in all
	PerPage int  // from one page
	InOrder bool // see snippetsIn
	// Count reads every page given, to count their matches. Without it
	// reading stops once Limit snippets are cut, and the count covers only
	// the pages read.
	Count bool
	// Places says where each snippet is, so that a reader can open it there:
	// only for a book with a KEPUB, whose chapters keep the EPUB's paths.
	Places bool
}

// Snippets reads the given pages of a book and cuts snippets, in the order
// of pages given. It also returns the matches on those pages.
func Snippets(ctx context.Context, epubPath string, q Query, pages []PageHit, o SnippetOpts) ([]Snippet, int, error) {
	b, err := epub.Open(epubPath)
	if err != nil {
		return nil, 0, err
	}
	defer b.Close()
	var out []Snippet
	total := 0
	for _, p := range pages {
		if len(out) >= o.Limit && !o.Count {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if p.Index >= len(b.Spine()) {
			continue
		}
		pg, err := b.Page(p.Index)
		if err != nil {
			continue
		}
		room := max(0, min(o.PerPage, o.Limit-len(out)))
		found, n := q.snippetsIn(pg.Text, room, o.InOrder)
		total += n
		for _, f := range found {
			sn := Snippet{Page: p.Index, Title: p.Title, Parts: f.parts}
			if o.Places {
				sn.File, sn.Match = pg.Href, f.match
			}
			out = append(out, sn)
		}
	}
	return out, total, nil
}
