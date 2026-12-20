package hardcover

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	_ "time/tzdata" // the owner's time zone without relying on the system's zone files

	"bookserver/internal/review"
	"bookserver/internal/store"
)

// The two-way sync end to end: real SQLite store, the fakeShelf from
// sync_test.go as Hardcover, syncBook called directly (no queue timing).

func execSQL(t *testing.T, st *store.Store, q string, args ...any) {
	t.Helper()
	if _, err := st.W.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// linked adds library book id linked to Hardcover book hcID. The link is
// set on insert, so the link trigger does not queue it. pages is the
// Hardcover book's page count (0: unknown).
func (f *syncFixture) linked(t *testing.T, id, hcID int64, pages int) {
	t.Helper()
	now := time.Now().UTC()
	execSQL(t, f.st, `INSERT INTO books (id, uuid, title, sort_title, hardcover_id, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, fmt.Sprintf("u%d", id), fmt.Sprintf("Book %d", id), fmt.Sprintf("Book %d", id), hcID, now, now)
	execSQL(t, f.st, `INSERT INTO hc_books (id, title, pages, fetched_at) VALUES (?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		hcID, fmt.Sprintf("Hardcover %d", hcID), sql.NullInt64{Int64: int64(pages), Valid: pages > 0}, now)
}

type libState struct {
	status            string
	progress, rating  *float64
	started, finished *time.Time
}

func nf(p *float64) sql.NullFloat64 {
	if p == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *p, Valid: true}
}

func nt(p *time.Time) sql.NullTime {
	if p == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: p.UTC(), Valid: true}
}

// noon is a library date at midday local time (its local day is d in every zone).
func noon(d int) *time.Time {
	x := time.Date(2026, 12, d, 12, 0, 0, 0, time.Local)
	return &x
}

// setLocal writes the library's reading state as changed at `at` (the
// triggers note the change times and queue the book, as for any writer).
func (f *syncFixture) setLocal(t *testing.T, id int64, s libState, at time.Time) {
	t.Helper()
	execSQL(t, f.st, `INSERT INTO reading_states (book_id, status, progress, rating, started_at, finished_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (book_id) DO UPDATE SET status = excluded.status,
		progress = excluded.progress, rating = excluded.rating, started_at = excluded.started_at,
		finished_at = excluded.finished_at, updated_at = excluded.updated_at`,
		id, s.status, nf(s.progress), nf(s.rating), nt(s.started), nt(s.finished), at.UTC())
}

// changedAt sets when a library field last changed (for "newest wins").
func (f *syncFixture) changedAt(t *testing.T, id int64, field string, at time.Time) {
	t.Helper()
	execSQL(t, f.st, `INSERT INTO reading_changes (book_id, field, changed_at) VALUES (?, ?, ?)
		ON CONFLICT (book_id, field) DO UPDATE SET changed_at = excluded.changed_at`, id, field, at.UTC())
}

// agreed records the values both sides last agreed on (a missing key: never agreed).
func (f *syncFixture) agreed(t *testing.T, id, hcID int64, v map[string]string) {
	t.Helper()
	col := func(k string) sql.NullString { s, ok := v[k]; return sql.NullString{String: s, Valid: ok} }
	execSQL(t, f.st, `INSERT INTO hc_sync_base (book_id, hc_book_id, status, progress, rating, started_on, finished_on, synced_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, hcID, col("status"), col("progress"), col("rating"), col("started"), col("finished"), t0)
}

// hcEntry is a shelf entry on Hardcover.
type hcEntry struct {
	status            int // Hardcover status id
	rating            *float64
	started, finished string // YYYY-MM-DD, "" = none
	pages             *int   // progress pages of the read
	at                time.Time
}

// shelve puts a book on the fake Hardcover shelf and in the cache, as a
// refresh would have left it.
func (f *syncFixture) shelve(t *testing.T, hcID int64, e hcEntry) {
	t.Helper()
	f.shelf.mu.Lock()
	f.shelf.nextID++
	ub := &fakeUB{ID: f.shelf.nextID, BookID: hcID, Status: e.status, Rating: e.rating, At: e.at.UTC()}
	var readID sql.NullInt64
	if e.started != "" || e.finished != "" || e.pages != nil {
		f.shelf.nextID++
		rd := &fakeRead{ID: f.shelf.nextID, Pages: e.pages}
		if e.started != "" {
			s := e.started
			rd.Started = &s
		}
		if e.finished != "" {
			s := e.finished
			rd.Finished = &s
		}
		ub.Reads = []*fakeRead{rd}
		readID = sql.NullInt64{Int64: rd.ID, Valid: true}
	}
	f.shelf.ubs[ub.ID] = ub
	edition := f.shelf.pages
	f.shelf.mu.Unlock()

	day := func(s string) sql.NullTime {
		if s == "" {
			return sql.NullTime{}
		}
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return sql.NullTime{Time: d, Valid: true}
	}
	var prog sql.NullFloat64
	var pp sql.NullInt64
	if e.pages != nil {
		prog = sql.NullFloat64{Float64: float64(*e.pages) / float64(edition), Valid: true}
		pp = sql.NullInt64{Int64: int64(*e.pages), Valid: true}
	}
	execSQL(t, f.st, `INSERT INTO hc_user_books (hc_book_id, user_book_id, status, rating, progress, progress_pages,
			started_at, finished_at, remote_updated_at, fetched_at, read_id, edition_pages)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		hcID, ub.ID, statusByID[e.status], nf(e.rating), prog, pp, day(e.started), day(e.finished), e.at.UTC(),
		time.Now().UTC(), readID, edition)
}

