package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"
)

// Queries for KEPUBs and Kobo sync (feat/kobo). Hand-written because they
// load a whole book in a few set queries.

// BookMeta is a book with everything KEPUB conversion and Kobo sync need.
type BookMeta struct {
	ID            int64
	UUID          string
	Title         string
	Subtitle      string
	Description   string
	Language      string
	Publisher     string
	PublishedDate string
	ISBN          string
	Series        string
	SeriesIndex   sql.NullFloat64
	CoverVersion  int64
	AddedAt       time.Time
	UpdatedAt     time.Time
	Authors       []MetaAuthor
	Files         map[string]MetaFile // by format: epub, kepub
	Kepub         *KepubStatus        // nil = never converted
	Reading       Reading
}

type MetaAuthor struct{ Name, SortName string }

type MetaFile struct {
	Path   string // relative to the data folder
	Size   int64
	SHA256 string
}

type KepubStatus struct {
	SourceSHA256 string
	MetaHash     string
	Converter    string
	Error        string
}

// Reading is the book's row in reading_states ("want" when it has none).
type Reading struct {
	Status     string
	Progress   sql.NullFloat64
	StartedAt  sql.NullTime
	FinishedAt sql.NullTime
	UpdatedAt  sql.NullTime
}

// LoadBookMeta loads the given books (missing ids are left out), in id order.
func (s *Store) LoadBookMeta(ctx context.Context, ids []int64) ([]*BookMeta, error) {
	out := []*BookMeta{}
	for len(ids) > 0 {
		n := min(len(ids), 500)
		part, err := s.loadBookMeta(ctx, ids[:n])
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
		ids = ids[n:]
	}
	// Each query sorts its own chunk; sort the whole.
	slices.SortFunc(out, func(a, b *BookMeta) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func (s *Store) loadBookMeta(ctx context.Context, ids []int64) ([]*BookMeta, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.R.QueryContext(ctx, `SELECT b.id, b.uuid, b.title, COALESCE(b.subtitle, ''), COALESCE(b.description, ''),
			COALESCE(b.language, ''), COALESCE(b.publisher, ''), COALESCE(b.published_date, ''), COALESCE(b.isbn, ''),
			COALESCE(s.name, ''), b.series_index, b.cover_version, b.added_at, b.updated_at,
			COALESCE(rs.status, 'want'), rs.progress, rs.started_at, rs.finished_at, rs.updated_at,
			ks.source_sha256, ks.meta_hash, ks.converter, COALESCE(ks.error, '')
		FROM books b
		LEFT JOIN series s ON s.id = b.series_id
		LEFT JOIN reading_states rs ON rs.book_id = b.id
		LEFT JOIN kepub_status ks ON ks.book_id = b.id
		WHERE b.id IN (`+ph+`) ORDER BY b.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*BookMeta
	byID := map[int64]*BookMeta{}
	for rows.Next() {
		m := &BookMeta{Files: map[string]MetaFile{}}
		var src, mh, conv sql.NullString
		var kerr string
		if err := rows.Scan(&m.ID, &m.UUID, &m.Title, &m.Subtitle, &m.Description, &m.Language, &m.Publisher,
			&m.PublishedDate, &m.ISBN, &m.Series, &m.SeriesIndex, &m.CoverVersion, &m.AddedAt, &m.UpdatedAt,
			&m.Reading.Status, &m.Reading.Progress, &m.Reading.StartedAt, &m.Reading.FinishedAt, &m.Reading.UpdatedAt,
			&src, &mh, &conv, &kerr); err != nil {
			return nil, err
		}
		if src.Valid {
			m.Kepub = &KepubStatus{SourceSHA256: src.String, MetaHash: mh.String, Converter: conv.String, Error: kerr}
		}
		out = append(out, m)
		byID[m.ID] = m
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}

	arows, err := s.R.QueryContext(ctx, `SELECT ba.book_id, a.name, a.sort_name FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id WHERE ba.book_id IN (`+ph+`) ORDER BY ba.book_id, ba.position`, args...)
	if err != nil {
		return nil, err
	}
	for arows.Next() {
		var id int64
		var a MetaAuthor
		if err := arows.Scan(&id, &a.Name, &a.SortName); err != nil {
			arows.Close()
			return nil, err
		}
		if m := byID[id]; m != nil {
			m.Authors = append(m.Authors, a)
		}
	}
	arows.Close()
	if err := arows.Err(); err != nil {
		return nil, err
	}

	frows, err := s.R.QueryContext(ctx, `SELECT book_id, format, path, size, sha256 FROM book_files
		WHERE book_id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer frows.Close()
	for frows.Next() {
		var id int64
		var format string
		var f MetaFile
		if err := frows.Scan(&id, &format, &f.Path, &f.Size, &f.SHA256); err != nil {
			return nil, err
		}
		if m := byID[id]; m != nil {
			m.Files[format] = f
		}
	}
	return out, frows.Err()
}

// BookIDs returns the ids of all books.
func (s *Store) BookIDs(ctx context.Context) ([]int64, error) {
	return s.ids(ctx, "SELECT id FROM books ORDER BY id")
}

// BookIDsOnShelves returns the books on any of the given shelves (manual
// shelves' books and smart shelves' matches), by id.
func (s *Store) BookIDsOnShelves(ctx context.Context, shelfIDs []int64) ([]int64, error) {
	seen := map[int64]bool{}
	out := []int64{}
	for _, sid := range shelfIDs {
		ids, err := s.ShelfBookIDs(ctx, sid)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Store) ids(ctx context.Context, q string, args ...any) ([]int64, error) {
	rows, err := s.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetKepub records a successful conversion: the book's KEPUB file and how
// it was made. It returns the path of a previous KEPUB file that is no
// longer used ("" if none), and sql.ErrNoRows if the book is gone.
func (s *Store) SetKepub(ctx context.Context, bookID int64, f MetaFile, st KepubStatus, now time.Time) (string, error) {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM books WHERE id = ?", bookID).Scan(&one); err != nil {
		return "", err
	}
	var old string
	err = tx.QueryRowContext(ctx, "SELECT path FROM book_files WHERE book_id = ? AND format = 'kepub'", bookID).Scan(&old)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO book_files (book_id, format, path, size, sha256, created_at)
		VALUES (?, 'kepub', ?, ?, ?, ?)
		ON CONFLICT (book_id, format) DO UPDATE SET path = excluded.path, size = excluded.size,
			sha256 = excluded.sha256, created_at = excluded.created_at`,
		bookID, f.Path, f.Size, f.SHA256, now); err != nil {
		return "", err
	}
	if err := upsertKepubStatus(ctx, tx, bookID, st, now); err != nil {
		return "", err
	}
	if old == f.Path {
		old = ""
	}
	return old, tx.Commit()
}

// SetKepubFailed records a failed conversion; the book keeps no KEPUB. It
// returns the path of the KEPUB file that was dropped ("" if none).
func (s *Store) SetKepubFailed(ctx context.Context, bookID int64, st KepubStatus, now time.Time) (string, error) {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM books WHERE id = ?", bookID).Scan(&one); err != nil {
		return "", err
	}
	var old string
	err = tx.QueryRowContext(ctx, "DELETE FROM book_files WHERE book_id = ? AND format = 'kepub' RETURNING path", bookID).Scan(&old)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	if err := upsertKepubStatus(ctx, tx, bookID, st, now); err != nil {
		return "", err
	}
	return old, tx.Commit()
}

func upsertKepubStatus(ctx context.Context, tx *sql.Tx, bookID int64, st KepubStatus, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO kepub_status (book_id, source_sha256, meta_hash, converter, error, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (book_id) DO UPDATE SET source_sha256 = excluded.source_sha256, meta_hash = excluded.meta_hash,
			converter = excluded.converter, error = excluded.error, updated_at = excluded.updated_at`,
		bookID, st.SourceSHA256, st.MetaHash, st.Converter, sql.NullString{String: st.Error, Valid: st.Error != ""}, now)
	return err
}
