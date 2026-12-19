package api

import (
	"context"
	"math"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"bookserver/internal/home"
	"bookserver/internal/store"
)

// ---- home widgets (feat/widget-home) ----

// summaries loads book summaries (with palettes) for ids, keyed by id.
func (s *Server) summaries(ctx context.Context, ids []int64) (map[int64]BookSummary, error) {
	out := make(map[int64]BookSummary, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	items, _, err := s.Store.ListBooks(ctx, store.BookListQuery{IDs: ids, Limit: len(ids)})
	if err != nil {
		return nil, err
	}
	list := make([]BookSummary, len(items))
	for i, it := range items {
		list[i] = bookSummary(it)
	}
	if err := s.addPalettes(ctx, list); err != nil {
		return nil, err
	}
	for _, b := range list {
		out[b.Id] = b
	}
	return out, nil
}

// summaryList keeps the order of ids and skips books that are gone.
func (s *Server) summaryList(ctx context.Context, ids []int64) ([]BookSummary, error) {
	m, err := s.summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]BookSummary, 0, len(ids))
	for _, id := range ids {
		if b, ok := m[id]; ok {
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *Server) GetCurrentReads(ctx context.Context, _ GetCurrentReadsRequestObject) (GetCurrentReadsResponseObject, error) {
	reads, err := s.Home.CurrentReads(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(reads))
	for i, r := range reads {
		ids[i] = r.BookID
	}
	books, err := s.summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := GetCurrentReads200JSONResponse{Items: make([]CurrentRead, 0, len(reads))}
	for _, r := range reads {
		b, ok := books[r.BookID]
		if !ok {
			continue
		}
		last := r.LastReadAt
		out.Items = append(out.Items, CurrentRead{
			Book: b, StartedAt: r.StartedAt, LastReadAt: &last,
			PageCount: r.PageCount, PagesLeft: r.PagesLeft, MinutesLeft: r.MinutesLeft,
		})
	}
	return out, nil
}

func (s *Server) GetRediscover(ctx context.Context, req GetRediscoverRequestObject) (GetRediscoverResponseObject, error) {
	count, offset := 1, 0
	if req.Params.Count != nil {
		count = min(max(*req.Params.Count, 1), 50)
	}
	if req.Params.Offset != nil {
		offset = max(*req.Params.Offset, 0)
	}
	ids, total, day, err := s.Home.Rediscover(ctx, count, offset)
	if err != nil {
		return nil, err
	}
	items, err := s.summaryList(ctx, ids)
	if err != nil {
		return nil, err
	}
	return GetRediscover200JSONResponse{Items: items, Total: total, Day: dateOf(day)}, nil
}

func (s *Server) GetOnThisDay(ctx context.Context, req GetOnThisDayRequestObject) (GetOnThisDayResponseObject, error) {
	years := 1
	if req.Params.YearsAgo != nil {
		years = min(max(*req.Params.YearsAgo, 1), 50)
	}
	d, err := s.Home.OnThisDay(ctx, years)
	if err != nil {
		return nil, err
	}
	all := append(append(append([]int64{}, d.Finished...), d.Started...), d.Reading...)
	books, err := s.summaries(ctx, all)
	if err != nil {
		return nil, err
	}
	pick := func(ids []int64) []BookSummary {
		out := make([]BookSummary, 0, len(ids))
		for _, id := range ids {
			if b, ok := books[id]; ok {
				out = append(out, b)
			}
		}
		return out
	}
	return GetOnThisDay200JSONResponse{
		Day: dateOf(d.Day), From: dateOf(d.From), To: dateOf(d.To),
		Finished: pick(d.Finished), Started: pick(d.Started), Reading: pick(d.Reading),
	}, nil
}

func (s *Server) GetFinishedInYear(ctx context.Context, req GetFinishedInYearRequestObject) (GetFinishedInYearResponseObject, error) {
	year := 0
	if req.Params.Year != nil {
		year = *req.Params.Year
	}
	fin, year, err := s.Home.FinishedIn(ctx, year)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(fin))
	for i, f := range fin {
		ids[i] = f.BookID
	}
	books, err := s.summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := GetFinishedInYear200JSONResponse{Year: year, Items: make([]FinishedBook, 0, len(fin))}
	for _, f := range fin {
		if b, ok := books[f.BookID]; ok {
			out.Items = append(out.Items, FinishedBook{Book: b, FinishedAt: f.At})
		}
	}
	return out, nil
}

