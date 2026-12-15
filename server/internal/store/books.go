package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"bookserver/internal/store/dbq"
)

type BookListQuery struct {
	Q        string
	Sort     string // added | title | author | series | published
	Desc     bool
	Status   string  // "" = any
	AuthorID int64   // 0 = any
	SeriesID int64   // 0 = any
	IDs      []int64 // nil = any; only these books
	Offset   int
	Limit    int
}

type BookListItem struct {
	ID           int64
	UUID         string
	Title        string
	SeriesID     sql.NullInt64
	SeriesName   sql.NullString
	SeriesIndex  sql.NullFloat64
	CoverVersion int64
	CoverColor   sql.NullString
	AddedAt      time.Time
	Status       string
	Progress     sql.NullFloat64
	Rating       sql.NullFloat64
	Authors      []dbq.AuthorsForBooksRow
}

// bookFilter builds the FROM/WHERE part shared by ListBooks and
// LibraryCounts. Tables: b = books, s = series, rs = reading_states.
func bookFilter(lq BookListQuery) (string, []any) {
	var where []string
	var args []any
	if q := strings.TrimSpace(lq.Q); q != "" {
		for _, term := range strings.Fields(q) {
			like := "%" + escapeLike(term) + "%"
			where = append(where, `(b.title LIKE ? ESCAPE '\' OR b.subtitle LIKE ? ESCAPE '\' OR s.name LIKE ? ESCAPE '\'
				OR EXISTS (SELECT 1 FROM book_authors ba JOIN authors a ON a.id = ba.author_id
				           WHERE ba.book_id = b.id AND a.name LIKE ? ESCAPE '\'))`)
			args = append(args, like, like, like, like)
		}
	}
	if lq.Status != "" {
		where = append(where, "COALESCE(rs.status, 'unread') = ?")
		args = append(args, lq.Status)
	}
	if lq.AuthorID != 0 {
		where = append(where, "EXISTS (SELECT 1 FROM book_authors ba WHERE ba.book_id = b.id AND ba.author_id = ?)")
		args = append(args, lq.AuthorID)
	}
	if lq.IDs != nil {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(lq.IDs)), ",")
		if ph == "" {
			ph = "NULL"
		}
		where = append(where, "b.id IN ("+ph+")")
		for _, id := range lq.IDs {
			args = append(args, id)
		}
	}
	if lq.SeriesID != 0 {
		where = append(where, "b.series_id = ?")
		args = append(args, lq.SeriesID)
	}

	from := ` FROM books b
		LEFT JOIN series s ON s.id = b.series_id
		LEFT JOIN reading_states rs ON rs.book_id = b.id`
	if len(where) > 0 {
		from += " WHERE " + strings.Join(where, " AND ")
	}
	return from, args
}

// ListBooks returns one page of books and the total number of matches.
func (s *Store) ListBooks(ctx context.Context, lq BookListQuery) ([]BookListItem, int, error) {
	from, args := bookFilter(lq)

	dir := " ASC"
	if lq.Desc {
		dir = " DESC"
	}
	var order string
	switch lq.Sort {
	case "title":
		order = "b.sort_title COLLATE NOCASE" + dir + ", b.id" + dir
	case "author":
		order = `(SELECT a.sort_name FROM book_authors ba JOIN authors a ON a.id = ba.author_id
		          WHERE ba.book_id = b.id ORDER BY ba.position LIMIT 1) COLLATE NOCASE` + dir +
			", b.sort_title COLLATE NOCASE, b.id"
	case "series":
		order = "s.sort_name IS NULL, s.sort_name COLLATE NOCASE" + dir + ", b.series_index" + dir + ", b.id"
	case "published":
		order = "b.published_date IS NULL, b.published_date" + dir + ", b.id" + dir
	default:
		order = "b.added_at" + dir + ", b.id" + dir
	}

	var total int
	if err := s.R.QueryRowContext(ctx, "SELECT COUNT(*)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := lq.Limit
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.R.QueryContext(ctx, `SELECT b.id, b.uuid, b.title, b.series_id, s.name, b.series_index,
		b.cover_version, b.cover_color, b.added_at, COALESCE(rs.status, 'unread'), rs.progress, rs.rating`+
		from+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, limit, lq.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := []BookListItem{}
	ids := []int64{}
	for rows.Next() {
		var it BookListItem
		if err := rows.Scan(&it.ID, &it.UUID, &it.Title, &it.SeriesID, &it.SeriesName, &it.SeriesIndex,
			&it.CoverVersion, &it.CoverColor, &it.AddedAt, &it.Status, &it.Progress, &it.Rating); err != nil {
			return nil, 0, err
		}
		items = append(items, it)
		ids = append(ids, it.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(ids) == 0 {
		return items, total, nil
	}

	authors, err := s.RQ.AuthorsForBooks(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	byBook := map[int64][]dbq.AuthorsForBooksRow{}
	for _, a := range authors {
		byBook[a.BookID] = append(byBook[a.BookID], a)
	}
	for i := range items {
		items[i].Authors = byBook[items[i].ID]
	}
	return items, total, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
