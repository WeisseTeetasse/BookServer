package store

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
)

// Library views: counts per reading status, authors and series with a few
// covers each. All read-only, on the reader pool.

// LibraryCounts returns the number of matching books per reading status and
// in total. lq.Status is ignored.
func (s *Store) LibraryCounts(ctx context.Context, lq BookListQuery) (map[string]int, int, error) {
	lq.Status = ""
	lq, err := s.resolveShelf(ctx, lq)
	if err != nil {
		return nil, 0, err
	}
	from, args := bookFilter(lq)
	rows, err := s.R.QueryContext(ctx, "SELECT COALESCE(rs.status, 'want'), COUNT(*)"+from+" GROUP BY 1", args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := map[string]int{"want": 0, "reading": 0, "read": 0, "dnf": 0}
	total := 0
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, 0, err
		}
		out[st] = n
		total += n
	}
	return out, total, rows.Err()
}

// CoverItem is one cover shown on an author or series tile.
type CoverItem struct {
	BookID       int64
	CoverVersion int64
	CoverColor   sql.NullString
}

type AuthorItem struct {
	ID        int64
	Name      string
	SortName  string
	BookCount int
	ReadCount int
	Covers    []CoverItem
}

type SeriesItem struct {
	ID        int64
	Name      string
	BookCount int
	ReadCount int
	Authors   []AuthorRefItem
	Covers    []CoverItem
}

type AuthorRefItem struct {
	ID   int64
	Name string
}

// GroupQuery selects authors or series. ID != 0 returns just that one.
type GroupQuery struct {
	ID   int64
	IDs  []int64 // nil = any; only these (search)
	Q    string
	Sort string // name | books | added
}

const coversPerGroup = 4

