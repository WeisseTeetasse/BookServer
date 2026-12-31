package home

// The Stats pages (owner, 2026-12-30): a month as a calendar of covers with
// its recap, a year, all years, habits, books, taste and the goal. Each
// function answers one page. Books are listed once, in Books, and named by
// key everywhere else.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// ErrBadPeriod: not a month or year the pages can show.
var ErrBadPeriod = errors.New("no such month or year")

// bookSet collects the books an answer names, each once.
type bookSet struct {
	l    *library
	seen map[string]bool
	list []*Read
}

func (l *library) set() *bookSet { return &bookSet{l: l, seen: map[string]bool{}, list: []*Read{}} }

func (s *bookSet) add(b *Read) string {
	if !s.seen[b.Key] {
		s.seen[b.Key] = true
		own := *b // the API puts the library's covers in; the picture is shared
		s.list = append(s.list, &own)
	}
	return b.Key
}

func (s *bookSet) keys(books []*Read) []string {
	out := make([]string, len(books))
	for i, b := range books {
		out[i] = s.add(b)
	}
	return out
}

// Sum is the reading of a period.
type Sum struct {
	Pages          int `json:"pages"`          // logged day by day
	EstimatedPages int `json:"estimatedPages"` // more, from books without daily logging
	Minutes        int `json:"minutes"`
	ReadingDays    int `json:"readingDays"`
	Books          int `json:"books"`    // finished
	Listened       int `json:"listened"` // of those, listened to
}

// PageDay is one calendar day.
type PageDay struct {
	Day            string `json:"day"`
	Pages          int    `json:"pages"`
	EstimatedPages int    `json:"estimatedPages"`
	Minutes        int    `json:"minutes"`
}

// period lists every day from `from` to `to` and sums it up.
func (l *library) period(from, to string) ([]PageDay, Sum) {
	days := []PageDay{}
	var sum Sum
	estimated := 0.0
	for d := from; d <= to; d = addDays(d, 1) {
		p := PageDay{Day: d, EstimatedPages: int(math.Round(l.estimated[d]))}
		for _, b := range l.days[d] {
			p.Pages += b.Pages
			p.Minutes += b.Minutes
		}
		if len(l.days[d]) > 0 {
			sum.ReadingDays++
		}
		sum.Pages += p.Pages
		sum.Minutes += p.Minutes
		estimated += l.estimated[d]
		days = append(days, p)
	}
	sum.EstimatedPages = int(math.Round(estimated))
	for _, b := range l.finished(from, to) {
		sum.Books++
		if b.Listened {
			sum.Listened++
		}
	}
	return days, sum
}

// bestDay is the day with the most logged pages, nil without any.
func bestDay(days []PageDay) *PageDay {
	var best *PageDay
	for i, d := range days {
		if d.Pages > 0 && (best == nil || d.Pages > best.Pages) {
			best = &days[i]
		}
	}
	return best
}

func ratingOf(books []*Read) *float64 {
	sum, n := 0.0, 0
	for _, b := range books {
		if b.Rating > 0 {
			sum += b.Rating
			n++
		}
	}
	if n == 0 {
		return nil
	}
	avg := math.Round(sum/float64(n)*100) / 100
	return &avg
}

// calendarDays are the days the calendar and the year's bars show something on
// besides finishes and logged reading: starts, and days with estimated pages.
func (l *library) calendarDays() []string {
	out := slices.Collect(maps.Keys(l.estimated))
	for _, b := range l.books {
		if b.Started >= "1900" && b.status != "want" {
			out = append(out, b.Started)
		}
	}
	return out
}

// firstDay is the first day anything is known of: a finish, a day's reading or
// one of the others given.
func (l *library) firstDay(others ...string) string {
	first := l.today
	for _, d := range others {
		first = min(first, d)
	}
	for _, b := range l.books {
		if b.Finished != "" {
			first = min(first, b.Finished)
		}
	}
	for d := range l.days {
		first = min(first, d)
	}
	return first
}

// years with something to show, newest first; always this year, and those of
// the other days given.
func (l *library) years(others ...string) []int {
	seen := map[int]bool{parseDay(l.today).Year(): true}
	for _, d := range others {
		if d <= l.today {
			seen[parseDay(d).Year()] = true
		}
	}
	for _, b := range l.books {
		if b.Finished != "" && b.Finished <= l.today {
			seen[parseDay(b.Finished).Year()] = true
		}
	}
	for d := range l.days {
		seen[parseDay(d).Year()] = true
	}
	out := []int{}
	for y := range seen {
		out = append(out, y)
	}
	slices.SortFunc(out, func(a, b int) int { return cmp.Compare(b, a) })
	return out
}

func yearDays(y int) (from, to string) {
	return fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-12-31", y)
}

// scope turns a year (nil: this year, 0: all years) into days.
func (l *library) scope(year *int) (y int, from, to string, err error) {
	this := parseDay(l.today).Year()
	y = this
	if year != nil {
		y = *year
	}
	switch {
	case y == 0:
		return 0, l.firstDay(), l.today, nil
	case y < 1900 || y > this:
		return 0, "", "", ErrBadPeriod
	}
	from, to = yearDays(y)
	return y, from, to, nil
}

// ---- month and recap ----

// DayBook is a book on a calendar day: read that day, started or finished.
type DayBook struct {
	BookDay
	Started  bool `json:"started"`
	Finished bool `json:"finished"`
}

