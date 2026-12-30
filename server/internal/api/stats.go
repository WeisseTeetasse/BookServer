package api

import (
	"context"
	"database/sql"
	"errors"

	"bookserver/internal/home"
)

// ---- stats pages (feat/stats) ----

// statsCovers gives library books the library's own cover; the others keep
// Hardcover's.
func (s *Server) statsCovers(ctx context.Context, books []*home.Read) error {
	var ids []int64
	for _, b := range books {
		if b.BookID != 0 {
			ids = append(ids, b.BookID)
		}
	}
	lib, err := s.summaries(ctx, ids)
	if err != nil {
		return err
	}
	for _, b := range books {
		l, ok := lib[b.BookID]
		if !ok || l.CoverUrl == nil {
			continue
		}
		b.CoverURL = *l.CoverUrl
		if l.CoverColor != nil {
			b.CoverColor = *l.CoverColor
		}
	}
	return nil
}

func badPeriod(err error) (BadRequestJSONResponse, bool) {
	if errors.Is(err, home.ErrBadPeriod) {
		return BadRequestJSONResponse(errBody("%v", err)), true
	}
	return BadRequestJSONResponse{}, false
}

func (s *Server) GetStatsMonth(ctx context.Context, req GetStatsMonthRequestObject) (GetStatsMonthResponseObject, error) {
	month := ""
	if req.Params.Month != nil {
		month = *req.Params.Month
	}
	st, err := s.Home.StatsMonth(ctx, month)
	if bad, ok := badPeriod(err); ok {
		return GetStatsMonth400JSONResponse{bad}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.statsCovers(ctx, st.Books); err != nil {
		return nil, err
	}
	return GetStatsMonth200JSONResponse(convert[StatsMonth](st)), nil
}

func (s *Server) GetStatsYear(ctx context.Context, req GetStatsYearRequestObject) (GetStatsYearResponseObject, error) {
	st, err := s.Home.StatsYear(ctx, req.Params.Year)
	if bad, ok := badPeriod(err); ok {
		return GetStatsYear400JSONResponse{bad}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.statsCovers(ctx, st.Books); err != nil {
		return nil, err
	}
	return GetStatsYear200JSONResponse(convert[StatsYear](st)), nil
}

func (s *Server) GetStatsYears(ctx context.Context, _ GetStatsYearsRequestObject) (GetStatsYearsResponseObject, error) {
	st, err := s.Home.StatsYears(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.statsCovers(ctx, st.Books); err != nil {
		return nil, err
	}
	return GetStatsYears200JSONResponse(convert[StatsYears](st)), nil
}

func (s *Server) GetStatsHabits(ctx context.Context, req GetStatsHabitsRequestObject) (GetStatsHabitsResponseObject, error) {
	st, err := s.Home.StatsHabits(ctx, req.Params.Year)
	if bad, ok := badPeriod(err); ok {
		return GetStatsHabits400JSONResponse{bad}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.statsCovers(ctx, st.Books); err != nil {
		return nil, err
	}
	return GetStatsHabits200JSONResponse(convert[StatsHabits](st)), nil
}

func (s *Server) GetStatsBooks(ctx context.Context, req GetStatsBooksRequestObject) (GetStatsBooksResponseObject, error) {
	st, err := s.Home.StatsBooks(ctx, req.Params.Year)
	if bad, ok := badPeriod(err); ok {
		return GetStatsBooks400JSONResponse{bad}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.statsCovers(ctx, st.Books); err != nil {
		return nil, err
	}
	return GetStatsBooks200JSONResponse(convert[StatsBooks](st)), nil
}

func (s *Server) GetStatsTaste(ctx context.Context, req GetStatsTasteRequestObject) (GetStatsTasteResponseObject, error) {
	st, err := s.Home.StatsTaste(ctx, req.Params.Year)
	if bad, ok := badPeriod(err); ok {
		return GetStatsTaste400JSONResponse{bad}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.statsCovers(ctx, st.Books); err != nil {
		return nil, err
	}
	return GetStatsTaste200JSONResponse(convert[StatsTaste](st)), nil
}

func (s *Server) GetStatsGoal(ctx context.Context, req GetStatsGoalRequestObject) (GetStatsGoalResponseObject, error) {
	st, err := s.Home.StatsGoal(ctx, req.Params.Year)
	if bad, ok := badPeriod(err); ok {
		return GetStatsGoal400JSONResponse{bad}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.statsCovers(ctx, st.Books); err != nil {
		return nil, err
	}
	return GetStatsGoal200JSONResponse(convert[StatsGoal](st)), nil
}

func (s *Server) SetListened(ctx context.Context, req SetListenedRequestObject) (SetListenedResponseObject, error) {
	var book, hc int64
	if req.Body.BookId != nil {
		book = *req.Body.BookId
	}
	if req.Body.HardcoverBookId != nil {
		hc = *req.Body.HardcoverBookId
	}
	if (book == 0) == (hc == 0) {
		return SetListened400JSONResponse{BadRequestJSONResponse(errBody("give either bookId or hardcoverBookId"))}, nil
	}
	err := s.Home.SetListened(ctx, book, hc, req.Body.Listened)
	if errors.Is(err, sql.ErrNoRows) {
		return SetListened404JSONResponse{NotFoundJSONResponse(errBody("no such book"))}, nil
	}
	if err != nil {
		return nil, err
	}
	if book != 0 {
		s.notifyReading(book)
	} else {
		s.Events.Publish("hardcover", HardcoverEvent{What: HardcoverEventWhatUserBooks})
	}
	return SetListened204Response{}, nil
}
