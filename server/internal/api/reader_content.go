package api

// The web reader's book: chapters, files and search hits (feat/reader).

import (
	"context"
	"net/http"
	"strconv"

	"bookserver/internal/reader"
)

func (s *Server) GetReaderBook(ctx context.Context, req GetReaderBookRequestObject) (GetReaderBookResponseObject, error) {
	b, err := s.Reader.Book(ctx, req.BookId)
	if err != nil {
		return nil, err
	}
	return GetReaderBook200JSONResponse(bookOut(b)), nil
}

func bookOut(b *reader.Book) ReaderBook {
	out := ReaderBook{Title: b.Title, Sha: b.SHA,
		Chapters: make([]ReaderChapter, len(b.Chapters)), Contents: make([]ReaderContentsEntry, len(b.Contents))}
	for i, c := range b.Chapters {
		out.Chapters[i] = ReaderChapter{File: c.File, MediaType: c.MediaType, Size: c.Size, Start: c.Start, Share: c.Share}
	}
	for i, e := range b.Contents {
		out.Contents[i] = ReaderContentsEntry{Title: e.Title, Depth: e.Depth, File: strPtr(e.File), Id: strPtr(e.ID)}
	}
	return out
}

func (s *Server) FindInBook(ctx context.Context, req FindInBookRequestObject) (FindInBookResponseObject, error) {
	match := 0
	if req.Params.Match != nil {
		match = *req.Params.Match
	}
	r, err := s.Reader.Find(ctx, req.BookId, req.Params.Q, req.Params.File, match)
	if err != nil {
		return nil, err
	}
	return FindInBook200JSONResponse(rangeOut(r)), nil
}

// readerFile serves GET /api/reader/{bookId}/files/{sha}/{path...}.
func (s *Server) readerFile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("bookId"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("bad book id"))
		return
	}
	if err := s.Reader.ServeFile(w, r, id, r.PathValue("sha"), r.PathValue("path")); err != nil {
		s.answerError(w, r, err)
	}
}
