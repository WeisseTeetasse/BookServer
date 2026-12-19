package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

const stableIDsVersion = 20261219133000

// 20261219133000 rebuilds books, authors, series, shelves, review items,
// Kobo devices, highlights and jobs with AUTOINCREMENT. Existing rows keep
// their ids and every reference to them, foreign keys work as before, search
// still finds everything, and ids that are gone but still referred to (logs,
// smart shelf filters) are never handed out again.
func TestMigrationStableIDs(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	if err := goose.UpToContext(ctx, db, "migrations", stableIDsVersion-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	const at = "2026-12-01 10:00:00"
	exec(`INSERT INTO series (id, name, sort_name) VALUES (1, 'Culture', 'Culture')`)
	exec(`INSERT INTO authors (id, name, sort_name) VALUES (1, 'Iain M. Banks', 'Banks, Iain M.'), (2, 'Ursula K. Le Guin', 'Le Guin, Ursula K.')`)
	exec(`INSERT INTO books (id, uuid, title, sort_title, series_id, series_index, cover_version, cover_color, hardcover_id, added_at, updated_at) VALUES
		(1, 'u1', 'The Player of Games', 'Player of Games, The', 1, 2, 3, '#112233', 77, ?1, ?1),
		(2, 'u2', 'Excession', 'Excession', 1, 5, 0, NULL, NULL, ?1, ?1),
		(3, 'u3', 'The Dispossessed', 'Dispossessed, The', NULL, NULL, 1, NULL, NULL, ?1, ?1),
		(4, 'u4', 'Gone', 'Gone', NULL, NULL, 0, NULL, NULL, ?1, ?1)`, at)
	exec(`INSERT INTO book_authors (book_id, author_id, position) VALUES (1, 1, 0), (2, 1, 0), (3, 2, 0)`)
	exec(`INSERT INTO cover_palettes (book_id, cover_version, colors) VALUES (2, 4, '[]')`) // Excession had cover 4, then it was removed
	exec(`INSERT INTO reading_states (book_id, status, rating, updated_at) VALUES (1, 'read', 4.5, ?1)`, at)
	exec(`INSERT INTO shelves (id, name, kind, filter, position, created_at, updated_at, description, sort, sort_order, hardcover_list_id) VALUES
		(1, 'Culture', 'manual', NULL, 0, ?1, ?1, 'Minds', 'shelf', 'asc', 12),
		(2, 'On a gone shelf', 'smart', '{"shelfId":9}', 1, ?1, ?1, NULL, NULL, NULL, NULL),
		(3, 'On gone people', 'smart', '{"authorId":7,"seriesId":8}', 2, ?1, ?1, NULL, NULL, NULL, NULL)`, at)
	exec(`INSERT INTO shelf_books (shelf_id, book_id, position, added_at) VALUES (1, 1, 0, ?1), (1, 2, 1, ?1)`, at)
	exec(`INSERT INTO review_items (id, kind, book_id, other_book_id, reason, created_at) VALUES (5, 'duplicate', 2, 1, 'sameTitleAuthor', ?1)`, at)
	exec(`INSERT INTO kobo_devices (id, token, name, created_at, kobo_device_id, sync_issued, sync_confirmed) VALUES (3, 'tok', 'Libra', ?1, 'kd', 4, 3)`, at)
	exec(`INSERT INTO annotations (id, kobo_id, book_id, device_id, kind, text, kobo_json, kobo_modified_at, created_at, updated_at, hc_choice, hc_book_id)
		VALUES (6, 'k6', 1, 3, 'highlight', 'Words', '{}', ?1, ?1, ?1, 'send', 77)`, at)
	exec(`INSERT INTO kobo_reading (book_id, device_id, status, last_modified) VALUES (1, 3, 'Reading', ?1)`, at)
	exec(`INSERT INTO jobs (id, kind, status, created_at) VALUES (8, 'import', 'done', ?1)`, at)
	exec(`INSERT INTO log_entries (at, level, area, message, book_id, job_id) VALUES (?1, 0, 'import', 'old', 40, 30)`, at)
	exec(`DELETE FROM books WHERE id = 4`)

	// DROP TABLE takes a table's indexes and triggers with it: each one that
	// was there before must be back, word for word.
	objects := func() map[string]string {
		t.Helper()
		rows, err := db.QueryContext(ctx, `SELECT type || ' ' || name, sql FROM sqlite_master WHERE type IN ('index', 'trigger', 'view') AND sql IS NOT NULL`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		m := map[string]string{}
		for rows.Next() {
			var name, def string
			if err := rows.Scan(&name, &def); err != nil {
				t.Fatal(err)
			}
			m[name] = strings.Join(strings.Fields(def), " ")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return m
	}
	before := objects()

	if err := goose.UpToContext(ctx, db, "migrations", stableIDsVersion, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}

	after := objects()
	for name, def := range before {
		if after[name] != def {
			t.Errorf("%s after the rebuild:\n got %q\nwant %q", name, after[name], def)
		}
	}

	// Foreign keys are on again for the connection, and nothing dangles.
	var fk int
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys after the migration: %d %v", fk, err)
	}
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var tbl, parent string
		var rowid sql.NullInt64
		var idx int
		rows.Scan(&tbl, &rowid, &parent, &idx)
		t.Errorf("foreign key violation: %s row %v -> %s", tbl, rowid, parent)
	}
	rows.Close()
	var ok string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity check: %q %v", ok, err)
	}

	// Every table uses AUTOINCREMENT now.
	for _, tbl := range []string{"books", "authors", "series", "shelves", "review_items", "kobo_devices", "annotations", "jobs"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ? AND sql LIKE '%AUTOINCREMENT%'`, tbl).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s has no AUTOINCREMENT (%v)", tbl, err)
		}
	}

	// The data is unchanged.
	one := func(q string, args ...any) string {
		t.Helper()
		var s sql.NullString
		if err := db.QueryRowContext(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
		return s.String
	}
	checks := []struct{ q, want string }{
		{`SELECT group_concat(id || ':' || title || ':' || COALESCE(series_id, '-') || ':' || cover_version || ':' || cover_serial || ':' || COALESCE(hardcover_id, '-'), '|') FROM (SELECT * FROM books ORDER BY id)`,
			"1:The Player of Games:1:3:3:77|2:Excession:1:0:4:-|3:The Dispossessed:-:1:1:-"},
		{`SELECT group_concat(book_id || '-' || author_id, ',') FROM (SELECT * FROM book_authors ORDER BY book_id)`, "1-1,2-1,3-2"},
		{`SELECT group_concat(id || ':' || name, ',') FROM (SELECT * FROM authors ORDER BY id)`, "1:Iain M. Banks,2:Ursula K. Le Guin"},
		{`SELECT name || ':' || description || ':' || sort || ':' || sort_order || ':' || hardcover_list_id FROM shelves WHERE id = 1`, "Culture:Minds:shelf:asc:12"},
		{`SELECT filter FROM shelves WHERE id = 3`, `{"authorId":7,"seriesId":8}`},
		{`SELECT group_concat(book_id, ',') FROM (SELECT * FROM shelf_books ORDER BY book_id)`, "1,2"},
		{`SELECT id || ':' || book_id || ':' || other_book_id || ':' || reason FROM review_items`, "5:2:1:sameTitleAuthor"},
		{`SELECT id || ':' || name || ':' || kobo_device_id || ':' || sync_issued || ':' || sync_confirmed FROM kobo_devices`, "3:Libra:kd:4:3"},
		{`SELECT id || ':' || book_id || ':' || device_id || ':' || text || ':' || hc_choice || ':' || hc_book_id FROM annotations`, "6:1:3:Words:send:77"},
		{`SELECT id || ':' || status FROM jobs`, "8:done"},
		{`SELECT status || ':' || rating FROM reading_states WHERE book_id = 1`, "read:4.5"},
		// Search keeps working for existing rows ...
		{`SELECT group_concat(rowid) FROM books_fts WHERE books_fts MATCH 'excession'`, "2"},
	}
	for _, c := range checks {
		if got := one(c.q); got != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.q, got, c.want)
		}
	}
	// names_fts: series 1 is rowid 6, shelf 1 ("Culture") rowid 7.
	if got := one(`SELECT group_concat(rowid) FROM (SELECT rowid FROM names_fts WHERE names_fts MATCH 'culture' ORDER BY rowid)`); got != "6,7" {
		t.Errorf("names_fts for Culture: %q, want 6,7", got)
	}

	// ... and the rebuilt tables' triggers are back.
	exec(`UPDATE series SET name = 'The Culture' WHERE id = 1`)
	if got := one(`SELECT group_concat(rowid) FROM (SELECT rowid FROM books_fts WHERE books_fts MATCH 'series:"the culture"' ORDER BY rowid)`); got != "1,2" {
		t.Errorf("books in the renamed series found by search: %q, want 1,2", got)
	}
	exec(`UPDATE books SET hardcover_id = 99 WHERE id = 3`)
	if got := one(`SELECT COUNT(*) FROM hc_sync_queue WHERE book_id = 3`); got != "1" {
		t.Errorf("linking a book queued %s syncs, want 1 (books_sync_link)", got)
	}

	// New ids start above everything in use or still referred to.
	newID := func(q string, args ...any) int64 {
		t.Helper()
		res, err := db.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
		id, _ := res.LastInsertId()
		return id
	}
	for _, c := range []struct {
		what string
		id   int64
		min  int64
	}{
		{"book (log refers to book 40)", newID(`INSERT INTO books (uuid, title, sort_title, added_at, updated_at) VALUES ('n', 'Solaris', 'Solaris', ?1, ?1)`, at), 41},
		{"author (smart shelf on author 7)", newID(`INSERT INTO authors (name, sort_name) VALUES ('Lem', 'Lem')`), 8},
		{"series (smart shelf on series 8)", newID(`INSERT INTO series (name, sort_name) VALUES ('Other', 'Other')`), 9},
		{"shelf (smart shelf on shelf 9)", newID(`INSERT INTO shelves (name, kind, created_at, updated_at) VALUES ('New', 'manual', ?1, ?1)`, at), 10},
		{"review item", newID(`INSERT INTO review_items (kind, book_id, created_at) VALUES ('hardcover.match', 1, ?1)`, at), 6},
		{"Kobo device", newID(`INSERT INTO kobo_devices (token, name, created_at) VALUES ('t2', 'Clara', ?1)`, at), 4},
		{"highlight", newID(`INSERT INTO annotations (kobo_id, book_id, kind, kobo_json, kobo_modified_at, created_at, updated_at) VALUES ('k7', 1, 'note', '{}', ?1, ?1, ?1)`, at), 7},
		{"job (log refers to job 30)", newID(`INSERT INTO jobs (kind, created_at) VALUES ('x', ?1)`, at), 31},
	} {
		if c.id < c.min {
			t.Errorf("new %s got id %d, want at least %d", c.what, c.id, c.min)
		}
	}
	if got := one(`SELECT group_concat(rowid) FROM books_fts WHERE books_fts MATCH 'solaris'`); got == "" || got == "4" {
		t.Errorf("new book in search: %q", got)
	}

	// Foreign key actions still reach the rebuilt parents' children.
	exec(`DELETE FROM kobo_devices WHERE id = 3`)
	if got := one(`SELECT COALESCE(device_id, 'NULL') FROM annotations WHERE id = 6`); got != "NULL" {
		t.Errorf("highlight's device after deleting the device: %s, want NULL", got)
	}
	exec(`DELETE FROM books WHERE id = 1`)
	for _, q := range []string{
		`SELECT COUNT(*) FROM shelf_books WHERE book_id = 1`, `SELECT COUNT(*) FROM book_authors WHERE book_id = 1`,
		`SELECT COUNT(*) FROM annotations WHERE book_id = 1`, `SELECT COUNT(*) FROM review_items WHERE other_book_id = 1`,
		`SELECT COUNT(*) FROM reading_states WHERE book_id = 1`, `SELECT COUNT(*) FROM books_fts WHERE rowid = 1`,
	} {
		if got := one(q); got != "0" {
			t.Errorf("%s: %s after deleting the book", q, got)
		}
	}

	// Going back leaves the same indexes and triggers too.
	if err := goose.DownToContext(ctx, db, "migrations", stableIDsVersion-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	after = objects()
	for name, def := range before {
		if after[name] != def {
			t.Errorf("%s after going back:\n got %q\nwant %q", name, after[name], def)
		}
	}
	if got := one(`SELECT COUNT(*) FROM sqlite_master WHERE sql LIKE '%AUTOINCREMENT%' AND name IN ('books', 'jobs')`); got != "0" {
		t.Errorf("%s tables still have AUTOINCREMENT after going back", got)
	}
}
