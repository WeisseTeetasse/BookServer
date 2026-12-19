package store

// Stable ids (pass-2 review BS-18, BS-36) and AUTOINCREMENT on every table
// whose ids the API hands out.

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"bookserver/internal/store/dbq"
)

// BS-18 (shelf): smart shelves referring to a deleted shelf match nothing
// until edited, also after a new shelf is created.
func TestSmartShelfIgnoresNewShelfAfterDelete(t *testing.T) {
	s, ctx, now := shelfStore(t)
	smart, _ := s.CreateShelf(ctx, ShelfInput{Name: "From Banks", Filter: &ShelfFilter{}}, now)
	manual, _ := s.CreateShelf(ctx, ShelfInput{Name: "Banks", BookIDs: []int64{3, 4}}, now)
	if err := s.UpdateShelf(ctx, smart, ShelfPatch{Filter: &ShelfFilter{ShelfID: manual}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteShelf(ctx, manual); err != nil {
		t.Fatal(err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: smart}); len(got) != 0 {
		t.Fatalf("right after delete: %v", got)
	}
	n, err := s.CreateShelf(ctx, ShelfInput{Name: "Holiday", BookIDs: []int64{1}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if n <= manual {
		t.Errorf("new shelf got id %d, want above the deleted shelf's %d", n, manual)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: smart}); len(got) != 0 {
		t.Errorf("the smart shelf on the deleted shelf now shows %v", got)
	}
}

// BS-18 (author): a smart shelf on an author whose books are gone (author
// pruned) does not pick up the next new author.
func TestSmartShelfIgnoresNewAuthorAfterPrune(t *testing.T) {
	s, ctx, now := shelfStore(t)
	auth, _ := s.CreateShelf(ctx, ShelfInput{Name: "Banks only", Filter: &ShelfFilter{AuthorID: 2}}, now)
	if _, err := s.W.ExecContext(ctx, `DELETE FROM books WHERE id IN (3, 4); DELETE FROM authors WHERE id = 2;
		INSERT INTO authors (name, sort_name) VALUES ('Someone Else', 'Else, Someone');
		INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (5, 'u5', 'Unrelated', 'Unrelated', ?, ?);
		INSERT INTO book_authors (book_id, author_id) VALUES (5, (SELECT id FROM authors WHERE name = 'Someone Else'));`, now, now); err != nil {
		t.Fatal(err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: auth}); len(got) != 0 {
		t.Errorf("the smart shelf for a removed author now shows %v", got)
	}
}

// Deleting the newest row of any table whose ids leave the server and
// inserting a new one never gives the new row the old id.
func TestDeletedIDsNeverReturn(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if _, err := s.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (1, 'keep', 'Keep', 'Keep', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	inserts := map[string]string{
		"books":        `INSERT INTO books (uuid, title, sort_title, added_at, updated_at) VALUES (lower(hex(randomblob(8))), 'B', 'B', ?1, ?1)`,
		"authors":      `INSERT INTO authors (name, sort_name) VALUES (lower(hex(randomblob(8))), 'A')`,
		"series":       `INSERT INTO series (name, sort_name) VALUES (lower(hex(randomblob(8))), 'S')`,
		"shelves":      `INSERT INTO shelves (name, kind, created_at, updated_at) VALUES ('S', 'manual', ?1, ?1)`,
		"review_items": `INSERT INTO review_items (kind, book_id, created_at) VALUES (lower(hex(randomblob(8))), 1, ?1)`,
		"kobo_devices": `INSERT INTO kobo_devices (token, name, created_at) VALUES (lower(hex(randomblob(8))), 'K', ?1)`,
		"annotations": `INSERT INTO annotations (kobo_id, book_id, kind, kobo_json, kobo_modified_at, created_at, updated_at)
			VALUES (lower(hex(randomblob(8))), 1, 'highlight', '{}', ?1, ?1, ?1)`,
		"jobs": `INSERT INTO jobs (kind, created_at) VALUES ('test', ?1)`,
	}
	for table, ins := range inserts {
		insert := func() int64 {
			res, err := s.W.ExecContext(ctx, ins, now)
			if err != nil {
				t.Fatalf("%s: %v", table, err)
			}
			id, _ := res.LastInsertId()
			return id
		}
		a := insert()
		b := insert()
		if _, err := s.W.ExecContext(ctx, `DELETE FROM `+table+` WHERE id = ?`, b); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if c := insert(); c <= b || c <= a {
			t.Errorf("%s: after deleting the newest row %d the next row got %d", table, b, c)
		}
	}
}

// BS-36: a cover added after the old one was removed gets a version the book
// never had, so its immutable URL (?v=) cannot serve the old picture.
func TestCoverVersionNeverRepeats(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if _, err := s.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, cover_version, added_at, updated_at)
		VALUES (1, 'u1', 'T', 'T', 1, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	version := func() int64 {
		var v int64
		if err := s.W.QueryRowContext(ctx, `SELECT cover_version FROM books WHERE id = 1`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	seen := map[int64]bool{version(): true}
	color := sql.NullString{String: "#123456", Valid: true}
	steps := []struct {
		name string
		do   func() error
	}{
		{"set", func() error {
			return s.WQ.SetBookCover(ctx, dbq.SetBookCoverParams{CoverColor: color, UpdatedAt: now, ID: 1})
		}},
		{"remove", func() error { return s.WQ.RemoveBookCover(ctx, dbq.RemoveBookCoverParams{UpdatedAt: now, ID: 1}) }},
		{"set again", func() error {
			return s.WQ.SetBookCover(ctx, dbq.SetBookCoverParams{CoverColor: color, UpdatedAt: now, ID: 1})
		}},
		{"rebuilt", func() error { return s.WQ.CoverRebuilt(ctx, dbq.CoverRebuiltParams{CoverColor: color, ID: 1}) }},
		{"remove again", func() error { return s.WQ.RemoveBookCover(ctx, dbq.RemoveBookCoverParams{UpdatedAt: now, ID: 1}) }},
		{"set a third time", func() error {
			return s.WQ.SetBookCover(ctx, dbq.SetBookCoverParams{CoverColor: color, UpdatedAt: now, ID: 1})
		}},
	}
	for _, st := range steps {
		if err := st.do(); err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		v := version()
		if v == 0 {
			continue // no cover
		}
		if seen[v] {
			t.Fatalf("after %q the cover version is %d again", st.name, v)
		}
		seen[v] = true
	}
}
