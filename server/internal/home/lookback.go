package home

// The look back at a finished book on its page (owner, 2026-12-31): the days
// it was read on, the longest and the fastest of them, and the longest run.
// All of it comes from the kept picture of the library (library.go), so a
// book page costs no further query (one, for a book read twice).

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"
)

// LookBackDay is one day of a read.
type LookBackDay struct {
	Day     string // YYYY-MM-DD
	Pages   int
	Minutes int
}

// LookBack is what the days of one finished read add up to.
type LookBack struct {
	Timed        bool          // the days have minutes; false: only pages
	Days         []LookBackDay // with reading only, oldest first
	Longest      LookBackDay   // the most minutes (pages when not Timed)
	Fastest      *LookBackDay  // nil: no day to tell by
	PagesPerHour int           // on Fastest
	RunDays      int           // the most days in a row
	RunFrom      string
	RunTo        string
}

const (
	// Nobody reads more pages a minute than this over a whole book: with
	// fewer minutes than that, part of the reading was not logged.
	maxPagesPerMinute = 2
	// A day tells how fast the book was read from this many pages and
	// minutes on, and up to this speed. Faster ones brought pages read, or
	// skipped, at another time.
	fastPages, fastMinutes, fastPerHour = 20, 20, 100
)

// readDays is the logged reading of one book.
type readDays struct {
	days     []LookBackDay // from start to finish
	minutes  int           // in days
	pages    int           // in days
	reread   bool          // it was read at another time too (see earlier)
	other    int           // minutes of the running total that belong to that
	finished string
}

// daysOf picks the days of one read from the picture. Without a start or a
// finish that side is open.
func (l *library) daysOf(bookID int64, started, finished *time.Time) readDays {
	var r readDays
	from, to := "", l.today
	if started != nil {
		from = started.Format(time.DateOnly)
	}
	if finished != nil {
		r.finished = finished.Format(time.DateOnly)
		to = r.finished
	}
	key := l.key(bookID)
	// The logged days are far fewer than the days of an old start date.
	for day, books := range l.days {
		for _, b := range books {
			if b.Key != key || b.Pages == 0 && b.Minutes == 0 {
				continue
			}
			if day >= from && day <= to {
				r.days = append(r.days, LookBackDay{Day: day, Pages: b.Pages, Minutes: b.Minutes})
				r.minutes += b.Minutes
				r.pages += b.Pages
			} else if from != "" && day < addDays(from, -nearDays) || day > addDays(to, nearDays) {
				r.reread = r.reread || b.Minutes > 0
			}
		}
	}
	slices.SortFunc(r.days, func(a, b LookBackDay) int { return cmp.Compare(a.Day, b.Day) })
	return r
}

// otherMinutes adds up what the running total of this copy has from other
// reads of it. The days in the picture cannot tell: they have all copies of
// the book in one, and imported times, which never were in the total.
func (s *Service) otherMinutes(ctx context.Context, bookID int64, started, finished *time.Time) (int, error) {
	loc := s.now().Location()
	from, to := time.Time{}, s.now()
	if started != nil {
		from = started.In(loc).AddDate(0, 0, -nearDays)
	}
	if finished != nil {
		to = finished.In(loc).AddDate(0, 0, nearDays+1)
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT at, minutes FROM reading_log WHERE book_id = ? AND source = 'library' AND minutes > 0`, bookID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	sum := 0
	for rows.Next() {
		var at time.Time
		var minutes int
		if err := rows.Scan(&at, &minutes); err != nil {
			return 0, err
		}
		if at = at.In(loc); !importedByDay(at) && (at.Before(from) || !at.Before(to)) {
			sum += minutes
		}
	}
	return sum, rows.Err()
}

// timed tells whether the times logged can be those of the whole read of that
// many pages: half of the pages at least, at a speed that is possible.
func (r readDays) timed(pages int) bool {
	return r.minutes > 0 && r.minutes*maxPagesPerMinute >= pages && r.half(pages)
}

func (r readDays) half(pages int) bool { return r.pages*2 >= pages }

// minutesSpent is the reading time of the read. reported is the running total
// of the Kobo and the web reader. It begins when BookServer first sent the
// book to the Kobo, so it lacks the reading before (known from an import or
// an older sync), and it goes on through a second read. The log has the
// reading by day; the larger of the two is the more complete one.
func (r readDays) minutesSpent(reported, pages int) int {
	spent := max(reported-r.other, 0)
	if r.timed(pages) {
		spent = max(spent, r.minutes)
	}
	return spent
}

// lookBack adds the days up; nil when they are not enough to tell the story of
// the read.
func (r readDays) lookBack(pages int) *LookBack {
	lb := &LookBack{Timed: r.timed(pages), Days: r.days}
	if len(r.days) < 2 || !lb.Timed && (r.pages == 0 || !r.half(pages)) {
		return nil
	}
	size := func(d LookBackDay) int {
		if lb.Timed {
			return d.Minutes
		}
		return d.Pages
	}
	var run int
	var best float64
	for i, d := range r.days {
		if i == 0 || size(d) > size(lb.Longest) {
			lb.Longest = d
		}
		if i > 0 && r.days[i-1].Day == addDays(d.Day, -1) {
			run++
		} else {
			run = 1
		}
		if run > lb.RunDays {
			lb.RunDays, lb.RunFrom, lb.RunTo = run, addDays(d.Day, 1-run), d.Day
		}
		if !lb.Timed || d.Pages < fastPages || d.Minutes < fastMinutes || d.Day == r.finished ||
			i > 0 && r.days[i-1].Pages == 0 { // its pages came with this day's
			continue
		}
		if perHour := float64(d.Pages) / float64(d.Minutes) * 60; perHour <= fastPerHour && perHour > best {
			best = perHour
			lb.Fastest, lb.PagesPerHour = &r.days[i], int(math.Round(perHour))
		}
	}
	return lb
}