type CalendarDay struct {
	PageDay
	Books []DayBook `json:"books"`
}

type MonthBooks struct {
	Month string `json:"month"` // YYYY-MM
	Books int    `json:"books"` // finished
}

type GoalThen struct {
	Goal  int `json:"goal"`
	Books int `json:"books"` // finished in the year up to the end of the month
}

type MonthStats struct {
	Month         string        `json:"month"`
	Today         string        `json:"today"`
	First         string        `json:"first"` // the first and last month there is
	Last          string        `json:"last"`
	Months        []MonthBooks  `json:"months"` // of the month's year
	Days          []CalendarDay `json:"days"`
	Finished      []string      `json:"finished"`
	Sum           Sum           `json:"sum"`
	DaysSoFar     int           `json:"daysSoFar"`
	BestDay       *PageDay      `json:"bestDay,omitempty"`
	RatingAverage *float64      `json:"ratingAverage,omitempty"`
	BookOfMonth   string        `json:"bookOfMonth,omitempty"`
	Before        *Sum          `json:"before,omitempty"` // the month before
	Goal          *GoalThen     `json:"goal,omitempty"`
	Books         []*Read       `json:"books"`
}

// glance is how few minutes without a page do not put a book on the calendar
// when others were read that day.
const glance = 5

// StatsMonth answers the month page and its recap; "" is this month.
func (s *Service) StatsMonth(ctx context.Context, month string) (MonthStats, error) {
	l, err := s.library(ctx)
	if err != nil {
		return MonthStats{}, err
	}
	if month == "" {
		month = l.today[:7]
	}
	start, err := time.Parse("2006-01", month)
	if err != nil || month > l.today[:7] || start.Year() < 1900 {
		return MonthStats{}, ErrBadPeriod
	}
	from, to := month+"-01", start.AddDate(0, 1, -1).Format(time.DateOnly)
	out := MonthStats{Month: month, Today: l.today, First: min(l.firstDay(l.calendarDays()...)[:7], month), Last: l.today[:7],
		DaysSoFar: daysBetween(from, min(to, l.today)) + 1}
	set := l.set()

	// Books of a day: the ones read, plus those started or finished on it.
	// That is all there is to show of a book listened to.
	started, ended := map[string][]*Read{}, map[string][]*Read{}
	for _, b := range l.books {
		if b.Started != "" && b.status != "want" {
			started[b.Started] = append(started[b.Started], b)
		}
		if b.Finished != "" {
			ended[b.Finished] = append(ended[b.Finished], b)
		}
	}
	days, sum := l.period(from, to)
	for _, d := range days {
		c := CalendarDay{PageDay: d, Books: []DayBook{}}
		at := map[string]int{}
		put := func(b BookDay) *DayBook {
			i, ok := at[b.Key]
			if !ok {
				i = len(c.Books)
				at[b.Key] = i
				c.Books = append(c.Books, DayBook{BookDay: b})
			}
			return &c.Books[i]
		}
		for _, b := range l.days[d.Day] {
			if l.books[b.Key] != nil {
				put(b)
			}
		}
		for _, b := range started[d.Day] {
			put(BookDay{Key: b.Key}).Started = true
		}
		for _, b := range ended[d.Day] {
			put(BookDay{Key: b.Key}).Finished = true
		}
		worth := func(b DayBook) bool { return b.Pages > 0 || b.Minutes >= glance || b.Started || b.Finished }
		if slices.ContainsFunc(c.Books, worth) {
			c.Books = slices.DeleteFunc(c.Books, func(b DayBook) bool { return !worth(b) })
		}
		slices.SortFunc(c.Books, func(a, b DayBook) int {
			if a.Finished != b.Finished {
				if a.Finished {
					return -1
				}
				return 1
			}
			return cmp.Or(cmp.Compare(b.Pages, a.Pages), cmp.Compare(b.Minutes, a.Minutes), cmp.Compare(a.Key, b.Key))
		})
		for _, b := range c.Books {
			set.add(l.books[b.Key])
		}
		out.Days = append(out.Days, c)
	}
	out.Sum, out.BestDay = sum, bestDay(days)

	done := l.finished(from, to)
	out.Finished, out.RatingAverage = set.keys(done), ratingOf(done)
	out.BookOfMonth = l.bookOfMonth(done, from, to)
	yearFrom, _ := yearDays(start.Year())
	for i := range 12 {
		m := time.Date(start.Year(), time.Month(i+1), 1, 0, 0, 0, 0, time.UTC)
		out.Months = append(out.Months, MonthBooks{Month: m.Format("2006-01"),
			Books: len(l.finished(m.Format(time.DateOnly), m.AddDate(0, 1, -1).Format(time.DateOnly)))})
	}
	if month > out.First {
		_, before := l.period(start.AddDate(0, -1, 0).Format(time.DateOnly), addDays(from, -1))
		out.Before = &before
	}
	goals, err := s.yearGoals(ctx)
	if err != nil {
		return out, err
	}
	if g, ok := goals[start.Year()]; ok {
		out.Goal = &GoalThen{Goal: g.Goal, Books: len(l.finished(yearFrom, to))}
	}
	out.Books = set.list
	return out, nil
}

