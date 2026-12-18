package api

import (
	"context"
	"database/sql"
	"errors"

	"bookserver/internal/hardcover"
)

// Duplicate Hardcover records (internal/hardcover/duplicates.go): listed in
// Settings > Activity, with "Check again" after the owner merged them.

func (s *Server) ListHardcoverDuplicates(ctx context.Context, _ ListHardcoverDuplicatesRequestObject) (ListHardcoverDuplicatesResponseObject, error) {
	ds, err := s.Hardcover.Duplicates(ctx)
	if err != nil {
		return nil, err
	}
	out := ListHardcoverDuplicates200JSONResponse{Items: make([]HardcoverDuplicate, len(ds))}
	for i, d := range ds {
		out.Items[i] = HardcoverDuplicate{BookId: d.BookID, Title: d.Title, Linked: hcBook(d.Linked), Shelved: hcBook(d.Shelved)}
	}
	return out, nil
}

func (s *Server) CheckHardcoverDuplicate(ctx context.Context, req CheckHardcoverDuplicateRequestObject) (CheckHardcoverDuplicateResponseObject, error) {
	j, err := s.Hardcover.EnqueueRecheck(ctx, req.BookId)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return CheckHardcoverDuplicate404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	case errors.Is(err, hardcover.ErrNoToken):
		return CheckHardcoverDuplicate409JSONResponse{hcNotConfigured()}, nil
	case err != nil:
		return nil, err
	}
	return CheckHardcoverDuplicate202JSONResponse(JobFromDB(j)), nil
}
