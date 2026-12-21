package highlights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

type hlEnv struct {
	s  *Service
	st *store.Store

	mu      sync.Mutex
	changed []int64 // book ids passed to Changed
}

func (e *hlEnv) changes() []int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]int64(nil), e.changed...)
}

// hlSetup: book 1 "Alpha" (linked to Hardcover 501), book 2 "Beta", one Kobo.
func hlSetup(t *testing.T) *hlEnv {
	t.Helper()
	ctx := context.Background()
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := storetest.Open(ctx, paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Now().UTC()
	if _, err := st.W.ExecContext(ctx, `
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ann Author', 'Author, Ann'), (2, 'Bob Writer', 'Writer, Bob');
		INSERT INTO books (id, uuid, title, sort_title, hardcover_id, added_at, updated_at) VALUES
			(1, 'u1', 'Alpha', 'Alpha', 501, ?1, ?1),
			(2, 'u2', 'Beta', 'Beta', NULL, ?1, ?1);
		INSERT INTO book_authors (book_id, author_id) VALUES (1, 1), (2, 2);
		INSERT INTO kobo_devices (id, token, name, created_at) VALUES (1, 'tok', 'Libra', ?1);`, now); err != nil {
		t.Fatal(err)
	}
	e := &hlEnv{st: st}
	e.s = &Service{Store: st, Paths: paths, Changed: func(ids []int64) {
		e.mu.Lock()
		e.changed = append(e.changed, ids...)
		e.mu.Unlock()
	}}
	return e
}

// kann describes a Kobo annotation for tests.
type kann struct {
	id, typ, text, mod string
	note               *string
	chapter, file      string
	progress           *float64
	startPath          string
}

func (a kann) raw() json.RawMessage {
	span := map[string]any{"chapterFilename": a.file, "chapterTitle": a.chapter, "startPath": a.startPath, "startChar": 0}
	if a.progress != nil {
		span["chapterProgress"] = *a.progress
	}
	m := map[string]any{
		"id": a.id, "type": a.typ, "highlightedText": a.text, "clientLastModifiedUtc": a.mod,
		"location": map[string]any{"span": span}, "attachments": map[string]any{"kept": true}, "context": nil,
	}
	if a.note != nil {
		m["noteText"] = *a.note
	}
	data, _ := json.Marshal(m)
	return data
}

func raws(as ...kann) []json.RawMessage {
	out := make([]json.RawMessage, len(as))
	for i, a := range as {
		out[i] = a.raw()
	}
	return out
}

func strp(s string) *string   { return &s }
func f64p(f float64) *float64 { return &f }

type annRow struct {
	ID        int64
	BookID    int64
	Kind      string
	Text      string
	Note      sql.NullString
	File      sql.NullString
	Device    sql.NullInt64
	JSON      string
	Modified  time.Time
	Created   time.Time
	DeletedAt sql.NullTime
	DeletedBy sql.NullString
	Purged    bool
	Starred   bool
	Journal   sql.NullInt64
}

// row reads an annotation by Kobo id; ok is false when there is none.
func (e *hlEnv) row(t *testing.T, koboID string) (annRow, bool) {
	t.Helper()
	var r annRow
	err := e.st.R.QueryRowContext(context.Background(), `SELECT id, book_id, kind, text, note, chapter_file, device_id, kobo_json,
		kobo_modified_at, created_at, deleted_at, deleted_by, purged, starred, hc_journal_id FROM annotations WHERE kobo_id = ?`, koboID).
		Scan(&r.ID, &r.BookID, &r.Kind, &r.Text, &r.Note, &r.File, &r.Device, &r.JSON, &r.Modified, &r.Created,
			&r.DeletedAt, &r.DeletedBy, &r.Purged, &r.Starred, &r.Journal)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return r, true
}

func (e *hlEnv) mustRow(t *testing.T, koboID string) annRow {
	t.Helper()
	r, ok := e.row(t, koboID)
	if !ok {
		t.Fatalf("annotation %s missing", koboID)
	}
	return r
}

func (e *hlEnv) count(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.st.R.QueryRow(`SELECT COUNT(*) FROM annotations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func hids(hs []Highlight) []int64 {
	out := []int64{}
	for _, h := range hs {
		out = append(out, h.ID)
	}
	return out
}

const (
	mod1 = "2026-12-01T10:00:00.1234567Z"
	mod2 = "2026-12-02T10:00:00.0000000Z"
	mod0 = "2026-11-30T10:00:00.0000000Z"
)

// FromKobo stores each Kobo annotation once: the same copy again changes nothing, a later one updates it, an older one is ignored; kinds follow the Kobo's type.
func TestFromKoboUpsert(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	first := []kann{
		{id: "k1", typ: "highlight", text: "  The first line.  ", mod: mod1, file: "OEBPS/ch1.xhtml", chapter: "One", progress: f64p(0.4)},
		{id: "k2", typ: "dogear", mod: mod1, startPath: "OEBPS/ch2.xhtml#kobo.3.1"},
		{id: "k3", typ: "note", text: "Noted words", note: strp(" my thought "), mod: mod1},
		{id: "k4", typ: "Highlight", text: "Upper case type", mod: mod1},
	}
	n, err := e.s.FromKobo(ctx, 1, 1, append(raws(first...), json.RawMessage(`{"type":"highlight"}`), json.RawMessage(`not json`)))
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 || e.count(t) != 4 {
		t.Fatalf("stored %d (%d rows), want the 4 readable ones", n, e.count(t))
	}
	if c := e.changes(); !slices.Equal(c, []int64{1}) {
		t.Fatalf("changed = %v, want book 1 once", c)
	}
	k1 := e.mustRow(t, "k1")
	if k1.Kind != "highlight" || k1.Text != "The first line." || k1.BookID != 1 || k1.Device.Int64 != 1 {
		t.Errorf("k1 = %+v", k1)
	}
	if want := time.Date(2026, 12, 1, 10, 0, 0, 123456700, time.UTC); !k1.Modified.Equal(want) {
		t.Errorf("k1 modified %v, want %v", k1.Modified, want)
	}
	if k1.JSON != string(first[0].raw()) {
		t.Errorf("kobo_json not kept as sent:\n%s\n%s", k1.JSON, first[0].raw())
	}
	if k2 := e.mustRow(t, "k2"); k2.Kind != "bookmark" || k2.File.String != "OEBPS/ch2.xhtml" {
		t.Errorf("dogear: %+v", k2)
	}
	if k3 := e.mustRow(t, "k3"); k3.Kind != "note" || k3.Note.String != "my thought" {
		t.Errorf("note: %+v", k3)
	}
	if k4 := e.mustRow(t, "k4"); k4.Kind != "highlight" {
		t.Errorf("type in another case: %+v", k4)
	}

	// The same annotations again: nothing changes.
	n, err = e.s.FromKobo(ctx, 1, 1, raws(first...))
	if err != nil || n != 0 || e.count(t) != 4 || len(e.changes()) != 1 {
		t.Fatalf("repeat: n=%d rows=%d changes=%v err=%v", n, e.count(t), e.changes(), err)
	}

	// A later copy updates; an older one is ignored.
	newer := first[0]
	newer.text, newer.mod = "The first line, longer.", mod2
	if n, err = e.s.FromKobo(ctx, 1, 1, raws(newer)); err != nil || n != 1 {
		t.Fatalf("newer: %d %v", n, err)
	}
	older := first[0]
	older.text, older.mod = "Stale text", mod0
	if n, err = e.s.FromKobo(ctx, 1, 1, raws(older)); err != nil || n != 0 {
		t.Fatalf("older: %d %v", n, err)
	}
	if k1 := e.mustRow(t, "k1"); k1.Text != "The first line, longer." || k1.JSON != string(newer.raw()) || e.count(t) != 4 {
		t.Errorf("after newer and older copies: %+v", k1)
	}

	// A note with a typed note but type "highlight" is a note.
	if _, err := e.s.FromKobo(ctx, 0, 2, raws(kann{id: "k5", typ: "highlight", text: "x", note: strp("typed"), mod: mod1})); err != nil {
		t.Fatal(err)
	}
	if k5 := e.mustRow(t, "k5"); k5.Kind != "note" || k5.BookID != 2 || k5.Device.Valid {
		t.Errorf("k5 = %+v", k5)
	}
}

// Deleted on the Kobo means into the 30-day trash (not gone), out of what Kobos get, and Restore brings it back.
func TestDeletedOnKoboGoesToTrash(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	if _, err := e.s.FromKobo(ctx, 1, 1, raws(
		kann{id: "k1", typ: "highlight", text: "one", mod: mod1},
		kann{id: "k2", typ: "highlight", text: "two", mod: mod1})); err != nil {
		t.Fatal(err)
	}
	before := len(e.changes())
	n, err := e.s.DeletedOnKobo(ctx, 1, []string{"k1", "unknown"})
	if err != nil || n != 1 {
		t.Fatalf("deleted %d %v", n, err)
	}
	if len(e.changes()) != before+1 {
		t.Errorf("no change notification")
	}
	k1, ok := e.row(t, "k1")
	if !ok || !k1.DeletedAt.Valid || k1.DeletedBy.String != "kobo" {
		t.Fatalf("k1 after Kobo deletion: %+v (exists %v)", k1, ok)
	}
	if n, _ := e.s.DeletedOnKobo(ctx, 1, []string{"k1"}); n != 0 {
		t.Errorf("deleting again counted %d", n)
	}
	live, total, _ := e.s.List(ctx, Query{})
	trash, _, _ := e.s.List(ctx, Query{Trash: true})
	if total != 1 || len(live) != 1 || live[0].Text != "two" || len(trash) != 1 || trash[0].ID != k1.ID {
		t.Fatalf("live %v trash %v", hids(live), hids(trash))
	}
	if trash[0].DeletedBy == nil || *trash[0].DeletedBy != "kobo" || trash[0].DeletedAt == nil {
		t.Errorf("trash entry %+v", trash[0])
	}
	set, _, _ := e.s.KoboSet(ctx, 1)
	if len(set) != 1 {
		t.Errorf("Kobo set has %d, want only the one not deleted on the Kobo", len(set))
	}

	h, err := e.s.Restore(ctx, k1.ID)
	if err != nil || h.DeletedAt != nil || h.DeletedBy != nil {
		t.Fatalf("restore: %+v %v", h, err)
	}
	if live, _, _ = e.s.List(ctx, Query{}); len(live) != 2 {
		t.Errorf("after restore: %v", hids(live))
	}
	if _, err := e.s.Restore(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("restore unknown: %v", err)
	}
}

// A delete here goes to the trash and never changes the Kobo: Kobos still get it, and a newer Kobo copy keeps it deleted here.
func TestUserDeleteStaysForKobo(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	a := kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	if _, err := e.s.FromKobo(ctx, 1, 1, raws(a)); err != nil {
		t.Fatal(err)
	}
	set1, tag1, _ := e.s.KoboSet(ctx, 1)
	id := e.mustRow(t, "k1").ID
	if err := e.s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Delete(ctx, id); err != nil {
		t.Errorf("second delete: %v", err)
	}
	r := e.mustRow(t, "k1")
	if !r.DeletedAt.Valid || r.DeletedBy.String != "user" {
		t.Fatalf("after delete: %+v", r)
	}
	if trash, _, _ := e.s.List(ctx, Query{Trash: true}); len(trash) != 1 {
		t.Errorf("not in the trash: %v", hids(trash))
	}
	set2, tag2, _ := e.s.KoboSet(ctx, 1)
	if len(set2) != 1 || string(set2[0]) != string(set1[0]) || tag2 != tag1 {
		t.Errorf("a delete here changed what the Kobo gets: %d items, etag %s -> %s", len(set2), tag1, tag2)
	}

	b := a
	b.text, b.mod = "one, edited on the Kobo", mod2
	if _, err := e.s.FromKobo(ctx, 1, 1, raws(b)); err != nil {
		t.Fatal(err)
	}
	r = e.mustRow(t, "k1")
	if r.DeletedBy.String != "user" || !r.DeletedAt.Valid || r.JSON != string(b.raw()) {
		t.Errorf("newer Kobo copy of a deleted highlight: %+v", r)
	}
	if live, _, _ := e.s.List(ctx, Query{}); len(live) != 0 {
		t.Errorf("deleted highlight is back: %v", hids(live))
	}
	if err := e.s.Delete(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete unknown: %v", err)
	}
}

// KoboSet hands back exactly what the Kobos sent, and its ETag changes only when that set changes.
func TestKoboSetETag(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	set, tag0, err := e.s.KoboSet(ctx, 1)
	if err != nil || len(set) != 0 || tag0 == "" {
		t.Fatalf("empty set: %v %q %v", set, tag0, err)
	}
	a := kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	b := kann{id: "k2", typ: "note", text: "two", note: strp("n"), mod: mod1}
	e.s.FromKobo(ctx, 1, 1, raws(a, b))
	e.s.FromKobo(ctx, 1, 2, raws(kann{id: "other", typ: "highlight", text: "other book", mod: mod1}))
	set, tag1, _ := e.s.KoboSet(ctx, 1)
	got := []string{}
	for _, r := range set {
		got = append(got, string(r))
	}
	slices.Sort(got)
	want := []string{string(a.raw()), string(b.raw())}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("set = %v\nwant %v", got, want)
	}
	if _, again, _ := e.s.KoboSet(ctx, 1); again != tag1 || tag1 == tag0 {
		t.Fatalf("etag %q then %q (empty %q)", tag1, again, tag0)
	}
	// Starring is ours, not the Kobo's: same set.
	e.s.SetStarred(ctx, e.mustRow(t, "k1").ID, true)
	if _, tag, _ := e.s.KoboSet(ctx, 1); tag != tag1 {
		t.Errorf("starring changed the etag")
	}
	a.text, a.mod = "one, edited", mod2
	e.s.FromKobo(ctx, 1, 1, raws(a))
	_, tag2, _ := e.s.KoboSet(ctx, 1)
	if tag2 == tag1 {
		t.Errorf("edit on the Kobo kept the etag")
	}
	e.s.DeletedOnKobo(ctx, 1, []string{"k2"})
	set, tag3, _ := e.s.KoboSet(ctx, 1)
	if tag3 == tag2 || len(set) != 1 {
		t.Errorf("after Kobo deletion: %d items, etag changed %v", len(set), tag3 != tag2)
	}
}

// ReplaceFromKobo takes the Kobo cloud's set as complete: missing annotations of that book go to the trash, other books stay.
func TestReplaceFromKobo(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	a := kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	b := kann{id: "k2", typ: "highlight", text: "two", mod: mod1}
	c := kann{id: "k3", typ: "highlight", text: "three", mod: mod1}
	e.s.FromKobo(ctx, 1, 1, raws(a, b, c))
	e.s.FromKobo(ctx, 1, 2, raws(kann{id: "o1", typ: "highlight", text: "other", mod: mod1}))
	n, err := e.s.ReplaceFromKobo(ctx, 1, 1, raws(a, c))
	if err != nil || n != 1 {
		t.Fatalf("replace: %d %v", n, err)
	}
	if k2 := e.mustRow(t, "k2"); k2.DeletedBy.String != "kobo" || !k2.DeletedAt.Valid {
		t.Errorf("missing one not trashed: %+v", k2)
	}
	for _, k := range []string{"k1", "k3", "o1"} {
		if r := e.mustRow(t, k); r.DeletedAt.Valid {
			t.Errorf("%s deleted", k)
		}
	}
}

// The Kobo cloud's silence is no deletion (real Kobo, 2026-12-19): an imported highlight it never had stays, with or without
// other highlights in the answer, and an empty answer (a reset Kobo, a book the cloud does not know) trashes nothing at all.
func TestReplaceFromKoboKeepsWhatTheCloudNeverHad(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	imported := kann{id: "imp", typ: "note", text: "imported", note: strp("n"), mod: mod1}
	if n, err := e.s.ImportFromKobo(ctx, 1, raws(imported), map[string]time.Time{}); err != nil || n != 1 {
		t.Fatalf("import: %d %v", n, err)
	}
	a := kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	b := kann{id: "k2", typ: "highlight", text: "two", mod: mod1}
	e.s.FromKobo(ctx, 1, 1, raws(a, b))
	alive := func(step string, want map[string]bool) {
		t.Helper()
		for k, w := range want {
			if r := e.mustRow(t, k); r.DeletedAt.Valid == w {
				t.Errorf("%s: %s kept %v, want %v", step, k, !r.DeletedAt.Valid, w)
			}
		}
	}

	if n, err := e.s.ReplaceFromKobo(ctx, 1, 1, nil); err != nil || n != 0 {
		t.Fatalf("empty answer: %d changes, %v", n, err)
	}
	alive("empty answer", map[string]bool{"imp": true, "k1": true, "k2": true})

	if _, err := e.s.ReplaceFromKobo(ctx, 1, 1, raws(a)); err != nil {
		t.Fatal(err)
	}
	alive("answer without the import", map[string]bool{"imp": true, "k1": true, "k2": false})

	// Once a Kobo has sent its own newer copy, it is like any other. (The same copy counts too: TestSameCopyMarksImportSynced.)
	imported.text, imported.mod = "edited on the Kobo", mod2
	e.s.FromKobo(ctx, 1, 1, raws(imported))
	if _, err := e.s.ReplaceFromKobo(ctx, 1, 1, raws(a)); err != nil {
		t.Fatal(err)
	}
	alive("synced later, then gone", map[string]bool{"imp": false, "k1": true})

	// Deleting on the Kobo itself names the highlight, and still counts, down to the last one.
	if n, err := e.s.DeletedOnKobo(ctx, 1, []string{"k1"}); err != nil || n != 1 {
		t.Fatalf("delete the last one: %d %v", n, err)
	}
	alive("deleted on the Kobo", map[string]bool{"k1": false})
}

// After 30 days in the trash, Kobo deletions are gone for good and deletions here are hidden for good but kept for the Kobo; younger ones stay restorable.
func TestCleanTrash(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old, young := now.AddDate(0, 0, -(TrashDays+1)), now.AddDate(0, 0, -(TrashDays-1))
	for _, r := range []struct {
		kobo, by string
		at       time.Time
	}{{"kobo-old", "kobo", old}, {"kobo-young", "kobo", young}, {"user-old", "user", old}, {"user-young", "user", young}} {
		raw := kann{id: r.kobo, typ: "highlight", text: r.kobo, mod: mod1}.raw()
		if _, err := e.st.W.ExecContext(ctx, `INSERT INTO annotations (kobo_id, book_id, kind, text, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at, deleted_by)
			VALUES (?, 1, 'highlight', ?, ?, ?, ?, ?, ?, ?)`, r.kobo, r.kobo, string(raw), old, old, r.at, r.at, r.by); err != nil {
			t.Fatal(err)
		}
	}
	userOld := e.mustRow(t, "user-old").ID

	if err := e.s.cleanTrash(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.row(t, "kobo-old"); ok {
		t.Error("Kobo deletion older than 30 days kept")
	}
	if r, ok := e.row(t, "user-old"); !ok || !r.Purged {
		t.Errorf("old deletion here: exists %v purged %v, want kept and purged", ok, r.Purged)
	}
	for _, k := range []string{"kobo-young", "user-young"} {
		if r, ok := e.row(t, k); !ok || r.Purged {
			t.Errorf("%s: exists %v purged %v, want still in the trash", k, ok, r.Purged)
		}
	}
	trash, _, _ := e.s.List(ctx, Query{Trash: true})
	if len(trash) != 2 {
		t.Errorf("trash = %v, want the two younger ones", hids(trash))
	}
	if _, err := e.s.Get(ctx, userOld); !errors.Is(err, ErrNotFound) {
		t.Errorf("purged highlight still readable: %v", err)
	}
	set, _, _ := e.s.KoboSet(ctx, 1)
	found := false
	for _, r := range set {
		var a KoboAnnotation
		json.Unmarshal(r, &a)
		found = found || a.ID == "user-old"
	}
	if !found || len(set) != 2 {
		t.Errorf("Kobo set has %d items (user-old there: %v), want user-old and user-young", len(set), found)
	}
	if sum, _ := e.s.Summary(ctx); sum.Trash != 2 || sum.Highlights != 0 {
		t.Errorf("summary %+v", sum)
	}
}

// listData: four highlights and notes plus a bookmark over two books, with fixed creation times.
func listData(t *testing.T, e *hlEnv) map[string]int64 {
	t.Helper()
	ctx := context.Background()
	day := func(d int) time.Time { return time.Date(2026, 1, d, 12, 0, 0, 0, time.UTC) }
	alpha := []kann{
		{id: "k1", typ: "highlight", text: "Growth of 100% in a year", mod: mod1, chapter: "Numbers", progress: f64p(0.8)},
		{id: "k2", typ: "highlight", text: "We sold 1000 copies", mod: mod1, chapter: "Sales", progress: f64p(0.2)},
		{id: "k3", typ: "note", text: "snake_case names", note: strp("remember this"), mod: mod1, chapter: "Code", progress: f64p(0.5)},
		{id: "k4", typ: "dogear", mod: mod1, progress: f64p(0.9)},
	}
	created := map[string]time.Time{"k1": day(1), "k2": day(2), "k3": day(3), "k4": day(4), "k5": day(5)}
	if _, err := e.s.ImportFromKobo(ctx, 1, raws(alpha...), created); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ImportFromKobo(ctx, 2, raws(kann{id: "k5", typ: "highlight", text: "plain words", mod: mod1, progress: f64p(0.1)}), created); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for k := range created {
		ids[k] = e.mustRow(t, k).ID
	}
	return ids
}

// List filters by book, kinds (bookmarks only when asked), starred, search (LIKE wildcards taken literally) and trash, sorts newest/oldest/by book and pages with the full total.
func TestListFilters(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	id := listData(t, e)
	if _, err := e.s.SetStarred(ctx, id["k2"], true); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		q     Query
		want  []string
		total int
	}{
		{"default newest, no bookmarks", Query{}, []string{"k5", "k3", "k2", "k1"}, 4},
		{"oldest", Query{Sort: "oldest"}, []string{"k1", "k2", "k3", "k5"}, 4},
		{"by book and position", Query{Sort: "book"}, []string{"k2", "k3", "k1", "k5"}, 4},
		{"one book", Query{BookID: 2}, []string{"k5"}, 1},
		{"bookmarks", Query{Kinds: []string{"bookmark"}}, []string{"k4"}, 1},
		{"starred", Query{Starred: true}, []string{"k2"}, 1},
		{"percent is literal", Query{Search: "100%"}, []string{"k1"}, 1},
		{"underscore is literal", Query{Search: "_"}, []string{"k3"}, 1},
		{"note text", Query{Search: "remember"}, []string{"k3"}, 1},
		{"book title", Query{Search: "beta"}, []string{"k5"}, 1},
		{"author", Query{Search: "Bob"}, []string{"k5"}, 1},
		{"chapter", Query{Search: "numbers"}, []string{"k1"}, 1},
		{"page", Query{Limit: 2, Offset: 1}, []string{"k3", "k2"}, 4},
	}
	for _, c := range cases {
		hs, total, err := e.s.List(ctx, c.q)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		want := []int64{}
		for _, k := range c.want {
			want = append(want, id[k])
		}
		if !slices.Equal(hids(hs), want) || total != c.total {
			t.Errorf("%s: %v (total %d), want %v (total %d)", c.name, hids(hs), total, want, c.total)
		}
	}
	hs, _, _ := e.s.List(ctx, Query{BookID: 1, Starred: true})
	if len(hs) != 1 || hs[0].BookTitle != "Alpha" || !slices.Equal(hs[0].Authors, []string{"Ann Author"}) || !hs[0].Starred ||
		hs[0].ChapterTitle == nil || *hs[0].ChapterTitle != "Sales" || !hs[0].CreatedAt.Equal(time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("highlight details: %+v", hs)
	}

	// Trash: newest deletion first.
	if err := e.s.Delete(ctx, id["k1"]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.DeletedOnKobo(ctx, 2, []string{"k5"}); err != nil {
		t.Fatal(err)
	}
	trash, total, _ := e.s.List(ctx, Query{Trash: true})
	if !slices.Equal(hids(trash), []int64{id["k5"], id["k1"]}) || total != 2 {
		t.Errorf("trash = %v (%d), want k5 then k1", hids(trash), total)
	}
}

// Summary counts live highlights and notes, their books, starred ones and the trash; SetStarred stars and unstars.
func TestStarredAndSummary(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	id := listData(t, e)
	sum, err := e.s.Summary(ctx)
	if err != nil || sum != (Summary{Highlights: 4, Books: 2, Starred: 0, Trash: 0}) {
		t.Fatalf("summary %+v %v", sum, err)
	}
	h, err := e.s.SetStarred(ctx, id["k3"], true)
	if err != nil || !h.Starred || h.ID != id["k3"] {
		t.Fatalf("star: %+v %v", h, err)
	}
	e.s.SetStarred(ctx, id["k4"], true) // a bookmark does not count
	e.s.Delete(ctx, id["k1"])
	e.s.DeletedOnKobo(ctx, 2, []string{"k5"})
	if sum, _ = e.s.Summary(ctx); sum != (Summary{Highlights: 2, Books: 1, Starred: 1, Trash: 2}) {
		t.Errorf("summary %+v", sum)
	}
	if h, err = e.s.SetStarred(ctx, id["k3"], false); err != nil || h.Starred {
		t.Errorf("unstar: %+v %v", h, err)
	}
	if _, err := e.s.SetStarred(ctx, 9999, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("star unknown: %v", err)
	}
}

// Settings default to no quotes on Hardcover (private if turned on); only the documented values are accepted.
func TestSettings(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	st, err := e.s.Settings(ctx)
	if err != nil || st != (Settings{HardcoverQuotes: "off", HardcoverPrivacy: "private"}) {
		t.Fatalf("defaults %+v %v", st, err)
	}
	want := Settings{HardcoverQuotes: "starred", HardcoverPrivacy: "followers"}
	if _, err := e.s.SetSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Settings{{"some", "private"}, {"all", "friends"}, {"", "public"}} {
		if _, err := e.s.SetSettings(ctx, bad); !errors.Is(err, ErrBadSetting) {
			t.Errorf("%+v accepted: %v", bad, err)
		}
	}
	if st, _ = e.s.Settings(ctx); st != want {
		t.Errorf("settings %+v, want %+v", st, want)
	}
}

// Page numbers come from the book's page list, else an estimate from the page count; Relocate works them out again.
func TestPageNumbersAndRelocate(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	chapter := `<html xmlns="http://www.w3.org/1999/xhtml"><body><p><span class="koboSpan" id="kobo.1.1">First sentence here.</span> ` +
		`<span id="pb"/><span class="koboSpan" id="kobo.1.2">Second and last sentence.</span></p></body></html>`
	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf": `<package><manifest><item id="a" href="a.xhtml"/><item id="b" href="b.xhtml"/>` +
			`<item id="nav" href="nav.xhtml" properties="nav"/></manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"OEBPS/a.xhtml": chapter,
		"OEBPS/b.xhtml": chapter,
		"OEBPS/nav.xhtml": `<html><body><nav epub:type="page-list"><ol><li><a href="a.xhtml">7</a></li>` +
			`<li><a href="a.xhtml#pb">8</a></li><li><a href="b.xhtml">9</a></li></ol></nav></body></html>`,
	}
	place := func(name string, files map[string]string) string {
		src := writeZip(t, files)
		rel := filepath.Join("books", name)
		if err := renameInto(src, filepath.Join(e.s.Paths.Root, rel)); err != nil {
			t.Fatal(err)
		}
		return rel
	}
	withList := place("a.kepub.epub", files)
	delete(files, "OEBPS/nav.xhtml")
	noList := place("b.kepub.epub", files)
	e.st.W.ExecContext(ctx, `INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES
		(1, 'kepub', ?, 1, 'sha-a', ?), (2, 'kepub', ?, 1, 'sha-b', ?)`, withList, time.Now().UTC(), noList, time.Now().UTC())

	hl := func(id string) kann {
		return kann{id: id, typ: "highlight", text: "Second", mod: mod1, file: "OEBPS/b.xhtml", startPath: `span#kobo\.1\.2`}
	}
	e.s.FromKobo(ctx, 1, 1, raws(hl("p1")))
	e.s.FromKobo(ctx, 1, 2, raws(hl("p2")))
	get := func(k string) Highlight {
		t.Helper()
		h, err := e.s.Get(ctx, e.mustRow(t, k).ID)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if h := get("p1"); h.PageLabel == nil || *h.PageLabel != "9" || *h.PageSource != "print" || h.Position == nil || *h.Position <= 0.5 {
		t.Errorf("printed page: %+v", h)
	}
	if h := get("p2"); h.PageLabel != nil || h.Position == nil {
		t.Errorf("no page list, no page count: %+v", h)
	}
	e.st.W.ExecContext(ctx, `UPDATE books SET page_count = 300 WHERE id = 2`)
	if err := e.s.Relocate(ctx, 2); err != nil {
		t.Fatal(err)
	}
	h := get("p2")
	if h.PageLabel == nil || h.PageSource == nil || *h.PageSource != "estimate" {
		t.Fatalf("estimate after Relocate: label %v source %v", h.PageLabel, h.PageSource)
	}
	// The highlight is in the second half of the book: past page 150 of 300.
	if n, err := strconv.Atoi(*h.PageLabel); err != nil || n <= 150 || n > 300 {
		t.Errorf("estimated page %q", *h.PageLabel)
	}
}

func renameInto(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// Quote scope and privacy are saved together: a reader running beside the
// writes only ever sees a pair that was saved, never the new scope with the
// old privacy (BS-49).
func TestSettingsSavedAsOnePair(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	a := Settings{HardcoverQuotes: "starred", HardcoverPrivacy: "followers"}
	b := Settings{HardcoverQuotes: "all", HardcoverPrivacy: "public"}
	if _, err := e.s.SetSettings(ctx, a); err != nil {
		t.Fatal(err)
	}
	done, stop := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 300; i++ {
			next := a
			if i%2 == 0 {
				next = b
			}
			select {
			case <-stop:
				return
			default:
			}
			if _, err := e.s.SetSettings(ctx, next); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	var mixed *Settings
	for mixed == nil {
		select {
		case <-done:
			return
		default:
		}
		st, err := e.s.Settings(ctx)
		if err != nil {
			close(stop)
			<-done
			t.Fatal(err)
		}
		if st != a && st != b {
			mixed = &st
		}
	}
	close(stop)
	<-done
	t.Fatalf("mixed pair read: %+v", *mixed)
}