// bookOfMonth picks the best rated book finished (the longer one of two),
// else the one most was read of.
func (l *library) bookOfMonth(done []*Read, from, to string) string {
	if len(done) > 0 {
		return slices.MaxFunc(done, func(a, b *Read) int {
			return cmp.Or(cmp.Compare(a.Rating, b.Rating), cmp.Compare(a.Pages, b.Pages), cmp.Compare(b.Key, a.Key))
		}).Key
	}
	read := map[string]int{}
	best := ""
	for d := from; d <= to; d = addDays(d, 1) {
		for _, b := range l.days[d] {
			if l.books[b.Key] == nil {
				continue
			}
			read[b.Key] += b.Pages
			if n := read[b.Key]; n > 0 && (best == "" || n > read[best]) {
				best = b.Key
			}
		}
	}
	return best
}

// ---- year and all years ----

type YearMonth struct {
	Month string `json:"month"`
	Sum
	BestDay *PageDay `json:"bestDay,omitempty"`
}

type YearStats struct {
	Year     int         `json:"year"`
	Today    string      `json:"today"`
	Years    []int       `json:"years"`
	Since    string      `json:"loggedSince,omitempty"`
	Sum      Sum         `json:"sum"`
	Months   []YearMonth `json:"months"`
	Days     []PageDay   `json:"days"`
	Finished []string    `json:"finished"`
	Books    []*Read     `json:"books"`
}

func (s *Service) StatsYear(ctx context.Context, year *int) (YearStats, error) {
	l, err := s.library(ctx)
	if err != nil {
		return YearStats{}, err
	}
	y, from, to, err := l.scope(year)
	if err != nil || y == 0 {
		return YearStats{}, cmp.Or(err, ErrBadPeriod)
	}
	out := YearStats{Year: y, Today: l.today, Years: l.years(l.calendarDays()...), Since: l.since}
	out.Days, out.Sum = l.period(from, to)
	for i := range 12 {
		m := time.Date(y, time.Month(i+1), 1, 0, 0, 0, 0, time.UTC)
		days, sum := l.period(m.Format(time.DateOnly), m.AddDate(0, 1, -1).Format(time.DateOnly))
		out.Months = append(out.Months, YearMonth{Month: m.Format("2006-01"), Sum: sum, BestDay: bestDay(days)})
	}
	set := l.set()
	out.Finished = set.keys(l.finished(from, to))
	out.Books = set.list
	return out, nil
}

type YearShelf struct {
	Year          int      `json:"year"`
	Finished      []string `json:"finished"`
	Pages         int      `json:"pages"` // page counts of the finished books, without those listened to
	Listened      int      `json:"listened"`
	RatingAverage *float64 `json:"ratingAverage,omitempty"`
	Longest       string   `json:"longest,omitempty"`
	TopAuthor     *Author  `json:"topAuthor,omitempty"`
}

type Author struct {
	Name     string   `json:"name"`
	Pages    int      `json:"pages"`
	Finished []string `json:"finished"`
}

type AllYears struct {
	Books   []*Read     `json:"books"`
	Pages   int         `json:"pages"`
	Undated int         `json:"undated"` // read books without a finish date
	Years   []YearShelf `json:"years"`   // oldest first, none left out in between
	Scopes  []int       `json:"scopes"`  // years with something to show, newest first
}

func (s *Service) StatsYears(ctx context.Context) (AllYears, error) {
	l, err := s.library(ctx)
	if err != nil {
		return AllYears{}, err
	}
	set := l.set()
	out := AllYears{Years: []YearShelf{}, Scopes: l.years(l.calendarDays()...)}
	shelves := l.years()
	for _, b := range l.books {
		if b.status == "read" && b.Finished == "" {
			out.Undated++
		}
	}
	for y := shelves[len(shelves)-1]; y <= shelves[0]; y++ {
		done := l.finished(yearDays(y))
		shelf := YearShelf{Year: y, Finished: set.keys(done), RatingAverage: ratingOf(done)}
		var longest *Read
		for _, b := range done {
			shelf.Pages += b.pagesRead()
			if b.Listened {
				shelf.Listened++
			}
			if n := b.pagesRead(); n > 0 && (longest == nil || n > longest.Pages) {
				longest = b
			}
		}
		if longest != nil {
			shelf.Longest = longest.Key
		}
		if a := authorsOf(done, 1); len(a) > 0 {
			shelf.TopAuthor = &a[0]
		}
		out.Pages += shelf.Pages
		out.Years = append(out.Years, shelf)
	}
	out.Books = set.list
	return out, nil
}

// authorsOf lists the n authors with the most of these books.
func authorsOf(books []*Read, n int) []Author {
	tally := authorTally{}
	for _, b := range books {
		tally.add(b.Authors, b.pagesRead())
	}
	out := []Author{}
	for _, a := range tally.top(n) {
		x := Author{Name: a.Name, Pages: a.Pages, Finished: []string{}}
		for _, b := range books {
			if slices.ContainsFunc(b.Authors, func(name string) bool { return authorKey(name) == authorKey(a.Name) }) {
				x.Finished = append(x.Finished, b.Key)
			}
		}
		out = append(out, x)
	}
	return out
}

// ---- habits ----

type Sittings struct {
	From           string  `json:"from"` // first and last day known
	To             string  `json:"to"`
	Count          int     `json:"count"` // see sittingBreak
	Hours          []int   `json:"hours"` // minutes by hour of the day, 0 to 23
	BestFrom       int     `json:"bestFrom"`
	BestShare      float64 `json:"bestShare"` // of the reading time in the bestHours from bestFrom
	LongestMinutes int     `json:"longestMinutes"`
	LongestDay     string  `json:"longestDay"`
}

