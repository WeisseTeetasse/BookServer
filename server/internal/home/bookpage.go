package home

// The figures of one book's page (feat/bookpage): how far the read is, its
// pace and forecast, time spent and left, and the owner's Hardcover review.
// Also the series row and "more by the author" groups.

import (
	"context"
	"database/sql"
	"math"
	"sort"
	"time"

	"bookserver/internal/store"
)

// DefaultMinutesPerPage is used for time estimates until the Kobo has
// reported enough reading time to measure the owner's own speed
// (about 250 words a page at 210 words a minute).
const DefaultMinutesPerPage = 1.2

// Habits are the owner's recent reading speed, for forecasts.
type Habits struct {
	PagesPerDay    float64 // recent pages per calendar day (0: not enough reading to tell)
	MinutesPerPage float64 // measured from Kobo minutes, else DefaultMinutesPerPage
	Measured       bool    // MinutesPerPage comes from the owner's own reading
}

// habitWindow is how far back Habits looks.
const habitWindow = 30

// Habits works out the recent pace: pages over the last 30 days, divided by
// the days since the first reading day in that window (so a library that is
// a week old is not averaged over a month), and minutes per page from days
// that have both Kobo minutes and pages.
func (s *Service) Habits(ctx context.Context) (Habits, error) {
	l, err := s.library(ctx)
	if err != nil {
		return Habits{}, err
	}
	return l.habits(midnight(s.now())), nil
}

func (l *library) habits(today time.Time) Habits {
	m := l.perDay(today.AddDate(0, 0, -(habitWindow - 1)))
	h := Habits{MinutesPerPage: DefaultMinutesPerPage}
	pages, first := 0, ""
	minPages, minutes := 0, 0
	for _, d := range m {
		pages += d.Pages
		if d.Pages > 0 && (first == "" || d.Day < first) {
			first = d.Day
		}
		if d.Pages > 0 && d.Minutes > 0 {
			minPages += d.Pages
			minutes += d.Minutes
		}
	}
	if first != "" && pages >= 20 {
		f, _ := time.ParseInLocation(time.DateOnly, first, today.Location())
		span := int(math.Round(today.Sub(f).Hours()/24)) + 1
		h.PagesPerDay = float64(pages) / float64(max(span, 1))
	}
	if minutes >= 60 && minPages > 0 {
		h.MinutesPerPage = float64(minutes) / float64(minPages)
		h.Measured = true
	}
	return h
}

// BookReview is the owner's own Hardcover review.
type BookReview struct {
	Text       string
	ReviewedAt *time.Time
	Spoilers   bool
}

// BookStats is what the book page shows about reading one book. Zero
// values and nil pointers mean "not shown".
type BookStats struct {
	Status         string
	Progress       *float64
	PageCount      int
	Page           int // reached (reading, dnf)
	PagesLeft      int // reading
	Started        *time.Time
	Finished       *time.Time
	Days           int
	PagesPerDay    float64
	MinutesSpent   int
	MinutesLeft    int
	DaysAtPace     int // want
	FinishForecast *time.Time
	Highlights     int
	HardcoverSlug  string
	Listened       *bool       // read books: listened to, so no reading pace
	Review         *BookReview // read books with a review only
	Accent         string      // the cover's strongest colour, "" without one
	LookBack       *LookBack   // read books with enough logged days only
}