type libRow struct {
	status            string
	progress, rating  sql.NullFloat64
	started, finished sql.NullTime
}

func (f *syncFixture) lib(t *testing.T, id int64) libRow {
	t.Helper()
	var r libRow
	err := f.st.R.QueryRow(`SELECT status, progress, rating, started_at, finished_at FROM reading_states WHERE book_id = ?`, id).
		Scan(&r.status, &r.progress, &r.rating, &r.started, &r.finished)
	if err == sql.ErrNoRows {
		return libRow{status: "want"}
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// drainDue runs one drain round over everything queued (settled an hour
// from now, in UTC as stored).
func (f *syncFixture) drainDue(t *testing.T) {
	t.Helper()
	st, err := f.svc.SyncSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.drain(context.Background(), st, now().Add(time.Hour), nil)
}

func (f *syncFixture) syncNow(t *testing.T, id int64) {
	t.Helper()
	ctx := context.Background()
	st, err := f.svc.SyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := f.svc.syncBook(ctx, id, st, true)
	if err != nil || pending {
		t.Fatalf("sync book %d: pending %v, %v", id, pending, err)
	}
}

func (f *syncFixture) rules(t *testing.T, fn func(*SyncSettings)) {
	t.Helper()
	ctx := context.Background()
	st, err := f.svc.SyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fn(&st)
	if _, err := f.svc.SetSyncSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
}

// mutations counts writes sent to the fake Hardcover.
func (f *syncFixture) mutations() int {
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	n := 0
	for op, c := range f.shelf.calls {
		if strings.Contains(op, "Insert") || strings.Contains(op, "Update") || strings.Contains(op, "Delete") {
			n += c
		}
	}
	return n
}

func (f *syncFixture) requests() int {
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	n := 0
	for _, c := range f.shelf.calls {
		n += c
	}
	return n
}

func (f *syncFixture) baseOf(t *testing.T, id int64, field string) (string, bool) {
	t.Helper()
	col := map[string]string{"status": "status", "progress": "progress", "rating": "rating", "started": "started_on", "finished": "finished_on"}[field]
	var v sql.NullString
	if err := f.st.R.QueryRow(`SELECT `+col+` FROM hc_sync_base WHERE book_id = ?`, id).Scan(&v); err != nil {
		t.Fatalf("base of %d: %v", id, err)
	}
	return v.String, v.Valid
}

func localDay(t sql.NullTime) string { return localDate(t) }

// A rating is always sent with the status, so it never marks a book read (or un-pauses it) on Hardcover.
func TestSyncRatingKeepsHardcoverStatus(t *testing.T) {
	f := newSyncFixture(t)
	// Want to read on Hardcover, rated here.
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 1, at: t0})
	f.agreed(t, 1, 100, kv{"status": "want", "progress": "", "rating": "", "started": "", "finished": ""})
	f.setLocal(t, 1, libState{status: "want", rating: ptr(4.0)}, t0.Add(time.Hour))
	// Not on Hardcover yet, rated here.
	f.linked(t, 2, 200, 200)
	f.setLocal(t, 2, libState{status: "want", rating: ptr(4.5)}, t0)
	// Paused on Hardcover (reading here), rated here.
	f.linked(t, 3, 300, 200)
	f.shelve(t, 300, hcEntry{status: 4, started: "2026-12-01", pages: ptr(50), at: t0})
	f.agreed(t, 3, 300, kv{"status": "reading", "progress": "25", "rating": "", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 3, libState{status: "reading", progress: ptr(0.25), rating: ptr(3.0), started: noon(1)}, t0.Add(time.Hour))

	for _, id := range []int64{1, 2, 3} {
		f.syncNow(t, id)
	}
	for hc, want := range map[int64]struct {
		status int
		rating float64
	}{100: {1, 4}, 200: {1, 4.5}, 300: {4, 3}} {
		ub := f.remote(hc)
		if ub == nil || ub.Status != want.status || ub.Rating == nil || *ub.Rating != want.rating {
			t.Errorf("Hardcover book %d: %+v, want status %d rating %v", hc, ub, want.status, want.rating)
		}
	}
}

// Hardcover "paused" counts as reading: no change while reading here, arrives here as reading.
func TestSyncPausedCountsAsReading(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 4, started: "2026-12-01", at: t0})
	f.setLocal(t, 1, libState{status: "reading", started: noon(1)}, t0)
	f.linked(t, 2, 200, 200)
	f.shelve(t, 200, hcEntry{status: 4, started: "2026-12-05", at: t0})

	f.syncNow(t, 1)
	f.syncNow(t, 2)
	if n := f.mutations(); n != 0 {
		t.Errorf("%d writes to Hardcover", n)
	}
	for _, hc := range []int64{100, 200} {
		if ub := f.remote(hc); ub.Status != 4 {
			t.Errorf("Hardcover book %d status %d, want 4 (paused)", hc, ub.Status)
		}
	}
	if v, ok := f.baseOf(t, 1, "status"); !ok || v != "reading" {
		t.Errorf("book 1 agreed status %q %v, want reading", v, ok)
	}
	if r := f.lib(t, 2); r.status != "reading" || localDay(r.started) != "2026-12-05" {
		t.Errorf("book 2 here: %s started %s", r.status, localDay(r.started))
	}
}

