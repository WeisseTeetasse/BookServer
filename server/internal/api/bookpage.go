package api

// The book page's own data (feat/bookpage): reading figures and related books.

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"bookserver/internal/home"
	"bookserver/internal/store"
)

func (s *Server) GetBookStats(ctx context.Context, req GetBookStatsRequestObject) (GetBookStatsResponseObject, error) {
	st, err := s.Home.BookStats(ctx, req.BookId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetBookStats404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetBookStats200JSONResponse(bookStatsOut(st)), nil
}

func bookStatsOut(st home.BookStats) BookStats {
	pos := func(n int) *int {
		if n <= 0 {
			return nil
		}
		return &n
	}
	out := BookStats{
		Status: ReadingStatus(st.Status), Progress: st.Progress, Highlights: st.Highlights,
		PageCount: pos(st.PageCount), Page: pos(st.Page), Days: pos(st.Days),
		MinutesSpent: pos(st.MinutesSpent), MinutesLeft: pos(st.MinutesLeft), DaysAtPace: pos(st.DaysAtPace),
		Listened: st.Listened,
	}
	if st.Status == "reading" && st.PageCount > 0 {
		out.PagesLeft = &st.PagesLeft // 0 left is worth showing
	}
	if st.PagesPerDay > 0 {
		v := math.Round(st.PagesPerDay*10) / 10
		out.PagesPerDay = &v
	}
	if st.Started != nil {
		d := dateOf(*st.Started)
		out.StartedAt = &d
	}
	if st.Finished != nil {
		d := dateOf(*st.Finished)
		out.FinishedAt = &d
	}
	if st.FinishForecast != nil {
		d := dateOf(*st.FinishForecast)
		out.FinishForecast = &d
	}
	if st.HardcoverSlug != "" {
		out.HardcoverUrl = strPtr("https://hardcover.app/books/" + st.HardcoverSlug)
	}
	if r := st.Review; r != nil {
		out.Review = &BookReview{Text: r.Text, Spoilers: r.Spoilers, Url: out.HardcoverUrl}
		if r.ReviewedAt != nil {
			d := dateOf(*r.ReviewedAt)
			out.Review.ReviewedAt = &d
		}
	}
	if st.Accent != "" {
		out.Accent = &st.Accent
	}
	out.LookBack = lookBackOut(st.LookBack)
	return out
}

func lookBackOut(lb *home.LookBack) *LookBack {
	if lb == nil {
		return nil
	}
	day := func(d home.LookBackDay) LookBackDay {
		return LookBackDay{Day: dayDate(d.Day), Pages: d.Pages, Minutes: d.Minutes}
	}
	out := &LookBack{Timed: lb.Timed, Days: make([]LookBackDay, len(lb.Days)), LongestDay: day(lb.Longest)}
	for i, d := range lb.Days {
		out.Days[i] = day(d)
	}
	if lb.Fastest != nil {
		f := day(*lb.Fastest)
		out.FastestDay, out.PagesPerHour = &f, &lb.PagesPerHour
	}
	if lb.RunDays > 1 {
		out.LongestRun = &LookBackRun{Days: lb.RunDays, From: dayDate(lb.RunFrom), To: dayDate(lb.RunTo)}
	}
	if v := lb.Speed; v != nil {
		out.Speed = &LookBackSpeed{PagesPer: Day, Speed: v.Speed, Usual: v.Usual, Percent: v.Percent}
		if lb.Timed {
			out.Speed.PagesPer = Hour
		}
	}
	return out
}

func (s *Server) GetBookRelated(ctx context.Context, req GetBookRelatedRequestObject) (GetBookRelatedResponseObject, error) {
	rel, err := s.Home.Related(ctx, req.BookId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetBookRelated404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	summaries := func(items []store.BookListItem) []BookSummary {
		out := make([]BookSummary, len(items))
		for i, it := range items {
			out[i] = bookSummary(it)
		}
		return out
	}
	var out BookRelated
	if rs := rel.Series; rs != nil {
		out.Series = &RelatedSeries{Id: rs.ID, Name: rs.Name, Books: summaries(rs.Books)}
		if rs.UpNextID != 0 {
			out.Series.UpNextId = &rs.UpNextID
		}
		if rs.Position > 0 {
			out.Series.Position = &rs.Position
		}
	}
	if ra := rel.Author; ra != nil {
		out.Author = &RelatedAuthor{Id: ra.ID, Name: ra.Name, BookCount: ra.BookCount, Groups: make([]RelatedGroup, len(ra.Groups))}
		for i, g := range ra.Groups {
			out.Author.Groups[i] = RelatedGroup{Name: g.Name, Books: summaries(g.Books)}
			if g.SeriesID != 0 {
				id := g.SeriesID
				out.Author.Groups[i].SeriesId = &id
			}
		}
	}
	return GetBookRelated200JSONResponse(out), nil
}
