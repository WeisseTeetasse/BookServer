package store

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

// migrationName is the documented form: <UTC timestamp>_<name>.sql.
var migrationName = regexp.MustCompile(`^(\d{14})_[a-z0-9]+(?:_[a-z0-9]+)*\.sql$`)

// migrationVersions returns the embedded migrations' versions, oldest first.
func migrationVersions(t *testing.T) []int64 {
	t.Helper()
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	var out []int64
	for _, e := range entries {
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		v, _ := strconv.ParseInt(m[1], 10, 64)
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// rawDB opens an empty SQLite file without running the migrations, with the
// pragmas the store uses.
func rawDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "m.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	goose.SetBaseFS(migrations)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { goose.SetLogger(gooseLogger{}) })
	return db
}

// schema describes every table, index, trigger and view with its columns,
// so two states can be compared without depending on how SQLite rewrote
// the CREATE statements (ALTER TABLE, RENAME).
func schema(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT type, name, tbl_name FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%' AND name != 'goose_db_version' ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	type obj struct{ typ, name, tbl string }
	var objs []obj
	for rows.Next() {
		var o obj
		if err := rows.Scan(&o.typ, &o.name, &o.tbl); err != nil {
			t.Fatal(err)
		}
		objs = append(objs, o)
	}
	rows.Close()
	var out []string
	for _, o := range objs {
		line := o.typ + " " + o.name + " on " + o.tbl
		if o.typ == "table" || o.typ == "view" {
			cr, err := db.Query(`SELECT name, type, "notnull", COALESCE(dflt_value, ''), pk FROM pragma_table_xinfo(?)`, o.name)
			if err != nil {
				t.Fatal(err)
			}
			var cols []string
			for cr.Next() {
				var name, typ, dflt string
				var notnull, pk int
				if err := cr.Scan(&name, &typ, &notnull, &dflt, &pk); err != nil {
					t.Fatal(err)
				}
				cols = append(cols, fmt.Sprintf("%s %s nn=%d d=%s pk=%d", name, typ, notnull, dflt, pk))
			}
			cr.Close()
			line += " (" + strings.Join(cols, ", ") + ")"
		}
		out = append(out, line)
	}
	return out
}

func dbVersion(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	v, err := goose.GetDBVersionContext(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Migration files are named <UTC timestamp>_<name>.sql with a valid, unique
// timestamp, have an Up and a Down section, and all of them are embedded.
func TestMigrationFileNames(t *testing.T) {
	disk, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if len(disk) != len(embedded) {
		t.Errorf("%d files in migrations/, %d embedded: every migration must end in .sql", len(disk), len(embedded))
	}
	seen := map[string]string{}
	for _, e := range disk {
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			t.Errorf("%s: want <UTC timestamp>_<name>.sql", e.Name())
			continue
		}
		ts, err := time.Parse("20060102150405", m[1])
		if err != nil {
			t.Errorf("%s: timestamp %s is not a valid date and time: %v", e.Name(), m[1], err)
		} else if ts.Year() < 2026 {
			t.Errorf("%s: timestamp %s predates the project", e.Name(), m[1])
		}
		if prev, ok := seen[m[1]]; ok {
			t.Errorf("%s and %s share the timestamp %s", prev, e.Name(), m[1])
		}
		seen[m[1]] = e.Name()
		data, err := fs.ReadFile(migrations, "migrations/"+e.Name())
		if err != nil {
			t.Errorf("%s is not embedded: %v", e.Name(), err)
			continue
		}
		up := strings.Index(string(data), "-- +goose Up")
		down := strings.Index(string(data), "-- +goose Down")
		if up < 0 || down < 0 || down < up {
			t.Errorf("%s: want a -- +goose Up section followed by a -- +goose Down section (up at %d, down at %d)", e.Name(), up, down)
		}
	}
}

// Every migration applies on an empty database, and each Down section
// restores exactly the schema before its Up, so the Up applies again.
func TestMigrationsUpDownEachStep(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	versions := migrationVersions(t)
	if len(versions) == 0 {
		t.Fatal("no migrations found")
	}
	before := schema(t, db)
	prev := int64(0)
	for _, v := range versions {
		if err := goose.UpByOneContext(ctx, db, "migrations", goose.WithAllowMissing()); err != nil {
			t.Fatalf("up to %d: %v", v, err)
		}
		if got := dbVersion(t, db); got != v {
			t.Fatalf("after up: version %d, want %d", got, v)
		}
		after := schema(t, db)
		if len(after) == 0 {
			t.Fatalf("no schema after migration %d", v)
		}
		if err := goose.DownContext(ctx, db, "migrations"); err != nil {
			t.Fatalf("down from %d: %v", v, err)
		}
		if got := dbVersion(t, db); got != prev {
			t.Fatalf("after down from %d: version %d, want %d", v, got, prev)
		}
		if got := schema(t, db); !slices.Equal(got, before) {
			t.Fatalf("down from %d does not restore the schema before it:\n got %v\nwant %v", v, got, before)
		}
		if err := goose.UpByOneContext(ctx, db, "migrations", goose.WithAllowMissing()); err != nil {
			t.Fatalf("up to %d again: %v", v, err)
		}
		if got := schema(t, db); !slices.Equal(got, after) {
			t.Fatalf("up to %d twice gives another schema:\n got %v\nwant %v", v, got, after)
		}
		before, prev = after, v
	}
}

// Migrating all the way down to zero leaves no tables behind, and the full
// set applies again afterwards; the final schema has no dangling foreign keys.
func TestMigrationsDownToZeroAndUp(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	versions := migrationVersions(t)
	last := versions[len(versions)-1]
	if err := goose.UpContext(ctx, db, "migrations", goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	full := schema(t, db)
	if err := goose.DownToContext(ctx, db, "migrations", 0); err != nil {
		t.Fatalf("down to 0: %v", err)
	}
	if got := schema(t, db); len(got) != 0 {
		t.Fatalf("objects left after migrating down to 0: %v", got)
	}
	if err := goose.UpContext(ctx, db, "migrations", goose.WithAllowMissing()); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if got := dbVersion(t, db); got != last {
		t.Fatalf("version %d, want %d", got, last)
	}
	if got := schema(t, db); !slices.Equal(got, full) {
		t.Fatalf("schema after down and up differs:\n got %v\nwant %v", got, full)
	}

	// Every foreign key points at a table that exists.
	tables := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables[n] = true
	}
	rows.Close()
	for tbl := range tables {
		fr, err := db.Query(`SELECT "table" FROM pragma_foreign_key_list(?)`, tbl)
		if err != nil {
			t.Fatal(err)
		}
		for fr.Next() {
			var ref string
			fr.Scan(&ref)
			if !tables[ref] {
				t.Errorf("%s has a foreign key to missing table %s", tbl, ref)
			}
		}
		fr.Close()
	}
	var ok string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity check: %q %v", ok, err)
	}
}

// Opening a migrated database again changes nothing and keeps the data.
func TestOpenTwice(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if _, err := s.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at)
		VALUES (1, 'u1', 'Kept', 'Kept', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	v1 := dbVersion(t, s.W)
	s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer s.Close()
	if v2 := dbVersion(t, s.W); v2 != v1 {
		t.Fatalf("version changed from %d to %d", v1, v2)
	}
	var title string
	if err := s.R.QueryRowContext(ctx, `SELECT title FROM books WHERE id = 1`).Scan(&title); err != nil || title != "Kept" {
		t.Fatalf("book after reopening: %q %v", title, err)
	}
	// The reader pool cannot write.
	if _, err := s.R.ExecContext(ctx, `DELETE FROM books`); err == nil {
		t.Fatal("the reader pool accepted a write")
	}
}

// Out-of-order migrations: a database that already has newer migrations
// gets an older one that was merged later applied when the store opens.
// (The log table's migration stands in for it: nothing else depends on it.)
func TestOpenAppliesMissingOlderMigration(t *testing.T) {
	ctx := context.Background()
	const older = "20261216171000_logs.sql"
	data, err := fs.ReadFile(migrations, "migrations/"+older)
	if err != nil {
		t.Fatalf("%s: %v (update this test if the migration was renamed)", older, err)
	}
	version, _ := strconv.ParseInt(older[:14], 10, 64)
	versions := migrationVersions(t)
	if versions[len(versions)-1] <= version {
		t.Fatalf("%s must not be the newest migration for this test", older)
	}
	path := filepath.Join(t.TempDir(), "m.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	// Take it out again by hand, as if it had never run.
	_, down, _ := strings.Cut(string(data), "-- +goose Down")
	if _, err := s.W.ExecContext(ctx, down); err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.ExecContext(ctx, `DELETE FROM goose_db_version WHERE version_id = ?`, version); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("open with a missing older migration: %v", err)
	}
	defer s.Close()
	var n int
	if err := s.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM goose_db_version WHERE version_id = ? AND is_applied = 1`, version).Scan(&n); err != nil || n != 1 {
		t.Fatalf("migration %d recorded %d times (%v), want once", version, n, err)
	}
	if _, err := s.R.ExecContext(ctx, `SELECT COUNT(*) FROM log_entries`); err != nil {
		t.Fatalf("table of the missing migration: %v", err)
	}
}

// A Kobo that was limited to some shelves gets every book after 20261217183100
// (owner's rule, 2026-12-17: every Kobo gets every book).
func TestMigrationKoboAllBooks(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	if err := goose.UpToContext(ctx, db, "migrations", 20261217183000, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO kobo_devices (id, token, name, only_shelves, created_at) VALUES
		(1, 'a', 'Libra', '[3,5]', '2026-12-01 10:00:00'), (2, 'b', 'Clara', NULL, '2026-12-01 10:00:00')`); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, db, "migrations", goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM kobo_devices WHERE only_shelves IS NULL`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("devices with every book: %d %v, want 2", n, err)
	}
}

// Books already taken off Hardcover before 20261217184500 count as removed
// at their last comparison; others have no removal time.
func TestMigrationHCSyncRemovedAt(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	if err := goose.UpToContext(ctx, db, "migrations", 20261217184400, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES
		(1, 'u1', 'A', 'A', '2026-12-01 10:00:00', '2026-12-01 10:00:00'), (2, 'u2', 'B', 'B', '2026-12-01 10:00:00', '2026-12-01 10:00:00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO hc_sync_base (book_id, hc_book_id, status, synced_at) VALUES
		(1, 100, '', '2026-12-10 09:00:00'), (2, 200, 'reading', '2026-12-11 09:00:00')`); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, db, "migrations", goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	rows, err := db.Query(`SELECT book_id, COALESCE(CAST(removed_at AS TEXT), 'NULL') FROM hc_sync_base`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var v string
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		got[id] = v
	}
	if got[1] != "2026-12-10 09:00:00" || got[2] != "NULL" {
		t.Fatalf("removed_at: %v", got)
	}
}

