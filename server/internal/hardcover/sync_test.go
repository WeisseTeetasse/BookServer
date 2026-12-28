package hardcover

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/offline"
	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

// ---- plan: pure decisions ----

func row(local, remote map[string]string, base map[string]string) syncRow {
	r := syncRow{BookID: 1, HCBookID: 100, Title: "T", HasRemote: remote != nil, Pages: 200,
		Local:  map[string]string{"status": "want", "progress": "", "rating": "", "started": "", "finished": ""},
		Remote: map[string]string{"status": "", "progress": "", "rating": "", "started": "", "finished": ""},
		Base:   map[string]*string{}, ChangedAt: map[string]time.Time{}, Conflicts: map[string]conflictValues{}}
	for k, v := range local {
		r.Local[k] = v
	}
	for k, v := range remote {
		r.Remote[k] = v
	}
	for k, v := range base {
		v := v
		r.Base[k] = &v
	}
	return r
}

func changes(p syncPlan) string {
	var out []string
	for _, c := range p.Changes {
		out = append(out, fmt.Sprintf("%s %s %s->%s %s", c.Field, c.Direction, c.From, c.To, c.Outcome))
	}
	return strings.Join(out, "; ")
}

// ---- end to end against a fake Hardcover shelf ----

type fakeRead struct {
	ID       int64   `json:"id"`
	Started  *string `json:"started_at"`
	Finished *string `json:"finished_at"`
	Pages    *int    `json:"progress_pages"`
	Seconds  *int
	Percent  *float64 // worked out when pages or seconds were set
}

// fakeEdition has pages, a length (audiobook) or neither.
type fakeEdition struct{ Pages, Seconds int }

type fakeUB struct {
	ID     int64
	BookID int64
	Status int
	Rating *float64
	Reads  []*fakeRead
	At     time.Time
	// Edition on the shelf, a key of fakeShelf.editions (0: one with fakeShelf.pages).
	Edition int64

	Review     string
	Spoilers   bool
	ReviewedAt string
}

type fakeListBook struct{ List, Book int64 }

type staleUB struct {
	json string
	left int
}

// fakeShelf behaves like Hardcover where the sync relies on it (checked
// live 2026-12-15): status 2 opens a read, status 3 finishes it, a rating
// without a status marks the book read, progress comes from pages.
type fakeShelf struct {
	mu     sync.Mutex
	ubs    map[int64]*fakeUB // by user book id
	nextID int64
	calls  map[string]int
	pages  int
	// failReview: updates carrying a review are refused.
	failReview bool
	// loseReadInserts: this many inserts of a read are done, but answered
	// with a server error (the answer is lost on the way).
	loseReadInserts int
	// stale: after an update, this many fetches of the entry still answer
	// with it as it was before (seen live 2026-12-19).
	stale int
	// opensNone: status 2 opens no read, as if Hardcover never got to it.
	opensNone bool
	behind    map[int64]*staleUB
	// search answers BookServerSearch: Hardcover's search hits (documents).
	search []map[string]any
	// editions by id. paged: the one BookServerPagedEdition answers with (0: none).
	editions map[int64]fakeEdition
	paged    int64
	// failGiveBack: setting only a read's edition is answered with an error.
	failGiveBack bool
	// lists: list entries by their id. failLists: removals answered with an error.
	lists     map[int64]fakeListBook
	failLists bool
	// listAsked, listDeleted: the "list:book" of each lookup and removal sent.
	listAsked, listDeleted []string
	// listAdded: the "list:book" of each addition sent.
	listAdded []string
	// unknown: operations it has no answer for; they fail the test.
	unknown []string
}

