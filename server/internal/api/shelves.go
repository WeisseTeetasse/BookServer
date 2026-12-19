package api

import (
	"context"
	"errors"
	"time"

	"bookserver/internal/store"
)

// Shelves (feat/shelves): manual and smart shelves. The rules live in
// internal/store (shelves.go); this file only translates.

func (s *Server) NotifyShelves(action string, ids ...int64) {
	if ids == nil {
		ids = []int64{}
	}
	s.Events.Publish("shelves", ShelfEvent{Action: ShelfEventAction(action), ShelfIds: ids})
}

func (s *Server) ListShelves(ctx context.Context, _ ListShelvesRequestObject) (ListShelvesResponseObject, error) {
	out, err := s.shelfList(ctx)
	if err != nil {
		return nil, err
	}
	return ListShelves200JSONResponse(out), nil
}

func (s *Server) shelfList(ctx context.Context) (ShelfList, error) {
	shelves, err := s.Store.ListShelves(ctx)
	if err != nil {
		return ShelfList{}, err
	}
	statuses, err := s.Store.StatusShelves(ctx)
	if err != nil {
		return ShelfList{}, err
	}
	out := ShelfList{Items: make([]Shelf, len(shelves)), Statuses: make([]StatusShelf, len(statuses))}
	for i, sh := range shelves {
		out.Items[i] = shelfFromStore(sh)
	}
	for i, st := range statuses {
		out.Statuses[i] = StatusShelf{Status: ReadingStatus(st.Status), BookCount: st.BookCount, Covers: coverRefs(st.Covers)}
	}
	return out, nil
}

func (s *Server) CreateShelf(ctx context.Context, req CreateShelfRequestObject) (CreateShelfResponseObject, error) {
	b := req.Body
	if b == nil {
		return CreateShelf400JSONResponse{BadRequestJSONResponse(errBody("missing body"))}, nil
	}
	in := store.ShelfInput{Name: b.Name, Filter: filterToStore(b.Filter)}
	if b.Description != nil {
		in.Description = *b.Description
	}
	if b.Kind != nil {
		in.Kind = string(*b.Kind)
	}
	if b.Sort != nil {
		in.Sort = string(*b.Sort)
	}
	if b.Order != nil {
		d := *b.Order == "desc"
		in.Desc = &d
	}
	if b.BookIds != nil {
		in.BookIDs = *b.BookIds
	}
	id, err := s.Store.CreateShelf(ctx, in, time.Now().UTC())
	if msg, ok := invalidMsg(err); ok {
		return CreateShelf400JSONResponse{BadRequestJSONResponse(errBody("%s", msg))}, nil
	}
	if err != nil {
		return nil, err
	}
	s.NotifyShelves("created", id)
	sh, err := s.Store.GetShelf(ctx, id)
	if err != nil {
		return nil, err
	}
	return CreateShelf201JSONResponse(shelfFromStore(sh)), nil
}

func (s *Server) OrderShelves(ctx context.Context, req OrderShelvesRequestObject) (OrderShelvesResponseObject, error) {
	var ids []int64
	if req.Body != nil {
		ids = req.Body.ShelfIds
	}
	if err := s.Store.OrderShelves(ctx, ids); err != nil {
		return nil, err
	}
	s.NotifyShelves("order", ids...)
	out, err := s.shelfList(ctx)
	if err != nil {
		return nil, err
	}
	return OrderShelves200JSONResponse(out), nil
}

