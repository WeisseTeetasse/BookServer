package hardcover

// Duplicate books on Hardcover. Hardcover sometimes has two book records
// for the same book. When a library book is linked to one of them and the
// other is on the owner's shelves, the sync would add a second shelf entry
// for the same book. Instead it adds nothing and the case is listed
// (Settings > Activity), so the owner, a Hardcover librarian, merges the
// records on Hardcover; "Check again" then fetches the shelves and matches
// the book again. Editions are never changed (owner, 2026-12-18).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"bookserver/internal/jobs"
	"bookserver/internal/store/dbq"
)

// KindRecheck fetches the Hardcover shelves and matches one book again.
const KindRecheck = "hardcover.recheck"

// Twin thresholds: the same title (articles, case, accents, a series note
// aside) by the same author.
const (
	twinTitle  = 0.95
	twinAuthor = 0.85
)

// twinOf returns the shelved book that is the same book as target under
// another Hardcover id, if any (the most similar one).
func twinOf(target Book, shelf []Book) (Book, bool) {
	prepared := make([]twinCand, len(shelf))
	for i, b := range shelf {
		prepared[i] = prepareTwin(b)
	}
	return twinIn(prepareTwin(target), prepared)
}

// The twin search compares one book with every shelved book, and a sync
// run asks once per linked book that is not on the shelves, so it must be
// cheap. It gives exactly the answers of comparing with TitleSimilarity
// (the equivalence is tested against that), but skips work that cannot
// reach twinTitle:
//   - a cut title form scores at most 0.93, below twinTitle, so only the
//     uncut forms are compared;
//   - stringSim is the best of two edit distance ratios and 0.95 x the
//     word overlap. An edit distance ratio of twinTitle or more needs the
//     lengths to differ by at most (1 - twinTitle) of the longer one; the
//     word overlap needs both to have the same set of words. A pair that
//     fails both is not compared at all;
//   - an edit distance is at least the number of letters one title has
//     and the other lacks (counted with repeats; the "bag distance"), so
//     a pair whose letters alone keep both edit distance ratios below
//     twinTitle is not compared either;
//   - the title forms of the shelved books are made once and kept with
//     the cached shelves.

// twinForm is one uncut title form, made ready for the twin search.
type twinForm struct {
	text  string
	runes int    // length in runes, capped as levRatio caps it
	set   string // the sorted distinct words
	// The letters of text and of its words in sorted order, each capped as
	// levRatio caps it, sorted: for the bag distance.
	bag, sortedBag []rune
}

// twinCand is a book with its title forms made ready once.
type twinCand struct {
	b     Book
	forms []twinForm
}

func prepareTwin(b Book) twinCand {
	c := twinCand{b: b}
	for _, f := range titleForms(b.Title, b.Subtitle) {
		if f.cut {
			continue
		}
		words := slices.Sorted(slices.Values(strings.Fields(f.text)))
		c.forms = append(c.forms, twinForm{
			text:      f.text,
			runes:     min(utf8.RuneCountInString(f.text), 300),
			set:       strings.Join(slices.Compact(slices.Clone(words)), " "),
			bag:       runeBag(f.text),
			sortedBag: runeBag(strings.Join(words, " ")),
		})
	}
	return c
}

// mayBeTwinTitle says whether stringSim(a.text, b.text) can reach twinTitle.
func mayBeTwinTitle(a, b twinForm) bool {
	if a.set == b.set {
		return true
	}
	d := a.runes - b.runes
	if d < 0 {
		d = -d
	}
	// The small margin keeps rounding from ever skipping a pair that
	// would reach the threshold.
	if float64(d) > (1-twinTitle)*float64(max(a.runes, b.runes))+1e-9 {
		return false
	}
	return bagRatio(a.bag, b.bag) >= twinTitle-1e-9 || bagRatio(a.sortedBag, b.sortedBag) >= twinTitle-1e-9
}

// runeBag is the letters of s as levRatio sees them (capped), sorted.
func runeBag(s string) []rune {
	r := []rune(s)
	if len(r) > 300 {
		r = r[:300]
	}
	slices.Sort(r)
	return r
}

// bagRatio is an upper bound of levRatio for strings with these letters:
// the edit distance is at least the longer one's length minus the letters
// both share.
func bagRatio(a, b []rune) float64 {
	n := max(len(a), len(b))
	if n == 0 {
		return 1
	}
	common := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] == b[j]:
			common++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return float64(common) / float64(n)
}