// bestHours is how many hours in a row "the time of day you read" spans.
const bestHours = 3

type Speed struct {
	Key          string  `json:"key"`
	PagesPerHour float64 `json:"pagesPerHour"`
}

type YearReading struct {
	Year        int `json:"year"`
	ReadingDays int `json:"readingDays"`
	Pages       int `json:"pages"`
	Minutes     int `json:"minutes"`
}

type HabitStats struct {
	Year          int           `json:"year"` // 0: all years
	Today         string        `json:"today"`
	Years         []int         `json:"years"`
	Since         string        `json:"loggedSince,omitempty"`
	Sittings      *Sittings     `json:"sittings,omitempty"`
	Weekdays      []float64     `json:"weekdays"` // average Kobo minutes, Monday first
	MinutesSince  string        `json:"minutesSince,omitempty"`
	CurrentStreak int           `json:"currentStreak"`
	LongestStreak int           `json:"longestStreak"` // within the period
	ReadingDays   int           `json:"readingDays"`
	Days          []PageDay     `json:"days"`   // of the year; empty for all years
	ByYear        []YearReading `json:"byYear"` // all years only
	PagesPerHour  float64       `json:"pagesPerHour"`
	Speeds        []Speed       `json:"speeds"` // fastest first
	Books         []*Read       `json:"books"`
}

const (
	// A book's speed counts days with both pages and Kobo minutes: at least
	// this long, and at least this much of the book.
	speedMinutes, speedShare = 120, 0.5
	speedsShown              = 9
)

func (s *Service) StatsHabits(ctx context.Context, year *int) (HabitStats, error) {
	l, err := s.library(ctx)
	if err != nil {
		return HabitStats{}, err
	}
	y, from, to, err := l.scope(year)
	if err != nil {
		return HabitStats{}, err
	}
	spans, err := s.spans(ctx, l.loc)
	if err != nil {
		return HabitStats{}, err
	}
	out := HabitStats{Year: y, Today: l.today, Years: l.years(spanDays(spans, l.loc)...), Since: l.since, Weekdays: make([]float64, 7),
		Days: []PageDay{}, ByYear: []YearReading{}, Speeds: []Speed{}}
	set := l.set()
	upTo := min(to, l.today)

	// Streaks. The current one may have begun before the period.
	run := 0
	for d := from; d <= upTo; d = addDays(d, 1) {
		if len(l.days[d]) > 0 {
			run++
			out.ReadingDays++
			out.LongestStreak = max(out.LongestStreak, run)
		} else {
			run = 0
		}
	}
	d := l.today
	if len(l.days[d]) == 0 {
		d = addDays(d, -1) // today is still open
	}
	for ; len(l.days[d]) > 0; d = addDays(d, -1) {
		out.CurrentStreak++
	}

	// Weekdays: from the first day with minutes, days without reading count.
	days, _ := l.period(from, upTo)
	if i := slices.IndexFunc(days, func(d PageDay) bool { return d.Minutes > 0 }); i >= 0 {
		out.MinutesSince = days[i].Day
		var minutes, n [7]int
		for _, d := range days[i:] {
			w := (int(parseDay(d.Day).Weekday()) + 6) % 7
			minutes[w] += d.Minutes
			n[w]++
		}
		for w := range n {
			if n[w] > 0 {
				out.Weekdays[w] = math.Round(float64(minutes[w])/float64(n[w])*10) / 10
			}
		}
	}
	if y != 0 {
		out.Days = days
	} else {
		for i := len(out.Years) - 1; i >= 0; i-- {
			a, b := yearDays(out.Years[i])
			_, sum := l.period(a, min(b, l.today))
			if sum.ReadingDays > 0 {
				out.ByYear = append(out.ByYear, YearReading{Year: out.Years[i], ReadingDays: sum.ReadingDays, Pages: sum.Pages, Minutes: sum.Minutes})
			}
		}
	}

	// Speed.
	both := map[string]daySum{}
	for d, books := range l.days {
		if d < from || d > upTo {
			continue
		}
		for _, b := range books {
			if b.Pages > 0 && b.Minutes > 0 && l.books[b.Key] != nil {
				x := both[b.Key]
				both[b.Key] = daySum{x.pages + b.Pages, x.minutes + b.Minutes}
			}
		}
	}
	var all daySum
	for key, x := range both {
		if b := l.books[key]; b.Pages == 0 || x.minutes < speedMinutes || float64(x.pages) < speedShare*float64(b.Pages) {
			continue
		}
		if l.tooFast(key, float64(x.pages)/float64(x.minutes)*60) {
			continue
		}
		all = daySum{all.pages + x.pages, all.minutes + x.minutes}
		out.Speeds = append(out.Speeds, Speed{Key: key, PagesPerHour: math.Round(float64(x.pages)/float64(x.minutes)*600) / 10})
	}
	slices.SortFunc(out.Speeds, func(a, b Speed) int {
		return cmp.Or(cmp.Compare(b.PagesPerHour, a.PagesPerHour), cmp.Compare(a.Key, b.Key))
	})
	out.Speeds = out.Speeds[:min(len(out.Speeds), speedsShown)]
	for _, x := range out.Speeds {
		set.add(l.books[x.Key])
	}
	if all.minutes > 0 {
		out.PagesPerHour = math.Round(float64(all.pages)/float64(all.minutes)*600) / 10
	}
	out.Books = set.list
	if y == 0 {
		from = "1900-01-01" // times can go back further than the finishes and the log
	}
	out.Sittings = sittings(spans, l.loc, from, upTo)
	return out, nil
}