func (s *Server) GetShelf(ctx context.Context, req GetShelfRequestObject) (GetShelfResponseObject, error) {
	sh, err := s.Store.GetShelf(ctx, req.ShelfId)
	if errors.Is(err, store.ErrShelfNotFound) {
		return GetShelf404JSONResponse{NotFoundJSONResponse(errBody("shelf %d not found", req.ShelfId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetShelf200JSONResponse(shelfFromStore(sh)), nil
}

func (s *Server) UpdateShelf(ctx context.Context, req UpdateShelfRequestObject) (UpdateShelfResponseObject, error) {
	b := req.Body
	if b == nil {
		return UpdateShelf400JSONResponse{BadRequestJSONResponse(errBody("missing body"))}, nil
	}
	p := store.ShelfPatch{Name: b.Name, Description: b.Description, Filter: filterToStore(b.Filter)}
	if b.Sort != nil {
		v := string(*b.Sort)
		p.Sort = &v
	}
	if b.Order != nil {
		d := *b.Order == "desc"
		p.Desc = &d
	}
	err := s.Store.UpdateShelf(ctx, req.ShelfId, p, time.Now().UTC())
	if errors.Is(err, store.ErrShelfNotFound) {
		return UpdateShelf404JSONResponse{NotFoundJSONResponse(errBody("shelf %d not found", req.ShelfId))}, nil
	}
	if msg, ok := invalidMsg(err); ok {
		return UpdateShelf400JSONResponse{BadRequestJSONResponse(errBody("%s", msg))}, nil
	}
	if err != nil {
		return nil, err
	}
	s.NotifyShelves("updated", req.ShelfId)
	sh, err := s.Store.GetShelf(ctx, req.ShelfId)
	if err != nil {
		return nil, err
	}
	return UpdateShelf200JSONResponse(shelfFromStore(sh)), nil
}

func (s *Server) DeleteShelf(ctx context.Context, req DeleteShelfRequestObject) (DeleteShelfResponseObject, error) {
	err := s.Store.DeleteShelf(ctx, req.ShelfId)
	if errors.Is(err, store.ErrShelfNotFound) {
		return DeleteShelf404JSONResponse{NotFoundJSONResponse(errBody("shelf %d not found", req.ShelfId))}, nil
	}
	if err != nil {
		return nil, err
	}
	s.NotifyShelves("deleted", req.ShelfId)
	return DeleteShelf204Response{}, nil
}

// changeShelfBooks is shared by add, remove and move. It returns the shelf
// after the change, or a 400/404 message.
func (s *Server) changeShelfBooks(ctx context.Context, id int64, op store.ShelfBooksOp, b *ShelfBooksChange) (*Shelf, int, string, error) {
	if b == nil {
		return nil, 400, "missing body", nil
	}
	var before int64
	if b.Before != nil {
		before = *b.Before
	}
	_, err := s.Store.ChangeShelfBooks(ctx, id, op, b.BookIds, before, time.Now().UTC())
	if errors.Is(err, store.ErrShelfNotFound) {
		return nil, 404, "shelf not found", nil
	}
	if msg, ok := invalidMsg(err); ok {
		return nil, 400, msg, nil
	}
	if err != nil {
		return nil, 0, "", err
	}
	s.NotifyShelves("books", id)
	sh, err := s.Store.GetShelf(ctx, id)
	if err != nil {
		return nil, 0, "", err
	}
	out := shelfFromStore(sh)
	return &out, 200, "", nil
}

func (s *Server) AddShelfBooks(ctx context.Context, req AddShelfBooksRequestObject) (AddShelfBooksResponseObject, error) {
	sh, code, msg, err := s.changeShelfBooks(ctx, req.ShelfId, store.ShelfAdd, req.Body)
	switch {
	case err != nil:
		return nil, err
	case code == 404:
		return AddShelfBooks404JSONResponse{NotFoundJSONResponse(errBody("%s", msg))}, nil
	case code == 400:
		return AddShelfBooks400JSONResponse{BadRequestJSONResponse(errBody("%s", msg))}, nil
	}
	return AddShelfBooks200JSONResponse(*sh), nil
}

func (s *Server) RemoveShelfBooks(ctx context.Context, req RemoveShelfBooksRequestObject) (RemoveShelfBooksResponseObject, error) {
	sh, code, msg, err := s.changeShelfBooks(ctx, req.ShelfId, store.ShelfRemove, req.Body)
	switch {
	case err != nil:
		return nil, err
	case code == 404:
		return RemoveShelfBooks404JSONResponse{NotFoundJSONResponse(errBody("%s", msg))}, nil
	case code == 400:
		return RemoveShelfBooks400JSONResponse{BadRequestJSONResponse(errBody("%s", msg))}, nil
	}
	return RemoveShelfBooks200JSONResponse(*sh), nil
}

func (s *Server) MoveShelfBooks(ctx context.Context, req MoveShelfBooksRequestObject) (MoveShelfBooksResponseObject, error) {
	sh, code, msg, err := s.changeShelfBooks(ctx, req.ShelfId, store.ShelfMove, req.Body)
	switch {
	case err != nil:
		return nil, err
	case code == 404:
		return MoveShelfBooks404JSONResponse{NotFoundJSONResponse(errBody("%s", msg))}, nil
	case code == 400:
		return MoveShelfBooks400JSONResponse{BadRequestJSONResponse(errBody("%s", msg))}, nil
	}
	return MoveShelfBooks200JSONResponse(*sh), nil
}

func (s *Server) GetBookShelves(ctx context.Context, req GetBookShelvesRequestObject) (GetBookShelvesResponseObject, error) {
	if _, err := s.Store.RQ.GetBook(ctx, req.BookId); err != nil {
		return GetBookShelves404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	refs, err := s.Store.BookShelves(ctx, req.BookId)
	if err != nil {
		return nil, err
	}
	out := GetBookShelves200JSONResponse{Items: make([]ShelfRef, len(refs))}
	for i, r := range refs {
		out.Items[i] = ShelfRef{Id: r.ID, Name: r.Name, Kind: ShelfKind(r.Kind)}
	}
	return out, nil
}

func invalidMsg(err error) (string, bool) {
	var inv store.InvalidError
	if errors.As(err, &inv) {
		return string(inv), true
	}
	return "", false
}

func shelfFromStore(sh store.Shelf) Shelf {
	out := Shelf{
		Id: sh.ID, Name: sh.Name, Kind: ShelfKind(sh.Kind), Sort: ShelfSort(sh.Sort), Order: "asc",
		BookCount: sh.BookCount, ReadCount: sh.ReadCount, Covers: coverRefs(sh.Covers),
		CreatedAt: sh.CreatedAt, UpdatedAt: sh.UpdatedAt,
	}
	if sh.Desc {
		out.Order = "desc"
	}
	if sh.Description != "" {
		d := sh.Description
		out.Description = &d
	}
	if sh.Filter != nil {
		out.Filter = filterFromStore(*sh.Filter)
	}
	return out
}

func filterToStore(f *ShelfFilter) *store.ShelfFilter {
	if f == nil {
		return nil
	}
	out := &store.ShelfFilter{}
	if f.Q != nil {
		out.Q = *f.Q
	}
	if f.Status != nil {
		out.Status = string(*f.Status)
	}
	if f.AuthorId != nil {
		out.AuthorID = *f.AuthorId
	}
	if f.SeriesId != nil {
		out.SeriesID = *f.SeriesId
	}
	if f.ShelfId != nil {
		out.ShelfID = *f.ShelfId
	}
	if f.MinRating != nil {
		out.MinRating = *f.MinRating
	}
	if f.Language != nil {
		out.Language = *f.Language
	}
	if f.AddedWithinDays != nil {
		out.AddedWithinDays = *f.AddedWithinDays
	}
	if f.HardcoverListId != nil {
		out.HardcoverListID = *f.HardcoverListId
	}
	return out
}

func filterFromStore(f store.ShelfFilter) *ShelfFilter {
	out := &ShelfFilter{}
	if f.Q != "" {
		out.Q = &f.Q
	}
	if f.Status != "" {
		st := ReadingStatus(f.Status)
		out.Status = &st
	}
	if f.AuthorID != 0 {
		out.AuthorId = &f.AuthorID
	}
	if f.SeriesID != 0 {
		out.SeriesId = &f.SeriesID
	}
	if f.ShelfID != 0 {
		out.ShelfId = &f.ShelfID
	}
	if f.MinRating != 0 {
		out.MinRating = &f.MinRating
	}
	if f.Language != "" {
		out.Language = &f.Language
	}
	if f.AddedWithinDays != 0 {
		out.AddedWithinDays = &f.AddedWithinDays
	}
	if f.HardcoverListID != 0 {
		out.HardcoverListId = &f.HardcoverListID
	}
	return out
}

// bookFilterParams copies the shared library filters onto a store query
// (listBooks and getLibraryCounts take the same ones).
func bookFilterParams(q *store.BookListQuery, shelfID *int64, minRating *float64, language *string, addedWithinDays *int, hardcoverListID *int64) {
	if shelfID != nil {
		q.ShelfID = *shelfID
	}
	if minRating != nil {
		q.MinRating = *minRating
	}
	if language != nil {
		q.Language = *language
	}
	if addedWithinDays != nil {
		q.AddedWithinDays = *addedWithinDays
	}
	if hardcoverListID != nil {
		q.HardcoverListID = *hardcoverListID
	}
}

func (s *Server) ListLanguages(ctx context.Context, _ ListLanguagesRequestObject) (ListLanguagesResponseObject, error) {
	langs, err := s.Store.Languages(ctx)
	if err != nil {
		return nil, err
	}
	out := ListLanguages200JSONResponse{}
	for _, l := range langs {
		out.Items = append(out.Items, struct {
			BookCount int    `json:"bookCount"`
			Language  string `json:"language"`
		}{l.BookCount, l.Language})
	}
	if out.Items == nil {
		out.Items = make([]struct {
			BookCount int    `json:"bookCount"`
			Language  string `json:"language"`
		}, 0)
	}
	return out, nil
}