// hcPlainText is roughly what Hardcover keeps of a Markdown review in
// review_raw: the words without emphasis, heading and list marks, and a
// link's text without its address.
func hcPlainText(md string) string {
	md = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`).ReplaceAllString(md, "$1")
	md = regexp.MustCompile(`(?m)^(#+|[-*]) `).ReplaceAllString(md, "")
	return strings.NewReplacer("**", "", "*", "", "__", "", "_", "").Replace(md)
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (f *fakeShelf) today() string { return time.Now().UTC().Format(time.DateOnly) }

func (f *fakeShelf) open(ub *fakeUB) *fakeRead {
	for _, r := range ub.Reads {
		if r.Finished == nil {
			return r
		}
	}
	return nil
}

func (f *fakeShelf) setStatus(ub *fakeUB, s int) {
	ub.Status = s
	d := f.today()
	switch s {
	case 2:
		if f.open(ub) == nil && !f.opensNone {
			f.nextID++
			ub.Reads = append([]*fakeRead{{ID: f.nextID, Started: &d}}, ub.Reads...)
		}
	case 3:
		r := f.open(ub)
		if r == nil {
			f.nextID++
			r = &fakeRead{ID: f.nextID}
			ub.Reads = append([]*fakeRead{r}, ub.Reads...)
		}
		r.Finished = &d
		p, full := f.pages, 100.0
		r.Pages, r.Percent = &p, &full
	}
}

func (f *fakeShelf) edition(ub *fakeUB) fakeEdition {
	if ub.Edition == 0 {
		return fakeEdition{Pages: f.pages}
	}
	return f.editions[ub.Edition]
}

func (f *fakeShelf) json(ub *fakeUB) string {
	ed := f.edition(ub)
	num := func(n int) any {
		if n == 0 {
			return nil
		}
		return n
	}
	edition := map[string]any{"id": ub.Edition, "pages": num(ed.Pages), "audio_seconds": num(ed.Seconds)}
	type read struct {
		ID       int64    `json:"id"`
		Started  *string  `json:"started_at"`
		Finished *string  `json:"finished_at"`
		Progress *float64 `json:"progress"`
		Pages    *int     `json:"progress_pages"`
		Seconds  *int     `json:"progress_seconds"`
		Edition  any      `json:"edition"`
	}
	var reads []read
	for _, r := range ub.Reads {
		rd := read{ID: r.ID, Started: r.Started, Finished: r.Finished, Pages: r.Pages, Seconds: r.Seconds, Progress: r.Percent, Edition: edition}
		if r.Pages != nil && r.Percent == nil {
			p := float64(*r.Pages) / float64(f.pages) * 100
			rd.Progress = &p
		}
		reads = append(reads, rd)
	}
	b, _ := json.Marshal(map[string]any{
		"id": ub.ID, "book_id": ub.BookID, "status_id": ub.Status, "rating": ub.Rating,
		"updated_at": ub.At.Format(time.RFC3339Nano), "edition": edition,
		"user_book_reads": reads,
		"review_raw":      ub.Review, "review_has_spoilers": ub.Spoilers, "reviewed_at": orNull(ub.ReviewedAt),
	})
	return string(b)
}

func (f *fakeShelf) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OperationName string         `json:"operationName"`
		Variables     map[string]any `json:"variables"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[req.OperationName]++
	v := req.Variables
	id := func(k string) int64 { n, _ := v[k].(float64); return int64(n) }
	list := func(ubs ...*fakeUB) {
		var parts []string
		for _, ub := range ubs {
			parts = append(parts, f.json(ub))
		}
		fmt.Fprintf(w, `{"data":{"user_books":[%s]}}`, strings.Join(parts, ","))
	}
	touch := func(ub *fakeUB) { ub.At = time.Now().UTC() }
	switch req.OperationName {
	case "BookServerMe":
		io.WriteString(w, `{"data":{"me":[{"id":42,"username":"tester"}]}}`)
	case "BookServerUserBook":
		if old := f.behind[id("id")]; old != nil && old.left > 0 {
			old.left--
			fmt.Fprintf(w, `{"data":{"user_books":[%s]}}`, old.json)
		} else if ub := f.ubs[id("id")]; ub != nil {
			list(ub)
		} else {
			list()
		}
	case "BookServerDeleteUserBook":
		delete(f.ubs, id("id"))
		fmt.Fprintf(w, `{"data":{"delete_user_book":{"id":%d}}}`, id("id"))
	case "BookServerUserBookByBook":
		for _, ub := range f.ubs {
			if ub.BookID == id("bookId") {
				list(ub)
				return
			}
		}
		list()
	case "BookServerInsertUserBook":
		obj := v["object"].(map[string]any)
		f.nextID++
		ub := &fakeUB{ID: f.nextID, BookID: int64(obj["book_id"].(float64))}
		f.ubs[ub.ID] = ub
		if s, ok := obj["status_id"].(float64); ok {
			f.setStatus(ub, int(s))
		}
		if rt, ok := obj["rating"].(float64); ok {
			ub.Rating = &rt
		}
		touch(ub)
		fmt.Fprintf(w, `{"data":{"insert_user_book":{"id":%d,"error":null}}}`, ub.ID)
	case "BookServerUpdateUserBook":
		ub := f.ubs[id("id")]
		if f.stale > 0 {
			f.behind = map[int64]*staleUB{ub.ID: {json: f.json(ub), left: f.stale}}
		}
		obj := v["object"].(map[string]any)
		if f.failReview && (obj["review_markdown"] != nil || obj["review_slate"] != nil) {
			io.WriteString(w, `{"data":{"update_user_book":{"id":null,"error":"try later"}}}`)
			return
		}
		// Checked live 2026-12-19: an empty review_markdown is ignored, only
		// a slate with an empty paragraph clears the review. The review is
		// read as Markdown and given back as plain text.
		if md, _ := obj["review_markdown"].(string); strings.TrimSpace(md) != "" {
			ub.Review = hcPlainText(md)
		}
		if sl, _ := json.Marshal(obj["review_slate"]); strings.Contains(string(sl), `"text":""`) {
			ub.Review = ""
		}
		if sp, ok := obj["review_has_spoilers"].(bool); ok {
			ub.Spoilers = sp
		}
		if at, ok := obj["reviewed_at"].(string); ok {
			ub.ReviewedAt = at
		}
		if rt, ok := obj["rating"]; ok {
			if x, ok := rt.(float64); ok {
				ub.Rating = &x
			} else {
				ub.Rating = nil
			}
			if _, hasStatus := obj["status_id"]; !hasStatus && ub.Rating != nil {
				f.setStatus(ub, 3) // what Hardcover does
			}
		}
		if s, ok := obj["status_id"].(float64); ok && int(s) != ub.Status {
			f.setStatus(ub, int(s))
		}
		touch(ub)
		fmt.Fprintf(w, `{"data":{"update_user_book":{"id":%d,"error":null}}}`, ub.ID)
	case "BookServerInsertRead", "BookServerUpdateRead":
		rd := v["read"].(map[string]any)
		var target *fakeRead
		var owner *fakeUB
		if req.OperationName == "BookServerInsertRead" {
			owner = f.ubs[id("ubId")]
			f.nextID++
			target = &fakeRead{ID: f.nextID}
			owner.Reads = append([]*fakeRead{target}, owner.Reads...)
		} else {
			for _, ub := range f.ubs {
				for _, r := range ub.Reads {
					if r.ID == id("id") {
						target, owner = r, ub
					}
				}
			}
		}
		before := ""
		if req.OperationName == "BookServerUpdateRead" {
			before = f.json(owner)
		}
		if x, ok := rd["started_at"]; ok {
			s, _ := x.(string)
			target.Started = &s
		}
		if x, ok := rd["finished_at"]; ok {
			s, _ := x.(string)
			target.Finished = &s
		}
		e, setsEdition := rd["edition_id"].(float64)
		if setsEdition && len(rd) == 1 && f.failGiveBack {
			io.WriteString(w, `{"errors":[{"message":"try later"}]}`)
			return
		}
		if setsEdition { // the shelf entry's edition changes too, the progress stays
			owner.Edition = int64(e)
		}
		// Pages for an edition without any are dropped, without an error.
		ed := f.edition(owner)
		if x, ok := rd["progress_pages"].(float64); ok && ed.Pages > 0 {
			n, p := int(x), x/float64(ed.Pages)*100
			target.Pages, target.Seconds, target.Percent = &n, nil, &p
		}
		if x, ok := rd["progress_seconds"].(float64); ok && ed.Seconds > 0 {
			n, p := int(x), x/float64(ed.Seconds)*100
			target.Seconds, target.Pages, target.Percent = &n, nil, &p
		}
		if f.stale > 0 && before != "" {
			f.behind = map[int64]*staleUB{owner.ID: {json: before, left: f.stale}}
		}
		touch(owner)
		if req.OperationName == "BookServerInsertRead" && f.loseReadInserts > 0 {
			f.loseReadInserts--
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fmt.Fprintf(w, `{"data":{"x":{"id":%d,"error":null}}}`, target.ID)
	case "BookServerUserBooks", "BookServerUserBooksSince":
		var all []*fakeUB
		for _, ub := range f.ubs {
			all = append(all, ub)
		}
		list(all...)
	case "BookServerListBookIds":
		f.listAsked = append(f.listAsked, fmt.Sprintf("%d:%d", id("listId"), id("bookId")))
		var parts []string
		for i, lb := range f.lists {
			if lb.List == id("listId") && lb.Book == id("bookId") {
				parts = append(parts, fmt.Sprintf(`{"id":%d}`, i))
			}
		}
		fmt.Fprintf(w, `{"data":{"list_books":[%s]}}`, strings.Join(parts, ","))
	case "BookServerInsertListBook":
		f.listAdded = append(f.listAdded, fmt.Sprintf("%d:%d", id("listId"), id("bookId")))
		if f.failLists {
			io.WriteString(w, `{"errors":[{"message":"try later"}]}`)
			return
		}
		// Checked live 2026-12-26: at the end; a book already there keeps its entry.
		want := fakeListBook{id("listId"), id("bookId")}
		var entry, pos int64
		for i, lb := range f.lists {
			if lb == want {
				entry = i
			} else if lb.List == want.List {
				pos++
			}
		}
		if entry == 0 {
			if f.lists == nil {
				f.lists = map[int64]fakeListBook{}
			}
			f.nextID++
			entry = f.nextID
			f.lists[entry] = want
		}
		fmt.Fprintf(w, `{"data":{"insert_list_book":{"id":%d,"list_book":{"position":%d}}}}`, entry, pos)
	case "BookServerDeleteListBook":
		if f.failLists {
			io.WriteString(w, `{"errors":[{"message":"try later"}]}`)
			return
		}
		lb := f.lists[id("id")]
		f.listDeleted = append(f.listDeleted, fmt.Sprintf("%d:%d", lb.List, lb.Book))
		delete(f.lists, id("id"))
		fmt.Fprintf(w, `{"data":{"delete_list_book":{"id":%d}}}`, id("id"))
	case "BookServerPagedEdition":
		if f.paged == 0 {
			io.WriteString(w, `{"data":{"editions":[]}}`)
			return
		}
		fmt.Fprintf(w, `{"data":{"editions":[{"id":%d,"pages":%d}]}}`, f.paged, f.editions[f.paged].Pages)
	case "BookServerMyLists":
		io.WriteString(w, `{"data":{"me":[{"lists":[]}]}}`)
	case "BookServerFollowedLists":
		io.WriteString(w, `{"data":{"followed_lists":[]}}`)
	case "BookServerLinks":
		var links []string
		for _, id := range req.Variables["ids"].([]any) {
			links = append(links, fmt.Sprintf(`{"id":%.0f,"canonical_id":null}`, id))
		}
		fmt.Fprintf(w, `{"data":{"books":[%s]}}`, strings.Join(links, ","))
	case "BookServerBooks":
		io.WriteString(w, `{"data":{"books":[]}}`)
	case "BookServerSearch":
		var hits []map[string]any
		for _, d := range f.search {
			hits = append(hits, map[string]any{"document": d})
		}
		res, _ := json.Marshal(map[string]any{"hits": hits, "found": len(hits)})
		out, _ := json.Marshal(map[string]any{"data": map[string]any{"search": map[string]any{"results": json.RawMessage(res)}}})
		w.Write(out)
	case "BookServerGoals":
		io.WriteString(w, `{"data":{"me":[{"goals":[]}]}}`)
	case "BookServerJournal":
		io.WriteString(w, `{"data":{"reading_journals":[]}}`)
	default:
		f.unknown = append(f.unknown, req.OperationName)
		http.Error(w, "unknown op "+req.OperationName, 400)
	}
}

type syncFixture struct {
	svc   *Service
	st    *store.Store
	shelf *fakeShelf
	gate  *hcGate // between the server and the shelf; see hcgate_test.go
}

func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	offline.Watch(t)
	ctx, cancel := context.WithCancel(context.Background())
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	shelf := &fakeShelf{ubs: map[int64]*fakeUB{}, nextID: 1000, calls: map[string]int{}, pages: 200}
	gate := newGate(shelf)
	srv := httptest.NewServer(gate)
	client := NewClient(srv.URL)
	client.Limiter = NewLimiter(1000, time.Second, 100)
	client.SetToken("good")
	jm := jobs.NewManager(st, 2, nil)
	svc := New(st, client, jm, events.NewBroker())
	t.Cleanup(func() {
		cancel()
		srv.Close()
		st.Close()
		shelf.mu.Lock()
		defer shelf.mu.Unlock()
		if len(shelf.unknown) > 0 {
			t.Errorf("operations the fake Hardcover does not know: %v", shelf.unknown)
		}
	})
	set := DefaultSyncSettings()
	set.Enabled = true
	if _, err := svc.SetSyncSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	// The token's account counts as fetched in full, as after the first
	// refresh: the sync never compares before that (account.go).
	svc.updateState(ctx, func(st *syncState) { st.CacheToken = client.TokenFingerprint() })
	return &syncFixture{svc: svc, st: st, shelf: shelf, gate: gate}
}

func (f *syncFixture) book(t *testing.T, id, hcID int64) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := f.st.W.Exec(`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, fmt.Sprintf("u%d", id), fmt.Sprintf("Book %d", id), fmt.Sprintf("Book %d", id), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.W.Exec(`INSERT INTO hc_books (id, title, pages, fetched_at) VALUES (?, 'x', 200, ?)`, hcID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.W.Exec(`UPDATE books SET hardcover_id = ? WHERE id = ?`, hcID, id); err != nil {
		t.Fatal(err)
	}
}

func (f *syncFixture) drain(t *testing.T) {
	t.Helper()
	st, _ := f.svc.SyncSettings(context.Background())
	f.svc.drain(context.Background(), st, now().Add(time.Hour), nil) // UTC, as the sync loop passes it
}

func (f *syncFixture) local(t *testing.T, id int64) (status string, progress sql.NullFloat64, rating sql.NullFloat64, fin sql.NullTime) {
	t.Helper()
	err := f.st.R.QueryRow(`SELECT status, progress, rating, finished_at FROM reading_states WHERE book_id = ?`, id).
		Scan(&status, &progress, &rating, &fin)
	if err == sql.ErrNoRows {
		return "unread", progress, rating, fin
	}
	if err != nil {
		t.Fatal(err)
	}
	return
}

func (f *syncFixture) remote(hcID int64) *fakeUB {
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	for _, ub := range f.shelf.ubs {
		if ub.BookID == hcID {
			c := *ub
			return &c
		}
	}
	return nil
}

func (f *syncFixture) refresh(t *testing.T) {
	t.Helper()
	if _, err := f.svc.refresh(context.Background(), true, func(float64, string) {}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncEndToEnd(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()

	// A newly linked book goes to Hardcover as want-to-read.
	f.book(t, 1, 100)
	f.drain(t)
	ub := f.remote(100)
	if ub == nil || ub.Status != 1 {
		t.Fatalf("new book on Hardcover: %+v", ub)
	}
	var queued int
	_ = f.st.R.QueryRow(`SELECT count(*) FROM hc_sync_queue`).Scan(&queued)
	if queued != 0 {
		t.Fatalf("queue not emptied: %d", queued)
	}

	// Reading here with progress and a rating: status, rating and pages go out,
	// and the rating does not turn the book into "read".
	p, r := 0.4, 4.0
	if err := f.st.UpdateReadingState(ctx, 1, store.ReadingUpdate{Status: ptr("reading"), Progress: &p, Rating: &r}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
	ub = f.remote(100)
	if ub.Status != 2 || ub.Rating == nil || *ub.Rating != 4 {
		t.Fatalf("after reading here: status %d rating %v", ub.Status, ub.Rating)
	}
	if rd := ub.Reads[0]; rd.Pages == nil || *rd.Pages != 80 || rd.Started == nil {
		t.Fatalf("read: %+v", rd)
	}

	// Marked read on Hardcover: the next refresh brings it here.
	f.shelf.mu.Lock()
	for _, u := range f.shelf.ubs {
		f.shelf.setStatus(u, 3)
		d := "2026-12-14"
		f.shelf.open(u)
		u.Reads[0].Finished = &d
		u.At = time.Now().UTC().Add(time.Second)
	}
	f.shelf.mu.Unlock()
	f.refresh(t)
	status, prog, _, fin := f.local(t, 1)
	if status != "read" || prog.Float64 != 1 || localDate(fin) != "2026-12-14" {
		t.Fatalf("after read on Hardcover: %s %v %v", status, prog, fin)
	}
	f.drain(t)
	if rd := f.remote(100).Reads[0]; rd.Pages == nil || *rd.Pages != 200 {
		t.Fatalf("old progress pushed onto a read book: %+v", rd)
	}
	// Nothing left to push, and no echo.
	calls := f.shelf.calls["BookServerUpdateUserBook"]
	f.drain(t)
	f.refresh(t)
	if got := f.shelf.calls["BookServerUpdateUserBook"]; got != calls {
		t.Fatalf("echo pushes: %d -> %d", calls, got)
	}

	// Taken off the Hardcover shelves: not added again.
	f.shelf.mu.Lock()
	f.shelf.ubs = map[int64]*fakeUB{}
	f.shelf.mu.Unlock()
	f.book(t, 2, 200)
	f.drain(t)
	f.shelf.mu.Lock()
	for id, u := range f.shelf.ubs {
		if u.BookID == 200 {
			delete(f.shelf.ubs, id)
		}
	}
	f.shelf.mu.Unlock()
	f.refresh(t) // full: removal seen
	f.drain(t)
	if ub := f.remote(200); ub != nil {
		t.Fatalf("book 2 added again after removal: %+v", ub)
	}

	// The log has entries.
	log, err := f.svc.SyncLog(ctx, 0, 50)
	if err != nil || len(log) == 0 {
		t.Fatalf("log: %v %d", err, len(log))
	}
}

func TestSyncStaleCacheDoesNotOverwrite(t *testing.T) {
	f := newSyncFixture(t)
	// On Hardcover as read, but the cache does not know it yet.
	f.shelf.mu.Lock()
	ub := &fakeUB{ID: 77, BookID: 300}
	f.shelf.ubs[77] = ub
	f.shelf.setStatus(ub, 3)
	ub.At = time.Now().UTC()
	f.shelf.mu.Unlock()
	f.book(t, 3, 300)
	f.drain(t)
	if got := f.remote(300); got.Status != 3 {
		t.Fatalf("Hardcover status overwritten: %d", got.Status)
	}
	if st, _, _, _ := f.local(t, 3); st != "read" {
		t.Fatalf("library status: %s", st)
	}
	if n := f.shelf.calls["BookServerInsertUserBook"]; n != 0 {
		t.Fatalf("inserted %d times", n)
	}
}

func TestSyncConflictAsk(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	set, _ := f.svc.SyncSettings(ctx)
	set.Conflicts = "ask"
	if _, err := f.svc.SetSyncSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	f.book(t, 1, 100)
	r := 3.0
	_ = f.st.UpdateReadingState(ctx, 1, store.ReadingUpdate{Rating: &r}, time.Now().UTC())
	f.drain(t)
	if ub := f.remote(100); ub == nil || ub.Rating == nil || *ub.Rating != 3 {
		t.Fatalf("first push: %+v", ub)
	}
	// Both change the rating.
	r = 5
	_ = f.st.UpdateReadingState(ctx, 1, store.ReadingUpdate{Rating: &r}, time.Now().UTC())
	f.shelf.mu.Lock()
	for _, u := range f.shelf.ubs {
		x := 1.0
		u.Rating = &x
		u.At = time.Now().UTC()
	}
	f.shelf.mu.Unlock()
	f.refresh(t)
	var n int
	_ = f.st.R.QueryRow(`SELECT count(*) FROM review_items WHERE kind = ?`, KindConflict).Scan(&n)
	if n != 1 {
		t.Fatalf("review items: %d", n)
	}
	if err := f.svc.ResolveConflict(ctx, 1, true, nil); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
	if ub := f.remote(100); *ub.Rating != 5 {
		t.Fatalf("after keep library: %v", *ub.Rating)
	}
	_ = f.st.R.QueryRow(`SELECT count(*) FROM review_items WHERE kind = ?`, KindConflict).Scan(&n)
	if n != 0 {
		t.Fatalf("review item left: %d", n)
	}
}

func ptr[T any](v T) *T { return &v }
