// Package search is the global search: books (title, subtitle, authors,
// series, ISBN, tags), authors, series, shelves, the reading statuses and
// the server's settings, in one call. Book and name matching uses the FTS5
// indexes in the store; this package turns the typed text into a match
// expression, ranks the hits across kinds and knows the settings catalog.
//
// What a UI has of its own (its pages, widgets, commands) it searches
// itself; Score is exported so a UI on the same rules can rank those next
// to the server's hits.
package search

import (
	"context"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"bookserver/internal/store"
)

// Kinds, in the order groups appear when they score the same.
const (
	KindBook    = "book"
	KindAuthor  = "author"
	KindSeries  = "series"
	KindShelf   = "shelf"
	KindStatus  = "status"
	KindSetting = "setting"
)

var kindOrder = []string{KindBook, KindAuthor, KindSeries, KindShelf, KindStatus, KindSetting}

type Hit struct {
	Kind  string
	Score float64 // 0..1: 1 exact name, 0.9 starts with it, 0.8 words in order, ... 0.4 matched elsewhere

	Book    *store.BookListItem
	Doc     *store.BookDoc // books: the indexed text
	Matched string         // books: title | subtitle | author | series | isbn | tag
	Author  *store.AuthorItem
	Series  *store.SeriesItem
	Shelf   *store.Shelf
	Status  *store.StatusShelf
	Setting *Setting
}

type Group struct {
	Kind  string
	Total int
	Hits  []Hit
}

type Result struct {
	Query  string
	Groups []Group // best group first
}

type Service struct {
	Store *store.Store
}

// Search finds up to limit hits per kind. kind "" searches every kind.
func (s *Service) Search(ctx context.Context, q, kind string, limit int) (Result, error) {
	res := Result{Query: q, Groups: []Group{}}
	terms := Terms(q)
	if len(terms) == 0 {
		return res, nil
	}
	if limit <= 0 {
		limit = 6
	}
	want := func(k string) bool { return kind == "" || kind == k }
	match := matchExpr(terms)

	if want(KindBook) {
		g, err := s.books(ctx, q, terms, match, limit)
		if err != nil {
			return res, err
		}
		res.Groups = append(res.Groups, g)
	}
	if want(KindAuthor) || want(KindSeries) || want(KindShelf) {
		gs, err := s.names(ctx, q, match, limit, want)
		if err != nil {
			return res, err
		}
		res.Groups = append(res.Groups, gs...)
	}
	if want(KindStatus) {
		g, err := s.statuses(ctx, q, terms)
		if err != nil {
			return res, err
		}
		res.Groups = append(res.Groups, g)
	}
	if want(KindSetting) {
		res.Groups = append(res.Groups, settingsGroup(q, terms, limit))
	}

	res.Groups = slices.DeleteFunc(res.Groups, func(g Group) bool { return len(g.Hits) == 0 })
	slices.SortStableFunc(res.Groups, func(a, b Group) int {
		if a.Hits[0].Score != b.Hits[0].Score {
			if a.Hits[0].Score > b.Hits[0].Score {
				return -1
			}
			return 1
		}
		return slices.Index(kindOrder, a.Kind) - slices.Index(kindOrder, b.Kind)
	})
	return res, nil
}

func (s *Service) books(ctx context.Context, q string, terms []string, match string, limit int) (Group, error) {
	g := Group{Kind: KindBook}
	docs, total, err := s.Store.SearchBooks(ctx, match, max(limit*4, 40))
	if err != nil || len(docs) == 0 {
		return g, err
	}
	g.Total = total
	type scored struct {
		doc     store.BookDoc
		score   float64
		matched string
	}
	list := make([]scored, len(docs))
	for i, d := range docs {
		sc, m := bookScore(q, terms, d)
		list[i] = scored{d, sc - float64(i)*1e-6, m} // keep the index's order among equals
	}
	slices.SortStableFunc(list, func(a, b scored) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return 0
	})
	list = list[:min(limit, len(list))]
	ids := make([]int64, len(list))
	for i, it := range list {
		ids[i] = it.doc.ID
	}
	items, _, err := s.Store.ListBooks(ctx, store.BookListQuery{IDs: ids, Limit: len(ids)})
	if err != nil {
		return g, err
	}
	byID := map[int64]*store.BookListItem{}
	for i := range items {
		byID[items[i].ID] = &items[i]
	}
	for _, it := range list {
		if b := byID[it.doc.ID]; b != nil {
			d := it.doc
			g.Hits = append(g.Hits, Hit{Kind: KindBook, Score: round(it.score), Book: b, Doc: &d, Matched: it.matched})
		}
	}
	return g, nil
}