// span is a time read, in Unix seconds.
type span struct {
	from, to int64
	book     string // library id; "gone<id>" and "kobo<volume>" are not in the library
}

const (
	// maxSpan is the longest report taken for one sitting. A longer one is the
	// total of several days without Wi-Fi, and its times are not known.
	maxSpan = 6 * 3600
	// Reading the same book on within this many seconds is still one sitting.
	// A report has whole minutes, so up to one is missing before it: the web
	// reader reports every few pages, and a Kobo goes to sleep and is woken.
	sittingBreak = 60
	// A sitting of the Kobo's list and a report that end this close together
	// are the same one.
	sameEnd = 2
)

// importedByDay tells a time that was imported with its day only (local
// time): those stand at noon.
func importedByDay(at time.Time) bool {
	h, m, sec := at.Clock()
	return h == 12 && m == 0 && sec == 0
}

// spans lists all times read, oldest first, without overlaps.
//
// A Kobo reports a book when it is closed or the Kobo goes to sleep: with the
// minutes since the last report and the second the book was last read, so the
// time read ends there (checked against a Kobo's own list, 19 to 24 December
// 2026: the ends agree to a second). Without Wi-Fi several sittings arrive as
// one that ends with the last. The Kobo's own list, where it was uploaded
// (kobo_sessions), has them all: it replaces the reports of the same book it
// overlaps. Of reports of other books it only takes the time both have. The
// web reader reports the same way.
func (s *Service) spans(ctx context.Context, loc *time.Location) ([]span, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT COALESCE(CAST(b.id AS TEXT), 'kobo' || k.volume), k.started_at, k.ended_at
		FROM kobo_sessions k LEFT JOIN books b ON b.uuid = k.volume ORDER BY k.started_at, k.ended_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var own []span
	for rows.Next() {
		var x span
		if err := rows.Scan(&x.book, &x.from, &x.to); err != nil {
			return nil, err
		}
		own = append(own, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	listed := map[string][]span{} // the Kobo's own list by book
	for _, x := range own {
		listed[x.book] = append(listed[x.book], x)
	}
	for book := range listed {
		listed[book] = joined(listed[book])
	}
	own = joined(own)

	reports, err := s.Store.R.QueryContext(ctx, `SELECT CAST(book_id AS TEXT), at, minutes FROM reading_log
			WHERE source = 'library' AND book_id IS NOT NULL AND minutes > 0 AND minutes <= ?1
		UNION ALL SELECT 'gone' || book_id, at, minutes FROM removed_reading WHERE minutes > 0 AND minutes <= ?1`, maxSpan/60)
	if err != nil {
		return nil, err
	}
	defer reports.Close()
	all := slices.Clone(own)
	for reports.Next() {
		var x span
		var at time.Time
		var minutes int64
		if err := reports.Scan(&x.book, &at, &minutes); err != nil {
			return nil, err
		}
		if importedByDay(at.In(loc)) {
			continue
		}
		x.from, x.to = at.Unix()-minutes*60, at.Unix()
		// How much of it the Kobo's own list has. Under a minute can be the
		// rounding of a sitting that began right after a listed one.
		has := shared(listed[x.book], x)
		if len(listed[x.book]) == 0 {
			// The Kobo may know the book by an id the library does not have
			// (any more). The same end tells that it is this one.
			for _, o := range overlapping(own, x) {
				if d := o.to - x.to; strings.HasPrefix(o.book, "kobo") && d >= -sameEnd && d <= sameEnd {
					has = shared(listed[o.book], x)
				}
			}
		}
		if has < 60 && 2*has < x.to-x.from {
			all = append(all, without(x, own)...)
		}
	}
	return joined(all), reports.Err()
}

// overlapping are those of the spans (in order, without overlaps) that share
// time with x.
func overlapping(spans []span, x span) []span {
	i, _ := slices.BinarySearchFunc(spans, x.from+1, func(o span, t int64) int { return cmp.Compare(o.to, t) })
	j := i
	for j < len(spans) && spans[j].from < x.to {
		j++
	}
	return spans[i:j]
}

// shared is how many seconds of x the spans have.
func shared(spans []span, x span) int64 {
	n := int64(0)
	for _, o := range overlapping(spans, x) {
		n += min(o.to, x.to) - max(o.from, x.from)
	}
	return n
}

// without is what is left of x outside the spans.
func without(x span, spans []span) []span {
	var out []span
	for _, o := range overlapping(spans, x) {
		if o.from > x.from {
			out = append(out, span{x.from, o.from, x.book})
		}
		x.from = o.to
	}
	if x.from < x.to {
		out = append(out, x)
	}
	return out
}

// joined puts spans in order and cuts off what one shares with those before
// it: whole minutes reach a little into the sitting before.
func joined(all []span) []span {
	slices.SortFunc(all, func(a, b span) int { return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.to, b.to)) })
	out := []span{}
	for _, x := range all {
		if n := len(out); n > 0 {
			x.from = max(x.from, out[n-1].to)
		}
		if x.from < x.to {
			out = append(out, x)
		}
	}
	return out
}