func dateOf(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func dayDate(d string) openapi_types.Date {
	t, _ := time.Parse(time.DateOnly, d)
	return openapi_types.Date{Time: t}
}

func readingDays(ds []home.Day) []ReadingDay {
	out := make([]ReadingDay, len(ds))
	for i, d := range ds {
		out[i] = ReadingDay{Day: dayDate(d.Day), Pages: d.Pages, Minutes: d.Minutes, Books: d.Books}
	}
	return out
}

func hcGoal(g home.Goal, today time.Time) HardcoverGoal {
	p := home.PaceOf(g, today)
	return HardcoverGoal{
		Id: g.ID, Metric: g.Metric, Goal: g.Goal, Progress: g.Progress,
		StartDate: dayDate(g.StartDate), EndDate: dayDate(g.EndDate), Description: g.Description,
		State: g.State, Archived: g.Archived, CompletedAt: g.CompletedAt,
		Expected: p.Expected, Ahead: p.Ahead, DaysLeft: p.DaysLeft,
	}
}

func (s *Server) GetReadingStats(ctx context.Context, req GetReadingStatsRequestObject) (GetReadingStatsResponseObject, error) {
	days := 30
	if req.Params.Days != nil {
		days = min(max(*req.Params.Days, 7), 366)
	}
	st, err := s.Home.Stats(ctx, days)
	if err != nil {
		return nil, err
	}
	out := GetReadingStats200JSONResponse{
		Today: dateOf(st.Today), Days: readingDays(st.Days), PagesPerDay: math.Round(st.PagesPerDay*10) / 10,
		BooksPerMonth: make([]MonthCount, len(st.Months)), Year: st.Year, YearBooks: st.YearBooks,
		YearPages: st.YearPages, YearMinutes: st.YearMinutes, RatingAverage: st.RatingAverage,
		RatingCount: st.RatingCount, KoboMinutes: st.KoboMinutesAll,
		MinutesPerDay:   math.Round(st.MinutesPerDay*10) / 10,
		MinutesPerMonth: make([]MonthMinutes, len(st.MonthMinutes)),
		FinishTime:      FinishTime{Books: st.FinishTime.Books, Buckets: make([]FinishTimeBucket, len(st.FinishTime.Buckets))},
		TopAuthors:      make([]AuthorCount, len(st.TopAuthors)),
	}
	for i, m := range st.MonthMinutes {
		out.MinutesPerMonth[i] = MonthMinutes{Month: m.Month, Minutes: m.Minutes}
	}
	if ft := st.FinishTime; ft.Books > 0 {
		out.FinishTime.AverageDays, out.FinishTime.FastestDays = &ft.AverageDays, &ft.FastestDays
	}
	for i, b := range st.FinishTime.Buckets {
		out.FinishTime.Buckets[i] = FinishTimeBucket{MinDays: b.MinDays, Books: b.Books}
		if b.MaxDays > 0 {
			out.FinishTime.Buckets[i].MaxDays = &b.MaxDays
		}
	}
	for i, a := range st.TopAuthors {
		out.TopAuthors[i] = AuthorCount{Name: a.Name, Books: a.Books, Pages: a.Pages}
	}
	for i, m := range st.Months {
		out.BooksPerMonth[i] = MonthCount{Month: m.Month, Books: m.Books}
	}
	if st.Pace != nil {
		g := hcGoal(st.Pace.Goal, st.Today)
		out.Pace = &g
	}
	return out, nil
}

func (s *Server) GetReadingStreak(ctx context.Context, req GetReadingStreakRequestObject) (GetReadingStreakResponseObject, error) {
	weeks := 26
	if req.Params.Weeks != nil {
		weeks = min(max(*req.Params.Weeks, 1), 106)
	}
	st, err := s.Home.Streak(ctx, weeks)
	if err != nil {
		return nil, err
	}
	return GetReadingStreak200JSONResponse{
		From: dateOf(st.From), To: dateOf(st.To), Days: readingDays(st.Days), Current: st.Current, Longest: st.Longest,
	}, nil
}

func (s *Server) ListHardcoverGoals(ctx context.Context, _ ListHardcoverGoalsRequestObject) (ListHardcoverGoalsResponseObject, error) {
	goals, err := s.Home.Goals(ctx)
	if err != nil {
		return nil, err
	}
	today := s.Home.Today()
	out := ListHardcoverGoals200JSONResponse{Items: make([]HardcoverGoal, len(goals))}
	for i, g := range goals {
		out.Items[i] = hcGoal(g, today)
	}
	return out, nil
}
