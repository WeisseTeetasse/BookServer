package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"bookserver/internal/store"
)

// Library views (feat/library): counts, authors, series, reading state.

func (s *Server) GetLibraryCounts(ctx context.Context, req GetLibraryCountsRequestObject) (GetLibraryCountsResponseObject, error) {
	var q store.BookListQuery
	if p := req.Params; p.Q != nil {
		q.Q = *p.Q
	}
	if req.Params.AuthorId != nil {
		q.AuthorID = *req.Params.AuthorId
	}
	if req.Params.SeriesId != nil {
		q.SeriesID = *req.Params.SeriesId
	}
	p := req.Params
	bookFilterParams(&q, p.ShelfId, p.MinRating, p.Language, p.AddedWithinDays, p.HardcoverListId)
	by, total, err := s.Store.LibraryCounts(ctx, q)
	if err != nil {
		return nil, err
	}
	var out LibraryCounts
	out.Total = total
	out.Status.Want, out.Status.Reading = by["want"], by["reading"]
	out.Status.Read, out.Status.Dnf = by["read"], by["dnf"]
	return GetLibraryCounts200JSONResponse(out), nil
}

func (s *Server) ListAuthors(ctx context.Context, req ListAuthorsRequestObject) (ListAuthorsResponseObject, error) {
	gq := store.GroupQuery{Sort: "name"}
	if req.Params.Q != nil {
		gq.Q = *req.Params.Q
	}
	if req.Params.Sort != nil {
		gq.Sort = string(*req.Params.Sort)
	}
	items, err := s.Store.ListAuthors(ctx, gq)
	if err != nil {
		return nil, err
	}
	out := ListAuthors200JSONResponse{Items: make([]AuthorSummary, len(items))}
	for i, it := range items {
		out.Items[i] = authorFromStore(it)
	}
	return out, nil
}

func (s *Server) GetAuthor(ctx context.Context, req GetAuthorRequestObject) (GetAuthorResponseObject, error) {
	items, err := s.Store.ListAuthors(ctx, store.GroupQuery{ID: req.AuthorId})
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return GetAuthor404JSONResponse{NotFoundJSONResponse(errBody("author %d not found", req.AuthorId))}, nil
	}
	return GetAuthor200JSONResponse(authorFromStore(items[0])), nil
}

func (s *Server) ListSeries(ctx context.Context, req ListSeriesRequestObject) (ListSeriesResponseObject, error) {
	gq := store.GroupQuery{Sort: "name"}
	if req.Params.Q != nil {
		gq.Q = *req.Params.Q
	}
	if req.Params.Sort != nil {
		gq.Sort = string(*req.Params.Sort)
	}
	items, err := s.Store.ListSeries(ctx, gq)
	if err != nil {
		return nil, err
	}
	out := ListSeries200JSONResponse{Items: make([]SeriesSummary, len(items))}
	for i, it := range items {
		out.Items[i] = seriesFromStore(it)
	}
	return out, nil
}

func (s *Server) GetSeries(ctx context.Context, req GetSeriesRequestObject) (GetSeriesResponseObject, error) {
	items, err := s.Store.ListSeries(ctx, store.GroupQuery{ID: req.SeriesId})
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return GetSeries404JSONResponse{NotFoundJSONResponse(errBody("series %d not found", req.SeriesId))}, nil
	}
	return GetSeries200JSONResponse(seriesFromStore(items[0])), nil
}

