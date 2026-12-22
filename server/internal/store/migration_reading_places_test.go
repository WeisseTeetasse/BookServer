package store

import (
	"context"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

const readingPlacesVersion = 20261222213000

// 20261222213000 gives every place a source. The last report of a Kobo is that
// Kobo's place, so its next one is not taken for a move; what is on the way to
// a Kobo stays so; places go with their Kobo.
func TestMigrationReadingPlaces(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	if err := goose.UpToContext(ctx, db, "migrations", readingPlacesVersion-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	exec(`INSERT INTO kobo_devices (id, name, token, created_at) VALUES (7, 'Libra', 'tok', ?1)`, at)
	exec(`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at)
		SELECT value, 'u' || value, 'B' || value, 'B' || value, ?1, ?1 FROM json_each('[1,2,3,4,5]')`, at)
	exec(`INSERT INTO kobo_reading (book_id, device_id, status, progress_percent, location, last_modified) VALUES
		(1, 7, 'Reading', 42, '{"Value":"kobo.3.1","Type":"KoboSpan","Source":"OEBPS/a.xhtml"}', ?1),
		(2, 7, 'Reading', 5, '{"Value":"kobo.1.2","Type":"KoboSpan","Source":"0d-1!OEBPS!Text/b.xhtml"}', ?1),
		(3, 7, 'Reading', 6, '{"Value":"kobo.1.3","Type":"KoboSpan","Source":"0d-1!!c.xhtml"}', ?1),
		(4, 7, 'Reading', 7, NULL, ?1),
		(5, NULL, 'Reading', 8, '{"Value":"kobo.1.4","Type":"KoboSpan","Source":"d.xhtml"}', ?1)`, at)
	exec(`INSERT INTO kobo_sync_pending (device_id, receipt, kind, item, op, version, kobo_status, sent_at, opened_at, file_sha256)
		VALUES (7, 3, 'book', 'u1', 'put', 'v1', 'Reading', ?1, ?1, 'abc')`, at)

	if err := goose.UpToContext(ctx, db, "migrations", readingPlacesVersion, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	check := func(label, q, want string) {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, q).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", label, got, err, want)
		}
	}
	check("places", `SELECT group_concat(book_id || ' ' || source_key || ' ' || file || ' ' || span || ' ' || percent, '; ') FROM (SELECT * FROM reading_places ORDER BY book_id)`,
		"1 7 OEBPS/a.xhtml kobo.3.1 42.0; 2 7 OEBPS/Text/b.xhtml kobo.1.2 5.0; 3 7 c.xhtml kobo.1.3 6.0")
	var placed, reported time.Time
	if err := db.QueryRowContext(ctx, `SELECT at, reported_at FROM reading_places WHERE book_id = 1`).Scan(&placed, &reported); err != nil || !placed.Equal(at) || !reported.Equal(at) {
		t.Errorf("times %v and %v (%v), want %v", placed, reported, err, at)
	}
	const pending = `SELECT receipt || ' ' || item || ' ' || op || ' ' || version || ' ' || kobo_status || ' ' || file_sha256 || ' ' || (opened_at = sent_at) FROM kobo_sync_pending`
	check("on the way", pending, "3 u1 put v1 Reading abc 1")
	exec(`INSERT INTO kobo_sync_pending (device_id, receipt, kind, item, op, kobo_status, sent_at, place_at) VALUES (7, 4, 'book', 'u1', 'place', 'Reading', ?1, ?1)`, at)
	if _, err := db.ExecContext(ctx, `INSERT INTO kobo_sync_pending (device_id, receipt, kind, item, op, sent_at) VALUES (7, 5, 'book', 'u1', 'nonsense', ?1)`, at); err == nil {
		t.Error("an unknown kind of entry was taken")
	}
	exec(`INSERT INTO reading_places (book_id, source_key, file, span, at) VALUES (1, -1, 'a.xhtml', 'kobo.1.1', ?1)`, at)

	// Back: what the earlier version does not know goes.
	if err := goose.DownToContext(ctx, db, "migrations", readingPlacesVersion-1); err != nil {
		t.Fatal(err)
	}
	check("on the way, back again", pending, "3 u1 put v1 Reading abc 1")
	if err := goose.UpToContext(ctx, db, "migrations", readingPlacesVersion, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	exec(`DELETE FROM kobo_devices WHERE id = 7`)
	check("places after the Kobo was deleted", `SELECT group_concat(source_key) FROM reading_places`, "-1")
}