// spanDays are the first and last day of every span.
func spanDays(spans []span, loc *time.Location) []string {
	seen := map[string]bool{}
	for _, x := range spans {
		for _, t := range []int64{x.from, x.to - 1} {
			seen[time.Unix(t, 0).In(loc).Format(time.DateOnly)] = true
		}
	}
	return slices.Collect(maps.Keys(seen))
}

// sittings sums up the times read from one day to another, both included; nil
// when none are known.
func sittings(spans []span, loc *time.Location, from, to string) *Sittings {
	local := func(d string) int64 {
		t, _ := time.ParseInLocation(time.DateOnly, d, loc)
		return t.Unix()
	}
	period := span{from: local(from), to: local(addDays(to, 1))}
	day := func(t int64) string { return time.Unix(t, 0).In(loc).Format(time.DateOnly) }
	out := &Sittings{}
	var hours [24]float64
	var last span
	total, longest, sitting := 0.0, int64(0), int64(0)
	begun := ""
	for _, x := range overlapping(spans, period) {
		x.from, x.to = max(x.from, period.from), min(x.to, period.to)
		if out.Count == 0 {
			out.From = day(x.from)
		}
		out.To = day(x.from)
		if out.Count == 0 || x.book != last.book || x.from-last.to > sittingBreak {
			out.Count++
			sitting, begun = 0, day(x.from)
		}
		last = x
		if sitting += x.to - x.from; sitting > longest {
			longest, out.LongestDay = sitting, begun
		}
		for a := x.from; a < x.to; { // hour by hour
			t := time.Unix(a, 0).In(loc)
			next := min(x.to, a+int64(3600-t.Minute()*60-t.Second()))
			hours[t.Hour()] += float64(next-a) / 60
			total += float64(next-a) / 60
			a = next
		}
	}
	if out.Count == 0 {
		return nil
	}
	out.LongestMinutes = int(math.Round(float64(longest) / 60))
	best, middle := -1.0, 0.0
	for h := range hours {
		out.Hours = append(out.Hours, int(math.Round(hours[h])))
		sum := 0.0
		for i := range bestHours {
			sum += hours[(h+i)%24]
		}
		// Of two with the same, the one with more in its middle.
		if m := hours[(h+1)%24]; sum > best+1e-6 || sum > best-1e-6 && m > middle {
			best, middle, out.BestFrom = sum, m, h
		}
	}
	out.BestShare = math.Round(best/total*100) / 100
	return out
}

// ---- books ----

type YearPace struct {
	Year        int     `json:"year"`
	Books       int     `json:"books"`
	AverageDays float64 `json:"averageDays"`
}

type Record struct {
	Kind  string  `json:"kind"` // longest, shortest, fastest, slowest, bestRated
	Key   string  `json:"key"`
	Value float64 `json:"value"` // pages, pages, pages a day, days, stars
}

type BookFigures struct {
	Year        int        `json:"year"`
	Years       []int      `json:"years"`
	Finished    []string   `json:"finished"` // with a start and a finish date
	NoDates     int        `json:"noDates"`  // finished, but without a start date
	AverageDays float64    `json:"averageDays"`
	MedianDays  int        `json:"medianDays"`
	Records     []Record   `json:"records"`
	ByYear      []YearPace `json:"byYear"`
	Books       []*Read    `json:"books"`
}

// fastestPages: a shorter book read in a day is no record of speed.
const fastestPages = 300

func (s *Service) StatsBooks(ctx context.Context, year *int) (BookFigures, error) {
	l, err := s.library(ctx)
	if err != nil {
		return BookFigures{}, err
	}
	y, from, to, err := l.scope(year)
	if err != nil {
		return BookFigures{}, err
	}
	out := BookFigures{Year: y, Years: l.years(), Records: []Record{}, ByYear: []YearPace{}}
	set := l.set()
	done := l.finished(from, to)
	var timed []*Read
	var took []int
	for _, b := range done {
		if b.Days > 0 {
			timed = append(timed, b)
			took = append(took, b.Days)
		}
	}
	out.Finished, out.NoDates = set.keys(timed), len(done)-len(timed)
	if len(took) > 0 {
		out.AverageDays = finishTimeOf(took).AverageDays
		slices.Sort(took)
		out.MedianDays = took[(len(took)-1)/2]
	}
	// The best of a kind; books with no value (0) do not take part.
	record := func(kind string, sign float64, value func(*Read) float64) {
		var best *Read
		for _, b := range done {
			if v := value(b); v > 0 && (best == nil || sign*v > sign*value(best) || v == value(best) && b.Pages > best.Pages) {
				best = b
			}
		}
		if best != nil {
			out.Records = append(out.Records, Record{Kind: kind, Key: set.add(best), Value: math.Round(value(best)*10) / 10})
		}
	}
	pages := func(b *Read) float64 { return float64(b.pagesRead()) }
	record("longest", 1, pages)
	record("shortest", -1, pages)
	record("fastest", 1, func(b *Read) float64 {
		if b.Days == 0 || b.pagesRead() < fastestPages {
			return 0
		}
		return pages(b) / float64(b.Days)
	})
	record("slowest", 1, func(b *Read) float64 { return float64(b.Days) })
	record("bestRated", 1, func(b *Read) float64 { return b.Rating })
	for i := len(out.Years) - 1; i >= 0; i-- {
		var took []int
		for _, b := range l.finished(yearDays(out.Years[i])) {
			if b.Days > 0 {
				took = append(took, b.Days)
			}
		}
		if len(took) > 0 {
			out.ByYear = append(out.ByYear, YearPace{Year: out.Years[i], Books: len(took), AverageDays: finishTimeOf(took).AverageDays})
		}
	}
	out.Books = set.list
	return out, nil
}

