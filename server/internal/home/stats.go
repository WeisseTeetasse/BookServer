package home

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
)

// ---- reading days ----

// Day is the reading done on one local day.
type Day struct {
	Day     string // YYYY-MM-DD
	Pages   int
	Minutes int
	Books   int // books read in that day
}

// days adds up reading_log per day from `from` (a local midnight) to today.
// The same reading can be logged by the library (a Kobo step) and by
// Hardcover (the step pushed there and journaled), so for each book and day
// the larger of the two sides counts, not their sum. Books marked read are
// on neither side: the library logs only Kobo steps, and the journal copy
// leaves such jumps out. A library step counts pages only when the book's
// page count is known; it still marks the day as read.
func (s *Service) days(ctx context.Context, from time.Time) (map[string]*Day, error) {
	loc := from.Location()
	// Page counts and Hardcover links of library books.
	pagesOf := map[int64]int{}
	libOf := map[int64]int64{} // Hardcover book id -> library book id
	rows, err := s.Store.R.QueryContext(ctx, `SELECT b.id, b.hardcover_id, COALESCE(b.page_count,
			(SELECT hu.edition_pages FROM hc_user_books hu WHERE hu.hc_book_id = b.hardcover_id),
			(SELECT hb.pages FROM hc_books hb WHERE hb.id = b.hardcover_id), 0)
		FROM books b WHERE b.id IN (SELECT book_id FROM reading_log WHERE book_id IS NOT NULL) OR b.hardcover_id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var hc sql.NullInt64
		var pages int
		if err := rows.Scan(&id, &hc, &pages); err != nil {
			rows.Close()
			return nil, err
		}
		pagesOf[id] = pages
		if hc.Valid {
			if _, seen := libOf[hc.Int64]; !seen {
				libOf[hc.Int64] = id
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	type key struct {
		book string
		day  string
	}
	type side struct {
		lib, hc   float64
		minutes   int
		estimated bool // the position jumped: Hardcover's journal has the jump, not the reading
	}
	acc := map[key]*side{}
	get := func(k key) *side {
		if acc[k] == nil {
			acc[k] = &side{}
		}
		return acc[k]
	}

	rows, err = s.Store.R.QueryContext(ctx, `SELECT source, at, day, book_id, hc_book_id, progress_was, progress, pages, minutes, estimated
		FROM reading_log WHERE at >= ? OR day >= ?`, from.Add(-36*time.Hour).UTC(), from.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	start := from.Format(time.DateOnly)
	for rows.Next() {
		var (
			source           string
			at               time.Time
			day              sql.NullString
			bookID, hcBookID sql.NullInt64
			was, progress    sql.NullFloat64
			pages, minutes   sql.NullInt64
			estimated        bool
		)
		if err := rows.Scan(&source, &at, &day, &bookID, &hcBookID, &was, &progress, &pages, &minutes, &estimated); err != nil {
			return nil, err
		}
		d := at.In(loc).Format(time.DateOnly)
		if day.Valid && day.String != "" {
			d = day.String
		}
		if d < start {
			continue
		}
		var book string
		switch {
		case bookID.Valid:
			book = fmt.Sprint(bookID.Int64)
		case hcBookID.Valid:
			if id, ok := libOf[hcBookID.Int64]; ok {
				book = fmt.Sprint(id)
			} else {
				book = fmt.Sprintf("hc%d", hcBookID.Int64)
			}
		default:
			continue
		}
		sd := get(key{book, d})
		if source == "hardcover" {
			sd.hc += float64(pages.Int64)
			continue
		}
		sd.minutes += int(minutes.Int64)
		if progress.Valid && bookID.Valid {
			n := pagesOf[bookID.Int64]
			sd.lib += math.Max(progress.Float64-was.Float64, 0) * float64(n)
			sd.estimated = sd.estimated || estimated && n > 0
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	archived, err := s.Store.R.QueryContext(ctx, `SELECT book_id,at,pages,minutes FROM removed_reading WHERE at>=?`, from.Add(-36*time.Hour).UTC())
	if err != nil {
		return nil, err
	}
	defer archived.Close()
	for archived.Next() {
		var id int64
		var at time.Time
		var pages float64
		var minutes int
		if err := archived.Scan(&id, &at, &pages, &minutes); err != nil {
			return nil, err
		}
		if day := at.In(loc).Format(time.DateOnly); day >= start {
			a := get(key{fmt.Sprintf("gone%d", id), day})
			a.minutes += minutes
			a.lib += pages
		}
	}
	if err := archived.Err(); err != nil {
		return nil, err
	}
	out := map[string]*Day{}
	for k, sd := range acc {
		dd := out[k.day]
		if dd == nil {
			dd = &Day{Day: k.day}
			out[k.day] = dd
		}
		if sd.estimated {
			sd.hc = 0
		}
		dd.Pages += int(math.Round(math.Max(sd.lib, sd.hc)))
		dd.Minutes += sd.minutes
		dd.Books++
	}
	return out, nil
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// daysInclusive counts the days from one local midnight to another, both
// included: a book started and finished on one day took 1 day.
func daysInclusive(from, to time.Time) int {
	return int(math.Round(to.Sub(from).Hours()/24)) + 1
}

// ---- streak ----

type Streak struct {
	From, To time.Time
	Days     []Day // days with reading, oldest first
	Current  int   // days in a row up to today (or yesterday, while today is still open)
	Longest  int   // longest run within the period
}

// Streak returns the reading days of the last `weeks` weeks, starting on a
// Monday so a calendar lines up, and the current and longest runs.
func (s *Service) Streak(ctx context.Context, weeks int) (Streak, error) {
	today := midnight(s.now())
	from := today.AddDate(0, 0, -7*(weeks-1))
	from = from.AddDate(0, 0, -((int(from.Weekday()) + 6) % 7)) // back to Monday
	m, err := s.days(ctx, from)
	if err != nil {
		return Streak{}, err
	}
	st := Streak{From: from, To: today, Days: []Day{}}
	run := 0
	for d := from; !d.After(today); d = d.AddDate(0, 0, 1) {
		if day := m[d.Format(time.DateOnly)]; day != nil {
			st.Days = append(st.Days, *day)
			run++
			st.Longest = max(st.Longest, run)
		} else if !d.Equal(today) {
			run = 0
		}
	}
	// run now counts the days in a row ending today, or yesterday when
	// today has no reading yet (the loop did not reset on today).
	st.Current = run
	return st, nil
}

// ---- stats ----

type MonthCount struct {
	Month string // YYYY-MM
	Books int
}

type Pace struct {
	Goal     Goal
	Expected float64 // where the goal's progress should be today, at an even pace
	Ahead    float64 // progress - expected (negative: behind)
	DaysLeft int     // from today to the goal's end date, 0 once it is over
}

type Goal struct {
	ID          int64
	Metric      string
	Goal        int
	Progress    float64
	StartDate   string
	EndDate     string
	Description string
	State       string
	Archived    bool
	CompletedAt *time.Time
}

type MonthMinutes struct {
	Month   string // YYYY-MM
	Minutes int
}

// FinishTime is how long books took from start to finish, both days counted.
type FinishTime struct {
	Books       int // books with a start and a finish date
	AverageDays float64
	FastestDays int
	Buckets     []FinishBucket
}

// FinishBucket counts the books that took MinDays to MaxDays (0: no upper end).
type FinishBucket struct {
	MinDays, MaxDays, Books int
}

type AuthorCount struct {
	Name         string
	Books, Pages int
}

// topAuthors is how many authors Stats lists.
const topAuthors = 4

type Stats struct {
	Today          time.Time
	Days           []Day   // the last `days` days, oldest first, every day present
	PagesPerDay    float64 // average over those days
	Months         []MonthCount
	Year           int
	YearBooks      int
	YearPages      int
	YearMinutes    int
	MinutesPerDay  float64        // this year, from the first day with logged minutes to today
	MonthMinutes   []MonthMinutes // January to December of this year
	FinishTime     FinishTime     // books finished this year
	TopAuthors     []AuthorCount  // of the books finished this year
	RatingAverage  *float64       // books finished this year that have a rating
	RatingCount    int
	Pace           *Pace
	KoboMinutesAll int // all time spent reading on Kobos, as the devices report it, without looks
}

// Stats works out the reading figures the Stats widget offers.
func (s *Service) Stats(ctx context.Context, days int) (Stats, error) {
	now := s.now()
	today := midnight(now)
	loc := today.Location()
	st := Stats{Today: today, Year: today.Year()}

	yearStart := time.Date(today.Year(), 1, 1, 0, 0, 0, 0, loc)
	from := today.AddDate(0, 0, -(days - 1))
	earliest := from
	if yearStart.Before(earliest) {
		earliest = yearStart
	}
	m, err := s.days(ctx, earliest)
	if err != nil {
		return st, err
	}
	total := 0
	for d := from; !d.After(today); d = d.AddDate(0, 0, 1) {
		k := d.Format(time.DateOnly)
		day := Day{Day: k}
		if x := m[k]; x != nil {
			day = *x
		}
		st.Days = append(st.Days, day)
		total += day.Pages
	}
	st.PagesPerDay = float64(total) / float64(days)
	st.addMinutes(m, today)

	// Books finished per month, by finish date, as Hardcover counts them
	// (its reading goal counts the same way), plus the library's read books
	// that are not on the Hardcover shelves. Read books without a finish
	// date belong to no month and are not counted (owner, 2026-12-18).
	monthStart := time.Date(today.Year(), today.Month()-11, 1, 0, 0, 0, 0, loc)
	counts := map[string]int{}
	var ratingSum float64
	var took []int
	authors := authorTally{}
	// Authors as the library names them, else as Hardcover does.
	const libAuthors = `(SELECT json_group_array(name) FROM (SELECT a.name FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id WHERE ba.book_id = %s ORDER BY ba.position))`
	rows, err := s.Store.R.QueryContext(ctx, `SELECT hu.started_at, hu.finished_at, hu.rating,
			COALESCE(hu.edition_pages, (SELECT hb.pages FROM hc_books hb WHERE hb.id = hu.hc_book_id),
				(SELECT b.page_count FROM books b WHERE b.hardcover_id = hu.hc_book_id), 0),
			COALESCE(NULLIF(`+fmt.Sprintf(libAuthors, "(SELECT min(b.id) FROM books b WHERE b.hardcover_id = hu.hc_book_id)")+`, '[]'),
				(SELECT hb.authors FROM hc_books hb WHERE hb.id = hu.hc_book_id), '[]')
		FROM hc_user_books hu
		WHERE hu.status = 'read' AND hu.finished_at IS NOT NULL
		UNION ALL
		SELECT rs.started_at, rs.finished_at, rs.rating,
			COALESCE(b.page_count, (SELECT hb.pages FROM hc_books hb WHERE hb.id = b.hardcover_id), 0),
			`+fmt.Sprintf(libAuthors, "b.id")+`
		FROM reading_states rs JOIN books b ON b.id = rs.book_id
		WHERE rs.status = 'read' AND rs.finished_at IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM hc_user_books hu WHERE hu.hc_book_id = b.hardcover_id)`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var started sql.NullTime
		var at time.Time
		var rating sql.NullFloat64
		var pages int
		var names string
		if err := rows.Scan(&started, &at, &rating, &pages, &names); err != nil {
			rows.Close()
			return st, err
		}
		at = at.In(loc)
		if !at.Before(monthStart) {
			counts[at.Format("2006-01")]++
		}
		if at.Year() == st.Year {
			st.YearBooks++
			st.YearPages += pages
			if started.Valid {
				if d := daysInclusive(midnight(started.Time.In(loc)), midnight(at)); d > 0 {
					took = append(took, d)
				}
			}
			var list []string
			if err := json.Unmarshal([]byte(names), &list); err != nil {
				rows.Close()
				return st, fmt.Errorf("authors of a finished book: %w", err)
			}
			authors.add(list, pages)
			if rating.Valid && rating.Float64 > 0 {
				ratingSum += rating.Float64
				st.RatingCount++
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	st.FinishTime = finishTimeOf(took)
	st.TopAuthors = authors.top(topAuthors)
	for i := 0; i < 12; i++ {
		mo := monthStart.AddDate(0, i, 0).Format("2006-01")
		st.Months = append(st.Months, MonthCount{Month: mo, Books: counts[mo]})
	}
	if st.RatingCount > 0 {
		avg := math.Round(ratingSum/float64(st.RatingCount)*100) / 100
		st.RatingAverage = &avg
	}

	if err := s.Store.R.QueryRowContext(ctx, `SELECT COALESCE(SUM(MAX(COALESCE(spent_minutes, 0) + web_minutes - look_minutes, 0)), 0) + (SELECT coalesce(sum(minutes),0) FROM removed_minutes) FROM kobo_reading`).Scan(&st.KoboMinutesAll); err != nil {
		return st, err
	}

	goals, err := s.Goals(ctx)
	if err != nil {
		return st, err
	}
	if g := CurrentGoal(goals, today); g != nil {
		p := PaceOf(*g, today)
		st.Pace = &p
	}
	return st, nil
}

// addMinutes fills in the year's reading time from the reading days. The daily
// average starts at the first day with minutes, so a Kobo connected in
// December is not averaged over the whole year.
func (st *Stats) addMinutes(m map[string]*Day, today time.Time) {
	year := today.Format("2006")
	months := map[string]int{}
	first := ""
	for k, d := range m {
		if d.Minutes == 0 || k[:4] != year {
			continue
		}
		st.YearMinutes += d.Minutes
		months[k[:7]] += d.Minutes
		if first == "" || k < first {
			first = k
		}
	}
	for i := 1; i <= 12; i++ {
		mo := fmt.Sprintf("%s-%02d", year, i)
		st.MonthMinutes = append(st.MonthMinutes, MonthMinutes{Month: mo, Minutes: months[mo]})
	}
	if from, err := time.ParseInLocation(time.DateOnly, first, today.Location()); err == nil {
		st.MinutesPerDay = float64(st.YearMinutes) / float64(max(daysInclusive(from, today), 1))
	}
}

// finishTimeOf sums up how many days each book took.
func finishTimeOf(took []int) FinishTime {
	ft := FinishTime{Books: len(took), Buckets: []FinishBucket{
		{MinDays: 1, MaxDays: 7}, {MinDays: 8, MaxDays: 14}, {MinDays: 15, MaxDays: 21},
		{MinDays: 22, MaxDays: 28}, {MinDays: 29, MaxDays: 42}, {MinDays: 43},
	}}
	if len(took) == 0 {
		return ft
	}
	sum := 0
	for _, d := range took {
		sum += d
		for i := range ft.Buckets {
			if b := &ft.Buckets[i]; b.MaxDays == 0 || d <= b.MaxDays {
				b.Books++
				break
			}
		}
	}
	ft.AverageDays = math.Round(float64(sum)/float64(len(took))*10) / 10
	ft.FastestDays = slices.Min(took)
	return ft
}

// authorTally counts books and pages per author. The library and Hardcover
// write some names differently ("J. R. R. Tolkien", "J.R.R. Tolkien"), so only
// letters and digits tell authors apart.
type authorTally map[string]*AuthorCount

func (t authorTally) add(names []string, pages int) {
	seen := map[string]bool{}
	for _, name := range names {
		key := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, name)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if t[key] == nil {
			t[key] = &AuthorCount{Name: name}
		}
		t[key].Books++
		t[key].Pages += pages
	}
}

// top lists the n authors with the most books, then the most pages, then by name.
func (t authorTally) top(n int) []AuthorCount {
	out := make([]AuthorCount, 0, len(t))
	for _, a := range t {
		out = append(out, *a)
	}
	slices.SortFunc(out, func(a, b AuthorCount) int {
		return cmp.Or(cmp.Compare(b.Books, a.Books), cmp.Compare(b.Pages, a.Pages), cmp.Compare(a.Name, b.Name))
	})
	return out[:min(n, len(out))]
}

// ---- goals ----

// Goals returns the reading goals copied from Hardcover, current ones first.
func (s *Service) Goals(ctx context.Context) ([]Goal, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT id, metric, goal, progress, start_date, end_date, description,
		state, archived, completed_at FROM hc_goals ORDER BY archived, end_date DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Goal{}
	for rows.Next() {
		var g Goal
		var done sql.NullTime
		if err := rows.Scan(&g.ID, &g.Metric, &g.Goal, &g.Progress, &g.StartDate, &g.EndDate, &g.Description,
			&g.State, &g.Archived, &done); err != nil {
			return nil, err
		}
		if done.Valid {
			t := done.Time
			g.CompletedAt = &t
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// CurrentGoal is the goal that runs today, preferring a books goal.
func CurrentGoal(goals []Goal, today time.Time) *Goal {
	d := today.Format(time.DateOnly)
	var pick *Goal
	for i := range goals {
		g := &goals[i]
		if g.Archived || g.StartDate > d || g.EndDate < d {
			continue
		}
		if pick == nil || (g.Metric == "book" && pick.Metric != "book") {
			pick = g
		}
	}
	return pick
}

// PaceOf compares a goal's progress with an even pace from its start to its end date.
func PaceOf(g Goal, today time.Time) Pace {
	loc := today.Location()
	start, err1 := time.ParseInLocation(time.DateOnly, g.StartDate, loc)
	end, err2 := time.ParseInLocation(time.DateOnly, g.EndDate, loc)
	p := Pace{Goal: g}
	if err2 == nil {
		p.DaysLeft = max(daysInclusive(today, end)-1, 0)
	}
	if err1 != nil || err2 != nil || !end.After(start) {
		return p
	}
	// Calendar days, not hours: a clock change must not shift the pace.
	done := daysInclusive(start, today) // today counts as passed
	frac := math.Min(math.Max(float64(done)/float64(daysInclusive(start, end)), 0), 1)
	p.Expected = math.Round(float64(g.Goal)*frac*10) / 10
	p.Ahead = math.Round((g.Progress-float64(g.Goal)*frac)*10) / 10
	return p
}

// Today is the start of today in the server's time zone.
func (s *Service) Today() time.Time { return midnight(s.now()) }
