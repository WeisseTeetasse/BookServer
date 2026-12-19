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
//   - the title forms of the shelved books are made once and kept with
//     the cached shelves.

// twinForm is one uncut title form, made ready for the twin search.
type twinForm struct {
	text  string
	runes int    // length in runes, capped as levRatio caps it
	set   string // the sorted distinct words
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
		words := slices.Compact(slices.Sorted(slices.Values(strings.Fields(f.text))))
		c.forms = append(c.forms, twinForm{
			text:  f.text,
			runes: min(utf8.RuneCountInString(f.text), 300),
			set:   strings.Join(words, " "),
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
	return float64(d) <= (1-twinTitle)*float64(max(a.runes, b.runes))+1e-9
}

// twinIn is twinOf over shelved books made ready with prepareTwin.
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

// shelfBooks are the Hardcover books on the owner's shelves (any status
// but "ignored"), from the cache, made ready for the twin search. Kept in
// memory until the cached shelves or books change (a sync run asks once
// per book).
func (s *Service) shelfBooks(ctx context.Context) ([]twinCand, error) {
	var stamp string
	if err := s.Store.R.QueryRowContext(ctx, `SELECT
		(SELECT count(*) || '/' || coalesce(max(fetched_at), '') FROM hc_user_books) || '/' ||
		(SELECT count(*) || '/' || coalesce(max(fetched_at), '') FROM hc_books)`).Scan(&stamp); err != nil {
		return nil, err
	}
	s.shelfMu.Lock()
	if s.shelfStamp == stamp && s.shelfCache != nil {
		b := s.shelfCache
		s.shelfMu.Unlock()
		return b, nil
	}
	s.shelfMu.Unlock()
	loaded, err := s.loadShelfBooks(ctx)
	if err != nil {
		return nil, err
	}
	books := make([]twinCand, len(loaded))
	for i, b := range loaded {
		books[i] = prepareTwin(b)
	}
	s.shelfMu.Lock()
	s.shelfStamp, s.shelfCache = stamp, books
	s.shelfMu.Unlock()
	return books, nil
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
func (s *Service) shelfTwin(ctx context.Context, hcID int64, shelf []twinCand) (int64, error) {
	target, err := s.cachedBooks(ctx, []int64{hcID})
	if err != nil || len(target) == 0 {
		return 0, err
	}
	if shelf == nil {
		if shelf, err = s.shelfBooks(ctx); err != nil {
			return 0, err
		}
	}
	if twin, ok := twinIn(prepareTwin(target[0]), shelf); ok {
		return twin.ID, nil
	}
	return 0, nil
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
	shelf, err := s.shelfBooks(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		target, err := s.cachedBooks(ctx, []int64{c.hc})
		if err != nil {
			return nil, err
		}
		if len(target) == 0 {
			continue
		}
		if twin, ok := twinIn(prepareTwin(target[0]), shelf); ok {
			v, err := s.views(ctx, []Book{target[0], twin})
			if err != nil {
				return nil, err
			}
			out = append(out, Duplicate{BookID: c.id, Title: c.title, Linked: v[0], Shelved: v[1]})
		}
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
	if _, _, err := s.matchOne(ctx, p.BookID, true); err != nil {
		return nil, fmt.Errorf("match: %w", err)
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
			twin, err := s.shelfTwin(ctx, hc.Int64, nil)
			if err != nil {
				return nil, err
			}
			res.Duplicate = twin != 0
		}
	}
	s.publish(Event{What: "matches", BookIDs: []int64{p.BookID}})
	return res, nil
}
