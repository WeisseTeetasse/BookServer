package store

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"
)

const webReaderVersion = 20261222204500

// 20261222204500 adds the web reader's tables. Highlights and reading times
// there were before are the Kobo's; a highlight is from nowhere else than a
// Kobo or the web; the new rows go with their book.
func TestMigrationWebReader(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	if err := goose.UpToContext(ctx, db, "migrations", webReaderVersion-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	const at = "2026-12-01 10:00:00"
	exec(`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (1, 'u1', 'Tides', 'Tides', ?1, ?1)`, at)
	exec(`INSERT INTO annotations (id, kobo_id, book_id, kind, text, kobo_json, kobo_modified_at, created_at, updated_at)
		VALUES (1, 'k1', 1, 'highlight', 'Words', '{}', ?1, ?1, ?1)`, at)
	exec(`INSERT INTO kobo_reading (book_id, status, spent_minutes, last_modified) VALUES (1, 'Reading', 40, ?1)`, at)

	if err := goose.UpToContext(ctx, db, "migrations", webReaderVersion, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	var source string
	var web, spent int
	if err := db.QueryRowContext(ctx, `SELECT source FROM annotations WHERE id = 1`).Scan(&source); err != nil || source != "kobo" {
		t.Errorf("an earlier highlight's source: %q %v, want kobo", source, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT web_minutes, spent_minutes FROM kobo_reading WHERE book_id = 1`).Scan(&web, &spent); err != nil || web != 0 || spent != 40 {
		t.Errorf("minutes of an earlier reading: web %d, Kobo %d, %v; want 0 and 40", web, spent, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE annotations SET source = 'phone' WHERE id = 1`); err == nil {
		t.Error("a highlight from neither a Kobo nor the web was taken")
	}

	exec(`INSERT INTO web_reading_sessions (id, book_id, started_at, last_at) VALUES ('s1', 1, ?1, ?1)`, at)
	exec(`INSERT INTO reading_places (book_id, source_key, file, span, at) VALUES (1, -1, 'a.xhtml', 'kobo.1.1', ?1)`, at)
	// One place per source and book.
	if _, err := db.ExecContext(ctx, `INSERT INTO reading_places (book_id, source_key, file, span, at) VALUES (1, -1, 'b.xhtml', '', ?1)`, at); err == nil {
		t.Error("a second place of the web reader for one book was taken")
	}
	exec(`PRAGMA foreign_keys = ON`)
	exec(`DELETE FROM books WHERE id = 1`)
	for _, table := range []string{"web_reading_sessions", "reading_places"} {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s after the book was deleted: %d rows, %v", table, n, err)
		}
	}
}