func twinIn(target twinCand, shelf []twinCand) (Book, bool) {
	var best Book
	bestScore := 0.0
	for _, s := range shelf {
		if s.b.ID == target.b.ID || s.b.ID == 0 {
			continue
		}
		t := 0.0
		for _, a := range target.forms {
			for _, b := range s.forms {
				if mayBeTwinTitle(a, b) {
					t = max(t, stringSim(a.text, b.text))
				}
			}
		}
		if t < twinTitle {
			continue
		}
		a := AuthorSimilarity(target.b.Authors, s.b.Authors)
		if a < twinAuthor {
			continue
		}
		if sc := t + a; sc > bestScore {
			best, bestScore = s.b, sc
		}
	}
	return best, bestScore > 0
}

// shelfGen is one generation of the cached shelves: the shelved books made
// ready for the twin search, and the twins found against them so far.
type shelfGen struct {
	books []twinCand
	mu    sync.Mutex
	twins map[int64]int64 // Hardcover book id -> its shelved twin (0: none)
}

// shelfBooks are the Hardcover books on the owner's shelves (any status
// but "ignored"), from the cache, made ready for the twin search. Kept in
// memory until the cached shelves or books change (a sync run asks once
// per book).
func (s *Service) shelfBooks(ctx context.Context) ([]twinCand, error) {
	g, err := s.shelfGen(ctx)
	if err != nil {
		return nil, err
	}
	return g.books, nil
}

// shelfGen returns the current generation of the cached shelves. Every
// committed change to what the twin search reads (shelf entries, and the
// title, subtitle and authors of cached books) advances twin_generation
// (migration 20261219190000), so the twins found and the misses are never
// older than the books they were looked for among, whatever the clock did.
func (s *Service) shelfGen(ctx context.Context) (*shelfGen, error) {
	var stamp int64
	if err := s.Store.R.QueryRowContext(ctx, `SELECT generation FROM twin_generation WHERE id = 1`).Scan(&stamp); err != nil {
		return nil, err
	}
	s.shelfMu.Lock()
	if s.shelfStamp == stamp && s.shelfCache != nil {
		g := s.shelfCache
		s.shelfMu.Unlock()
		return g, nil
	}
	s.shelfMu.Unlock()
	loaded, err := s.loadShelfBooks(ctx)
	if err != nil {
		return nil, err
	}
	g := &shelfGen{books: make([]twinCand, len(loaded)), twins: map[int64]int64{}}
	for i, b := range loaded {
		g.books[i] = prepareTwin(b)
	}
	s.shelfMu.Lock()
	s.shelfStamp, s.shelfCache = stamp, g
	s.shelfMu.Unlock()
	return g, nil
}

func (s *Service) loadShelfBooks(ctx context.Context) ([]Book, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT ub.hc_book_id FROM hc_user_books ub WHERE ub.status <> 'ignored'`)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.cachedBooks(ctx, ids)
}

// shelfTwin is the shelved twin of the Hardcover book hcID (0 if none).
// Only asked for linked books that are not on the shelves themselves.
func (s *Service) shelfTwin(ctx context.Context, hcID int64) (int64, error) {
	twins, err := s.shelfTwins(ctx, []int64{hcID})
	return twins[hcID], err
}

// shelfTwins returns the shelved twin of each of the Hardcover books hcIDs
// (0 or missing: none). Each book is searched once per generation of the
// cached shelves: the sync preview, the sync and the duplicate list ask
// again and again while nothing changed.
func (s *Service) shelfTwins(ctx context.Context, hcIDs []int64) (map[int64]int64, error) {
	g, err := s.shelfGen(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(hcIDs))
	var todo []int64
	g.mu.Lock()
	for _, id := range hcIDs {
		if twin, ok := g.twins[id]; ok {
			out[id] = twin
		} else {
			todo = append(todo, id)
		}
	}
	g.mu.Unlock()
	if len(todo) == 0 {
		return out, nil
	}
	targets, err := s.cachedBooks(ctx, todo)
	if err != nil {
		return nil, err
	}
	found := make(map[int64]int64, len(todo))
	for _, id := range todo {
		found[id] = 0 // not in the cache: no twin, as before
	}
	for _, t := range targets {
		if twin, ok := twinIn(prepareTwin(t), g.books); ok {
			found[t.ID] = twin.ID
		}
	}
	g.mu.Lock()
	for id, twin := range found {
		g.twins[id] = twin
		out[id] = twin
	}
	g.mu.Unlock()
	return out, nil
}

// Duplicate is a library book linked to a Hardcover book that is not on the
// shelves while its twin is.
type Duplicate struct {
	BookID  int64
	Title   string
	Linked  BookView // the Hardcover book the library book is linked to
	Shelved BookView // the same book on the owner's shelves, under another id
}

// Duplicates lists every such book, by title.
func (s *Service) Duplicates(ctx context.Context) ([]Duplicate, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT b.id, b.title, b.hardcover_id FROM books b
		WHERE b.hardcover_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM hc_user_books ub WHERE ub.hc_book_id = b.hardcover_id)
		ORDER BY b.sort_title, b.id`)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id, hc int64
		title  string
	}
	var cs []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.title, &c.hc); err != nil {
			rows.Close()
			return nil, err
		}
		cs = append(cs, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Duplicate{}
	if len(cs) == 0 {
		return out, nil
	}
	hcIDs := make([]int64, len(cs))
	for i, c := range cs {
		hcIDs[i] = c.hc
	}
	twins, err := s.shelfTwins(ctx, hcIDs)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		twin := twins[c.hc]
		if twin == 0 {
			continue
		}
		pair, err := s.cachedBooks(ctx, []int64{c.hc, twin})
		if err != nil {
			return nil, err
		}
		if len(pair) < 2 {
			continue
		}
		v, err := s.views(ctx, pair)
		if err != nil {
			return nil, err
		}
		out = append(out, Duplicate{BookID: c.id, Title: c.title, Linked: v[0], Shelved: v[1]})
	}
	return out, nil
}

