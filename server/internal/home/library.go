package home

// Everything the owner read, as one picture: every book on the shelves (the
// library's and the ones only Hardcover knows) with its latest read, the
// reading of each day by book, and which books were listened to. The Stats
// pages, the Stats widget and the streak all work from it, so they agree.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"bookserver/internal/store/dbq"
)

// Read is a book with its latest read.
type Read struct {
	Key         string   `json:"key"` // library id, or "hc<id>" for a book only on Hardcover
	BookID      int64    `json:"bookId,omitempty"`
	HardcoverID int64    `json:"hardcoverBookId,omitempty"`
	Title       string   `json:"title"`
	Authors     []string `json:"authors"`
	CoverURL    string   `json:"coverUrl,omitempty"` // Hardcover's; the API puts the library's own in its place
	CoverColor  string   `json:"coverColor,omitempty"`
	// CoverVersion is that of the library's own cover, 0 without one.
	CoverVersion int64   `json:"-"`
	Pages        int     `json:"pages,omitempty"`
	Rating       float64 `json:"rating,omitempty"`
	Started      string  `json:"startedAt,omitempty"`  // local day
	Finished     string  `json:"finishedAt,omitempty"` // read books only
	Days         int     `json:"days,omitempty"`       // from start to finish, both counted
	Listened     bool    `json:"listened"`
	// Why: "owner" (said so), "hardcover" (an audiobook edition there) or
	// "guess". Set for books not listened to only when the owner said so.
	ListenedBy string `json:"listenedBy,omitempty"`

	status        string
	audio         bool
	genres, moods []string
}

// pagesRead is what the book adds to the pages read: nothing when listened to.
func (r *Read) pagesRead() int {
	if r.Listened {
		return 0
	}
	return r.Pages
}

// BookDay is the reading of one book on one day.
type BookDay struct {
	Key     string `json:"key"`
	Pages   int    `json:"pages"`
	Minutes int    `json:"minutes"`
}

type library struct {
	loc       *time.Location
	today     string
	books     map[string]*Read
	copyOf    map[int64]int64      // further library copies of a shelved book: the copy that stands for it
	days      map[string][]BookDay // by day; without the pages of books listened to
	estimated map[string]float64   // pages by day, see estimate
	since     string               // first day of steady daily logging ("": not yet)
	speeds    map[string]speed     // of the finished reads that tell one, see readSpeeds
}

const (
	// Daily logging is steady from the first day that starts steadyWindow
	// days with reading on at least steadyDays of them. Single entries from
	// years before do not count as daily logging.
	steadyWindow, steadyDays = 60, 30
	// A finished book was listened to when hardly any of it was logged: less
	// than this share of its pages and fewer than these Kobo minutes.
	listenedPages, listenedMinutes = 0.1, 15
	// Read books without a start date are taken to have lasted this long
	// where one is needed.
	assumedDays = 14
	// Reading this many days before the start or after the finish still
	// belongs to that read: dates are typed in later, and syncs come late.
	nearDays = 14
	// Nothing is guessed while less than this share of the days around a
	// read have any reading logged: the logging itself may have stopped.
	guessCoverage = 1.0 / 3
)

// key names a library book the way the picture does.
func (l *library) key(bookID int64) string {
	if first, ok := l.copyOf[bookID]; ok {
		bookID = first
	}
	return fmt.Sprint(bookID)
}

