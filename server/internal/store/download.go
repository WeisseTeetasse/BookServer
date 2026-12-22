package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
)

// OpenDownload usually needs only the supplied path. A conversion can
// publish another KEPUB and unlink this one after the reader looked it up.
// Resolve once more on ENOENT, never on a permission or other I/O error.
func (s *Store) OpenDownload(ctx context.Context, root string, id int64, format, path string) (*os.File, error) {
	f, err := os.Open(filepath.Join(root, path))
	if format != "kepub" || !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	var current string
	lookup := s.R.QueryRowContext(ctx, "SELECT path FROM book_files WHERE book_id=? AND format='kepub'", id).Scan(&current)
	if errors.Is(lookup, sql.ErrNoRows) {
		return nil, err
	}
	if lookup != nil {
		return nil, lookup
	}
	if current == path {
		return nil, err
	}
	return os.Open(filepath.Join(root, current))
}