// ListAuthors returns authors that have at least one book.
func (s *Store) ListAuthors(ctx context.Context, gq GroupQuery) ([]AuthorItem, error) {
	var where []string
	var args []any
	if gq.ID != 0 {
		where = append(where, "a.id = ?")
		args = append(args, gq.ID)
	}
	if gq.IDs != nil {
		w, a := idsIn("a.id", gq.IDs)
		where, args = append(where, w), append(args, a...)
	}
	for _, term := range strings.Fields(gq.Q) {
		where = append(where, `a.name LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(term)+"%")
	}
	w := ""
	if len(where) > 0 {
		w = " WHERE " + strings.Join(where, " AND ")
	}
	order := "a.sort_name COLLATE NOCASE"
	switch gq.Sort {
	case "books":
		order = "n DESC, " + order
	case "added":
		order = "last_added DESC, " + order
	}
	rows, err := s.R.QueryContext(ctx, `SELECT a.id, a.name, a.sort_name, COUNT(*) AS n,
			SUM(COALESCE(rs.status, '') = 'read'), MAX(b.added_at) AS last_added
		FROM authors a
		JOIN book_authors ba ON ba.author_id = a.id
		JOIN books b ON b.id = ba.book_id
		LEFT JOIN reading_states rs ON rs.book_id = b.id`+w+`
		GROUP BY a.id ORDER BY `+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AuthorItem{}
	idx := map[int64]int{}
	for rows.Next() {
		var it AuthorItem
		var last any
		if err := rows.Scan(&it.ID, &it.Name, &it.SortName, &it.BookCount, &it.ReadCount, &last); err != nil {
			return nil, err
		}
		idx[it.ID] = len(items)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}

	// A few covers per author (only the authors found): series order
	// first, then newest.
	cw, cargs := groupFilter(" WHERE ", "ba.author_id", gq, items, func(it AuthorItem) int64 { return it.ID })
	crows, err := s.R.QueryContext(ctx, `SELECT author_id, id, cover_version, cover_color FROM (
			SELECT ba.author_id, b.id, b.cover_version, b.cover_color,
				ROW_NUMBER() OVER (PARTITION BY ba.author_id
					ORDER BY b.cover_version = 0, b.series_id IS NULL, b.series_id, b.series_index, b.added_at DESC) AS rn
			FROM book_authors ba JOIN books b ON b.id = ba.book_id`+cw+`
		) WHERE rn <= ?`, append(cargs, coversPerGroup)...)
	if err != nil {
		return nil, err
	}
	defer crows.Close()
	n := 0
	for crows.Next() {
		var gid int64
		var c CoverItem
		if err := crows.Scan(&gid, &c.BookID, &c.CoverVersion, &c.CoverColor); err != nil {
			return nil, err
		}
		n++
		if i, ok := idx[gid]; ok {
			items[i].Covers = append(items[i].Covers, c)
		}
	}
	s.traceGroupRows("author covers", n)
	return items, crows.Err()
}

// ListSeries returns series that have at least one book.
func (s *Store) ListSeries(ctx context.Context, gq GroupQuery) ([]SeriesItem, error) {
	var where []string
	var args []any
	if gq.ID != 0 {
		where = append(where, "s.id = ?")
		args = append(args, gq.ID)
	}
	if gq.IDs != nil {
		w, a := idsIn("s.id", gq.IDs)
		where, args = append(where, w), append(args, a...)
	}
	for _, term := range strings.Fields(gq.Q) {
		like := "%" + escapeLike(term) + "%"
		where = append(where, `(s.name LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM books b2
			JOIN book_authors ba ON ba.book_id = b2.id JOIN authors a ON a.id = ba.author_id
			WHERE b2.series_id = s.id AND a.name LIKE ? ESCAPE '\'))`)
		args = append(args, like, like)
	}
	w := ""
	if len(where) > 0 {
		w = " WHERE " + strings.Join(where, " AND ")
	}
	order := "s.sort_name COLLATE NOCASE"
	switch gq.Sort {
	case "books":
		order = "n DESC, " + order
	case "added":
		order = "last_added DESC, " + order
	}
	rows, err := s.R.QueryContext(ctx, `SELECT s.id, s.name, COUNT(*) AS n,
			SUM(COALESCE(rs.status, '') = 'read'), MAX(b.added_at) AS last_added
		FROM series s
		JOIN books b ON b.series_id = s.id
		LEFT JOIN reading_states rs ON rs.book_id = b.id`+w+`
		GROUP BY s.id ORDER BY `+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SeriesItem{}
	idx := map[int64]int{}
	for rows.Next() {
		var it SeriesItem
		var last any
		if err := rows.Scan(&it.ID, &it.Name, &it.BookCount, &it.ReadCount, &last); err != nil {
			return nil, err
		}
		idx[it.ID] = len(items)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}

	// Covers and authors only for the series found.
	seriesID := func(it SeriesItem) int64 { return it.ID }
	cw, cargs := groupFilter(" WHERE series_id IS NOT NULL AND ", "series_id", gq, items, seriesID)
	crows, err := s.R.QueryContext(ctx, `SELECT series_id, id, cover_version, cover_color FROM (
			SELECT series_id, id, cover_version, cover_color,
				ROW_NUMBER() OVER (PARTITION BY series_id ORDER BY series_index IS NULL, series_index, added_at) AS rn
			FROM books`+cw+`
		) WHERE rn <= ?`, append(cargs, coversPerGroup)...)
	if err != nil {
		return nil, err
	}
	defer crows.Close()
	n := 0
	for crows.Next() {
		var gid int64
		var c CoverItem
		if err := crows.Scan(&gid, &c.BookID, &c.CoverVersion, &c.CoverColor); err != nil {
			return nil, err
		}
		n++
		if i, ok := idx[gid]; ok {
			items[i].Covers = append(items[i].Covers, c)
		}
	}
	s.traceGroupRows("series covers", n)
	if err := crows.Err(); err != nil {
		return nil, err
	}

	// Authors per series, most frequent first.
	aw, aargs := groupFilter(" WHERE b.series_id IS NOT NULL AND ", "b.series_id", gq, items, seriesID)
	arows, err := s.R.QueryContext(ctx, `SELECT b.series_id, a.id, a.name
		FROM books b JOIN book_authors ba ON ba.book_id = b.id JOIN authors a ON a.id = ba.author_id`+aw+`
		GROUP BY b.series_id, a.id ORDER BY b.series_id, COUNT(*) DESC, MIN(ba.position)`, aargs...)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	n = 0
	for arows.Next() {
		var gid int64
		var a AuthorRefItem
		if err := arows.Scan(&gid, &a.ID, &a.Name); err != nil {
			return nil, err
		}
		n++
		if i, ok := idx[gid]; ok {
			items[i].Authors = append(items[i].Authors, a)
		}
	}
	s.traceGroupRows("series authors", n)
	return items, arows.Err()
}

// groupFilter limits a follow-up query (covers, authors) to the groups the
// main query found. Without any filter every group was found, so the
// follow-up needs no id list; with one (a single id, an id list or a search)
// it reads only the found groups instead of the whole library. prefix is
// " WHERE " or a WHERE clause ending in "AND ".
func groupFilter[T any](prefix, col string, gq GroupQuery, items []T, id func(T) int64) (string, []any) {
	switch {
	case gq.ID != 0:
		return prefix + col + " = ?", []any{gq.ID}
	case gq.IDs == nil && strings.TrimSpace(gq.Q) == "":
		if p := strings.TrimSuffix(prefix, " AND "); p != prefix {
			return p, nil
		}
		return "", nil
	}
	// One JSON parameter instead of one per id: no limit on how many match.
	var b strings.Builder
	b.WriteByte('[')
	for i, it := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id(it), 10))
	}
	b.WriteByte(']')
	return prefix + col + " IN (SELECT value FROM json_each(?))", []any{b.String()}
}

// traceGroupRows reports how many rows a follow-up query read (tests only).
func (s *Store) traceGroupRows(what string, n int) {
	if s.groupRows != nil {
		s.groupRows(what, n)
	}
}

// idsIn is "col IN (?, ...)" for ids; an empty list matches nothing.
func idsIn(col string, ids []int64) (string, []any) {
	if len(ids) == 0 {
		return "0", nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return col + " IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")", args
}
