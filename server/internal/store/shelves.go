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
}

func (f ShelfFilter) query() BookListQuery {
	return BookListQuery{
		Q: f.Q, Status: f.Status, AuthorID: f.AuthorID, SeriesID: f.SeriesID, ShelfID: f.ShelfID,
		MinRating: f.MinRating, Language: f.Language, AddedWithinDays: f.AddedWithinDays,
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
		return "EXISTS (SELECT 1 FROM shelf_books sbf WHERE sbf.shelf_id = ? AND sbf.book_id = b.id)", []any{sc.manual}
	default:
		from, args := bookFilter(*sc.smart)
		return "b.id IN (SELECT b.id" + from + ")", args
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
func (s *Store) ListShelves(ctx context.Context) ([]Shelf, error) {
	rows, err := s.R.QueryContext(ctx, "SELECT "+shelfCols+" FROM shelves ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	out := []Shelf{}
	for rows.Next() {
		sh, err := scanShelf(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, sh)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := s.fillShelf(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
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

func (s *Store) fillShelf(ctx context.Context, sh *Shelf) error {
	by, total, err := s.LibraryCounts(ctx, BookListQuery{ShelfID: sh.ID})
	if err != nil {
		return err
	}
	sh.BookCount, sh.ReadCount = total, by["read"]
	items, _, err := s.ListBooks(ctx, BookListQuery{ShelfID: sh.ID, Sort: sh.Sort, Desc: sh.Desc, Limit: coversPerShelf})
	if err != nil {
		return err
	}
	sh.Covers = coverItems(items)
	return nil
}

func coverItems(items []BookListItem) []CoverItem {
	out := make([]CoverItem, len(items))
	for i, it := range items {
		out[i] = CoverItem{BookID: it.ID, CoverVersion: it.CoverVersion, CoverColor: it.CoverColor}
	}
	return out
}

// StatusShelves returns the reading statuses as built-in shelves.
func (s *Store) StatusShelves(ctx context.Context) ([]StatusShelf, error) {
	by, _, err := s.LibraryCounts(ctx, BookListQuery{})
	if err != nil {
		return nil, err
	}
	out := []StatusShelf{}
	for _, st := range []string{"want", "reading", "read", "dnf"} {
		items, _, err := s.ListBooks(ctx, BookListQuery{Status: st, Sort: "added", Desc: true, Limit: coversPerShelf})
		if err != nil {
			return nil, err
		}
		out = append(out, StatusShelf{Status: st, BookCount: by[st], Covers: coverItems(items)})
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
// it matches, in the shelves' order.
func (s *Store) BookShelves(ctx context.Context, bookID int64) ([]ShelfRefItem, error) {
	rows, err := s.R.QueryContext(ctx, "SELECT id, name, kind FROM shelves ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	var all []ShelfRefItem
	for rows.Next() {
		var r ShelfRefItem
		if err := rows.Scan(&r.ID, &r.Name, &r.Kind); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []ShelfRefItem{}
	for _, r := range all {
		_, n, err := s.ListBooks(ctx, BookListQuery{ShelfID: r.ID, IDs: []int64{bookID}, Limit: 1})
		if err != nil {
			return nil, err
		}
		if n > 0 {
			out = append(out, r)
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
		if err := writeShelfOrder(ctx, tx, id, dedupe(in.BookIDs), now); err != nil {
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
// in their current order.
func (s *Store) OrderShelves(ctx context.Context, ids []int64) error {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT id FROM shelves ORDER BY position, id")
	if err != nil {
		return err
	}
	var all []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		all = append(all, id)
	}
	rows.Close()
	order := []int64{}
	for _, id := range dedupe(ids) {
		if slices.Contains(all, id) {
			order = append(order, id)
		}
	}
	for _, id := range all {
		if !slices.Contains(order, id) {
			order = append(order, id)
		}
	}
	for i, id := range order {
		if _, err := tx.ExecContext(ctx, "UPDATE shelves SET position = ? WHERE id = ?", i+1, id); err != nil {
			return err
		}
	}
	return tx.Commit()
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
	cur, err := txIDs(ctx, tx, "SELECT book_id FROM shelf_books WHERE shelf_id = ? ORDER BY position, added_at, book_id", id)
	if err != nil {
		return nil, err
	}
	ids := dedupe(bookIDs)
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
			if exist[b] && !slices.Contains(cur, b) {
				changed = append(changed, b)
			}
		}
		next = insertBefore(cur, changed, before)
	case ShelfRemove:
		for _, b := range cur {
			if slices.Contains(ids, b) {
				changed = append(changed, b)
			} else {
				next = append(next, b)
			}
		}
		if len(changed) > 0 {
			ph := strings.TrimSuffix(strings.Repeat("?,", len(changed)), ",")
			args := []any{id}
			for _, b := range changed {
				args = append(args, b)
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM shelf_books WHERE shelf_id = ? AND book_id IN ("+ph+")", args...); err != nil {
				return nil, err
			}
		}
	case ShelfMove:
		var moving, rest []int64
		for _, b := range ids {
			if slices.Contains(cur, b) {
				moving = append(moving, b)
			}
		}
		for _, b := range cur {
			if !slices.Contains(moving, b) {
				rest = append(rest, b)
			}
		}
		if slices.Contains(moving, before) {
			before = 0 // moving a book in front of itself: keep the block where the first one was
			for _, b := range cur[slices.Index(cur, moving[0]):] {
				if !slices.Contains(moving, b) {
					before = b
					break
				}
			}
		}
		next = insertBefore(rest, moving, before)
	}
	if err := writeShelfOrder(ctx, tx, id, next, now); err != nil {
		return nil, err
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

// writeShelfOrder puts ids on the shelf at positions 1..n (adding missing ones).
func writeShelfOrder(ctx context.Context, tx *sql.Tx, shelfID int64, ids []int64, now time.Time) error {
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO shelf_books (shelf_id, book_id, position, added_at)
		SELECT ?, id, ?, ? FROM books WHERE id = ?
		ON CONFLICT (shelf_id, book_id) DO UPDATE SET position = excluded.position`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, b := range ids {
		if _, err := stmt.ExecContext(ctx, shelfID, i+1, now, b); err != nil {
			return err
		}
	}
	return nil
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