// bookScore ranks a book by its title; a book found by another field
// (author, series, ISBN, ...) scores 0.4, or 0.95 for an exact ISBN.
func bookScore(q string, terms []string, d store.BookDoc) (float64, string) {
	if sc := Score(q, d.Title); sc > 0 {
		return sc, "title"
	}
	if d.ISBN != "" && len(terms) == 1 && terms[0] == strings.ToLower(d.ISBN) {
		return 0.95, "isbn"
	}
	if sc := Score(q, d.Title+" "+d.Subtitle); sc > 0 {
		return min(sc, 0.7), "subtitle"
	}
	best, field := 0, "title"
	for _, f := range []struct{ name, text string }{
		{"author", d.Authors}, {"series", d.Series}, {"subtitle", d.Subtitle}, {"isbn", d.ISBN}, {"tag", d.Tags},
	} {
		if n := termsIn(terms, f.text); n > best {
			best, field = n, f.name
		}
	}
	return 0.4, field
}

func (s *Service) names(ctx context.Context, q, match string, limit int, want func(string) bool) ([]Group, error) {
	hits, err := s.Store.SearchNames(ctx, match, 500)
	if err != nil {
		return nil, err
	}
	ids := map[int][]int64{}
	for _, h := range hits {
		ids[h.Kind] = append(ids[h.Kind], h.ID)
	}
	var out []Group

	if want(KindAuthor) && len(ids[store.NameAuthor]) > 0 {
		items, err := s.Store.ListAuthors(ctx, store.GroupQuery{IDs: ids[store.NameAuthor]})
		if err != nil {
			return nil, err
		}
		g := Group{Kind: KindAuthor, Total: len(items)}
		for i := range items {
			g.Hits = append(g.Hits, Hit{Kind: KindAuthor, Score: Score(q, items[i].Name), Author: &items[i]})
		}
		out = append(out, finish(g, limit, func(h Hit) int { return h.Author.BookCount }))
	}
	if want(KindSeries) && len(ids[store.NameSeries]) > 0 {
		items, err := s.Store.ListSeries(ctx, store.GroupQuery{IDs: ids[store.NameSeries]})
		if err != nil {
			return nil, err
		}
		g := Group{Kind: KindSeries, Total: len(items)}
		for i := range items {
			g.Hits = append(g.Hits, Hit{Kind: KindSeries, Score: Score(q, items[i].Name), Series: &items[i]})
		}
		out = append(out, finish(g, limit, func(h Hit) int { return h.Series.BookCount }))
	}
	if want(KindShelf) && len(ids[store.NameShelf]) > 0 {
		sids := ids[store.NameShelf]
		g := Group{Kind: KindShelf, Total: len(sids)}
		// Rank by name first; only the shown ones need counts and covers.
		type nh struct {
			id    int64
			score float64
		}
		var ranked []nh
		for _, h := range hits {
			if h.Kind == store.NameShelf {
				ranked = append(ranked, nh{h.ID, Score(q, h.Name)})
			}
		}
		slices.SortStableFunc(ranked, func(a, b nh) int { return cmpDesc(a.score, b.score) })
		ranked = ranked[:min(limit, len(ranked))]
		keep := make([]int64, len(ranked))
		for i, r := range ranked {
			keep[i] = r.id
		}
		shelves, err := s.Store.GetShelvesByID(ctx, keep)
		if err != nil {
			return nil, err
		}
		for i := range shelves {
			g.Hits = append(g.Hits, Hit{Kind: KindShelf, Score: ranked[i].score, Shelf: &shelves[i]})
		}
		out = append(out, g)
	}
	return out, nil
}

// finish sorts a group by score (then by size) and keeps limit hits.
func finish(g Group, limit int, size func(Hit) int) Group {
	slices.SortStableFunc(g.Hits, func(a, b Hit) int {
		if c := cmpDesc(a.Score, b.Score); c != 0 {
			return c
		}
		return size(b) - size(a)
	})
	g.Hits = g.Hits[:min(limit, len(g.Hits))]
	return g
}