// ---- taste ----

type Genre struct {
	Name     string  `json:"name"`
	Books    int     `json:"books"`
	Share    float64 `json:"share"`    // of the period's books with genres
	ShareAll float64 `json:"shareAll"` // the same over all years
}

type Mood struct {
	Name  string `json:"name"`
	Books int    `json:"books"`
}

type Highlighted struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

type TasteStats struct {
	Year          int           `json:"year"`
	Years         []int         `json:"years"`
	Rated         []string      `json:"rated"`
	RatingAverage *float64      `json:"ratingAverage,omitempty"`
	WithGenres    int           `json:"withGenres"` // books Hardcover has genres for
	Genres        []Genre       `json:"genres"`
	Moods         []Mood        `json:"moods"`
	Authors       []Author      `json:"authors"`
	Highlighted   []Highlighted `json:"highlighted"` // by when the highlight was made
	Books         []*Read       `json:"books"`
}

// vagueGenres say nothing next to the others: umbrellas of two genres, and
// words that fit nearly any novel.
var vagueGenres = map[string]bool{"Science Fiction & Fantasy": true, "Science Fiction and Fantasy": true, "Science Fantasy": true,
	"Action & Adventure": true, "General": true, "Fiction": true, "Epic": true, "Space": true, "Military": true, "Literature & Fiction": true}

const (
	genresPerBook, moodsPerBook = 4, 3 // the most used tags of a book count
	genresShown, moodsShown     = 7, 5
	authorsShown, markedShown   = 4, 4
)

func genreCounts(books []*Read) (map[string]int, int) {
	counts, with := map[string]int{}, 0
	for _, b := range books {
		if len(b.genres) > 0 {
			with++
		}
		n := 0
		for _, g := range b.genres {
			if vagueGenres[g] {
				continue
			}
			if n++; n > genresPerBook {
				break
			}
			counts[g]++
		}
	}
	return counts, with
}

// topNames lists the n names with the highest counts, then by name.
func topNames(counts map[string]int, n int) []string {
	names := []string{}
	for k := range counts {
		names = append(names, k)
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b)) })
	return names[:min(n, len(names))]
}

