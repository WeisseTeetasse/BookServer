package api

// Where to read on, between the web reader and the Kobos (feat/reader).

import (
	"context"

	"bookserver/internal/reader"
)

// NotifyPlace publishes that a book's place changed.
func (s *Server) NotifyPlace(bookID int64) { s.Events.Publish("place", PlaceEvent{BookId: bookID}) }

func (s *Server) GetReaderPlace(ctx context.Context, req GetReaderPlaceRequestObject) (GetReaderPlaceResponseObject, error) {
	p, err := s.Reader.Where(ctx, req.BookId)
	if err != nil {
		return nil, err
	}
	return GetReaderPlace200JSONResponse(placesOut(p)), nil
}

func (s *Server) ReportReaderPlace(ctx context.Context, req ReportReaderPlaceRequestObject) (ReportReaderPlaceResponseObject, error) {
	b := req.Body
	p, err := s.Reader.Record(ctx, req.BookId, reader.Report{
		Session: b.Session, At: b.At, File: b.File, Span: b.Span, Page: b.Page, Pages: b.Pages,
		Seconds: b.Seconds, Lookup: b.Lookup, LookupSeconds: b.LookupSeconds, Finished: b.Finished,
	})
	if err != nil {
		return nil, err
	}
	return ReportReaderPlace200JSONResponse(placesOut(p)), nil
}

func (s *Server) ChooseReaderPlace(ctx context.Context, req ChooseReaderPlaceRequestObject) (ChooseReaderPlaceResponseObject, error) {
	if !req.Body.Keep.Valid() {
		return ChooseReaderPlace400JSONResponse{BadRequestJSONResponse(errBody("keep must be place or otherPlace"))}, nil
	}
	p, err := s.Reader.Choose(ctx, req.BookId, req.Body.Keep == OtherPlace, req.Body.OtherAt)
	if err != nil {
		return nil, err
	}
	return ChooseReaderPlace200JSONResponse(placesOut(p)), nil
}

func placesOut(p reader.Places) ReaderPlaces {
	return ReaderPlaces{Place: placeOut(p.Place), OtherPlace: placeOut(p.Other), LookupMinutes: p.LookupMinutes}
}

func placeOut(p *reader.Place) *ReaderPlace {
	if p == nil {
		return nil
	}
	return &ReaderPlace{File: p.File, Span: p.Span, Share: p.Share, Percent: p.Percent, At: p.At, From: ReadingSource(p.From)}
}
