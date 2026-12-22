package reader

import (
	"context"
	"net/http"

	"bookserver/internal/readertype"
)

// fileCache keeps the last books read open.
type fileCache struct{}

// Start runs in the background until ctx ends: it closes books nobody reads
// any more, and those replaced or deleted.
func (s *Service) Start(ctx context.Context) {}

// ServeFile sends one file of a book's KEPUB, found by its path in it. sha is
// the KEPUB's checksum, so an address never changes what it shows. It returns
// an error only when it has written nothing.
func (s *Service) ServeFile(w http.ResponseWriter, r *http.Request, bookID int64, sha, path string) error {
	return readertype.ErrNotBuilt
}
