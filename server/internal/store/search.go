package store

import (
	"context"
)

// Global search over the FTS5 indexes made by migration 20261216190000_search
// (books_fts, names_fts; kept current by triggers). The match expression is
// built by internal/search; here are only the queries.

// BookDoc is one book's indexed text, as the index holds it.
type BookDoc struct {
	ID       int64
	Title    string
	Subtitle string
	Authors  string // "A · B"
	Series   string
	ISBN     string // digits only
	Tags     string // "A · B"
}

// SearchBooks returns up to limit books matching an FTS5 expression, best
// first, and how many match in all. Title and ISBN weigh most, then authors
// and series, then subtitle, then tags.
func (s *Store) SearchBooks(ctx context.Context, match string, limit int) ([]BookDoc, int, error) {
	var total int
	if err := s.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM books_fts WHERE books_fts MATCH ?`, match).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []BookDoc{}, 0, nil
	}
	rows, err := s.R.QueryContext(ctx, `SELECT rowid, title, subtitle, authors, series, isbn, tags
		FROM books_fts WHERE books_fts MATCH ?
		ORDER BY bm25(books_fts, 10.0, 3.0, 6.0, 5.0, 10.0, 1.0) LIMIT ?`, match, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []BookDoc{}
	for rows.Next() {
		var d BookDoc
		if err := rows.Scan(&d.ID, &d.Title, &d.Subtitle, &d.Authors, &d.Series, &d.ISBN, &d.Tags); err != nil {
			return nil, 0, err
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}

// Kinds of names_fts rows (rowid = id*4 + kind).
const (
	NameAuthor = 1
	NameSeries = 2
	NameShelf  = 3
)

type NameHit struct {
	Kind int
	ID   int64
	Name string
}

// SearchNames returns authors, series and shelves whose name matches, best
// first. Authors and series without books are left out.
func (s *Store) SearchNames(ctx context.Context, match string, limit int) ([]NameHit, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT rowid, name FROM names_fts
		WHERE names_fts MATCH ?
		  AND CASE names_fts.rowid % 4
		        WHEN 1 THEN EXISTS (SELECT 1 FROM book_authors WHERE author_id = names_fts.rowid / 4)
		        WHEN 2 THEN EXISTS (SELECT 1 FROM books WHERE series_id = names_fts.rowid / 4)
		        ELSE 1 END
		ORDER BY rank LIMIT ?`, match, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NameHit{}
	for rows.Next() {
		var rowid int64
		var h NameHit
		if err := rows.Scan(&rowid, &h.Name); err != nil {
			return nil, err
		}
		h.Kind, h.ID = int(rowid%4), rowid/4
		out = append(out, h)
	}
	return out, rows.Err()
}

// GetShelvesByID returns these shelves (with counts and covers), skipping
// ones that do not exist.
func (s *Store) GetShelvesByID(ctx context.Context, ids []int64) ([]Shelf, error) {
	out := []Shelf{}
	for _, id := range ids {
		sh, err := s.GetShelf(ctx, id)
		if err == ErrShelfNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, nil
}