// library loads the picture. The tables have a few thousand rows at most.
//
// Working it out takes the Pi about 70 ms, most of the time of every Stats
// page, so the last picture is kept. It serves as long as nothing at all was
// written to the database and the day is the same; there is no other way to
// make it outdated, and nothing to tell it. Callers share it and must not
// change it.
func (s *Service) library(ctx context.Context) (*library, error) {
	// Asked first: a write that comes while the picture is made leaves it
	// with the older version, and the next caller makes a new one.
	version, err := s.Store.Version(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock() // two pages asking at once make it once
	if l := s.kept; l != nil && s.keptAt == version && l.today == now.Format(time.DateOnly) && l.loc == now.Location() {
		return l, nil
	}
	l, err := s.makeLibrary(ctx, now)
	if err != nil {
		return nil, err
	}
	s.kept, s.keptAt = l, version
	return l, nil
}

func (s *Service) makeLibrary(ctx context.Context, now time.Time) (*library, error) {
	l := &library{loc: now.Location(), today: now.Format(time.DateOnly), books: map[string]*Read{},
		days: map[string][]BookDay{}, copyOf: map[int64]int64{}}
	if err := s.loadReads(ctx, l); err != nil {
		return nil, err
	}
	logged, err := s.bookDays(ctx, l, time.Date(1900, 1, 1, 0, 0, 0, 0, l.loc))
	if err != nil {
		return nil, err
	}
	l.since = steadySince(logged)
	if err := s.markListened(ctx, l, logged); err != nil {
		return nil, err
	}
	byBook := map[string]map[string]daySum{}
	for k, d := range logged {
		if byBook[k.book] == nil {
			byBook[k.book] = map[string]daySum{}
		}
		byBook[k.book][k.day] = d
	}
	for key, days := range byBook {
		b := l.books[key]
		if b != nil && b.Listened {
			minutes := 0
			for day, d := range days {
				if b.heard(day) {
					minutes += d.minutes
				}
			}
			if minutes < listenedMinutes { // looked into, no more
				days = maps.Clone(days) // estimate needs them all
				maps.DeleteFunc(days, func(day string, _ daySum) bool { return b.heard(day) })
			}
		}
		for day, d := range days {
			if b != nil && b.heard(day) {
				if d.pages = 0; d.minutes == 0 {
					continue
				}
			}
			l.days[day] = append(l.days[day], BookDay{Key: key, Pages: d.pages, Minutes: d.minutes})
		}
	}
	for _, books := range l.days {
		slices.SortFunc(books, func(a, b BookDay) int {
			return cmp.Or(cmp.Compare(b.Pages, a.Pages), cmp.Compare(b.Minutes, a.Minutes), cmp.Compare(a.Key, b.Key))
		})
	}
	l.estimate(byBook)
	l.readSpeeds()
	return l, nil
}

func (s *Service) loadReads(ctx context.Context, l *library) error {
	// Hardcover's shelf has a book once, however many copies the library has.
	copies, err := s.Store.R.QueryContext(ctx, `SELECT b.id, f.first FROM books b
		JOIN (SELECT hardcover_id, min(id) AS first FROM books WHERE hardcover_id IS NOT NULL GROUP BY hardcover_id HAVING count(*) > 1) f
			ON f.hardcover_id = b.hardcover_id
		WHERE b.id != f.first AND EXISTS (SELECT 1 FROM hc_user_books hu WHERE hu.hc_book_id = b.hardcover_id AND hu.status != 'ignored')`)
	if err != nil {
		return err
	}
	defer copies.Close()
	for copies.Next() {
		var id, first int64
		if err := copies.Scan(&id, &first); err != nil {
			return err
		}
		l.copyOf[id] = first
	}
	if err := copies.Err(); err != nil {
		return err
	}

	// Authors as the library names them, else as Hardcover does.
	const libAuthors = `(SELECT json_group_array(name) FROM (SELECT a.name FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id WHERE ba.book_id = b.id ORDER BY ba.position))`
	const shelves = `SELECT COALESCE(b.id, 0), hu.hc_book_id, COALESCE(b.title, hb.title, ''), COALESCE(hb.image_url, ''), hu.status,
			hu.started_at, hu.finished_at, hu.rating, COALESCE(hu.edition_pages, hb.pages, b.page_count, 0), hu.audio, COALESCE(b.cover_version, 0), COALESCE(b.cover_color, ''),
			COALESCE(NULLIF(` + libAuthors + `, '[]'), hb.authors, '[]'), COALESCE(hb.genres, '[]'), COALESCE(hb.moods, '[]')
		FROM hc_user_books hu
		LEFT JOIN hc_books hb ON hb.id = hu.hc_book_id
		LEFT JOIN books b ON b.id = (SELECT min(x.id) FROM books x WHERE x.hardcover_id = hu.hc_book_id)
		WHERE hu.status != 'ignored'`
	const own = `SELECT b.id, COALESCE(b.hardcover_id, 0), b.title, '', COALESCE(rs.status, 'want'),
			rs.started_at, rs.finished_at, rs.rating, COALESCE(b.page_count, hb.pages, 0), 0, b.cover_version, COALESCE(b.cover_color, ''),
			` + libAuthors + `, COALESCE(hb.genres, '[]'), COALESCE(hb.moods, '[]')
		FROM books b LEFT JOIN reading_states rs ON rs.book_id = b.id
		LEFT JOIN hc_books hb ON hb.id = b.hardcover_id
		WHERE NOT EXISTS (SELECT 1 FROM hc_user_books hu WHERE hu.hc_book_id = b.hardcover_id AND hu.status != 'ignored')`
	day := func(t sql.NullTime) string {
		if !t.Valid {
			return ""
		}
		return t.Time.In(l.loc).Format(time.DateOnly)
	}
	for _, q := range []string{shelves, own} {
		rows, err := s.Store.R.QueryContext(ctx, q)
		if err != nil {
			return err
		}
		for rows.Next() {
			b := &Read{}
			var started, finished sql.NullTime
			var rating sql.NullFloat64
			var authors, genres, moods string
			if err := rows.Scan(&b.BookID, &b.HardcoverID, &b.Title, &b.CoverURL, &b.status, &started, &finished, &rating,
				&b.Pages, &b.audio, &b.CoverVersion, &b.CoverColor, &authors, &genres, &moods); err != nil {
				rows.Close()
				return err
			}
			if err := errors.Join(json.Unmarshal([]byte(authors), &b.Authors), json.Unmarshal([]byte(genres), &b.genres),
				json.Unmarshal([]byte(moods), &b.moods)); err != nil {
				rows.Close()
				return fmt.Errorf("details of %q: %w", b.Title, err)
			}
			b.Key = fmt.Sprint(b.BookID)
			if b.BookID == 0 {
				b.Key = fmt.Sprintf("hc%d", b.HardcoverID)
			}
			if b.Pages == 1 {
				b.Pages = 0 // stands for "unknown" on Hardcover
			}
			b.Rating = rating.Float64
			b.Started = day(started)
			if b.status == "read" {
				b.Finished = day(finished)
			}
			if b.Started != "" && b.Finished != "" {
				b.Days = max(daysBetween(b.Started, b.Finished)+1, 0)
			}
			l.books[b.Key] = b
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// steadySince finds the first day of steady daily logging (see steadyDays).
func steadySince(logged map[dayKey]daySum) string {
	seen := map[string]bool{}
	for k := range logged {
		seen[k.day] = true
	}
	days := slices.Sorted(maps.Keys(seen))
	for i := range days {
		if j := i + steadyDays - 1; j < len(days) && daysBetween(days[i], days[j]) < steadyWindow {
			return days[i]
		}
	}
	return ""
}

// markListened decides which books were listened to. The owner's word counts
// first, then an audiobook edition on Hardcover. Hardcover's edition is seldom
// set for audiobooks, so a book finished since the daily logging is steady of
// which hardly anything was logged, from a while before its start to a while
// after its finish, is taken for one too, if other reading was logged then.
func (s *Service) markListened(ctx context.Context, l *library, logged map[dayKey]daySum) error {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT COALESCE(book_id, 0), COALESCE(hc_book_id, 0), listened FROM listened_books`)
	if err != nil {
		return err
	}
	defer rows.Close()
	byBook, byHC := map[int64]bool{}, map[int64]bool{}
	for rows.Next() {
		var id, hc int64
		var listened bool
		if err := rows.Scan(&id, &hc, &listened); err != nil {
			return err
		}
		if id != 0 {
			byBook[id] = listened
		}
		if hc != 0 {
			byHC[hc] = listened
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	read := map[string]daySum{}
	active := map[string]bool{}
	for k, d := range logged {
		active[k.day] = true
		if b := l.books[k.book]; b != nil && b.near(k.day) {
			sum := read[k.book]
			read[k.book] = daySum{sum.pages + d.pages, sum.minutes + d.minutes}
		}
	}
	for key, b := range l.books {
		said, ok := byBook[b.BookID]
		if !ok || b.BookID == 0 {
			said, ok = byHC[b.HardcoverID]
			ok = ok && b.HardcoverID != 0
		}
		got := read[key]
		switch {
		case ok:
			b.Listened, b.ListenedBy = said, "owner"
		case b.audio:
			b.Listened, b.ListenedBy = true, "hardcover"
		case b.Finished != "" && l.since != "" && b.begin() >= l.since && got.minutes < listenedMinutes &&
			(got.pages == 0 || float64(got.pages) < listenedPages*float64(b.Pages)) && l.covered(b, active):
			b.Listened, b.ListenedBy = true, "guess"
		}
	}
	return nil
}

// begin is the day the read started, or about when it will have.
func (r *Read) begin() string {
	if r.Started != "" || r.Finished == "" {
		return r.Started
	}
	return addDays(r.Finished, 1-assumedDays)
}

// near tells whether reading on that day belongs to the latest read.
func (r *Read) near(day string) bool {
	return day >= addDays(r.begin(), -nearDays) && day <= addDays(r.Finished, nearDays)
}

// heard tells whether that day's pages of the book are left out. A guess says
// nothing about reading long before or after; the owner's word and an
// audiobook edition are about the book.
func (r *Read) heard(day string) bool {
	return r.Listened && (r.ListenedBy != "guess" || r.near(day))
}

// covered tells whether enough was logged around a read, of any book, for a
// missing log to mean something.
func (l *library) covered(b *Read, active map[string]bool) bool {
	days, with := 0, 0
	for d := addDays(b.begin(), -nearDays); d <= min(addDays(b.Finished, nearDays), l.today); d = addDays(d, 1) {
		if days++; active[d] {
			with++
		}
	}
	return float64(with) >= guessCoverage*float64(days)
}

// estimate spreads the pages of finished books over the days they were read
// on, for the time before the daily logging: only days without a log, and
// only books of which less than half was logged.
func (l *library) estimate(byBook map[string]map[string]daySum) {
	l.estimated = map[string]float64{}
	for key, b := range l.books {
		if b.Finished == "" || b.pagesRead() == 0 || b.begin() > b.Finished {
			continue
		}
		missing := b.Pages
		var open []string
		for d := b.begin(); d <= b.Finished; d = addDays(d, 1) {
			if x, ok := byBook[key][d]; ok {
				missing -= x.pages
			} else {
				open = append(open, d)
			}
		}
		if len(open) == 0 || missing*2 < b.Pages {
			continue
		}
		for _, d := range open {
			if l.since == "" || d < l.since {
				l.estimated[d] += float64(missing) / float64(len(open))
			}
		}
	}
}

// finished lists the read books with a finish date from `from` to `to` (both
// included, "": no limit), oldest first.
func (l *library) finished(from, to string) []*Read {
	var out []*Read
	for _, b := range l.books {
		if b.Finished != "" && b.Finished >= from && (to == "" || b.Finished <= to) {
			out = append(out, b)
		}
	}
	slices.SortFunc(out, func(a, b *Read) int {
		return cmp.Or(cmp.Compare(a.Finished, b.Finished), cmp.Compare(a.Started, b.Started), cmp.Compare(a.Key, b.Key))
	})
	return out
}

// SetListened records what the owner says about a book, by its library id or
// (0) its Hardcover id; sql.ErrNoRows if there is no such book.
func (s *Service) SetListened(ctx context.Context, bookID, hcID int64, listened bool) error {
	return s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		var id, hc sql.NullInt64
		var err error
		if bookID != 0 {
			id = sql.NullInt64{Int64: bookID, Valid: true}
			err = tx.QueryRowContext(ctx, `SELECT hardcover_id FROM books WHERE id = ?`, bookID).Scan(&hc)
		} else {
			err = tx.QueryRowContext(ctx, `SELECT hu.hc_book_id, (SELECT min(b.id) FROM books b WHERE b.hardcover_id = hu.hc_book_id)
				FROM hc_user_books hu WHERE hu.hc_book_id = ?`, hcID).Scan(&hc, &id)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM listened_books WHERE book_id = ? OR hc_book_id = ?`, id, hc); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO listened_books (book_id, hc_book_id, listened, updated_at) VALUES (?, ?, ?, ?)`,
			id, hc, listened, s.now().UTC())
		return err
	})
}

// ---- days as text (YYYY-MM-DD) ----

func parseDay(d string) time.Time {
	t, _ := time.Parse(time.DateOnly, d)
	return t
}

func addDays(d string, n int) string { return parseDay(d).AddDate(0, 0, n).Format(time.DateOnly) }

func daysBetween(from, to string) int {
	return int(math.Round(parseDay(to).Sub(parseDay(from)).Hours() / 24))
}