// BookStats works the figures out for one book; sql.ErrNoRows if there is
// no such book.
func (s *Service) BookStats(ctx context.Context, bookID int64) (BookStats, error) {
	var (
		st                BookStats
		progress          sql.NullFloat64
		started, finished sql.NullTime
		updated           sql.NullTime
		pages             sql.NullInt64
		spent, remaining  sql.NullInt64
		slug, review      sql.NullString
		reviewedAt        sql.NullTime
		spoilers          sql.NullInt64
		ownText           sql.NullString
		ownAt             sql.NullTime
		ownSpoilers       sql.NullInt64
		accent            sql.NullString
	)
	err := s.Store.R.QueryRowContext(ctx, `SELECT COALESCE(rs.status, 'want'), rs.progress, rs.started_at, rs.finished_at, rs.updated_at,
			COALESCE(NULLIF(b.page_count, 0), hu.edition_pages, hb.pages),
			CASE WHEN kr.spent_minutes IS NOT NULL OR kr.web_minutes > 0 THEN MAX(COALESCE(kr.spent_minutes, 0) + kr.web_minutes - kr.look_minutes, 0) END, CASE WHEN rs.progress_seed IS NULL THEN kr.remaining_minutes END, hb.slug,
			hu.review, hu.reviewed_at, hu.review_spoilers, ow.body, ow.written_at, ow.spoilers,
			(SELECT COUNT(*) FROM annotations a WHERE a.book_id = b.id AND a.kind != 'bookmark' AND a.deleted_at IS NULL), cp.accent
		FROM books b
		LEFT JOIN reading_states rs ON rs.book_id = b.id
		LEFT JOIN hc_user_books hu ON hu.hc_book_id = b.hardcover_id
		LEFT JOIN hc_books hb ON hb.id = b.hardcover_id
		LEFT JOIN kobo_reading kr ON kr.book_id = b.id
		LEFT JOIN own_reviews ow ON ow.book_id = b.id AND (ow.state != 'sent' OR hu.hc_book_id IS NULL)
		LEFT JOIN cover_palettes cp ON cp.book_id = b.id AND cp.cover_version = b.cover_version
		WHERE b.id = ?`, bookID).Scan(&st.Status, &progress, &started, &finished, &updated, &pages,
		&spent, &remaining, &slug, &review, &reviewedAt, &spoilers, &ownText, &ownAt, &ownSpoilers, &st.Highlights, &accent)
	if err != nil {
		return st, err
	}
	// A review written here shows at once; once Hardcover has it,
	// Hardcover's counts (it may be edited there).
	if ownText.Valid {
		review, reviewedAt, spoilers = ownText, ownAt, ownSpoilers
	}
	loc := s.now().Location()
	today := midnight(s.now())
	day := func(t time.Time) time.Time { return midnight(t.In(loc)) }
	ptime := func(t time.Time) *time.Time { return &t }

	st.PageCount = int(pages.Int64)
	st.HardcoverSlug = slug.String
	st.Accent = accent.String
	if progress.Valid {
		p := progress.Float64
		st.Progress = &p
	}
	if started.Valid {
		st.Started = ptime(day(started.Time))
	}
	if finished.Valid {
		st.Finished = ptime(day(finished.Time))
	}
	l, err := s.library(ctx)
	if err != nil {
		return st, err
	}
	h := l.habits(today)
	pageAt := func(p float64) int { return int(math.Round(p * float64(st.PageCount))) }
	forecast := func(left int, pace float64) *time.Time {
		if pace <= 0 {
			return nil
		}
		return ptime(today.AddDate(0, 0, int(math.Ceil(float64(left)/pace))))
	}

	switch st.Status {
	case "reading":
		p := 0.0
		if st.Progress != nil {
			p = *st.Progress
		}
		if st.Started != nil {
			st.Days = daysInclusive(day(*st.Started), day(today))
		}
		if st.PageCount > 0 {
			st.Page = pageAt(p)
			st.PagesLeft = st.PageCount - st.Page
			if st.Days > 0 && st.Page > 0 {
				st.PagesPerDay = float64(st.Page) / float64(st.Days)
			}
			pace := st.PagesPerDay
			if pace == 0 {
				pace = h.PagesPerDay
			}
			st.FinishForecast = forecast(st.PagesLeft, pace)
			st.MinutesLeft = int(math.Round(float64(st.PagesLeft) * h.MinutesPerPage))
		}
		if remaining.Valid && remaining.Int64 > 0 {
			st.MinutesLeft = int(remaining.Int64) // the Kobo knows the book and the reader best (none while it is behind a progress_seed)
		}
	case "want":
		st.Progress = nil
		if st.PageCount > 0 {
			st.MinutesLeft = int(math.Round(float64(st.PageCount) * h.MinutesPerPage))
			if h.PagesPerDay > 0 {
				st.DaysAtPace = int(math.Ceil(float64(st.PageCount) / h.PagesPerDay))
				st.FinishForecast = ptime(today.AddDate(0, 0, st.DaysAtPace-1))
			}
		}
	case "read":
		if st.Started != nil && st.Finished != nil && !st.Finished.Before(*st.Started) {
			st.Days = daysInclusive(day(*st.Started), day(*st.Finished))
			if st.PageCount > 0 {
				st.PagesPerDay = float64(st.PageCount) / float64(st.Days)
			}
		}
		heard := l.heardBook(bookID)
		if st.Listened = &heard; heard {
			st.PagesPerDay = 0
		}
		if review.Valid && review.String != "" {
			r := &BookReview{Text: review.String, Spoilers: spoilers.Int64 != 0}
			if reviewedAt.Valid {
				r.ReviewedAt = ptime(day(reviewedAt.Time))
			}
			st.Review = r
		}
	case "dnf":
		if st.Progress != nil && st.PageCount > 0 {
			st.Page = pageAt(*st.Progress)
		}
		// The day of the last progress, else of the last change.
		last := updated
		var step time.Time
		err := s.Store.R.QueryRowContext(ctx, `SELECT at FROM reading_log WHERE book_id = ? AND progress IS NOT NULL
			ORDER BY at DESC LIMIT 1`, bookID).Scan(&step)
		if err == nil {
			last = sql.NullTime{Time: step, Valid: true}
		} else if err != sql.ErrNoRows {
			return st, err
		}
		if st.Started != nil && last.Valid && !day(last.Time).Before(*st.Started) {
			st.Days = daysInclusive(day(*st.Started), day(last.Time))
			if st.Page > 0 {
				st.PagesPerDay = float64(st.Page) / float64(st.Days)
			}
		}
	}
	read := l.daysOf(bookID, st.Started, st.Finished)
	if read.reread && spent.Int64 > 0 {
		if read.other, err = s.otherMinutes(ctx, bookID, st.Started, st.Finished); err != nil {
			return st, err
		}
	}
	pagesRead := st.Page
	if st.Status == "read" {
		pagesRead = st.PageCount
	}
	st.MinutesSpent = read.minutesSpent(int(spent.Int64), pagesRead)
	if st.Status == "read" && !*st.Listened && st.Started != nil && st.Finished != nil {
		if st.LookBack = read.lookBack(pagesRead); st.LookBack != nil {
			own := st.PagesPerDay
			if st.LookBack.Timed {
				own = read.perHour(pagesRead, st.MinutesSpent)
			}
			st.LookBack.Speed = l.compareSpeed(l.key(bookID), own, st.LookBack.Timed)
		}
	}
	return st, nil
}

