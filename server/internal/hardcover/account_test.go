package hardcover

// Pass-2 batch D: the Hardcover account and its cache (BS-20, 31 to 35).
// Only fake Hardcover servers are used.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/store"
)

// BS-20 (repro from the pass-2 review): switching to another Hardcover
// account must not keep the old account's sync baseline, or account B's
// different rating looks like an edit made on Hardcover and is pulled,
// although the library's value is newer.
func TestBS20AccountSwitchKeepsBaseline(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	if err := f.svc.switchUser(ctx, User{ID: 1, Username: "a"}); err != nil {
		t.Fatal(err)
	}
	f.linked(t, 1, 100, 200)
	f.agreed(t, 1, 100, kv{"status": "read", "progress": "", "rating": "5", "started": "", "finished": ""})
	f.setLocal(t, 1, libState{status: "read", rating: ptr(5.0)}, t0.Add(2*time.Hour))
	f.changedAt(t, 1, "rating", t0.Add(2*time.Hour))

	if err := f.svc.switchUser(ctx, User{ID: 2, Username: "b"}); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = f.st.R.QueryRow(`SELECT COUNT(*) FROM hc_sync_base`).Scan(&n)
	// Account B has the book read with 2 stars, set before the library's 5.
	f.shelve(t, 100, hcEntry{status: 3, rating: ptr(2.0), at: t0.Add(time.Hour)})
	f.syncNow(t, 1)
	got := f.lib(t, 1)
	if n > 0 || got.rating.Float64 != 5 {
		t.Errorf("%d baseline row(s) of account A survive the switch; library rating is now %v (newest wins keeps 5 and sends it to B)",
			n, got.rating.Float64)
	}
	if ub := f.remote(100); ub == nil || ub.Rating == nil || *ub.Rating != 5 {
		t.Errorf("account B has %+v, want the library's newer 5 stars", ub)
	}
}

