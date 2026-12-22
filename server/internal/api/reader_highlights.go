package api

// Highlights shown and made in the web reader (feat/reader).

import (
	"context"

	"bookserver/internal/highlights"
	"bookserver/internal/readertype"
)

func (s *Server) ListReaderHighlights(ctx context.Context, req ListReaderHighlightsRequestObject) (ListReaderHighlightsResponseObject, error) {
	hs, err := s.Highlights.ReaderList(ctx, req.BookId)
	if err != nil {
		return nil, err
	}
	out := ListReaderHighlights200JSONResponse{Items: make([]ReaderHighlight, len(hs))}
	for i, h := range hs {
		out.Items[i] = readerHighlightOut(h)
	}
	return out, nil
}

func (s *Server) CreateReaderHighlight(ctx context.Context, req CreateReaderHighlightRequestObject) (CreateReaderHighlightResponseObject, error) {
	b := req.Body
	h, err := s.Highlights.CreateWeb(ctx, req.BookId, highlights.NewWebHighlight{
		ID: b.Id.String(), Range: rangeIn(b.Range), Text: b.Text, Note: b.Note,
	})
	if err != nil {
		return nil, err
	}
	s.NotifyHighlights([]int64{req.BookId})
	return CreateReaderHighlight200JSONResponse(readerHighlightOut(h)), nil
}

func (s *Server) UpdateReaderHighlight(ctx context.Context, req UpdateReaderHighlightRequestObject) (UpdateReaderHighlightResponseObject, error) {
	h, err := s.Highlights.SetWebNote(ctx, req.BookId, req.HighlightId, req.Body.Note)
	if err != nil {
		return nil, err
	}
	s.NotifyHighlights([]int64{req.BookId})
	return UpdateReaderHighlight200JSONResponse(readerHighlightOut(h)), nil
}

func readerHighlightOut(h highlights.ReaderHighlight) ReaderHighlight {
	out := ReaderHighlight{Id: h.ID, Kind: HighlightKind(h.Kind), Source: ReadingSource(h.Source), Text: h.Text,
		Note: h.Note, ChapterTitle: h.ChapterTitle, Position: h.Position, CreatedAt: h.CreatedAt}
	if h.Range != nil {
		r := rangeOut(*h.Range)
		out.Range = &r
	}
	return out
}

func rangeOut(r readertype.Range) ReaderRange {
	return ReaderRange{File: r.File,
		Start: ReaderSpot{Span: r.Start.Span, Char: r.Start.Char}, End: ReaderSpot{Span: r.End.Span, Char: r.End.Char}}
}

func rangeIn(r ReaderRange) readertype.Range {
	return readertype.Range{File: r.File,
		Start: readertype.Spot{Span: r.Start.Span, Char: r.Start.Char}, End: readertype.Spot{Span: r.End.Span, Char: r.End.Char}}
}
