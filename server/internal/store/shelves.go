package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Shelves (feat/shelves). A manual shelf holds the books put on it, in its
// own order (shelf_books.position). A smart shelf holds every book matching
// its filter, which is a saved library filter (the same fields as
// BookListQuery), so anything the library can filter by, a smart shelf can
// too. Book lists take ShelfID for both kinds.

// ShelfFilter is a smart shelf's rule, stored as JSON in shelves.filter.
// The field names are the API's (ShelfFilter in api/openapi.yaml).
type ShelfFilter struct {
	Q               string  `json:"q,omitempty"`
	Status          string  `json:"status,omitempty"`
	AuthorID        int64   `json:"authorId,omitempty"`
	SeriesID        int64   `json:"seriesId,omitempty"`
	ShelfID         int64   `json:"shelfId,omitempty"`
	MinRating       float64 `json:"minRating,omitempty"`
	Language        string  `json:"language,omitempty"`
	AddedWithinDays int     `json:"addedWithinDays,omitempty"`
	HardcoverListID int64   `json:"hardcoverListId,omitempty"`
}

func (f ShelfFilter) query() BookListQuery {
	return BookListQuery{
		Q: f.Q, Status: f.Status, AuthorID: f.AuthorID, SeriesID: f.SeriesID, ShelfID: f.ShelfID,
		MinRating: f.MinRating, Language: f.Language, AddedWithinDays: f.AddedWithinDays,
		HardcoverListID: f.HardcoverListID,
	}
}

type Shelf struct {
	ID          int64
	Name        string
	Description string
	Kind        string // manual | smart
	Filter      *ShelfFilter
	Sort        string // shelf | added | title | author | series | published
	Desc        bool
	Position    int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	BookCount   int
	ReadCount   int
	Covers      []CoverItem
}

type ShelfRefItem struct {
	ID   int64
	Name string
	Kind string
}

// StatusShelf is a reading status shown like a shelf.
type StatusShelf struct {
	Status    string
	BookCount int
	Covers    []CoverItem
}

// InvalidError is a request the store refuses (bad name, wrong kind, ...).
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

func invalid(format string, a ...any) error { return InvalidError(fmt.Sprintf(format, a...)) }

// ErrShelfNotFound is returned for a shelf id that does not exist.
var ErrShelfNotFound = errors.New("shelf not found")

const coversPerShelf = 6

// ---- shelf scope in book lists ----

// shelfScope is BookListQuery.ShelfID resolved: a manual shelf's id, or a
// smart shelf's own (resolved) filter. A missing shelf, or smart shelves
// that refer to each other in a loop, match no books.
type shelfScope struct {
	manual int64
	smart  *BookListQuery
	none   bool
}

func (sc *shelfScope) where() (string, []any) {
	switch {
	case sc == nil || sc.none:
		return "0", nil
	case sc.manual != 0:
		return "b.id IN (SELECT sbf.book_id FROM shelf_books sbf WHERE sbf.shelf_id = ?)", []any{sc.manual}
	default:
		// The smart filter's conditions apply to the same row (same tables
		// and aliases), so no subquery over the whole library is needed.
		where, args := bookWhere(*sc.smart)
		if len(where) == 0 {
			return "1", nil
		}
		return "(" + strings.Join(where, " AND ") + ")", args
	}
}

func (s *Store) resolveShelf(ctx context.Context, lq BookListQuery) (BookListQuery, error) {
	return s.resolveShelfSeen(ctx, lq, nil)
}

func (s *Store) resolveShelfSeen(ctx context.Context, lq BookListQuery, seen []int64) (BookListQuery, error) {
	if lq.ShelfID == 0 || lq.shelf != nil {
		return lq, nil
	}
	if slices.Contains(seen, lq.ShelfID) || len(seen) > 8 {
		lq.shelf = &shelfScope{none: true}
		return lq, nil
	}
	var kind string
	var filter sql.NullString
	err := s.R.QueryRowContext(ctx, "SELECT kind, filter FROM shelves WHERE id = ?", lq.ShelfID).Scan(&kind, &filter)
	if errors.Is(err, sql.ErrNoRows) {
		lq.shelf = &shelfScope{none: true}
		return lq, nil
	}
	if err != nil {
		return lq, err
	}
	if kind == "manual" {
		lq.shelf = &shelfScope{manual: lq.ShelfID}
		return lq, nil
	}
	f := parseFilter(filter)
	inner := f.query()
	inner.Now = lq.Now
	inner, err = s.resolveShelfSeen(ctx, inner, append(seen, lq.ShelfID))
	if err != nil {
		return lq, err
	}
	lq.shelf = &shelfScope{smart: &inner}
	return lq, nil
}