func count(t *testing.T, st *store.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := st.R.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Everything of the old account goes; links, book details and the log stay,
// and every linked book is queued to be compared with the new account.
func TestAccountSwitchDropsEverythingOfTheOldAccount(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	if err := f.svc.switchUser(ctx, User{ID: 1, Username: "a"}); err != nil {
		t.Fatal(err)
	}
	f.linked(t, 1, 100, 200)
	f.agreed(t, 1, 100, kv{"status": "read"})
	f.shelve(t, 100, hcEntry{status: 3, at: t0})
	execSQL(t, f.st, `INSERT INTO hc_sync_conflicts (book_id, field, library_value, hardcover_value, detected_at) VALUES (1, 'rating', '4', '2', ?)`, t0)
	execSQL(t, f.st, `INSERT INTO review_items (kind, book_id, reason, created_at) VALUES (?, 1, 'both', ?)`, KindConflict, t0)
	execSQL(t, f.st, `INSERT INTO hc_lists (id, name, own, fetched_at) VALUES (10, 'Up next', 1, ?), (77, 'Followed', 0, ?)`, t0, t0)
	execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (10, 100, 0), (77, 100, 0)`)
	execSQL(t, f.st, `INSERT INTO hc_goals (id, metric, goal, progress, start_date, end_date, state, fetched_at) VALUES (5, 'book', 20, 3, '2026-01-01', '2026-12-31', 'active', ?)`, t0)
	execSQL(t, f.st, `INSERT INTO hc_sync_log (at, book_id, hc_book_id, field, direction, outcome) VALUES (?, 1, 100, 'rating', 'toHardcover', 'done')`, t0)
	execSQL(t, f.st, `DELETE FROM hc_sync_queue`)
	f.svc.updateState(ctx, func(st *syncState) { st.CacheToken = f.svc.Client.TokenFingerprint() })

	// The same account under a new name keeps everything.
	if err := f.svc.switchUser(ctx, User{ID: 1, Username: "a2"}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_sync_base`); n != 1 {
		t.Fatalf("a renamed account lost its baseline (%d rows)", n)
	}

	if err := f.svc.switchUser(ctx, User{ID: 2, Username: "b"}); err != nil {
		t.Fatal(err)
	}
	for _, table := range accountTables {
		if n := count(t, f.st, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("%s still has %d row(s) of the old account", table, n)
		}
	}
	if n := count(t, f.st, `SELECT count(*) FROM review_items WHERE kind = ?`, KindConflict); n != 0 {
		t.Errorf("%d conflict(s) of the old account still wait for a decision", n)
	}
	if n := count(t, f.st, `SELECT count(*) FROM books WHERE id = 1 AND hardcover_id = 100`); n != 1 {
		t.Error("the link to Hardcover was dropped; links are not per account")
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_books WHERE id = 100`); n != 1 {
		t.Error("cached book details were dropped")
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_sync_log`); n != 1 {
		t.Error("the sync log was dropped")
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_sync_queue WHERE book_id = 1`); n != 1 {
		t.Error("the linked book is not queued for a comparison with the new account")
	}
	if f.svc.cacheReady(ctx) {
		t.Error("the sync may run before the new account's shelf was fetched")
	}
	me, _ := f.svc.account(ctx)
	if me.ID != 2 {
		t.Errorf("account %+v recorded, want b", me)
	}
}

// A new hc_* table must be sorted into account data or global data, so an
// account switch cannot forget it.
func TestEveryHardcoverTableIsClassified(t *testing.T) {
	f := newSyncFixture(t)
	rows, err := f.st.R.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'hc\_%' ESCAPE '\'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var have []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		have = append(have, n)
		if !slices.Contains(accountTables, n) && !slices.Contains(globalHCTables, n) {
			t.Errorf("table %s is neither in accountTables nor in globalHCTables (account.go)", n)
		}
	}
	for _, n := range append(slices.Clone(accountTables), globalHCTables...) {
		if !slices.Contains(have, n) {
			t.Errorf("account.go lists %s, which does not exist", n)
		}
	}
}

// A new token pauses the sync (no pushes, no pulls) until a full refresh
// fetched its account's shelf; the next refresh is a full one even when a
// quick one was asked for.
func TestNewTokenPausesSyncUntilItsShelfIsFetched(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	f.svc.updateState(ctx, func(st *syncState) { st.CacheToken = "" }) // never fetched
	if _, ok := f.svc.canSync(ctx); ok {
		t.Fatal("the sync runs before any full fetch")
	}
	f.book(t, 1, 100)
	f.refresh(t)
	if _, ok := f.svc.canSync(ctx); !ok {
		t.Fatal("the sync does not run after a full fetch")
	}
	f.drain(t)
	if f.remote(100) == nil {
		t.Fatal("setup: the book is not on Hardcover")
	}

	f.svc.Client.SetToken("another")
	f.update(t, 1, store.ReadingUpdate{Rating: ptr(4.0)})
	before := f.mutations()
	f.svc.syncRound(ctx, now().Add(time.Hour), time.Time{})
	if n := f.mutations() - before; n != 0 {
		t.Fatalf("%d write(s) sent with a token whose account was not fetched", n)
	}
	res, err := f.svc.refresh(ctx, false, func(float64, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Full {
		t.Error("the first refresh with a new token was a quick one")
	}
	if _, ok := f.svc.canSync(ctx); !ok {
		t.Fatal("the sync does not run after the new token's full fetch")
	}
	f.drainDue(t)
	if ub := f.remote(100); ub == nil || ub.Rating == nil || *ub.Rating != 4 {
		t.Errorf("on Hardcover: %+v, want the rating sent after the fetch", ub)
	}
}

// The whole switch as it happens: a new token for another account. The
// refresh drops account A's data, fetches B's shelf, and the comparison
// treats it as a first one: the library's newer rating wins.
func TestRefreshWithAnotherAccountStartsOver(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	f.linked(t, 1, 100, 200)
	f.setLocal(t, 1, libState{status: "read", rating: ptr(5.0)}, t0.Add(2*time.Hour))
	f.changedAt(t, 1, "rating", t0.Add(2*time.Hour))
	f.shelve(t, 100, hcEntry{status: 3, rating: ptr(5.0), at: t0})
	f.refresh(t) // account 42 agrees on 5 stars
	if v, ok := f.baseOf(t, 1, "rating"); !ok || v != "5" {
		t.Fatalf("setup: base %q %v", v, ok)
	}

	// Account 43: the same book with 2 stars, rated before the library's 5.
	f.gate.Replace(func(op string, _ map[string]any) (string, bool) {
		if op == "BookServerMe" {
			return `{"data":{"me":[{"id":43,"username":"real"}]}}`, true
		}
		return "", false
	})
	f.shelf.mu.Lock()
	for _, ub := range f.shelf.ubs {
		ub.Rating, ub.At = ptr(2.0), t0.Add(time.Hour)
	}
	f.shelf.mu.Unlock()
	f.svc.Client.SetToken("real-account")
	if _, err := f.svc.refresh(ctx, false, func(float64, string) {}); err != nil {
		t.Fatal(err)
	}
	if got := f.lib(t, 1); got.rating.Float64 != 5 {
		t.Errorf("library rating %v after the switch, want the newer 5", got.rating.Float64)
	}
	if ub := f.remote(100); ub == nil || ub.Rating == nil || *ub.Rating != 5 {
		t.Errorf("account 43 has %+v, want 5 stars", ub)
	}
}

// BS-31: when the followed lists cannot be loaded, the cached ones stay;
// own lists no longer on Hardcover still go.
func TestFollowedListsStayWhenTheirFetchFails(t *testing.T) {
	f := newFixture(t) // its Hardcover refuses the followed-lists query
	f.svc.Client.SetToken("good")
	ctx := context.Background()
	execSQL(t, f.st, `INSERT INTO hc_lists (id, name, own, fetched_at) VALUES (77, 'Followed', 0, ?), (12, 'Deleted own list', 1, ?)`, t0, t0)
	execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (77, 427401, 0)`)
	res, err := f.svc.refresh(ctx, true, func(float64, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_lists WHERE id = 77`); n != 1 {
		t.Error("the followed list was deleted because its fetch failed")
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_list_books WHERE list_id = 77`); n != 1 {
		t.Error("the followed list lost its books")
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_lists WHERE id = 12`); n != 0 {
		t.Error("an own list no longer on Hardcover stayed")
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_lists WHERE id IN (10, 11)`); n != 2 {
		t.Error("the own lists were not saved")
	}
	if res.Lists != 3 {
		t.Errorf("refresh reports %d lists, want 3 (two own, one followed kept)", res.Lists)
	}
}

// With the followed lists loaded, one no longer followed goes.
func TestUnfollowedListGoes(t *testing.T) {
	f := newSyncFixture(t) // follows nothing
	execSQL(t, f.st, `INSERT INTO hc_lists (id, name, own, fetched_at) VALUES (77, 'Followed', 0, ?)`, t0)
	f.refresh(t)
	if n := count(t, f.st, `SELECT count(*) FROM hc_lists WHERE id = 77`); n != 0 {
		t.Error("a list no longer followed stayed")
	}
}

// BS-32: a book imported while no token was set is matched after the first
// successful refresh, not only after a restart.
func TestBooksImportedWithoutTokenAreMatchedAfterRefresh(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.addBook(t, 7, "Piranesi", "Susanna Clarke", "") // imported, no token yet
	f.svc.Client.SetToken("good")
	j, err := f.svc.EnqueueRefresh(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.wait(t, j); got.Status != "done" {
		t.Fatalf("refresh %s: %s", got.Status, got.Message)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if m, err := f.svc.Match(ctx, 7); err == nil && m.State == "auto" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the book imported before the token was set was not matched")
		}
	}
	// Nothing left: the next refresh queues no match job.
	f.idle(t)
	before := count(t, f.st, `SELECT count(*) FROM jobs WHERE kind = ?`, KindMatch)
	f.svc.matchNeverMatched(ctx)
	if n := count(t, f.st, `SELECT count(*) FROM jobs WHERE kind = ?`, KindMatch); n != before {
		t.Errorf("a match job was queued with nothing to match")
	}
}

// BS-33: a manual match made while the automatic one waits for Hardcover
// wins; the automatic result is dropped.
func TestManualMatchMadeMeanwhileWins(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	execSQL(t, f.st, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (1, 'u1', 'The Lighthouse Keeper', 'Lighthouse Keeper', ?, ?)`, now, now)
	execSQL(t, f.st, `INSERT INTO authors (name, sort_name) VALUES ('Ada Example', 'Example, Ada')`)
	execSQL(t, f.st, `INSERT INTO book_authors (book_id, author_id) SELECT 1, id FROM authors WHERE name = 'Ada Example'`)
	execSQL(t, f.st, `INSERT INTO hc_books (id, title, authors, pages, fetched_at) VALUES (600, 'The Lighthouse Keeper (other edition)', '["Ada Example"]', 200, ?)`, now)
	f.shelf.mu.Lock()
	f.shelf.search = []map[string]any{{"id": 500, "title": "The Lighthouse Keeper",
		"contributions": []any{map[string]any{"author": map[string]any{"name": "Ada Example"}}}, "users_count": 50}}
	f.shelf.mu.Unlock()

	held, release := f.gate.Hold(t, "BookServerSearch")
	type result struct {
		d      Decision
		linked bool
		err    error
	}
	done := make(chan result, 1)
	go func() {
		d, linked, err := f.svc.matchOne(ctx, 1, false)
		done <- result{d, linked, err}
	}()
	select {
	case <-held:
	case r := <-done:
		t.Fatalf("matching ended before Hardcover answered: %+v", r)
	case <-time.After(10 * time.Second):
		t.Fatal("matching never searched Hardcover")
	}
	if _, err := f.svc.SetMatch(ctx, 1, 600); err != nil {
		t.Fatal(err)
	}
	release()
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	m, err := f.st.RQ.GetHCMatch(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var link sql.NullInt64
	_ = f.st.R.QueryRow(`SELECT hardcover_id FROM books WHERE id = 1`).Scan(&link)
	if m.State != "confirmed" || m.HcBookID.Int64 != 600 || link.Int64 != 600 || r.linked {
		t.Errorf("after the automatic match: state %s, match %v, link %v (linked %v); want the manual 600 kept",
			m.State, m.HcBookID, link, r.linked)
	}
}

// BS-34: the shelf is paged by id. An entry removed between two pages makes
// no other entry look removed.
func TestShelfPagingSkipsNothingWhenEntriesGo(t *testing.T) {
	const total = 150
	shelf := map[int]bool{}
	for i := 1; i <= total; i++ {
		shelf[i] = true
	}
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		if _, ok := req.Variables["offset"]; ok {
			t.Errorf("%s is paged by offset", req.OperationName)
		}
		after := int(req.Variables["after"].(float64))
		limit := int(req.Variables["limit"].(float64))
		switch req.OperationName {
		case "BookServerUserBooks":
			var parts []string
			for i := after + 1; i <= total && len(parts) < limit; i++ {
				if shelf[i] {
					parts = append(parts, fmt.Sprintf(`{"id":%d,"book_id":%d,"status_id":1,"user_book_reads":[]}`, i, 1000+i))
				}
			}
			pages++
			if pages == 1 {
				delete(shelf, 5) // removed on Hardcover while the pages are fetched
			}
			fmt.Fprintf(w, `{"data":{"user_books":[%s]}}`, strings.Join(parts, ","))
		case "BookServerListBooks":
			// Ids in one order, list positions in the other.
			var parts []string
			for i := after + 1; i <= total && len(parts) < limit; i++ {
				parts = append(parts, fmt.Sprintf(`{"id":%d,"book_id":%d,"position":%d}`, i, 1000+i, total-i))
			}
			fmt.Fprintf(w, `{"data":{"list_books":[%s]}}`, strings.Join(parts, ","))
		default:
			http.Error(w, "unknown", 400)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	c.Limiter = NewLimiter(1000, time.Second, 100)
	c.SetToken("good")
	ctx := context.Background()

	ubs, err := c.UserBooks(ctx, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]bool{}
	for _, u := range ubs {
		got[u.BookID] = true
	}
	for i := 1; i <= total; i++ {
		if i != 5 && !got[int64(1000+i)] {
			t.Errorf("entry %d is missing: it would look removed on Hardcover", i)
		}
	}

	es, err := c.ListBooks(ctx, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != total {
		t.Fatalf("%d list entries, want %d", len(es), total)
	}
	for i := 1; i < len(es); i++ {
		if es[i-1].Position > es[i].Position {
			t.Fatalf("list not in list order at %d: %d before %d", i, es[i-1].Position, es[i].Position)
		}
	}
}

// BS-35: relinked to another Hardcover book whose cover cannot be
// downloaded, the old book's cover does not stay as if it were the new
// one's; the book goes back to its own cover (none here).
func TestRelinkWithFailedCoverDropsTheOldBooksCover(t *testing.T) {
	f, _, paths := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "A Wizard of Earthsea", "Le Guin, Ursula K.", "978-0-547-77374-2")
	j, err := f.svc.EnqueueMatch(ctx, MatchParams{BookIDs: []int64{1}})
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, j)
	f.idle(t)
	meta, err := f.st.RQ.GetBookMetadata(ctx, 1)
	if err != nil || meta.HcCover != 1 || meta.HcBookID.Int64 != 427401 {
		t.Fatalf("setup: metadata %+v %v, want Earthsea's cover from Hardcover", meta, err)
	}

	books, err := f.svc.Client.Books(ctx, Interactive, []int64{37746})
	if err != nil || len(books) != 1 {
		t.Fatalf("setup: %v %v", books, err)
	}
	if err := f.svc.saveBooks(ctx, books); err != nil {
		t.Fatal(err)
	}
	old := coverHTTP
	coverHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("test: the image host is down")
	})}
	t.Cleanup(func() { coverHTTP = old })
	if _, err := f.svc.SetMatch(ctx, 1, 37746); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if meta, err = f.st.RQ.GetBookMetadata(ctx, 1); err == nil && meta.HcBookID.Int64 == 37746 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the relink was not applied: %+v %v", meta, err)
		}
	}
	if meta.HcCover != 0 {
		t.Error("Earthsea's cover is still marked as the Hardcover cover of The Tombs of Atuan")
	}
	if s := f.shown(t, 1); s.coverVersion != 0 {
		t.Errorf("cover version %d: the old book's cover is still shown", s.coverVersion)
	}
	if _, err := os.ReadFile(paths.CoverPath("u1", "full")); err == nil {
		t.Error("the old book's cover file is still there")
	}

	// Once the image host works again, an apply brings the new cover.
	coverHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(testJPEG(400, 600, color.RGBA{200, 60, 10, 255}))), Header: http.Header{}}, nil
	})}
	if _, err := f.svc.applyOne(ctx, 1, f.svc.MetadataSettings(ctx), true); err != nil {
		t.Fatal(err)
	}
	if meta, _ = f.st.RQ.GetBookMetadata(ctx, 1); meta.HcCover != 1 {
		t.Error("the new book's cover did not come once it could be downloaded")
	}
}