// Status labels as the default UI shows them, with other names people use.
var statusNames = map[string][]string{
	"want":    {"Want to read", "unread", "to read", "tbr"},
	"reading": {"Reading", "currently reading", "paused"},
	"read":    {"Read", "Finished", "done"},
	"dnf":     {"DNF", "Set aside", "did not finish", "abandoned"},
}

func (s *Service) statuses(ctx context.Context, q string, terms []string) (Group, error) {
	g := Group{Kind: KindStatus}
	scores := map[string]float64{}
	for st, names := range statusNames {
		for i, n := range names {
			sc := Score(q, n)
			if i > 1 {
				sc = min(sc, 0.7) // looser names never beat the labels
			}
			scores[st] = max(scores[st], sc)
		}
	}
	if !slices.ContainsFunc([]string{"want", "reading", "read", "dnf"}, func(st string) bool { return scores[st] > 0 }) {
		return g, nil
	}
	shelves, err := s.Store.StatusShelves(ctx)
	if err != nil {
		return g, err
	}
	for i := range shelves {
		if sc := scores[shelves[i].Status]; sc > 0 {
			g.Hits = append(g.Hits, Hit{Kind: KindStatus, Score: sc, Status: &shelves[i]})
		}
	}
	g.Total = len(g.Hits)
	slices.SortStableFunc(g.Hits, func(a, b Hit) int { return cmpDesc(a.Score, b.Score) })
	return g, nil
}

// ---- matching ----

// Normalize lower-cases, drops accents and turns everything but letters
// and digits into single spaces: "Brontë, Charlotte" -> "bronte charlotte".
// Safe for concurrent use.
func Normalize(s string) string {
	var b strings.Builder
	space := true
	put := func(r rune) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
			space = false
		} else if !space && !unicode.Is(unicode.Mn, r) {
			b.WriteByte(' ')
			space = true
		}
	}
	for _, r := range s {
		if r < 0x80 {
			put(r)
			continue
		}
		// Decompose (é -> e + accent) and drop the accents.
		for _, d := range norm.NFD.String(string(r)) {
			if !unicode.Is(unicode.Mn, d) {
				put(d)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// Terms splits typed text into search words. Something that looks like an
// ISBN ("978-0-7653-2635-5") becomes one word of its digits.
func Terms(q string) []string {
	if d := isbnDigits(q); d != "" {
		return []string{d}
	}
	return strings.Fields(Normalize(q))
}

func isbnDigits(q string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(q) {
		switch {
		case r >= '0' && r <= '9', r == 'x' || r == 'X':
			b.WriteRune(unicode.ToLower(r))
		case r == '-' || r == ' ':
		default:
			return ""
		}
	}
	if n := b.Len(); n == 10 || n == 13 {
		return b.String()
	}
	return ""
}

// matchExpr is every word as a prefix, all required: "le gui" -> "le"* "gui"*.
func matchExpr(terms []string) string {
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"*`
	}
	return strings.Join(parts, " ")
}

// Score says how well typed text matches a name (title, author, setting):
// 1 the same, 0.9 the name starts with it, 0.8 every word starts a word of
// the name in order, 0.7 in any order, 0.6 found inside a word, 0 no match.
func Score(q, name string) float64 {
	qn, nn := Normalize(q), Normalize(name)
	if qn == "" || nn == "" {
		return 0
	}
	switch {
	case qn == nn:
		return 1
	case strings.HasPrefix(nn, qn):
		return 0.9
	}
	qw, nw := strings.Fields(qn), strings.Fields(nn)
	inOrder, j := true, 0
	for _, w := range qw {
		found := false
		for k := j; k < len(nw); k++ {
			if strings.HasPrefix(nw[k], w) {
				found, j = true, k+1
				break
			}
		}
		if !found {
			inOrder = false
			break
		}
	}
	if inOrder {
		return 0.8
	}
	if termsIn(qw, nn) == len(qw) {
		return 0.7
	}
	if strings.Contains(nn, qn) {
		return 0.6
	}
	return 0
}

// termsIn counts the terms that start a word of text.
func termsIn(terms []string, text string) int {
	words := strings.Fields(Normalize(text))
	n := 0
	for _, t := range terms {
		if slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, t) }) {
			n++
		}
	}
	return n
}

func cmpDesc(a, b float64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}

func round(f float64) float64 { return float64(int(f*1000+0.5)) / 1000 }