func (s *Service) StatsTaste(ctx context.Context, year *int) (TasteStats, error) {
	l, err := s.library(ctx)
	if err != nil {
		return TasteStats{}, err
	}
	y, from, to, err := l.scope(year)
	if err != nil {
		return TasteStats{}, err
	}
	out := TasteStats{Year: y, Years: l.years(), Genres: []Genre{}, Moods: []Mood{}, Highlighted: []Highlighted{}}
	set := l.set()
	done := l.finished(from, to)
	var rated []*Read
	moods := map[string]int{}
	for _, b := range done {
		if b.Rating > 0 {
			rated = append(rated, b)
		}
		for _, m := range b.moods[:min(len(b.moods), moodsPerBook)] {
			moods[m]++
		}
	}
	out.Rated, out.RatingAverage = set.keys(rated), ratingOf(rated)

	counts, with := genreCounts(done)
	allCounts, allWith := genreCounts(l.finished("", ""))
	out.WithGenres = with
	for _, g := range topNames(counts, genresShown) {
		out.Genres = append(out.Genres, Genre{Name: g, Books: counts[g],
			Share:    math.Round(float64(counts[g])/float64(with)*1000) / 1000,
			ShareAll: math.Round(float64(allCounts[g])/float64(allWith)*1000) / 1000})
	}
	for _, m := range topNames(moods, moodsShown) {
		out.Moods = append(out.Moods, Mood{Name: m, Books: moods[m]})
	}
	out.Authors = authorsOf(done, authorsShown)
	for _, a := range out.Authors {
		for _, k := range a.Finished {
			set.add(l.books[k])
		}
	}

	rows, err := s.Store.R.QueryContext(ctx, `SELECT a.book_id, a.created_at FROM annotations a
		WHERE a.kind != 'bookmark' AND a.deleted_at IS NULL`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	marks := map[string]int{}
	for rows.Next() {
		var id int64
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return out, err
		}
		if d := at.In(l.loc).Format(time.DateOnly); d < from && y != 0 || d > to {
			continue
		}
		if key := l.key(id); l.books[key] != nil {
			marks[key]++
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for _, k := range topNames(marks, markedShown) {
		out.Highlighted = append(out.Highlighted, Highlighted{Key: set.add(l.books[k]), Count: marks[k]})
	}
	out.Books = set.list
	return out, nil
}

// ---- goal ----

type GoalYear struct {
	Year  int `json:"year"`
	Goal  int `json:"goal"`
	Books int `json:"books"` // finished in the year, by finish date
}

// NextFinish is the book being read that will be finished first.
type NextFinish struct {
	Key         string `json:"key"`
	MinutesLeft int    `json:"minutesLeft,omitempty"`
	PagesLeft   int    `json:"pagesLeft,omitempty"`
}

type GoalStats struct {
	Year          int         `json:"year"`
	Today         string      `json:"today"`
	Goal          int         `json:"goal,omitempty"` // 0: no yearly books goal on Hardcover
	Finished      []string    `json:"finished"`
	Expected      float64     `json:"expected"` // books an even pace would have reached by now
	Ahead         float64     `json:"ahead"`    // negative: behind
	DaysLeft      int         `json:"daysLeft"`
	Forecast      int         `json:"forecast"`      // books at the end of the year
	MinutesPerDay int         `json:"minutesPerDay"` // on the Kobo, last 30 days
	Next          *NextFinish `json:"next,omitempty"`
	Goals         []GoalYear  `json:"goals"` // newest first
	Books         []*Read     `json:"books"`
}

// yearGoals are the goals for a number of books in a calendar year. The dates
// Hardcover sends can be a day off (31 December to 30 December), so the
// middle of the span tells the year.
func (s *Service) yearGoals(ctx context.Context) (map[int]Goal, error) {
	goals, err := s.Goals(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int]Goal{}
	for _, g := range goals { // current ones first
		n := daysBetween(g.StartDate, g.EndDate)
		if g.Metric != "book" || g.Goal <= 0 || n < 350 || n > 380 {
			continue
		}
		y := parseDay(addDays(g.StartDate, n/2)).Year()
		if _, ok := out[y]; !ok {
			out[y] = g
		}
	}
	return out, nil
}

// forecastWindow is how many days the forecast looks back on at least: a book
// finished on 1 January does not make 365 a year.
const forecastWindow = 90

// StatsGoal follows a year's goal by finish dates. Hardcover's own count is
// not used: it can miss books given their dates later.
func (s *Service) StatsGoal(ctx context.Context, year *int) (GoalStats, error) {
	l, err := s.library(ctx)
	if err != nil {
		return GoalStats{}, err
	}
	y, from, to, err := l.scope(year)
	if err != nil || y == 0 {
		return GoalStats{}, cmp.Or(err, ErrBadPeriod)
	}
	goals, err := s.yearGoals(ctx)
	if err != nil {
		return GoalStats{}, err
	}
	set := l.set()
	done := l.finished(from, to)
	out := GoalStats{Year: y, Today: l.today, Goal: goals[y].Goal, Finished: set.keys(done), Forecast: len(done), Goals: []GoalYear{}}
	for gy, g := range goals {
		if gy <= parseDay(l.today).Year() {
			out.Goals = append(out.Goals, GoalYear{Year: gy, Goal: g.Goal, Books: len(l.finished(yearDays(gy)))})
		}
	}
	slices.SortFunc(out.Goals, func(a, b GoalYear) int { return cmp.Compare(b.Year, a.Year) })
	total := daysBetween(from, to) + 1
	passed := daysBetween(from, min(to, l.today)) + 1 // today counts, as in PaceOf
	out.DaysLeft = total - passed
	even := float64(out.Goal) * float64(passed) / float64(total)
	out.Expected = math.Round(even*10) / 10
	out.Ahead = math.Round((float64(len(done))-even)*10) / 10
	if to <= l.today {
		out.Books = set.list
		return out, nil // the year is over
	}

	recent, _ := l.period(addDays(l.today, 1-habitWindow), l.today)
	minutes := 0
	for _, d := range recent {
		minutes += d.Minutes
	}
	out.MinutesPerDay = int(math.Round(float64(minutes) / habitWindow))
	h := l.habits(midnight(s.now()))
	reads, err := s.CurrentReads(ctx)
	if err != nil {
		return out, err
	}
	// A book already counted this year is not finished once more by a copy
	// still open here, and pages say nothing about one listened to.
	counted := map[string]bool{}
	for _, b := range done {
		counted[b.Key] = true
	}
	var next []NextFinish
	for _, r := range reads {
		b := l.books[l.key(r.BookID)]
		if b == nil || counted[b.Key] || b.Listened || r.MinutesLeft == nil && r.PagesLeft == nil {
			continue
		}
		counted[b.Key] = true // the copy read last stands for the others
		n := NextFinish{Key: b.Key}
		if r.PagesLeft != nil {
			n.PagesLeft = *r.PagesLeft
			n.MinutesLeft = int(math.Round(float64(n.PagesLeft) * h.MinutesPerPage))
		}
		if r.MinutesLeft != nil {
			n.MinutesLeft = *r.MinutesLeft
		}
		next = append(next, n)
	}
	slices.SortStableFunc(next, func(a, b NextFinish) int { return cmp.Compare(a.MinutesLeft, b.MinutesLeft) })
	// The year goes on as it went so far; in its first weeks, as the last
	// months went. Near its end that says little, so the books that can still
	// be finished in the time left count at least.
	window := max(passed, forecastWindow)
	lately := len(l.finished(addDays(l.today, 1-window), l.today))
	out.Forecast = int(math.Round(float64(len(done)) + float64(lately)/float64(window)*float64(out.DaysLeft)))
	left := float64(minutes) / habitWindow * float64(out.DaysLeft+1)
	reach := len(done)
	for _, n := range next {
		if left -= float64(n.MinutesLeft); left < 0 {
			break
		}
		reach++
	}
	out.Forecast = max(out.Forecast, reach)
	if len(next) > 0 {
		out.Next = &next[0]
		set.add(l.books[next[0].Key])
	}
	out.Books = set.list
	return out, nil
}

// ---- the book page ----

// heardBook tells whether a Read book was listened to.
func (l *library) heardBook(bookID int64) bool {
	b := l.books[l.key(bookID)]
	return b != nil && b.Listened
}