func parseFilter(ns sql.NullString) ShelfFilter {
	var f ShelfFilter
	if ns.Valid {
		_ = json.Unmarshal([]byte(ns.String), &f)
	}
	return f
}

// ---- reading ----

const shelfCols = `id, name, COALESCE(description, ''), kind, filter, COALESCE(sort, ''), COALESCE(sort_order, ''),
	position, created_at, updated_at`

func scanShelf(sc interface{ Scan(...any) error }) (Shelf, error) {
	var sh Shelf
	var filter sql.NullString
	var order string
	if err := sc.Scan(&sh.ID, &sh.Name, &sh.Description, &sh.Kind, &filter, &sh.Sort, &order,
		&sh.Position, &sh.CreatedAt, &sh.UpdatedAt); err != nil {
		return sh, err
	}
	if sh.Kind == "smart" {
		f := parseFilter(filter)
		sh.Filter = &f
	}
	if sh.Sort == "" {
		sh.Sort = defaultSort(sh.Kind)
	}
	if order == "" {
		sh.Desc = sh.Sort == "added"
	} else {
		sh.Desc = order == "desc"
	}
	return sh, nil
}

func defaultSort(kind string) string {
	if kind == "manual" {
		return "shelf"
	}
	return "added"
}

// ListShelves returns every shelf in the user's order, with counts and covers.
// Manual shelves are counted in one query; each shelf's covers are one
// light query (no totals, no authors).
func (s *Store) ListShelves(ctx context.Context) ([]Shelf, error) {
	out, err := s.readShelves(ctx, "SELECT "+shelfCols+" FROM shelves ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	counts, err := s.manualShelfCounts(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		sh := &out[i]
		if sh.Kind == "manual" {
			by := counts[sh.ID]
			for _, n := range by {
				sh.BookCount += n
			}
			sh.ReadCount = by["read"]
			if err := s.fillCovers(ctx, sh, BookListQuery{ShelfID: sh.ID, shelf: &shelfScope{manual: sh.ID}}); err != nil {
				return nil, err
			}
			continue
		}
		if err := s.fillShelf(ctx, sh); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) readShelves(ctx context.Context, q string, args ...any) ([]Shelf, error) {
	rows, err := s.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Shelf{}
	for rows.Next() {
		sh, err := scanShelf(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// manualShelfCounts is the number of books per reading status on every manual shelf.
func (s *Store) manualShelfCounts(ctx context.Context) (map[int64]map[string]int, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT sb.shelf_id, COALESCE(rs.status, 'want'), COUNT(*)
		FROM shelf_books sb JOIN books b ON b.id = sb.book_id
		LEFT JOIN reading_states rs ON rs.book_id = sb.book_id
		GROUP BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[string]int{}
	for rows.Next() {
		var id int64
		var st string
		var n int
		if err := rows.Scan(&id, &st, &n); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]int{}
		}
		out[id][st] = n
	}
	return out, rows.Err()
}

// GetShelf returns one shelf, or ErrShelfNotFound.
func (s *Store) GetShelf(ctx context.Context, id int64) (Shelf, error) {
	sh, err := scanShelf(s.R.QueryRowContext(ctx, "SELECT "+shelfCols+" FROM shelves WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return sh, ErrShelfNotFound
	}
	if err != nil {
		return sh, err
	}
	return sh, s.fillShelf(ctx, &sh)
}

// shelfQuery is the book query of a shelf already read, resolved without
// reading the shelf again.
func (s *Store) shelfQuery(ctx context.Context, sh Shelf) (BookListQuery, error) {
	if sh.Kind == "manual" {
		return BookListQuery{ShelfID: sh.ID, shelf: &shelfScope{manual: sh.ID}}, nil
	}
	var f ShelfFilter
	if sh.Filter != nil {
		f = *sh.Filter
	}
	inner, err := s.resolveShelfSeen(ctx, f.query(), []int64{sh.ID})
	if err != nil {
		return BookListQuery{}, err
	}
	return BookListQuery{ShelfID: sh.ID, shelf: &shelfScope{smart: &inner}}, nil
}

func (s *Store) fillShelf(ctx context.Context, sh *Shelf) error {
	q, err := s.shelfQuery(ctx, *sh)
	if err != nil {
		return err
	}
	by, total, err := s.LibraryCounts(ctx, q)
	if err != nil {
		return err
	}
	sh.BookCount, sh.ReadCount = total, by["read"]
	return s.fillCovers(ctx, sh, q)
}

// fillCovers sets a shelf's first covers in its own sort; q is resolved.
func (s *Store) fillCovers(ctx context.Context, sh *Shelf, q BookListQuery) error {
	q.Sort, q.Desc = sh.Sort, sh.Desc
	covers, err := s.coverPage(ctx, q, coversPerShelf)
	sh.Covers = covers
	return err
}

// coverPage is the first covers of a book list (lq resolved), without the
// list's total or other fields.
func (s *Store) coverPage(ctx context.Context, lq BookListQuery, limit int) ([]CoverItem, error) {
	from, args := bookFilter(lq)
	order, oargs := bookOrder(lq)
	rows, err := s.R.QueryContext(ctx, "SELECT b.id, b.cover_version, b.cover_color"+from+" ORDER BY "+order+" LIMIT ?",
		append(append(args, oargs...), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CoverItem{}
	for rows.Next() {
		var c CoverItem
		if err := rows.Scan(&c.BookID, &c.CoverVersion, &c.CoverColor); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// StatusShelves returns the reading statuses as built-in shelves.
func (s *Store) StatusShelves(ctx context.Context) ([]StatusShelf, error) {
	by, _, err := s.LibraryCounts(ctx, BookListQuery{})
	if err != nil {
		return nil, err
	}
	out := []StatusShelf{}
	for _, st := range []string{"want", "reading", "read", "dnf"} {
		covers, err := s.coverPage(ctx, BookListQuery{Status: st, Sort: "added", Desc: true}, coversPerShelf)
		if err != nil {
			return nil, err
		}
		out = append(out, StatusShelf{Status: st, BookCount: by[st], Covers: covers})
	}
	return out, nil
}

// ShelfBookIDs returns the books on (or matching) a shelf, in the shelf's order.
func (s *Store) ShelfBookIDs(ctx context.Context, id int64) ([]int64, error) {
	sh, err := scanShelf(s.R.QueryRowContext(ctx, "SELECT "+shelfCols+" FROM shelves WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return []int64{}, nil
	}
	if err != nil {
		return nil, err
	}
	lq, err := s.resolveShelf(ctx, BookListQuery{ShelfID: id})
	if err != nil {
		return nil, err
	}
	from, args := bookFilter(lq)
	order := "b.added_at DESC, b.id DESC"
	if sh.Kind == "manual" {
		order = "(SELECT sbo.position FROM shelf_books sbo WHERE sbo.shelf_id = ? AND sbo.book_id = b.id), b.id"
		args = append(args, id)
	}
	return s.ids(ctx, "SELECT b.id"+from+" ORDER BY "+order, args...)
}

// BookShelves returns the manual shelves a book is on and the smart shelves
// it matches, in the shelves' order: one query for the manual ones, one
// single-row check per smart shelf.
func (s *Store) BookShelves(ctx context.Context, bookID int64) ([]ShelfRefItem, error) {
	all, err := s.readShelves(ctx, "SELECT "+shelfCols+" FROM shelves ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	onShelf, err := s.ids(ctx, "SELECT shelf_id FROM shelf_books WHERE book_id = ? AND EXISTS (SELECT 1 FROM books WHERE id = ?)", bookID, bookID)
	if err != nil {
		return nil, err
	}
	manual := make(map[int64]bool, len(onShelf))
	for _, id := range onShelf {
		manual[id] = true
	}
	out := []ShelfRefItem{}
	for _, sh := range all {
		in := manual[sh.ID]
		if sh.Kind == "smart" {
			q, err := s.shelfQuery(ctx, sh)
			if err != nil {
				return nil, err
			}
			q.IDs = []int64{bookID}
			from, args := bookFilter(q)
			var one int
			err = s.R.QueryRowContext(ctx, "SELECT 1"+from+" LIMIT 1", args...).Scan(&one)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			in = err == nil
		}
		if in {
			out = append(out, ShelfRefItem{ID: sh.ID, Name: sh.Name, Kind: sh.Kind})
		}
	}
	return out, nil
}

// ---- writing ----

type ShelfInput struct {
	Name        string
	Description string
	Kind        string
	Filter      *ShelfFilter
	Sort        string // "" = the kind's default
	Desc        *bool
	BookIDs     []int64
}

var shelfSorts = []string{"shelf", "added", "title", "author", "series", "published"}

func checkSort(kind, sort string) error {
	if sort == "" {
		return nil
	}
	if !slices.Contains(shelfSorts, sort) {
		return invalid("unknown sort %q", sort)
	}
	if sort == "shelf" && kind != "manual" {
		return invalid("only manual shelves have their own order")
	}
	return nil
}

func checkFilter(f *ShelfFilter, self int64) error {
	if f == nil {
		return nil
	}
	if f.Status != "" && !slices.Contains([]string{"want", "reading", "read", "dnf"}, f.Status) {
		return invalid("unknown status %q", f.Status)
	}
	if self != 0 && f.ShelfID == self {
		return invalid("a smart shelf cannot refer to itself")
	}
	if f.MinRating < 0 || f.MinRating > 5 || f.AddedWithinDays < 0 {
		return invalid("filter out of range")
	}
	return nil
}

func (s *Store) checkName(ctx context.Context, tx *sql.Tx, name string, self int64) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", invalid("a shelf needs a name")
	}
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM shelves WHERE name = ? COLLATE NOCASE AND id != ?", name, self).Scan(&n); err != nil {
		return "", err
	}
	if n > 0 {
		return "", invalid("there is already a shelf called %q", name)
	}
	return name, nil
}

func nullIfEmpty(s string) any {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return s
}

func filterJSON(f *ShelfFilter) any {
	if f == nil {
		return "{}"
	}
	data, _ := json.Marshal(f)
	return string(data)
}

func orderStr(desc *bool) any {
	if desc == nil {
		return nil
	}
	if *desc {
		return "desc"
	}
	return "asc"
}

// CreateShelf adds a shelf at the end and returns its id.
func (s *Store) CreateShelf(ctx context.Context, in ShelfInput, now time.Time) (int64, error) {
	if in.Kind == "" {
		in.Kind = "manual"
		if in.Filter != nil {
			in.Kind = "smart"
		}
	}
	switch in.Kind {
	case "manual":
		if in.Filter != nil {
			return 0, invalid("a manual shelf has no filter")
		}
	case "smart":
		if len(in.BookIDs) > 0 {
			return 0, invalid("books cannot be put on a smart shelf; it shows what matches its filter")
		}
		if in.Filter == nil {
			in.Filter = &ShelfFilter{}
		}
	default:
		return 0, invalid("unknown kind %q", in.Kind)
	}
	if err := checkSort(in.Kind, in.Sort); err != nil {
		return 0, err
	}
	if err := checkFilter(in.Filter, 0); err != nil {
		return 0, err
	}
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	name, err := s.checkName(ctx, tx, in.Name, 0)
	if err != nil {
		return 0, err
	}
	var filter any
	if in.Kind == "smart" {
		filter = filterJSON(in.Filter)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO shelves (name, description, kind, filter, sort, sort_order, position, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM shelves), ?, ?)`,
		name, nullIfEmpty(in.Description), in.Kind, filter, nullIfEmpty(in.Sort), orderStr(in.Desc), now, now)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if len(in.BookIDs) > 0 {
		if _, err := writeShelfOrder(ctx, tx, id, dedupe(in.BookIDs), nil, now); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

type ShelfPatch struct {
	Name        *string
	Description *string
	Filter      *ShelfFilter
	Sort        *string
	Desc        *bool
}

// UpdateShelf changes the fields given.
func (s *Store) UpdateShelf(ctx context.Context, id int64, p ShelfPatch, now time.Time) error {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var kind string
	if err := tx.QueryRowContext(ctx, "SELECT kind FROM shelves WHERE id = ?", id).Scan(&kind); errors.Is(err, sql.ErrNoRows) {
		return ErrShelfNotFound
	} else if err != nil {
		return err
	}
	var sets []string
	var args []any
	if p.Name != nil {
		name, err := s.checkName(ctx, tx, *p.Name, id)
		if err != nil {
			return err
		}
		sets, args = append(sets, "name = ?"), append(args, name)
	}
	if p.Description != nil {
		sets, args = append(sets, "description = ?"), append(args, nullIfEmpty(*p.Description))
	}
	if p.Filter != nil {
		if kind != "smart" {
			return invalid("only smart shelves have a filter")
		}
		if err := checkFilter(p.Filter, id); err != nil {
			return err
		}
		sets, args = append(sets, "filter = ?"), append(args, filterJSON(p.Filter))
	}
	if p.Sort != nil {
		if err := checkSort(kind, *p.Sort); err != nil {
			return err
		}
		sets, args = append(sets, "sort = ?"), append(args, nullIfEmpty(*p.Sort))
	}
	if p.Desc != nil {
		sets, args = append(sets, "sort_order = ?"), append(args, orderStr(p.Desc))
	}
	sets, args = append(sets, "updated_at = ?"), append(args, now)
	if _, err := tx.ExecContext(ctx, "UPDATE shelves SET "+strings.Join(sets, ", ")+" WHERE id = ?", append(args, id)...); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteShelf removes a shelf; its books stay in the library. Smart shelves
// that referred to it then match nothing until their filter is changed.
func (s *Store) DeleteShelf(ctx context.Context, id int64) error {
	res, err := s.W.ExecContext(ctx, "DELETE FROM shelves WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrShelfNotFound
	}
	return nil
}

// OrderShelves puts the given shelves first, in that order; the others follow
// in their current order. Only shelves whose position changes are written.
func (s *Store) OrderShelves(ctx context.Context, ids []int64) error {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	all, pos, err := txPositions(ctx, tx, "SELECT id, position FROM shelves ORDER BY position, id")
	if err != nil {
		return err
	}
	order := make([]int64, 0, len(all))
	placed := make(map[int64]bool, len(all))
	for _, id := range dedupe(ids) {
		if _, ok := pos[id]; ok {
			order, placed[id] = append(order, id), true
		}
	}
	for _, id := range all {
		if !placed[id] {
			order = append(order, id)
		}
	}
	wrote := false
	for i, id := range order {
		if pos[id] == i+1 {
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE shelves SET position = ? WHERE id = ?", i+1, id); err != nil {
			return err
		}
		wrote = true
	}
	if !wrote {
		return nil
	}
	return tx.Commit()
}

// txPositions reads (id, position) rows: the ids in row order and each one's position.
func txPositions(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]int64, map[int64]int, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var ids []int64
	pos := map[int64]int{}
	for rows.Next() {
		var id int64
		var p int
		if err := rows.Scan(&id, &p); err != nil {
			return nil, nil, err
		}
		ids = append(ids, id)
		pos[id] = p
	}
	return ids, pos, rows.Err()
}

// ShelfBooksOp changes the books on a manual shelf.
type ShelfBooksOp int

const (
	ShelfAdd ShelfBooksOp = iota
	ShelfRemove
	ShelfMove
)

// ChangeShelfBooks adds, removes or moves books on a manual shelf. before is
// a book on the shelf to insert in front of (0 = the end). Returns the books
// whose membership changed (for add and remove).
func (s *Store) ChangeShelfBooks(ctx context.Context, id int64, op ShelfBooksOp, bookIDs []int64, before int64, now time.Time) ([]int64, error) {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var kind string
	if err := tx.QueryRowContext(ctx, "SELECT kind FROM shelves WHERE id = ?", id).Scan(&kind); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrShelfNotFound
	} else if err != nil {
		return nil, err
	}
	if kind != "manual" {
		return nil, invalid("a smart shelf shows the books matching its filter; change the filter instead")
	}
	cur, pos, err := txPositions(ctx, tx, "SELECT book_id, position FROM shelf_books WHERE shelf_id = ? ORDER BY position, added_at, book_id", id)
	if err != nil {
		return nil, err
	}
	ids := dedupe(bookIDs)
	want := make(map[int64]bool, len(ids))
	for _, b := range ids {
		want[b] = true
	}
	var changed []int64
	var next []int64
	switch op {
	case ShelfAdd:
		// Only books that exist and are not on the shelf yet.
		exist, err := existingBooks(ctx, tx, ids)
		if err != nil {
			return nil, err
		}
		for _, b := range ids {
			if _, on := pos[b]; exist[b] && !on {
				changed = append(changed, b)
			}
		}
		if len(changed) == 0 {
			return nil, nil
		}
		next = insertBefore(cur, changed, before)
	case ShelfRemove:
		for _, b := range cur {
			if want[b] {
				changed = append(changed, b)
			} else {
				next = append(next, b)
			}
		}
		if len(changed) == 0 {
			return nil, nil
		}
		for start := 0; start < len(changed); start += 500 {
			chunk := changed[start:min(start+500, len(changed))]
			ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			args := []any{id}
			for _, b := range chunk {
				args = append(args, b)
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM shelf_books WHERE shelf_id = ? AND book_id IN ("+ph+")", args...); err != nil {
				return nil, err
			}
		}
	case ShelfMove:
		var moving, rest []int64
		for _, b := range ids {
			if _, on := pos[b]; on {
				moving = append(moving, b)
			}
		}
		if len(moving) == 0 {
			return nil, nil
		}
		isMoving := make(map[int64]bool, len(moving))
		for _, b := range moving {
			isMoving[b] = true
		}
		for _, b := range cur {
			if !isMoving[b] {
				rest = append(rest, b)
			}
		}
		if isMoving[before] {
			before = 0 // moving a book in front of itself: keep the block where the first one was
			for _, b := range cur[slices.Index(cur, moving[0]):] {
				if !isMoving[b] {
					before = b
					break
				}
			}
		}
		next = insertBefore(rest, moving, before)
	}
	wrote, err := writeShelfOrder(ctx, tx, id, next, pos, now)
	if err != nil {
		return nil, err
	}
	if !wrote && op == ShelfMove {
		return nil, nil // already in that order
	}
	if _, err := tx.ExecContext(ctx, "UPDATE shelves SET updated_at = ? WHERE id = ?", now, id); err != nil {
		return nil, err
	}
	return changed, tx.Commit()
}

func insertBefore(list, add []int64, before int64) []int64 {
	at := len(list)
	if before != 0 {
		if i := slices.Index(list, before); i >= 0 {
			at = i
		}
	}
	out := make([]int64, 0, len(list)+len(add))
	out = append(out, list[:at]...)
	out = append(out, add...)
	return append(out, list[at:]...)
}

// writeShelfOrder puts ids on the shelf at positions 1..n (adding missing
// ones). pos is the books' current positions; a book already at its place
// is not written, so a move rewrites only the range between its old and new
// place. Reports whether anything was written.
func writeShelfOrder(ctx context.Context, tx *sql.Tx, shelfID int64, ids []int64, pos map[int64]int, now time.Time) (bool, error) {
	var stmt *sql.Stmt
	for i, b := range ids {
		if p, on := pos[b]; on && p == i+1 {
			continue
		}
		if stmt == nil {
			var err error
			stmt, err = tx.PrepareContext(ctx, `INSERT INTO shelf_books (shelf_id, book_id, position, added_at)
				SELECT ?, id, ?, ? FROM books WHERE id = ?
				ON CONFLICT (shelf_id, book_id) DO UPDATE SET position = excluded.position`)
			if err != nil {
				return false, err
			}
			defer stmt.Close()
		}
		if _, err := stmt.ExecContext(ctx, shelfID, i+1, now, b); err != nil {
			return false, err
		}
	}
	return stmt != nil, nil
}

func existingBooks(ctx context.Context, tx *sql.Tx, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		found, err := txIDs(ctx, tx, "SELECT id FROM books WHERE id IN ("+ph+")", args...)
		if err != nil {
			return nil, err
		}
		for _, id := range found {
			out[id] = true
		}
	}
	return out, nil
}

func txIDs(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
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

func dedupe(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id != 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// LanguageCount is one language of the library's books.
type LanguageCount struct {
	Language  string
	BookCount int
}

// Languages lists the books' languages (lower case, without region), most
// books first. Matches what the Language filter accepts.
func (s *Store) Languages(ctx context.Context) ([]LanguageCount, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT l, COUNT(*) AS n FROM (
			SELECT lower(CASE WHEN instr(language, '-') > 0 THEN substr(language, 1, instr(language, '-') - 1)
			                  WHEN instr(language, '_') > 0 THEN substr(language, 1, instr(language, '_') - 1)
			                  ELSE language END) AS l
			FROM books WHERE COALESCE(trim(language), '') != ''
		) GROUP BY l ORDER BY n DESC, l`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LanguageCount{}
	for rows.Next() {
		var lc LanguageCount
		if err := rows.Scan(&lc.Language, &lc.BookCount); err != nil {
			return nil, err
		}
		out = append(out, lc)
	}
	return out, rows.Err()
}
