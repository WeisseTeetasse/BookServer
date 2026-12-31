package home

// The look back at a finished book on its page (owner, 2026-12-31): the days
// it was read on, the longest and the usual one of them, and the longest run.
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
	Timed   bool          // the days have minutes; false: only pages
	Days    []LookBackDay // with reading only, oldest first
	Longest LookBackDay   // the most minutes (pages when not Timed)
	Usual   int           // the middle one of the days' minutes (pages when not Timed)
	RunDays int           // the most days in a row
	RunFrom string
	RunTo   string
	Speed   *SpeedCompared // nil: nothing to compare, or too few books to compare with
}

// SpeedCompared is how fast a book was read next to the other books: in pages
// an hour, or in pages a day when the times of the read are not known.
type SpeedCompared struct {
	Speed, Usual float64
	Percent      int // faster than usual; negative: slower
}

// speed is how fast one book was read; 0 where that cannot be told.
type speed struct{ perHour, perDay float64 }

const (
	// Nobody reads more pages a minute than this over a whole book: with
	// fewer minutes than that, part of the reading was not logged.
	maxPagesPerMinute = 2
	// A read tells its speed from this many minutes on, and there is a usual
	// speed from this many other books on.
	tellMinutes, usualBooks = 60, 5
	// Pages listened to, or read on another device, come without a time and
	// make a book look read faster than it was. More than this many percent
	// above the usual pages an hour is taken for that, and not shown. (Checked
	// with the page turns of 15 books on a Kobo, 2026-12-31: really read, the
	// fastest was 38 percent above. Leaving single fast days out, or taking
	// the middle one of the days' speeds, was further off for the other
	// books: a day's pages and minutes do not always belong together.)
	mostFaster = 50
)

// readDays is the logged reading of one book.
type readDays struct {
	days    []LookBackDay // from start to finish
	minutes int           // in days
	pages   int           // in days
	reread  bool          // it was read at another time too (see earlier)
	other   int           // minutes of the running total that belong to that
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
		to = finished.Format(time.DateOnly)
	}
	key := l.key(bookID)
	// The logged days are far fewer than the days of an old start date.
	for day, books := range l.days {
		for _, b := range books {
			if b.Key != key || b.Pages == 0 && b.Minutes == 0 {
				continue
			}
			if day >= from && day <= to {
				r.add(LookBackDay{Day: day, Pages: b.Pages, Minutes: b.Minutes})
			} else if from != "" && day < addDays(from, -nearDays) || day > addDays(to, nearDays) {
				r.reread = r.reread || b.Minutes > 0
			}
		}
	}
	r.sort()
	return r
}

func (r *readDays) add(d LookBackDay) {
	r.days = append(r.days, d)
	r.minutes += d.Minutes
	r.pages += d.Pages
}

func (r *readDays) sort() {
	slices.SortFunc(r.days, func(a, b LookBackDay) int { return cmp.Compare(a.Day, b.Day) })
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
	var sizes []float64
	for i, d := range r.days {
		if n := size(d); n > 0 { // a sync can bring pages on a day without reading
			sizes = append(sizes, float64(n))
		}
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
	}
	lb.Usual = int(math.Round(middle(sizes)))
	return lb
}

// perHour is the speed of the whole read in pages an hour, 0 when it cannot be
// told. It takes the book's page count, not the logged pages: those have gaps
// where the times have none, and an offline Kobo brings them on another day.
// Pages of days without any time are left out.
func (r readDays) perHour(pages, minutes int) float64 {
	if !r.timed(pages) || minutes < tellMinutes {
		return 0
	}
	for i, d := range r.days {
		if d.Minutes == 0 && (i == 0 || r.days[i-1].Pages > 0) { // else it brought the pages of an offline day
			pages -= d.Pages
		}
	}
	return max(float64(pages)/float64(minutes)*60, 0)
}

// readSpeeds works out the speed of every finished book that was read, not
// listened to, and has at least half of its pages logged.
func (l *library) readSpeeds() {
	l.speeds = map[string]speed{}
	reads := map[string]*readDays{}
	for day, books := range l.days {
		for _, d := range books {
			b := l.books[d.Key]
			if b == nil || b.status != "read" || b.Listened || b.Days == 0 || b.Pages == 0 || day < b.Started || day > b.Finished {
				continue
			}
			r := reads[d.Key]
			if r == nil {
				r = &readDays{}
				reads[d.Key] = r
			}
			r.add(LookBackDay{Day: day, Pages: d.Pages, Minutes: d.Minutes})
		}
	}
	for key, r := range reads {
		b := l.books[key]
		if len(r.days) < 2 || !r.half(b.Pages) {
			continue
		}
		r.sort()
		l.speeds[key] = speed{perHour: r.perHour(b.Pages, r.minutes), perDay: float64(b.Pages) / float64(b.Days)}
	}
}

// usualSpeed is the middle speed of the books other than key, in pages an hour
// or a day; 0 with too few of them.
func (l *library) usualSpeed(key string, hour bool) float64 {
	var others []float64
	for k, s := range l.speeds {
		v := s.perDay
		if hour {
			v = s.perHour
		}
		if k != key && v > 0 {
			others = append(others, v)
		}
	}
	if len(others) < usualBooks {
		return 0
	}
	return middle(others)
}

func percentAbove(v, usual float64) int { return int(math.Round((v/usual - 1) * 100)) }

// tooFast tells a book of which a part was listened to or read elsewhere (see
// mostFaster). perHour counts for a book whose whole read tells no speed.
func (l *library) tooFast(key string, perHour float64) bool {
	if v := l.speeds[key].perHour; v > 0 {
		perHour = v
	}
	usual := l.usualSpeed(key, true)
	return usual > 0 && percentAbove(perHour, usual) > mostFaster
}

// compareSpeed sets the speed of one read against the middle one of the other
// books: pages an hour when timed, else a day. nil also when the read cannot
// have been that fast (mostFaster).
func (l *library) compareSpeed(key string, own float64, timed bool) *SpeedCompared {
	usual := l.usualSpeed(key, timed)
	if own <= 0 || usual == 0 {
		return nil
	}
	v := &SpeedCompared{Speed: own, Usual: usual, Percent: percentAbove(own, usual)}
	if timed && v.Percent > mostFaster {
		return nil
	}
	return v
}

// middle is the median of v (not empty), which it sorts.
func middle(v []float64) float64 {
	slices.Sort(v)
	n := len(v)
	return (v[(n-1)/2] + v[n/2]) / 2
}