// ---- series and author ----

// RelatedSeries is the book's series as the library has it.
type RelatedSeries struct {
	ID       int64
	Name     string
	Books    []store.BookListItem // series order
	UpNextID int64                // 0: none
	Position int                  // this book's place in Books, from 1
}

// RelatedGroup is one series of the author (or one book outside a series).
type RelatedGroup struct {
	SeriesID int64 // 0: a single book
	Name     string
	Books    []store.BookListItem
}

type RelatedAuthor struct {
	ID        int64
	Name      string
	BookCount int
	Groups    []RelatedGroup
}

type Related struct {
	Series *RelatedSeries
	Author *RelatedAuthor
}

// maxGroups caps "more by the author".
const maxGroups = 8

// Related returns the book's series and the first author's other books;
// sql.ErrNoRows if there is no such book.
func (s *Service) Related(ctx context.Context, bookID int64) (Related, error) {
	var out Related
	var seriesID, authorID sql.NullInt64
	var seriesName, authorName sql.NullString
	err := s.Store.R.QueryRowContext(ctx, `SELECT b.series_id, s.name,
			(SELECT ba.author_id FROM book_authors ba WHERE ba.book_id = b.id ORDER BY ba.position, ba.author_id LIMIT 1),
			(SELECT a.name FROM book_authors ba JOIN authors a ON a.id = ba.author_id WHERE ba.book_id = b.id ORDER BY ba.position, ba.author_id LIMIT 1)
		FROM books b LEFT JOIN series s ON s.id = b.series_id WHERE b.id = ?`, bookID).
		Scan(&seriesID, &seriesName, &authorID, &authorName)
	if err != nil {
		return out, err
	}

	if seriesID.Valid {
		books, _, err := s.Store.ListBooks(ctx, store.BookListQuery{SeriesID: seriesID.Int64, Sort: "series", Limit: 500})
		if err != nil {
			return out, err
		}
		rs := &RelatedSeries{ID: seriesID.Int64, Name: seriesName.String, Books: books}
		furthest := -1
		for i, b := range books {
			if b.ID == bookID {
				rs.Position = i + 1
			}
			if b.Status == "read" || b.Status == "reading" {
				furthest = i
			}
		}
		if furthest >= 0 {
			for _, b := range books[furthest+1:] {
				if b.Status == "want" {
					rs.UpNextID = b.ID
					break
				}
			}
		}
		out.Series = rs
	}

	if authorID.Valid {
		books, total, err := s.Store.ListBooks(ctx, store.BookListQuery{AuthorID: authorID.Int64, Sort: "series", Limit: 1000})
		if err != nil {
			return out, err
		}
		bySeries := map[int64]*RelatedGroup{}
		var series, singles []*RelatedGroup
		for _, b := range books {
			if b.ID == bookID || (seriesID.Valid && b.SeriesID.Valid && b.SeriesID.Int64 == seriesID.Int64) {
				continue
			}
			if !b.SeriesID.Valid {
				singles = append(singles, &RelatedGroup{Name: b.Title, Books: []store.BookListItem{b}})
				continue
			}
			g := bySeries[b.SeriesID.Int64]
			if g == nil {
				g = &RelatedGroup{SeriesID: b.SeriesID.Int64, Name: b.SeriesName.String}
				bySeries[b.SeriesID.Int64] = g
				series = append(series, g)
			}
			g.Books = append(g.Books, b)
		}
		sort.SliceStable(series, func(i, j int) bool { return len(series[i].Books) > len(series[j].Books) })
		sort.SliceStable(singles, func(i, j int) bool { return singles[i].Books[0].AddedAt.After(singles[j].Books[0].AddedAt) })
		if len(series)+len(singles) > 0 {
			ra := &RelatedAuthor{ID: authorID.Int64, Name: authorName.String, BookCount: total}
			for _, g := range append(series, singles...) {
				if len(ra.Groups) == maxGroups {
					break
				}
				ra.Groups = append(ra.Groups, *g)
			}
			out.Author = ra
		}
	}
	return out, nil
}