type recheckParams struct {
	BookID int64 `json:"bookId"`
}

// RecheckResult says whether the book is still a duplicate after the check.
type RecheckResult struct {
	BookID    int64 `json:"bookId"`
	Duplicate bool  `json:"duplicate"`
	Linked    int64 `json:"hardcoverBookId,omitempty"`
}

// EnqueueRecheck starts "Check again" for one library book.
func (s *Service) EnqueueRecheck(ctx context.Context, bookID int64) (dbq.Job, error) {
	if _, err := s.Store.RQ.GetBook(ctx, bookID); err != nil {
		return dbq.Job{}, err
	}
	if !s.Client.HasToken() {
		return dbq.Job{}, ErrNoToken
	}
	return s.Jobs.Enqueue(ctx, KindRecheck, "", recheckParams{BookID: bookID})
}

// runRecheck fetches the shelves (what changed since the last fetch), then
// matches the book again, overriding an earlier decision: after a merge on
// Hardcover the old record may be gone.
func (s *Service) runRecheck(ctx context.Context, r *jobs.Run) (any, error) {
	var p recheckParams
	if err := r.Decode(&p); err != nil {
		return nil, err
	}
	r.Progress(0.1, "Fetching your Hardcover shelves")
	if _, err := s.refresh(ctx, false, func(float64, string) {}); err != nil {
		return nil, fmt.Errorf("fetch shelves: %w", err)
	}
	r.Progress(0.6, "Matching the book again")
	d, linked, err := s.matchOne(ctx, p.BookID, true)
	if err != nil {
		return nil, fmt.Errorf("match: %w", err)
	}
	if linked {
		s.publishLibrary([]int64{p.BookID})
	}
	if d == DecideAuto {
		// The details of the record it is linked to now, as after a match job
		// (skipped there when already applied).
		s.enqueueApplyQuietly(context.WithoutCancel(ctx), []int64{p.BookID})
	}
	res := RecheckResult{BookID: p.BookID}
	var hc sql.NullInt64
	if err := s.Store.R.QueryRowContext(ctx, `SELECT hardcover_id FROM books WHERE id = ?`, p.BookID).Scan(&hc); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return res, nil
		}
		return nil, err
	}
	res.Linked = hc.Int64
	if hc.Valid {
		var on int
		_ = s.Store.R.QueryRowContext(ctx, `SELECT count(*) FROM hc_user_books WHERE hc_book_id = ?`, hc.Int64).Scan(&on)
		if on == 0 {
			twin, err := s.shelfTwin(ctx, hc.Int64)
			if err != nil {
				return nil, err
			}
			res.Duplicate = twin != 0
		}
	}
	s.publish(Event{What: "matches", BookIDs: []int64{p.BookID}})
	return res, nil
}