// BS-30: the totals Kobos reported before minutes were counted per Kobo are
// taken over, so the next report logs only what was read since.
func TestMigrationKoboMinutesPerDevice(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	if err := goose.UpToContext(ctx, db, "migrations", 20261219131600, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES
			(1, 'a', 'A', 'a', '2026-12-01', '2026-12-01'), (2, 'b', 'B', 'b', '2026-12-01', '2026-12-01'), (3, 'c', 'C', 'c', '2026-12-01', '2026-12-01')`,
		`INSERT INTO kobo_devices (id, token, name, created_at) VALUES (7, 'tok', 'Libra', '2026-12-01')`,
		`INSERT INTO kobo_reading (book_id, device_id, status, spent_minutes, last_modified) VALUES
			(1, 7, 'Reading', 110, '2026-12-02'), (2, NULL, 'Reading', 30, '2026-12-02'), (3, 7, 'Reading', NULL, '2026-12-02')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := goose.UpContext(ctx, db, "migrations", goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRowContext(ctx, `SELECT group_concat(book_id || ':' || device_key || ':' || spent_minutes, ' ')
		FROM (SELECT * FROM kobo_device_minutes ORDER BY book_id)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "1:7:110 2:0:30"; got != want {
		t.Errorf("totals %q, want %q", got, want)
	}
}

// Highlights from before 20261220084900 are kept, none marked as restored,
// through the migration, its Down and the Up again.
func TestMigrationHighlightRestored(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	const version = 20261220084900
	if err := goose.UpToContext(ctx, db, "migrations", version-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (1, 'a', 'A', 'a', '2026-12-01', '2026-12-01')`,
		`INSERT INTO annotations (id, kobo_id, book_id, kind, text, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at, deleted_by) VALUES
			(1, 'k1', 1, 'highlight', 'one', '{}', '2026-12-01', '2026-12-01', '2026-12-01', NULL, NULL),
			(2, 'k2', 1, 'highlight', 'two', '{}', '2026-12-01', '2026-12-01', '2026-12-01', '2026-12-02', 'kobo')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step, query, want string) {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: %q %v, want %q", step, got, err, want)
		}
	}
	const marks = `SELECT group_concat(text || ':' || COALESCE(deleted_by, '-') || ':' || restored, ' ') FROM (SELECT * FROM annotations ORDER BY id)`
	if err := goose.UpToContext(ctx, db, "migrations", version, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	check("up", marks, "one:-:0 two:kobo:0")
	if err := goose.DownToContext(ctx, db, "migrations", version-1); err != nil {
		t.Fatal(err)
	}
	check("down", `SELECT group_concat(text, ' ') FROM (SELECT * FROM annotations ORDER BY id)`, "one two")
	if err := goose.UpToContext(ctx, db, "migrations", version, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	check("up again", marks, "one:-:0 two:kobo:0")
}

// 20261221110000 turns an author list stored as a JSON string (the broken
// "keep the new edition" snapshot) back into an array, and leaves good
// rows, other strings and non-JSON rows as they were.
func TestMigrationRepairFileAuthors(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	const version = 20261221110000
	if err := goose.UpToContext(ctx, db, "migrations", version-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	rows := map[int]string{
		1: `{"title":"FF3 Assassin’s Fate","authors":"[\"Hobb Robin\"]","series":"","hadCover":true}`,
		2: `{"title":"Fool's Assassin","authors":["Robin Hobb"],"hadCover":true}`,
		3: `{"title":"Odd","authors":"Robin Hobb","hadCover":false}`,
		4: `{"title":"Two","authors":"[\"A\",\"B\"]"}`,
		5: `not json`,
	}
	for id, fv := range rows {
		for _, q := range []string{
			`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?1, 'u' || ?1, 'T', 't', '2026-12-01', '2026-12-01')`,
			`INSERT INTO book_metadata (book_id, source, file_values, applied_at) VALUES (?1, 'hardcover', ?2, '2026-12-01')`,
		} {
			if _, err := db.ExecContext(ctx, q, id, fv); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := goose.UpToContext(ctx, db, "migrations", version, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	want := map[int]string{
		1: `{"title":"FF3 Assassin’s Fate","authors":["Hobb Robin"],"series":"","hadCover":true}`,
		2: rows[2],
		3: rows[3],
		4: `{"title":"Two","authors":["A","B"]}`,
		5: rows[5],
	}
	for id, w := range want {
		var got string
		if err := db.QueryRowContext(ctx, `SELECT file_values FROM book_metadata WHERE book_id = ?`, id).Scan(&got); err != nil || got != w {
			t.Fatalf("book %d: %s %v, want %s", id, got, err, w)
		}
	}
}

// 20261222090000 adds language, publisher and ISBN to the stored file
// details, from the columns nothing had changed until then.
func TestMigrationBookEdits(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	const version = 20261222090000
	if err := goose.UpToContext(ctx, db, "migrations", version-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO books (id, uuid, title, sort_title, language, publisher, isbn, added_at, updated_at) VALUES (1, 'u1', 'T', 't', 'de', 'Heyne', '9780547773742', '2026-12-01', '2026-12-01')`,
		`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (2, 'u2', 'T', 't', '2026-12-01', '2026-12-01'), (3, 'u3', 'T', 't', '2026-12-01', '2026-12-01')`,
		`INSERT INTO book_metadata (book_id, source, file_values, applied_at) VALUES
			(1, 'hardcover', '{"title":"One","authors":["A"],"hadCover":true}', '2026-12-01'),
			(2, 'file', '{"title":"Two","authors":[],"hadCover":false}', '2026-12-01'), (3, 'file', 'not json', '2026-12-01')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want ...string) {
		t.Helper()
		for i, w := range want {
			var got string
			if err := db.QueryRowContext(ctx, `SELECT file_values FROM book_metadata WHERE book_id = ?`, i+1).Scan(&got); err != nil || got != w {
				t.Fatalf("book %d: %s %v, want %s", i+1, got, err, w)
			}
		}
	}
	if err := goose.UpToContext(ctx, db, "migrations", version, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	check(`{"title":"One","authors":["A"],"hadCover":true,"language":"de","publisher":"Heyne","isbn":"9780547773742"}`,
		`{"title":"Two","authors":[],"hadCover":false,"language":"","publisher":"","isbn":""}`, "not json")
	if err := goose.DownToContext(ctx, db, "migrations", version-1); err != nil {
		t.Fatal(err)
	}
	check(`{"title":"One","authors":["A"],"hadCover":true}`, `{"title":"Two","authors":[],"hadCover":false}`, "not json")
}

// 20261222140000 notes which file a Kobo has: the present one, unless it came
// after the last sync.
func TestMigrationKoboFileSent(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	const version = 20261222140000
	if err := goose.UpToContext(ctx, db, "migrations", version-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	const synced = "2026-12-19 19:34:00.2 +0000 UTC"
	for _, q := range []string{
		`INSERT INTO kobo_devices (id, token, name, created_at) VALUES (1, 'tok', 'Libra', '2026-12-01')`,
		`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES
			(1, 'both', 'T', 't', '2026-12-01', '2026-12-01'), (2, 'epub', 'T', 't', '2026-12-01', '2026-12-01'),
			(3, 'replaced', 'T', 't', '2026-12-01', '2026-12-01')`,
		`INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES
			(1, 'epub', 'a', 1, 'a-epub', '2026-12-18 10:00:00 +0000 UTC'), (1, 'kepub', 'b', 1, 'a-kepub', '2026-12-18 10:00:05 +0000 UTC'),
			(2, 'epub', 'c', 1, 'b-epub', '2026-12-18 10:00:00 +0000 UTC'),
			(3, 'kepub', 'd', 1, 'c-new', '2026-12-21 10:00:00 +0000 UTC')`,
		`INSERT INTO kobo_device_books (device_id, book_uuid, version, synced_at) VALUES
			(1, 'both', 'v', '` + synced + `'), (1, 'epub', 'v', '` + synced + `'), (1, 'replaced', 'v', '` + synced + `'), (1, 'deleted', 'v', '` + synced + `')`,
		`INSERT INTO kobo_sync_pending (device_id, receipt, kind, item, op, version, sent_at) VALUES
			(1, 1, 'book', 'both', 'put', 'v', '` + synced + `'), (1, 1, 'book', 'epub', 'status', NULL, '` + synced + `'), (1, 1, 'tag', 'both', 'put', 'v', '` + synced + `')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := goose.UpToContext(ctx, db, "migrations", version, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	check := func(query, want string) {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", query, got, err, want)
		}
	}
	check(`SELECT group_concat(book_uuid || '=' || COALESCE(file_sha256, '?'), ' ') FROM (SELECT * FROM kobo_device_books ORDER BY book_uuid)`,
		"both=a-kepub deleted=? epub=b-epub replaced=?")
	check(`SELECT group_concat(kind || ' ' || op || '=' || COALESCE(file_sha256, '?'), ' ') FROM (SELECT * FROM kobo_sync_pending ORDER BY kind, op)`,
		"book put=a-kepub book status=? tag put=?")
	if err := goose.DownToContext(ctx, db, "migrations", version-1); err != nil {
		t.Fatal(err)
	}
	check("SELECT count(*) FROM kobo_device_books", "4")
}

// 20261222160500 notes the picture an automatic Hardcover cover came from
// where that is certain, and puts ISBNs found inside books into the file's
// details, except where the owner set the ISBN.
func TestMigrationAutoCoverURL(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	const version = 20261222160500
	if err := goose.UpToContext(ctx, db, "migrations", version-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	const before, applied, after = "2026-12-19 10:00:00.2 +0000 UTC", "2026-12-19 10:00:00.31 +0000 UTC", "2026-12-20 09:00:00 +0000 UTC"
	for _, q := range []string{
		`INSERT INTO books (id, uuid, title, sort_title, isbn, added_at, updated_at) VALUES
			(1, 'u1', 'T', 't', 'found', '2026-12-01', '2026-12-01'), (2, 'u2', 'T', 't', 'mine', '2026-12-01', '2026-12-01'),
			(3, 'u3', 'T', 't', 'other', '2026-12-01', '2026-12-01'), (4, 'u4', 'T', 't', NULL, '2026-12-01', '2026-12-01')`,
		`INSERT INTO book_edits (book_id, edits, updated_at) VALUES (1, '{"title":"X"}', '2026-12-01'), (2, '{"isbn":"mine"}', '2026-12-01')`,
		`INSERT INTO hc_books (id, title, image_url, fetched_at) VALUES (10, 'T', 'a.jpg', '` + before + `'), (11, 'T', 'b.jpg', '` + after + `')`,
		`INSERT INTO book_metadata (book_id, source, hc_book_id, hc_cover, cover_url, file_values, applied_at) VALUES
			(1, 'hardcover', 10, 1, NULL, '{"isbn":""}', '` + applied + `'), (2, 'hardcover', 11, 1, NULL, '{"title":"T"}', '` + applied + `'),
			(3, 'hardcover', 10, 1, 'chosen.jpg', '{"isbn":"file"}', '` + applied + `'), (4, 'hardcover', 10, 0, NULL, 'not json', '` + applied + `')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := goose.UpToContext(ctx, db, "migrations", version, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRowContext(ctx, `SELECT group_concat(COALESCE(auto_cover_url, '-') || ' ' || file_values, '; ') FROM (SELECT * FROM book_metadata ORDER BY book_id)`).Scan(&got); err != nil ||
		got != `a.jpg {"isbn":"found"}; - {"title":"T"}; - {"isbn":"file"}; - not json` {
		t.Fatalf("%s %v", got, err)
	}
	if err := goose.DownToContext(ctx, db, "migrations", version-1); err != nil {
		t.Fatal(err)
	}
}

// 20261224090000 keeps the cover ids the Kobos have, and starts the requests
// for missing covers over.
func TestMigrationKoboCoverIDs(t *testing.T) {
	ctx := context.Background()
	db := rawDB(t)
	const version = 20261224090000
	if err := goose.UpToContext(ctx, db, "migrations", version-1, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO kobo_devices (id, token, name, created_at) VALUES (1, 'tok', 'Libra', '2026-12-01')`,
		`INSERT INTO kobo_device_covers (device_id, book_uuid, cover_version, attempt, fetched, offered_at) VALUES
			(1, 'a', 2, 0, 1, '2026-12-22'), (1, 'b', 3, 3, 0, '2026-12-22'), (1, 'c', 1, 2, 1, '2026-12-22'), (1, 'd', 4, 0, 0, '2026-12-22')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := goose.UpToContext(ctx, db, "migrations", version, goose.WithAllowMissing()); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRowContext(ctx, `SELECT group_concat(image_id || ' ' || attempt || ' ' || fetched, ', ') FROM (SELECT * FROM kobo_device_covers ORDER BY book_uuid)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "a-2 0 1, b-3-3 0 0, c-1-2 2 1, d-4 0 0"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if err := goose.DownToContext(ctx, db, "migrations", version-1); err != nil {
		t.Fatal(err)
	}
}
