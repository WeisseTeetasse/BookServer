// Package home works out the values the home widgets show: what is being
// read, random unread picks, what was read a year ago, books finished in a
// year, and the Stats pages. Everything is read from the library; the only
// thing written here is which books were listened to.
//
// The functions return book ids plus their own details; the API turns the
// ids into book summaries. The reading table has one row per book, so the
// date logic runs in Go over all rows (a few thousand at most) rather than
// in SQL, which keeps it independent of how SQLite stores timestamps.
package home

import (
	"context"
	"database/sql"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"bookserver/internal/store"
)

type Service struct {
	Store *store.Store
	// Now and Loc default to time.Now and time.Local; tests set them.
	Now func() time.Time
	Loc *time.Location

	mu     sync.Mutex
	kept   *library // the last picture, see library
	keptAt store.Version
}

func (s *Service) now() time.Time {
	loc := s.Loc
	if loc == nil {
		loc = time.Local
	}
	if s.Now != nil {
		return s.Now().In(loc)
	}
	return time.Now().In(loc)
}

// state is one row of reading_states with what the widgets need around it.
type state struct {
	BookID   int64
	Status   string
	Progress sql.NullFloat64
	Started  sql.NullTime
	Finished sql.NullTime
	Updated  time.Time
}

func (s *Service) states(ctx context.Context, where string, args ...any) ([]state, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT book_id, status, progress, started_at, finished_at, updated_at
		FROM reading_states `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []state
	for rows.Next() {
		var st state
		if err := rows.Scan(&st.BookID, &st.Status, &st.Progress, &st.Started, &st.Finished, &st.Updated); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ---- Now reading ----

type CurrentRead struct {
	BookID      int64
	StartedAt   *time.Time
	LastReadAt  time.Time
	PageCount   *int
	PagesLeft   *int
	MinutesLeft *int
}

// CurrentReads lists every book with status reading, most recently read first.
// While progress taken over from Hardcover is shown (progress_seed), the Kobo is
// behind it: its time left belongs to that lower position and is left out.
func (s *Service) CurrentReads(ctx context.Context) ([]CurrentRead, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT rs.book_id, rs.progress, rs.started_at, rs.updated_at,
			(SELECT rc.changed_at FROM reading_changes rc WHERE rc.book_id = rs.book_id AND rc.field = 'progress'),
			COALESCE(b.page_count,
			         (SELECT hu.edition_pages FROM hc_user_books hu WHERE hu.hc_book_id = b.hardcover_id),
			         (SELECT hb.pages FROM hc_books hb WHERE hb.id = b.hardcover_id)),
			(SELECT kr.remaining_minutes FROM kobo_reading kr WHERE kr.book_id = rs.book_id AND rs.progress_seed IS NULL)
		FROM reading_states rs JOIN books b ON b.id = rs.book_id
		WHERE rs.status = 'reading'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CurrentRead
	for rows.Next() {
		var (
			c                CurrentRead
			progress         sql.NullFloat64
			started, changed sql.NullTime
			pages, minutes   sql.NullInt64
		)
		if err := rows.Scan(&c.BookID, &progress, &started, &c.LastReadAt, &changed, &pages, &minutes); err != nil {
			return nil, err
		}
		if started.Valid {
			t := started.Time
			c.StartedAt = &t
		}
		if changed.Valid {
			c.LastReadAt = changed.Time
		}
		if pages.Valid && pages.Int64 > 0 {
			n := int(pages.Int64)
			c.PageCount = &n
			left := int(math.Round(float64(n) * (1 - progress.Float64)))
			c.PagesLeft = &left
		}
		if minutes.Valid && minutes.Int64 > 0 {
			m := int(minutes.Int64)
			c.MinutesLeft = &m
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b CurrentRead) int { return b.LastReadAt.Compare(a.LastReadAt) })
	return out, nil
}

// ---- Rediscover ----

// RecentDays keeps books added this recently out of Rediscover (they are in
// "Recently added") while older unread books remain.
const RecentDays = 14

// Rediscover returns count unread books from the day's shuffled order,
// starting at offset, plus how many books take part and the day.
func (s *Service) Rediscover(ctx context.Context, count, offset int) ([]int64, int, time.Time, error) {
	now := s.now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	rows, err := s.Store.R.QueryContext(ctx, `SELECT b.id, b.added_at FROM books b
		LEFT JOIN reading_states rs ON rs.book_id = b.id
		WHERE COALESCE(rs.status, 'want') = 'want' ORDER BY b.id`)
	if err != nil {
		return nil, 0, day, err
	}
	defer rows.Close()
	var old, all []int64
	cut := now.AddDate(0, 0, -RecentDays)
	for rows.Next() {
		var id int64
		var added time.Time
		if err := rows.Scan(&id, &added); err != nil {
			return nil, 0, day, err
		}
		all = append(all, id)
		if added.Before(cut) {
			old = append(old, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, day, err
	}
	pool := old
	if len(pool) == 0 {
		pool = all
	}
	h := fnv.New64a()
	h.Write([]byte(day.Format(time.DateOnly)))
	r := rand.New(rand.NewPCG(h.Sum64(), 0x9e3779b97f4a7c15))
	r.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	if len(pool) == 0 {
		return []int64{}, 0, day, nil
	}
	out := make([]int64, 0, count)
	for i := 0; i < count && i < len(pool); i++ {
		out = append(out, pool[(offset+i)%len(pool)])
	}
	return out, len(pool), day, nil
}

// ---- This day, years ago ----

type OnThisDay struct {
	Day, From, To              time.Time
	Finished, Started, Reading []int64
}

// OnThisDay looks at the week around today's date yearsAgo years back:
// books finished or started in that week, and books being read on the day.
func (s *Service) OnThisDay(ctx context.Context, yearsAgo int) (OnThisDay, error) {
	now := s.now()
	loc := now.Location()
	day := time.Date(now.Year()-yearsAgo, now.Month(), now.Day(), 0, 0, 0, 0, loc)
	out := OnThisDay{Day: day, From: day.AddDate(0, 0, -3), To: day.AddDate(0, 0, 3),
		Finished: []int64{}, Started: []int64{}, Reading: []int64{}}
	end := out.To.AddDate(0, 0, 1) // exclusive
	sts, err := s.states(ctx, `WHERE started_at IS NOT NULL OR finished_at IS NOT NULL`)
	if err != nil {
		return out, err
	}
	in := func(t sql.NullTime) bool {
		return t.Valid && !t.Time.In(loc).Before(out.From) && t.Time.In(loc).Before(end)
	}
	type hit struct {
		id int64
		at time.Time
	}
	var fin, sta, rea []hit
	for _, st := range sts {
		switch {
		case in(st.Finished):
			fin = append(fin, hit{st.BookID, st.Finished.Time})
		case in(st.Started):
			sta = append(sta, hit{st.BookID, st.Started.Time})
		case st.Started.Valid && st.Started.Time.Before(out.From) &&
			((st.Finished.Valid && !st.Finished.Time.Before(end)) || (!st.Finished.Valid && st.Status == "reading")):
			rea = append(rea, hit{st.BookID, st.Started.Time})
		}
	}
	ids := func(hs []hit) []int64 {
		slices.SortFunc(hs, func(a, b hit) int { return a.at.Compare(b.at) })
		r := make([]int64, len(hs))
		for i, h := range hs {
			r[i] = h.id
		}
		return r
	}
	out.Finished, out.Started, out.Reading = ids(fin), ids(sta), ids(rea)
	return out, nil
}

// ---- Year in covers ----

type Finished struct {
	BookID int64
	At     time.Time
}

// FinishedIn lists the books finished in a year (0 = this year), in order.
func (s *Service) FinishedIn(ctx context.Context, year int) ([]Finished, int, error) {
	now := s.now()
	if year == 0 {
		year = now.Year()
	}
	loc := now.Location()
	sts, err := s.states(ctx, `WHERE finished_at IS NOT NULL AND status = 'read'`)
	if err != nil {
		return nil, year, err
	}
	out := []Finished{}
	for _, st := range sts {
		if st.Finished.Time.In(loc).Year() == year {
			out = append(out, Finished{st.BookID, st.Finished.Time})
		}
	}
	slices.SortFunc(out, func(a, b Finished) int { return a.At.Compare(b.At) })
	return out, year, nil
}
