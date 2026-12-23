package api

import (
	"context"
	"errors"

	"bookserver/internal/importer"
)

// ---- import ----

func (s *Server) UploadBooks(ctx context.Context, req UploadBooksRequestObject) (UploadBooksResponseObject, error) {
	if req.Body == nil {
		return UploadBooks400JSONResponse{BadRequestJSONResponse(errBody("send the files as multipart/form-data"))}, nil
	}
	dup := importer.DuplicatesReview
	if req.Params.Duplicates != nil {
		dup = string(*req.Params.Duplicates)
	}
	p, err := s.Importer.Stage(ctx, req.Body, dup)
	if errors.Is(err, importer.ErrNoFiles) {
		return UploadBooks400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
	}
	if err != nil {
		return nil, err
	}
	j, err := s.Jobs.Enqueue(ctx, importer.KindImport, importer.JobTitle(p), p.JobParams())
	if err != nil {
		s.Importer.Unstage(p)
		return nil, err
	}
	return UploadBooks202JSONResponse(JobFromDB(j)), nil
}

// NotifyLibrary publishes a `library` event. Feature packages get it as a
// callback, so they need not know the API types.
// The action "reading" is an update of nothing but the reading state.
func (s *Server) NotifyLibrary(action string, ids []int64) {
	if action == "reading" {
		s.notifyReading(ids...)
		return
	}
	s.Events.Publish("library", LibraryEvent{Action: LibraryEventAction(action), BookIds: ids})
}

func (s *Server) notifyReading(ids ...int64) {
	only := true
	s.Events.Publish("library", LibraryEvent{Action: LibraryEventActionUpdated, BookIds: ids, Reading: &only})
}
