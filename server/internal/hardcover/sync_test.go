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
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/store"
)

// ---- plan: pure decisions ----

func row(local, remote map[string]string, base map[string]string) syncRow {
	r := syncRow{BookID: 1, HCBookID: 100, Title: "T", HasRemote: remote != nil, Pages: 200,
		Local:  map[string]string{"status": "want", "progress": "", "rating": "", "started": "", "finished": ""},
		Remote: map[string]string{"status": "", "progress": "", "rating": "", "started": "", "finished": ""},
		Base:   map[string]*string{}, ChangedAt: map[string]time.Time{}, Conflicts: map[string]bool{}}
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

func TestPlan(t *testing.T) {
	st := DefaultSyncSettings()
	st.Enabled = true
	cases := []struct {
		name string
		r    syncRow
		st   func(*SyncSettings)
		want string
	}{
		{"new book goes to Hardcover as want",
			row(nil, nil, nil), nil, "status toHardcover ->want planned"},
		{"adding off",
			row(nil, nil, nil), func(s *SyncSettings) { s.AddToHardcover = false },
			"status toHardcover ->want skipped"},
		{"first compare: want here yields to Hardcover",
			row(nil, map[string]string{"status": "reading"}, nil), nil, "status fromHardcover want->reading planned"},
		{"local change pushed",
			row(map[string]string{"status": "reading", "progress": "40", "started": "2026-12-01"},
				map[string]string{"status": "want"},
				map[string]string{"status": "want", "progress": "", "started": ""}), nil,
			"status toHardcover want->reading planned; progress toHardcover ->40 planned; started toHardcover ->2026-12-01 planned"},
		{"progress never pulled (Kobo is the source)",
			row(map[string]string{"status": "reading", "progress": "40"},
				map[string]string{"status": "reading", "progress": "70"},
				map[string]string{"status": "reading", "progress": "40"}), nil, ""},
		{"progress within one percent is equal",
			row(map[string]string{"status": "reading", "progress": "41"},
				map[string]string{"status": "reading", "progress": "40"},
				map[string]string{"status": "reading", "progress": "35"}), nil, ""},
		{"remote read pulled",
			row(map[string]string{"status": "reading"}, map[string]string{"status": "read", "finished": "2026-12-14"},
				map[string]string{"status": "reading", "finished": ""}), nil,
			"status fromHardcover reading->read planned; finished fromHardcover ->2026-12-14 planned"},
		{"readOnly blocks other pulls",
			row(map[string]string{"status": "reading"}, map[string]string{"status": "dnf"},
				map[string]string{"status": "reading"}), func(s *SyncSettings) { s.StatusFromHardcover = "readOnly" }, ""},
		{"removed on Hardcover is respected",
			row(nil, nil, map[string]string{"status": ""}), nil, ""},
		{"conflict: newest wins (library newer)",
			func() syncRow {
				r := row(map[string]string{"rating": "4"}, map[string]string{"status": "want", "rating": "2"},
					map[string]string{"status": "want", "rating": "3"})
				r.RemoteAt = time.Now().Add(-time.Hour)
				r.ChangedAt["rating"] = time.Now()
				return r
			}(), nil, "rating toHardcover 2->4 planned"},
		{"conflict: newest wins (Hardcover newer)",
			func() syncRow {
				r := row(map[string]string{"rating": "4"}, map[string]string{"status": "want", "rating": "2"},
					map[string]string{"status": "want", "rating": "3"})
				r.RemoteAt = time.Now()
				r.ChangedAt["rating"] = time.Now().Add(-time.Hour)
				return r
			}(), nil, "rating fromHardcover 4->2 planned"},
		{"conflict: ask",
			row(map[string]string{"rating": "4"}, map[string]string{"status": "want", "rating": "2"},
				map[string]string{"status": "want", "rating": "3"}),
			func(s *SyncSettings) { s.Conflicts = "ask" }, "rating none 2->4 conflict"},
		{"field off",
			row(map[string]string{"rating": "4"}, map[string]string{"status": "want"}, map[string]string{"status": "want"}),
			func(s *SyncSettings) { s.Rating = DirOff }, ""},
		{"no page count",
			func() syncRow {
				r := row(map[string]string{"status": "reading", "progress": "40"}, map[string]string{"status": "reading"},
					map[string]string{"status": "reading", "progress": ""})
				r.Pages = 0
				return r
			}(), nil, "progress toHardcover ->40 skipped"},
	}
	for _, c := range cases {
		s := st
		if c.st != nil {
			c.st(&s)
		}
		if got := changes(plan(c.r, s)); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
	}
}

// ---- end to end against a fake Hardcover shelf ----

type fakeRead struct {
	ID       int64   `json:"id"`
	Started  *string `json:"started_at"`
	Finished *string `json:"finished_at"`
	Pages    *int    `json:"progress_pages"`
}

type fakeUB struct {
	ID     int64
	BookID int64
	Status int
	Rating *float64
	Reads  []*fakeRead
	At     time.Time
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
		if f.open(ub) == nil {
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
		p := f.pages
		r.Pages = &p
	}
}

func (f *fakeShelf) json(ub *fakeUB) string {
	type read struct {
		ID       int64    `json:"id"`
		Started  *string  `json:"started_at"`
		Finished *string  `json:"finished_at"`
		Progress *float64 `json:"progress"`
		Pages    *int     `json:"progress_pages"`
		Edition  any      `json:"edition"`
	}
	var reads []read
	for _, r := range ub.Reads {
		rd := read{ID: r.ID, Started: r.Started, Finished: r.Finished, Pages: r.Pages, Edition: map[string]int{"pages": f.pages}}
		if r.Pages != nil {
			p := float64(*r.Pages) / float64(f.pages) * 100
			rd.Progress = &p
		}
		reads = append(reads, rd)
	}
	b, _ := json.Marshal(map[string]any{
		"id": ub.ID, "book_id": ub.BookID, "status_id": ub.Status, "rating": ub.Rating,
		"updated_at": ub.At.Format(time.RFC3339Nano), "edition": map[string]int{"pages": f.pages},
		"user_book_reads": reads,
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
		if ub := f.ubs[id("id")]; ub != nil {
			list(ub)
		} else {
			list()
		}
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
		obj := v["object"].(map[string]any)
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
		if x, ok := rd["started_at"]; ok {
			s, _ := x.(string)
			target.Started = &s
		}
		if x, ok := rd["finished_at"]; ok {
			s, _ := x.(string)
			target.Finished = &s
		}
		if x, ok := rd["progress_pages"].(float64); ok {
			n := int(x)
			target.Pages = &n
		}
		touch(owner)
		fmt.Fprintf(w, `{"data":{"x":{"id":%d,"error":null}}}`, target.ID)
	case "BookServerUserBooks", "BookServerUserBooksSince":
		var all []*fakeUB
		for _, ub := range f.ubs {
			all = append(all, ub)
		}
		list(all...)
	case "BookServerMyLists":
		io.WriteString(w, `{"data":{"me":[{"lists":[]}]}}`)
	case "BookServerFollowedLists":
		io.WriteString(w, `{"data":{"followed_lists":[]}}`)
	case "BookServerBooks":
		io.WriteString(w, `{"data":{"books":[]}}`)
	default:
		http.Error(w, "unknown op "+req.OperationName, 400)
	}
}

type syncFixture struct {
	svc   *Service
	st    *store.Store
	shelf *fakeShelf
}

func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	shelf := &fakeShelf{ubs: map[int64]*fakeUB{}, nextID: 1000, calls: map[string]int{}, pages: 200}
	srv := httptest.NewServer(shelf)
	client := NewClient(srv.URL)
	client.Limiter = NewLimiter(1000, time.Second, 100)
	client.SetToken("good")
	jm := jobs.NewManager(st, 2, nil)
	svc := New(st, client, jm, events.NewBroker())
	t.Cleanup(func() { cancel(); srv.Close(); st.Close() })
	set := DefaultSyncSettings()
	set.Enabled = true
	if _, err := svc.SetSyncSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	return &syncFixture{svc: svc, st: st, shelf: shelf}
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
	if err := f.svc.ResolveConflict(ctx, 1, true); err != nil {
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