func (s *Server) UpdateReadingState(ctx context.Context, req UpdateReadingStateRequestObject) (UpdateReadingStateResponseObject, error) {
	if req.Body == nil {
		return UpdateReadingState400JSONResponse{BadRequestJSONResponse(errBody("missing body"))}, nil
	}
	if req.Body.Progress != nil {
		return UpdateReadingState400JSONResponse{BadRequestJSONResponse(errBody(
			"reading progress comes only from the Kobo and cannot be changed here; change the status instead"))}, nil
	}
	u := store.ReadingUpdate{Rating: req.Body.Rating}
	if st := req.Body.Status; st != nil {
		if !st.Valid() {
			return UpdateReadingState400JSONResponse{BadRequestJSONResponse(errBody("unknown status %q", *st))}, nil
		}
		v := string(*st)
		u.Status = &v
	}
	err := s.Store.UpdateReadingState(ctx, req.BookId, u, time.Now().UTC())
	if errors.Is(err, sql.ErrNoRows) {
		return UpdateReadingState404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	s.Events.Publish("library", LibraryEvent{Action: LibraryEventActionUpdated, BookIds: []int64{req.BookId}})
	s.Review.CloseRated(ctx, req.BookId)
	var what []string
	if u.Status != nil {
		what = append(what, "status "+*u.Status)
	}
	if u.Rating != nil {
		what = append(what, fmt.Sprintf("rating %v", *u.Rating))
	}
	slog.Info(fmt.Sprintf("You changed the reading state of book %d: %s.", req.BookId, strings.Join(what, ", ")), "code", "LIB-001", "book", req.BookId)

	res, err := s.GetBook(ctx, GetBookRequestObject{BookId: req.BookId})
	if err != nil {
		return nil, err
	}
	b, ok := res.(GetBook200JSONResponse)
	if !ok {
		return UpdateReadingState404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	return UpdateReadingState200JSONResponse(b), nil
}

func coverRefs(cs []store.CoverItem) []CoverRef {
	out := make([]CoverRef, len(cs))
	for i, c := range cs {
		out[i] = CoverRef{BookId: c.BookID, Url: coverURL(c.BookID, c.CoverVersion), Color: nullStrPtr(c.CoverColor)}
	}
	return out
}

func authorFromStore(it store.AuthorItem) AuthorSummary {
	return AuthorSummary{
		Id: it.ID, Name: it.Name, SortName: it.SortName,
		BookCount: it.BookCount, ReadCount: it.ReadCount, Covers: coverRefs(it.Covers),
	}
}

func seriesFromStore(it store.SeriesItem) SeriesSummary {
	out := SeriesSummary{
		Id: it.ID, Name: it.Name, BookCount: it.BookCount, ReadCount: it.ReadCount,
		Covers: coverRefs(it.Covers), Authors: make([]AuthorRef, len(it.Authors)),
	}
	for i, a := range it.Authors {
		out.Authors[i] = AuthorRef{Id: a.ID, Name: a.Name}
	}
	return out
}

// DeleteBook removes a book and everything that belongs to it (see the
// importer's DeleteBook). Last links queue remote removal.
func (s *Server) DeleteBook(ctx context.Context, req DeleteBookRequestObject) (DeleteBookResponseObject, error) {
	title, _, err := s.deleteBook(ctx, req.BookId)
	if errors.Is(err, sql.ErrNoRows) {
		return DeleteBook404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	slog.Info(fmt.Sprintf("You deleted the book %q (%d).", title, req.BookId), "code", "LIB-002", "book", req.BookId)
	return DeleteBook204Response{}, nil
}

func (s *Server) DeleteBooks(ctx context.Context, req DeleteBooksRequestObject) (DeleteBooksResponseObject, error) {
	if req.Body == nil || len(req.Body.BookIds) == 0 {
		return DeleteBooks400JSONResponse{BadRequestJSONResponse(errBody("bookIds is empty"))}, nil
	}
	deleted := []int64{}
	queued := []int64{}
	seen := map[int64]bool{}
	for _, id := range req.Body.BookIds {
		if seen[id] {
			continue
		}
		seen[id] = true
		_, pending, err := s.deleteBook(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return nil, err
		}
		if pending {
			queued = append(queued, id)
		}
		deleted = append(deleted, id)
	}
	if len(deleted) > 0 {
		slog.Info(fmt.Sprintf("You deleted %d book(s).", len(deleted)), "code", "LIB-003", "books", deleted)
	}
	return DeleteBooks200JSONResponse{Deleted: deleted, HardcoverQueued: queued}, nil
}

// deleteBook returns the deleted book's title, or sql.ErrNoRows.
func (s *Server) deleteBook(ctx context.Context, id int64) (string, bool, error) {
	b, err := s.Store.RQ.GetBook(ctx, id)
	if err != nil {
		return "", false, err
	}
	pending, err := s.Importer.RemoveBook(ctx, id)
	if pending && s.Hardcover != nil {
		s.Hardcover.RemovalQueued()
	}
	return b.Title, pending, err
}

// Selections can include books on pages the browser no longer has.
func (s *Server) PreviewDeleteBooks(ctx context.Context, req PreviewDeleteBooksRequestObject) (PreviewDeleteBooksResponseObject, error) {
	var out PreviewDeleteBooks200JSONResponse
	if req.Body == nil {
		return out, nil
	}
	ids, err := json.Marshal(req.Body.BookIds)
	if err != nil {
		return nil, err
	}
	err = s.Store.R.QueryRowContext(ctx, `SELECT coalesce(max(b.hardcover_id IS NOT NULL),0),
 coalesce(max(r.status='read' OR u.status='read'),0) FROM books b
 LEFT JOIN reading_states r ON r.book_id=b.id LEFT JOIN hc_user_books u ON u.hc_book_id=b.hardcover_id
 WHERE b.id IN (SELECT value FROM json_each(?))`, string(ids)).Scan(&out.Linked, &out.Read)
	if err != nil {
		return nil, err
	}
	// Named one by one: a selection may hold books the person cannot see now.
	rows, err := s.Store.R.QueryContext(ctx, `SELECT b.id, b.title,
 (SELECT json_group_array(name) FROM (SELECT a.name FROM book_authors ba JOIN authors a ON a.id=ba.author_id
  WHERE ba.book_id=b.id ORDER BY ba.position))
 FROM books b WHERE b.id IN (SELECT value FROM json_each(?)) ORDER BY b.sort_title, b.id`, string(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type named = struct {
		Authors []string `json:"authors"`
		Id      int64    `json:"id"`
		Title   string   `json:"title"`
	}
	out.Books = []named{}
	for rows.Next() {
		var b named
		var authors string
		if err := rows.Scan(&b.Id, &b.Title, &authors); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(authors), &b.Authors); err != nil {
			return nil, err
		}
		out.Books = append(out.Books, b)
	}
	return out, rows.Err()
}