// "Read" on Hardcover marks the book read here at 100 % with Hardcover's finish date, nothing echoed back.
func TestSyncReadOnHardcoverIsReadHere(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 3, started: "2026-12-01", finished: "2026-12-14", pages: ptr(200), at: t0.Add(time.Hour)})
	f.agreed(t, 1, 100, kv{"status": "reading", "progress": "40", "rating": "", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 1, libState{status: "reading", progress: ptr(0.4), started: noon(1)}, t0)

	f.syncNow(t, 1)
	f.syncNow(t, 1)
	r := f.lib(t, 1)
	if r.status != "read" || !r.progress.Valid || r.progress.Float64 != 1 || localDay(r.finished) != "2026-12-14" || localDay(r.started) != "2026-12-01" {
		t.Fatalf("library: %s progress %v finished %s started %s", r.status, r.progress, localDay(r.finished), localDay(r.started))
	}
	if n := f.mutations(); n != 0 {
		t.Errorf("%d writes to Hardcover", n)
	}
	for field, want := range map[string]string{"status": "read", "progress": "100", "finished": "2026-12-14"} {
		if v, _ := f.baseOf(t, 1, field); v != want {
			t.Errorf("agreed %s = %q, want %q", field, v, want)
		}
	}
}

// Read here becomes read on Hardcover with the library's finish date and all pages of the edition.
func TestSyncReadHereIsReadOnHardcover(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", pages: ptr(80), at: t0})
	f.agreed(t, 1, 100, kv{"status": "reading", "progress": "40", "rating": "", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 1, libState{status: "read", progress: ptr(1.0), started: noon(1), finished: noon(14)}, t0.Add(time.Hour))

	f.syncNow(t, 1)
	ub := f.remote(100)
	if ub.Status != 3 || len(ub.Reads) != 1 {
		t.Fatalf("Hardcover: %+v", ub)
	}
	rd := ub.Reads[0]
	if rd.Finished == nil || *rd.Finished != "2026-12-14" || rd.Started == nil || *rd.Started != "2026-12-01" || rd.Pages == nil || *rd.Pages != 200 {
		t.Fatalf("read: %+v", rd)
	}
}

// Progress goes out as pages of the Hardcover edition; Hardcover's progress never comes back.
func TestSyncProgressGoesOutAsEditionPages(t *testing.T) {
	f := newSyncFixture(t)
	f.shelf.mu.Lock()
	f.shelf.pages = 300 // the edition on Hardcover
	f.shelf.mu.Unlock()
	f.linked(t, 1, 100, 200) // the Hardcover book's default page count
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", pages: ptr(30), at: t0})
	f.agreed(t, 1, 100, kv{"status": "reading", "progress": "10", "rating": "", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 1, libState{status: "reading", progress: ptr(0.5), started: noon(1)}, t0.Add(time.Hour))

	f.syncNow(t, 1)
	ub := f.remote(100)
	if ub.Status != 2 || ub.Reads[0].Pages == nil || *ub.Reads[0].Pages != 150 {
		t.Fatalf("Hardcover after 50 %%: status %d read %+v, want 150 of 300 pages", ub.Status, ub.Reads[0])
	}

	// Hardcover's progress moves on (another app): the library keeps its own.
	f.shelf.mu.Lock()
	for _, u := range f.shelf.ubs {
		p := 270
		u.Reads[0].Pages, u.At = &p, t0.Add(3*time.Hour)
	}
	f.shelf.mu.Unlock()
	execSQL(t, f.st, `UPDATE hc_user_books SET progress = 0.9, progress_pages = 270, remote_updated_at = ? WHERE hc_book_id = 100`, t0.Add(3*time.Hour))
	before := f.mutations()
	f.syncNow(t, 1)
	if r := f.lib(t, 1); r.progress.Float64 != 0.5 || r.status != "reading" {
		t.Errorf("library after Hardcover moved: %s %v", r.status, r.progress)
	}
	if n := f.mutations(); n != before {
		t.Errorf("progress pushed back: %d writes", n-before)
	}
}

// Newest change wins per field: library change times (reading_changes) against Hardcover's.
func TestSyncNewestChangeWinsPerField(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, rating: ptr(2.0), started: "2026-12-02", at: t0.Add(time.Hour)})
	f.agreed(t, 1, 100, kv{"status": "reading", "progress": "", "rating": "3", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 1, libState{status: "reading", rating: ptr(4.0), started: noon(3)}, t0)
	f.changedAt(t, 1, "rating", t0.Add(2*time.Hour)) // after Hardcover's change
	f.changedAt(t, 1, "started", t0)                 // before it

	f.syncNow(t, 1)
	ub := f.remote(100)
	if ub.Rating == nil || *ub.Rating != 4 || ub.Status != 2 || *ub.Reads[0].Started != "2026-12-02" {
		t.Errorf("Hardcover: status %d rating %v read %+v; want reading, rating 4, started 2026-12-02", ub.Status, ub.Rating, ub.Reads[0])
	}
	if r := f.lib(t, 1); r.rating.Float64 != 4 || localDay(r.started) != "2026-12-02" {
		t.Errorf("library: rating %v started %s; want 4 and 2026-12-02", r.rating, localDay(r.started))
	}
}

// Rule "ask": a conflict is one hardcover.conflict review item and nothing is overwritten until resolved.
func TestSyncAskLeavesBothSidesUntilResolved(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	q := &review.Queue{Store: f.st}
	f.svc.Review = q
	q.Register(KindConflict, f.svc.ConflictKind())
	f.rules(t, func(s *SyncSettings) { s.Conflicts = "ask" })

	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, rating: ptr(2.0), started: "2026-12-02", at: t0.Add(time.Hour)})
	f.agreed(t, 1, 100, kv{"status": "reading", "progress": "", "rating": "3", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 1, libState{status: "reading", rating: ptr(4.0), started: noon(3)}, t0.Add(2*time.Hour))

	f.syncNow(t, 1)
	f.syncNow(t, 1) // a second comparison changes nothing either
	check := func(when string, libRating float64, libStarted string) {
		t.Helper()
		if n := f.mutations(); n != 0 {
			t.Errorf("%s: %d writes to Hardcover", when, n)
		}
		if ub := f.remote(100); *ub.Rating != 2 || *ub.Reads[0].Started != "2026-12-02" {
			t.Errorf("%s: Hardcover changed: rating %v read %+v", when, *ub.Rating, ub.Reads[0])
		}
		if r := f.lib(t, 1); r.rating.Float64 != libRating || localDay(r.started) != libStarted {
			t.Errorf("%s: library rating %v started %s, want %v %s", when, r.rating.Float64, localDay(r.started), libRating, libStarted)
		}
	}
	check("before resolving", 4, "2026-12-03")

	cs, err := f.svc.Conflicts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cs {
		got = append(got, fmt.Sprintf("%d %s %s|%s", c.BookID, c.Field, c.LibraryValue, c.HardcoverValue))
	}
	sort.Strings(got)
	if strings.Join(got, "; ") != "1 rating 4|2; 1 started 2026-12-03|2026-12-02" {
		t.Errorf("conflicts: %v", got)
	}
	items, err := f.st.RQ.ListReviewItems(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != KindConflict || items[0].BookID != 1 {
		t.Fatalf("review items: %+v", items)
	}

	// Keep Hardcover's values: they come here, Hardcover is left alone.
	if _, err := q.Resolve(ctx, items[0].ID, "keepHardcover", nil); err != nil {
		t.Fatal(err)
	}
	f.syncNow(t, 1)
	check("after keeping Hardcover's", 2, "2026-12-02")
	if cs, _ := f.svc.Conflicts(ctx); len(cs) != 0 {
		t.Errorf("conflicts left: %+v", cs)
	}
	if items, _ := f.st.RQ.ListReviewItems(ctx, 10); len(items) != 0 {
		t.Errorf("review items left: %+v", items)
	}
}

// A book taken off the Hardcover shelves is not added again, whatever its status here,
// and the library keeps its values (code comment in apply: "the library keeps its status").
// A newer status change here puts it back (newest change wins, owner 2026-12-17).
func TestSyncRemovedOnHardcoverStaysRemoved(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200) // reading on both sides
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", pages: ptr(80), at: t0})
	f.agreed(t, 1, 100, kv{"status": "reading", "progress": "40", "rating": "", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 1, libState{status: "reading", progress: ptr(0.4), started: noon(1)}, t0)
	f.linked(t, 2, 200, 200) // want to read on both sides
	f.shelve(t, 200, hcEntry{status: 1, at: t0})
	f.agreed(t, 2, 200, kv{"status": "want", "progress": "", "rating": "", "started": "", "finished": ""})

	// Removed on Hardcover; the full refresh drops them from the cache.
	f.shelf.mu.Lock()
	f.shelf.ubs = map[int64]*fakeUB{}
	f.shelf.mu.Unlock()
	execSQL(t, f.st, `DELETE FROM hc_user_books`)

	for round := 1; round <= 3; round++ { // every comparison (full refresh every 6 h)
		f.syncNow(t, 1)
		f.syncNow(t, 2)
		for _, hc := range []int64{100, 200} {
			if ub := f.remote(hc); ub != nil {
				t.Fatalf("round %d: Hardcover book %d added again: %+v", round, hc, ub)
			}
		}
	}
	r := f.lib(t, 1)
	if r.status != "reading" {
		t.Errorf("library status of book 1: %s, want reading (kept)", r.status)
	}
	if !r.progress.Valid || r.progress.Float64 != 0.4 {
		t.Errorf("library progress of book 1: %+v, want 0.4 (kept)", r.progress)
	}
	if !r.started.Valid || !r.started.Time.Equal(*noon(1)) {
		t.Errorf("library start of book 1: %+v, want %v (kept)", r.started, *noon(1))
	}

	// Book 1 is then finished here: the newer change puts it back on Hardcover, as read.
	f.setLocal(t, 1, libState{status: "read", progress: ptr(1.0), started: noon(1), finished: noon(5)}, now().Add(time.Minute))
	for round := 1; round <= 2; round++ {
		f.syncNow(t, 1)
		f.syncNow(t, 2)
		if ub := f.remote(100); ub == nil || ub.Status != 3 {
			t.Fatalf("round %d: book 1 on Hardcover after finishing it here: %+v, want status 3 (read)", round, ub)
		}
		if ub := f.remote(200); ub != nil {
			t.Fatalf("round %d: book 2 added again without a change here: %+v", round, ub)
		}
	}
	if r := f.lib(t, 1); r.status != "read" {
		t.Errorf("library status of book 1: %s, want read", r.status)
	}
}

// snapshot dumps the tables the sync may write, to prove nothing changed.
func (f *syncFixture) snapshot(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, table := range []string{"books", "reading_states", "reading_changes", "hc_sync_base", "hc_sync_queue",
		"hc_sync_log", "hc_sync_conflicts", "review_items", "hc_user_books", "settings", "jobs",
		"own_reviews", "kobo_reading", "reading_log", "hc_lists", "hc_list_books"} {
		rows, err := f.st.R.Query(`SELECT * FROM ` + table + ` ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "%s %v\n", table, vals)
		}
		rows.Close()
	}
	return b.String()
}

func listChanges(cs []SyncChange) string {
	var out []string
	for _, c := range cs {
		out = append(out, fmt.Sprintf("%d %s %s %s->%s %s", c.BookID, c.Field, c.Direction, c.From, c.To, c.Outcome))
	}
	return strings.Join(out, "; ")
}

// The sync preview works under any rules (also with sync off) and changes nothing on either side.
func TestSyncPreviewChangesNothing(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	f.rules(t, func(s *SyncSettings) { s.Enabled = false })
	// 1: linked, not on Hardcover.
	f.linked(t, 1, 100, 200)
	// 2: rating changed on both sides, Hardcover's change newer.
	f.linked(t, 2, 200, 200)
	f.shelve(t, 200, hcEntry{status: 1, rating: ptr(2.0), at: t0.Add(time.Hour)})
	f.agreed(t, 2, 200, kv{"status": "want", "progress": "", "rating": "3", "started": "", "finished": ""})
	f.setLocal(t, 2, libState{status: "want", rating: ptr(4.0)}, t0)
	// 3: read on Hardcover.
	f.linked(t, 3, 300, 200)
	f.shelve(t, 300, hcEntry{status: 3, started: "2026-12-01", finished: "2026-12-14", pages: ptr(200), at: t0})
	f.agreed(t, 3, 300, kv{"status": "reading", "progress": "40", "rating": "", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 3, libState{status: "reading", progress: ptr(0.4), started: noon(1)}, t0)

	before, calls := f.snapshot(t), f.requests()
	ask := DefaultSyncSettings()
	ask.Conflicts = "ask"
	got, err := f.svc.SyncPreview(ctx, &ask)
	if err != nil {
		t.Fatal(err)
	}
	want := "1 status toHardcover ->want planned; 2 rating none 2->4 conflict; " +
		"3 status fromHardcover reading->read planned; 3 finished fromHardcover ->2026-12-14 planned"
	if s := listChanges(got); s != want {
		t.Errorf("preview with ask:\n got  %s\n want %s", s, want)
	}
	got, err = f.svc.SyncPreview(ctx, nil) // the stored rules: newest wins
	if err != nil {
		t.Fatal(err)
	}
	if s := listChanges(got); !strings.Contains(s, "2 rating fromHardcover 4->2 planned") {
		t.Errorf("preview with stored rules: %s", s)
	}
	if after := f.snapshot(t); after != before {
		t.Errorf("preview wrote to the database:\n before %s\n after  %s", before, after)
	}
	if n := f.requests(); n != calls {
		t.Errorf("preview sent %d requests to Hardcover", n-calls)
	}
}

// Books on one side only are listed (or ignored), never added or removed by a full comparison.
func TestOneSidedBooksAreOnlyListed(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 1, at: t0})
	f.agreed(t, 1, 100, kv{"status": "want", "progress": "", "rating": "", "started": "", "finished": ""})
	now := time.Now().UTC()
	for id, title := range map[int64]string{2: "Beta", 3: "Gamma", 4: "Alpha"} {
		execSQL(t, f.st, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, fmt.Sprintf("u%d", id), title, title, now, now)
	}
	execSQL(t, f.st, `INSERT INTO authors (name, sort_name) VALUES ('Ann Author', 'Author, Ann')`)
	execSQL(t, f.st, `INSERT INTO book_authors (book_id, author_id) SELECT 2, id FROM authors WHERE name = 'Ann Author'`)
	execSQL(t, f.st, `INSERT INTO hc_matches (book_id, state, updated_at) VALUES (2, 'review', ?), (4, 'rejected', ?)`, now, now)
	f.setLocal(t, 2, libState{status: "reading", progress: ptr(0.1)}, t0)
	f.shelve(t, 500, hcEntry{status: 1, at: t0})
	f.shelve(t, 501, hcEntry{status: 6, at: t0}) // ignored: not on a shelf
	f.shelve(t, 502, hcEntry{status: 5, at: t0.Add(time.Hour)})
	execSQL(t, f.st, `INSERT INTO hc_books (id, title, authors, fetched_at) VALUES (500, 'Only There', '["Cy Writer","Di Poet"]', ?), (502, 'Set Aside', '[]', ?)`, now, now)

	hc, lib, err := f.svc.OneSided(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	str := func(bs []OneSidedBook) string {
		var out []string
		for _, b := range bs {
			out = append(out, fmt.Sprintf("%d/%d %s [%s] %s %s", b.BookID, b.HCBookID, b.Title, b.Authors, b.Status, b.Match))
		}
		return strings.Join(out, "; ")
	}
	if s := str(hc); s != "0/502 Set Aside [] dnf ; 0/500 Only There [Cy Writer, Di Poet] want " {
		t.Errorf("Hardcover only: %s", s)
	}
	if s := str(lib); s != "4/0 Alpha [] want rejected; 2/0 Beta [Ann Author] reading review; 3/0 Gamma [] want pending" {
		t.Errorf("library only: %s", s)
	}
	v, err := f.svc.SyncStatus(ctx)
	if err != nil || v.Linked != 1 || v.HardcoverOnly != 2 || v.LibraryOnly != 3 {
		t.Errorf("status: %v %+v", err, v)
	}

	f.rules(t, func(s *SyncSettings) { s.HardcoverOnly, s.LibraryOnly = "ignore", "ignore" })
	if hc, lib, err := f.svc.OneSided(ctx, 0); err != nil || len(hc) != 0 || len(lib) != 0 {
		t.Errorf("ignore: %v %d %d", err, len(hc), len(lib))
	}

	f.rules(t, func(s *SyncSettings) { s.HardcoverOnly, s.LibraryOnly = "list", "list" })
	f.svc.syncAfterRefresh(ctx, true, nil)
	if n := f.mutations(); n != 0 {
		t.Errorf("%d writes to Hardcover for one-sided books", n)
	}
	var books, cached int
	_ = f.st.R.QueryRow(`SELECT (SELECT count(*) FROM books), (SELECT count(*) FROM hc_user_books)`).Scan(&books, &cached)
	if books != 4 || cached != 4 {
		t.Errorf("books %d, Hardcover entries %d; want 4 and 4", books, cached)
	}
}

// opName reads the GraphQL operation name and leaves the body readable.
func opName(r *http.Request) string {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	var req struct {
		OperationName string `json:"operationName"`
	}
	_ = json.Unmarshal(body, &req)
	return req.OperationName
}

// queueRow reads a book's sync queue entry.
func (f *syncFixture) queueRow(t *testing.T, id int64) (attempts int, next time.Time, lastErr string, ok bool) {
	t.Helper()
	var le sql.NullString
	err := f.st.R.QueryRow(`SELECT attempts, next_at, last_error FROM hc_sync_queue WHERE book_id = ?`, id).Scan(&attempts, &next, &le)
	if err == sql.ErrNoRows {
		return 0, next, "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return attempts, next, le.String, true
}

// A rejected token ends the round at the first refusal, is marked, and stops all background work.
func TestSyncStopsWhenTokenRejected(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	f.svc.Client.Endpoint = srv.URL
	f.linked(t, 1, 100, 200)
	f.linked(t, 2, 200, 200)
	if err := f.svc.queueBooks(ctx, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}

	f.drainDue(t)
	if n := hits.Load(); n != 1 {
		t.Errorf("%d requests, want 1 (stop at the first refusal)", n)
	}
	if st := f.svc.state(ctx); !st.TokenRejected || st.LastError == "" {
		t.Errorf("state: %+v", st)
	}
	for _, id := range []int64{1, 2} {
		if attempts, _, _, ok := f.queueRow(t, id); !ok || attempts != 0 {
			t.Errorf("book %d: queued %v attempts %d (kept, not counted as a failure)", id, ok, attempts)
		}
	}
	if _, ok := f.svc.canSync(ctx); ok {
		t.Error("sync still allowed")
	}
	if next, why := f.svc.nextRefresh(ctx, false); !next.IsZero() || why == "" {
		t.Errorf("next refresh %v %q", next, why)
	}
	f.svc.syncAfterRefresh(ctx, true, nil)
	if n := hits.Load(); n != 1 {
		t.Errorf("background work went on: %d requests", n)
	}
}

// Below the daily reserve background sync stops, books stay queued and the token is not blamed.
func TestSyncStopsAtDailyQuota(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("X-Ratelimit-Daily-Limit", "5000")
		w.Header().Set("X-Ratelimit-Daily-Remaining", "100")
		w.Header().Set("X-Ratelimit-Daily-Reset", "4102444800") // 2100
		f.shelf.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.svc.Client.Endpoint = srv.URL
	f.linked(t, 1, 100, 200)
	f.linked(t, 2, 200, 200)
	if err := f.svc.queueBooks(ctx, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}

	f.drainDue(t)
	if n := hits.Load(); n > 1 {
		t.Errorf("%d requests after the quota was known", n)
	}
	if n := f.mutations(); n != 0 {
		t.Errorf("%d writes", n)
	}
	st := f.svc.state(ctx)
	if st.TokenRejected || !strings.Contains(st.LastError, "daily") {
		t.Errorf("state: %+v", st)
	}
	for _, id := range []int64{1, 2} {
		if attempts, _, _, ok := f.queueRow(t, id); !ok || attempts != 0 {
			t.Errorf("book %d: queued %v attempts %d", id, ok, attempts)
		}
	}
}

// A failed push stays queued, is logged and retried after the backoff (1 min first).
func TestSyncFailedPushIsRetriedLater(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	var inserts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if opName(r) == "BookServerInsertUserBook" {
			inserts.Add(1)
			io.WriteString(w, `{"errors":[{"message":"book is not visible","extensions":{"code":"validation-failed"}}]}`)
			return
		}
		f.shelf.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.svc.Client.Endpoint = srv.URL
	f.linked(t, 1, 100, 200)
	if err := f.svc.queueBooks(ctx, []int64{1}); err != nil {
		t.Fatal(err)
	}

	before := time.Now()
	f.drainDue(t)
	after := time.Now()
	attempts, next, lastErr, ok := f.queueRow(t, 1)
	if !ok || attempts != 1 || !strings.Contains(lastErr, "book is not visible") {
		t.Fatalf("queue: %v attempts %d error %q", ok, attempts, lastErr)
	}
	if next.Before(before.Add(time.Minute-time.Second)) || next.After(after.Add(time.Minute+time.Second)) {
		t.Errorf("next try at %v, want a minute after %v", next, before)
	}
	log, err := f.svc.SyncLog(ctx, 0, 10)
	if err != nil || len(log) == 0 || log[0].Outcome != "failed" || log[0].Field != "status" || !strings.Contains(log[0].Message, "book is not visible") {
		t.Errorf("log: %v %+v", err, log)
	}
	v, err := f.svc.SyncStatus(ctx)
	if err != nil || v.Queued != 1 || v.Retrying != 1 || v.LastError == "" {
		t.Errorf("status: %v %+v", err, v)
	}

	f.drainDue(t) // not due yet
	if n := inserts.Load(); n != 1 {
		t.Errorf("retried before the backoff: %d inserts", n)
	}
}

// Turning the sync on queues every linked book for a first comparison.
func TestSyncTurnedOnQueuesLinkedBooks(t *testing.T) {
	f := newSyncFixture(t)
	f.rules(t, func(s *SyncSettings) { s.Enabled = false })
	f.linked(t, 1, 100, 200)
	f.linked(t, 2, 200, 200)
	now := time.Now().UTC()
	execSQL(t, f.st, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (3, 'u3', 'Unlinked', 'Unlinked', ?, ?)`, now, now)
	execSQL(t, f.st, `DELETE FROM hc_sync_queue`)
	f.rules(t, func(s *SyncSettings) { s.Enabled = true })
	for id, want := range map[int64]bool{1: true, 2: true, 3: false} {
		if _, _, _, ok := f.queueRow(t, id); ok != want {
			t.Errorf("book %d queued %v, want %v", id, ok, want)
		}
	}
	// Invalid rules are refused and change nothing.
	st, _ := f.svc.SyncSettings(context.Background())
	bad := st
	bad.Progress = DirBoth
	if _, err := f.svc.SetSyncSettings(context.Background(), bad); err == nil {
		t.Error("progress both ways accepted")
	}
	if got, _ := f.svc.SyncSettings(context.Background()); got != st {
		t.Errorf("stored rules changed: %+v", got)
	}
}

// Stored rules fall back per field: progress "both" -> toHardcover, unknown values -> default.
func TestStoredSyncSettingsFallBackPerField(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	execSQL(t, f.st, `UPDATE settings SET value = ? WHERE key = ?`,
		`{"enabled":true,"status":"sideways","progress":"both","rating":"off","dates":"fromHardcover","lists":"off",`+
			`"statusFromHardcover":"readOnly","conflicts":"ask","push":"later","batchMinutes":2,"addToHardcover":false,`+
			`"hardcoverOnly":"ignore","libraryOnly":"list"}`, keySync)
	st, err := f.svc.SyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := DefaultSyncSettings()
	want := SyncSettings{Enabled: true, Status: d.Status, Progress: DirTo, Rating: DirOff, Dates: DirFrom, Lists: DirOff,
		StatusFromHardcover: "readOnly", Conflicts: "ask", Push: d.Push, BatchMinutes: d.BatchMinutes,
		AddToHardcover: false, HardcoverOnly: "ignore", LibraryOnly: "list"}
	if st != want {
		t.Errorf("\n got  %+v\n want %+v", st, want)
	}
	execSQL(t, f.st, `UPDATE settings SET value = ? WHERE key = ?`, `{"enabled":true,"progress":"fromHardcover"}`, keySync)
	if st, _ := f.svc.SyncSettings(ctx); st.Progress != DirOff {
		t.Errorf("progress fromHardcover -> %q, want off", st.Progress)
	}
	execSQL(t, f.st, `UPDATE settings SET value = 'not json' WHERE key = ?`, keySync)
	if st, _ := f.svc.SyncSettings(ctx); st != DefaultSyncSettings() {
		t.Errorf("unreadable rules -> %+v, want the defaults", st)
	}
}

// Dates are YYYY-MM-DD in the owner's time zone (Europe/Vienna), also around midnight.
func TestSyncDatesInOwnersTimeZone(t *testing.T) {
	if os.Getenv("HC_TEST_OWNER_TZ") != "1" {
		t.Parallel() // only the child process opens a store
		// The code uses the process's local zone: run this test in a child
		// process with TZ set, instead of changing time.Local here.
		cmd := exec.Command(os.Args[0], "-test.run=^TestSyncDatesInOwnersTimeZone$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), "TZ=Europe/Vienna", "HC_TEST_OWNER_TZ=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: TestSyncDatesInOwnersTimeZone") {
			t.Fatalf("in Europe/Vienna: %v\n%s", err, out)
		}
		return
	}
	vienna, err := time.LoadLocation("Europe/Vienna")
	if err != nil {
		t.Fatal(err)
	}
	if _, off := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local).Zone(); off != 3600 {
		t.Fatalf("local zone not Europe/Vienna: offset %d", off)
	}
	ctx := context.Background()
	f := newSyncFixture(t)
	utc := func(s string) *time.Time {
		x, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return &x
	}
	cases := []struct {
		id              int64
		state           libState
		field, wantDate string
	}{
		{1, libState{status: "reading", started: utc("2026-12-01T23:30:00Z")}, "started", "2026-12-02"},                    // 00:30 in Vienna
		{2, libState{status: "read", progress: ptr(1.0), finished: utc("2026-12-14T22:59:00Z")}, "finished", "2026-12-14"}, // 23:59
		{3, libState{status: "read", progress: ptr(1.0), finished: utc("2026-12-14T23:01:00Z")}, "finished", "2026-12-15"}, // 00:01
	}
	for _, c := range cases {
		f.linked(t, c.id, 100*c.id, 200)
		f.setLocal(t, c.id, c.state, t0)
		r, ok, err := f.svc.loadRow(ctx, c.id)
		if err != nil || !ok || r.Local[c.field] != c.wantDate {
			t.Errorf("book %d %s: %q (%v %v), want %s", c.id, c.field, r.Local[c.field], ok, err, c.wantDate)
		}
	}
	// Sent to Hardcover as the Vienna day.
	f.syncNow(t, 1)
	if ub := f.remote(100); ub == nil || ub.Reads[0].Started == nil || *ub.Reads[0].Started != "2026-12-02" {
		t.Errorf("Hardcover start date: %+v", ub)
	}
	// Hardcover's finish date is that day in Vienna.
	f.linked(t, 4, 400, 200)
	f.shelve(t, 400, hcEntry{status: 3, started: "2026-12-01", finished: "2026-12-14", pages: ptr(200), at: t0.Add(time.Hour)})
	f.agreed(t, 4, 400, kv{"status": "reading", "progress": "50", "rating": "", "started": "2026-12-01", "finished": ""})
	f.setLocal(t, 4, libState{status: "reading", progress: ptr(0.5), started: utc("2026-12-01T11:00:00Z")}, t0)
	f.syncNow(t, 4)
	if r := f.lib(t, 4); !r.finished.Valid || r.finished.Time.In(vienna).Format(time.DateOnly) != "2026-12-14" {
		t.Errorf("finished here: %v", r.finished)
	}
}

// Read on Hardcover without a finish date (2026-12-18, real shelf): the
// library takes "read" without making up a date, and nothing goes back to
// Hardcover. Before, the book got today's date, which was then pushed.
func TestSyncReadWithoutDatesStaysWithoutDates(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 3, at: t0.Add(time.Hour)})
	f.setLocal(t, 1, libState{status: "want"}, t0)

	f.syncNow(t, 1)
	f.syncNow(t, 1)
	r := f.lib(t, 1)
	if r.status != "read" || r.finished.Valid || r.started.Valid {
		t.Fatalf("library: %s finished %s started %s", r.status, localDay(r.finished), localDay(r.started))
	}
	if n := f.mutations(); n != 0 {
		t.Errorf("%d writes to Hardcover", n)
	}
}

