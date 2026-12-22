package api

// Stars and review of a finished book (the answer to a reading.rate item).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"bookserver/internal/hardcover"
)

func ownReviewOut(id int64, o hardcover.OwnReview) OwnReview {
	out := OwnReview{BookId: id, Status: ReadingStatus(o.Status), Rating: o.Rating, Text: o.Text, Spoilers: o.Spoilers,
		State: o.State, Linked: o.Linked, HardcoverText: o.HardcoverText, HardcoverSpoilers: o.HardcoverSpoilers}
	if o.Slug != "" {
		out.HardcoverUrl = strPtr("https://hardcover.app/books/" + o.Slug)
	}
	return out
}

func (s *Server) GetOwnReview(ctx context.Context, req GetOwnReviewRequestObject) (GetOwnReviewResponseObject, error) {
	o, err := s.Hardcover.OwnReview(ctx, req.BookId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetOwnReview404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetOwnReview200JSONResponse(ownReviewOut(req.BookId, o)), nil
}

func (s *Server) SaveOwnReview(ctx context.Context, req SaveOwnReviewRequestObject) (SaveOwnReviewResponseObject, error) {
	if req.Body == nil {
		return SaveOwnReview400JSONResponse{BadRequestJSONResponse(errBody("missing body"))}, nil
	}
	in := hardcover.ReviewInput{Rating: req.Body.Rating, HardcoverText: req.Body.HardcoverText, HardcoverSpoilers: req.Body.HardcoverSpoilers}
	if req.Body.Text != nil {
		in.Text = *req.Body.Text
	}
	if req.Body.Spoilers != nil {
		in.Spoilers = *req.Body.Spoilers
	}
	err := s.Hardcover.SaveOwnReview(ctx, req.BookId, in)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return SaveOwnReview404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	case errors.Is(err, hardcover.ErrNotRead), errors.Is(err, hardcover.ErrBadRating), errors.Is(err, hardcover.ErrTooLong):
		return SaveOwnReview400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
	case err != nil:
		return nil, err
	}
	slog.Info(fmt.Sprintf("You rated book %d with %v stars.", req.BookId, in.Rating), "code", "REV-121", "book", req.BookId, "review", in.Text != "")
	o, err := s.Hardcover.OwnReview(ctx, req.BookId)
	if err != nil {
		return nil, err
	}
	return SaveOwnReview200JSONResponse(ownReviewOut(req.BookId, o)), nil
}
