package api

import (
	"context"
	"errors"

	"bookserver/internal/hardcover"
)

// ---- "Hardcover list" home widget (feat/hc-list-widget) ----

func homeListSource(x hardcover.ListSource) HomeListSource {
	out := HomeListSource{
		Key: x.Key, Kind: HomeListSourceKind(x.Kind), Name: x.Name, BooksCount: x.BooksCount,
		Ranked: x.Ranked, Own: x.Own, Url: strPtr(x.URL),
	}
	if x.ListID != 0 {
		id := x.ListID
		out.ListId = &id
	}
	return out
}

func (s *Server) ListHomeListSources(ctx context.Context, _ ListHomeListSourcesRequestObject) (ListHomeListSourcesResponseObject, error) {
	srcs, auto, err := s.Hardcover.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	out := ListHomeListSources200JSONResponse{Automatic: auto, Connected: s.Hardcover.Connected(ctx), Items: make([]HomeListSource, len(srcs))}
	for i, x := range srcs {
		out.Items[i] = homeListSource(x)
	}
	return out, nil
}

func (s *Server) GetHomeList(ctx context.Context, req GetHomeListRequestObject) (GetHomeListResponseObject, error) {
	key, limit := "", 60
	if req.Params.Source != nil {
		key = *req.Params.Source
	}
	if req.Params.Limit != nil {
		limit = min(max(*req.Params.Limit, 1), 200)
	}
	src, books, total, err := s.Hardcover.ListSourceBooks(ctx, key, 0)
	if errors.Is(err, hardcover.ErrUnknownSource) {
		return GetHomeList404JSONResponse{NotFoundJSONResponse(errBody("no Hardcover list %q", key))}, nil
	}
	if err != nil {
		return nil, err
	}
	owned := 0 // of all its books, not only those returned
	for _, b := range books {
		if len(b.Book.LibraryBookIDs) > 0 {
			owned++
		}
	}
	if len(books) > limit {
		books = books[:limit]
	}
	var ids []int64
	for _, b := range books {
		if len(b.Book.LibraryBookIDs) > 0 {
			ids = append(ids, b.Book.LibraryBookIDs[0])
		}
	}
	lib, err := s.summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := GetHomeList200JSONResponse{Source: homeListSource(src), Total: total, Owned: owned, Books: make([]HomeListBook, len(books))}
	for i, b := range books {
		hb := HomeListBook{
			Position: b.Position, HardcoverBookId: b.Book.ID, Title: b.Book.Title,
			Authors: b.Book.Authors, ImageUrl: strPtr(b.Book.ImageURL),
		}
		if hb.Authors == nil {
			hb.Authors = []string{}
		}
		if len(b.Book.LibraryBookIDs) > 0 {
			if lb, ok := lib[b.Book.LibraryBookIDs[0]]; ok {
				hb.LibraryBook = &lb
			}
		}
		out.Books[i] = hb
	}
	return out, nil
}