// BS-22: when the answer to a new read is lost, the next try finds the read
// Hardcover added and changes it instead of adding a second one.
func TestLostReadInsertLeavesOneRead(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 3, at: t0}) // read on Hardcover, without dates
	f.agreed(t, 1, 100, kv{"status": "read", "progress": "", "rating": "", "started": "", "finished": ""})
	fin := t0.Add(24 * time.Hour)
	f.setLocal(t, 1, libState{status: "read", finished: &fin}, t0.Add(2*time.Hour))
	f.changedAt(t, 1, "finished", t0.Add(2*time.Hour))
	f.shelf.mu.Lock()
	f.shelf.loseReadInserts = 1
	f.shelf.mu.Unlock()

	ctx := context.Background()
	st, err := f.svc.SyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.syncBook(ctx, 1, st, true); err == nil {
		t.Fatal("the lost answer was taken for success")
	}
	f.syncNow(t, 1)
	ub := f.remote(100)
	if len(ub.Reads) != 1 {
		t.Fatalf("Hardcover has %d reads, want 1", len(ub.Reads))
	}
	if got := ub.Reads[0].Finished; got == nil || *got != fin.Format(time.DateOnly) {
		t.Errorf("finished on Hardcover: %v, want %s", got, fin.Format(time.DateOnly))
	}
}
