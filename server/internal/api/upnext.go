package api

import (
	"context"
	"database/sql"
	"errors"

	"bookserver/internal/hardcover"
)

// The Up next button of a book (internal/hardcover/upnextadd.go).

func upNextOut(st hardcover.UpNextState) BookUpNext {
	out := BookUpNext{On: st.On, Available: st.Available}
	if st.Waiting != "" {
		out.Waiting = &st.Waiting
	}
	return out
}

func (s *Server) GetBookUpNext(ctx context.Context, req GetBookUpNextRequestObject) (GetBookUpNextResponseObject, error) {
	st, err := s.Hardcover.UpNext(ctx, req.BookId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetBookUpNext404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetBookUpNext200JSONResponse(upNextOut(st)), nil
}

func (s *Server) AddBookToUpNext(ctx context.Context, req AddBookToUpNextRequestObject) (AddBookToUpNextResponseObject, error) {
	st, err := s.Hardcover.SetUpNext(ctx, req.BookId, true)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return AddBookToUpNext404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	case errors.Is(err, hardcover.ErrNoToken):
		return AddBookToUpNext409JSONResponse(errBody("no Hardcover token is set")), nil
	case errors.Is(err, hardcover.ErrNoUpNextList), errors.Is(err, hardcover.ErrBeingRead):
		return AddBookToUpNext409JSONResponse(errBody("%s", err.Error())), nil
	case err != nil:
		return nil, err
	}
	return AddBookToUpNext200JSONResponse(upNextOut(st)), nil
}

func (s *Server) TakeBookOffUpNext(ctx context.Context, req TakeBookOffUpNextRequestObject) (TakeBookOffUpNextResponseObject, error) {
	st, err := s.Hardcover.SetUpNext(ctx, req.BookId, false)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return TakeBookOffUpNext404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	case errors.Is(err, hardcover.ErrNoToken):
		return TakeBookOffUpNext409JSONResponse{hcNotConfigured()}, nil
	case err != nil:
		return nil, err
	}
	return TakeBookOffUpNext200JSONResponse(upNextOut(st)), nil
}
