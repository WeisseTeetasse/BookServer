package hardcover

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/offline"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

// mockHardcover answers our GraphQL operations with fixtures shaped like
// the live API's answers (recorded 2026-12-15).
type mockHardcover struct {
	mu    sync.Mutex
	calls map[string]int
	user  int64
	// books: answers other than mockBooks', for a book changed on Hardcover.
	books map[int64]string
	// booksAnswer, when set, is the answer to every request for books.
	booksAnswer string
	// gone: books merged into another one, or (0) deleted.
	gone map[int64]int64
	// linksAnswer, when set, is the answer to every question about links.
	linksAnswer string
	// unknown: operations it has no answer for; they fail the test.
	unknown []string
}

var mockBooks = map[int64]string{
	427401: `{"id":427401,"title":"A Wizard of Earthsea","subtitle":null,"slug":"a-wizard-of-earthsea","release_year":1968,"pages":183,"description":"Ged's story.","rating":3.9388297872340426,"users_count":4969,"image":{"url":"https://assets.hardcover.app/w.jpg"},"contributions":[{"contribution":"Author","author":{"name":"Ursula K. Le Guin"}}],"book_series":[{"position":1,"series":{"name":"Earthsea Cycle"}}]}`,
	175280: `{"id":175280,"title":"Piranesi","subtitle":null,"slug":"piranesi","release_year":2020,"pages":272,"description":null,"rating":"4.2","users_count":9593,"image":null,"contributions":[{"contribution":null,"author":{"name":"Susanna Clarke"}}],"book_series":[]}`,
	37746:  `{"id":37746,"title":"The Tombs of Atuan","slug":"the-tombs-of-atuan","release_year":1971,"pages":180,"rating":3.9,"users_count":2000,"image":{"url":"https://assets.hardcover.app/t.jpg"},"contributions":[{"contribution":"Author","author":{"name":"Ursula K. Le Guin"}}],"book_series":[{"position":2,"series":{"name":"Earthsea Cycle"}}]}`,
}

func (m *mockHardcover) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OperationName string         `json:"operationName"`
		Variables     map[string]any `json:"variables"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	m.mu.Lock()
	if m.calls == nil {
		m.calls = map[string]int{}
	}
	m.calls[req.OperationName]++
	user := m.user
	m.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer good" {
		io.WriteString(w, `{"errors":[{"message":"Could not verify JWT","extensions":{"code":"invalid-jwt"}}]}`)
		return
	}
	w.Header().Set("X-Ratelimit-Daily-Limit", "5000")
	w.Header().Set("X-Ratelimit-Daily-Remaining", "4990")
	switch req.OperationName {
	case "BookServerMe":
		fmt.Fprintf(w, `{"data":{"me":[{"id":%d,"username":"tester"}]}}`, user)
	case "BookServerMyLists":
		io.WriteString(w, `{"data":{"me":[{"lists":[
			{"id":10,"name":"Up next","slug":"up-next","description":"","books_count":3,"ranked":true,"updated_at":"2026-12-15T16:32:56.989056+00:00"},
			{"id":11,"name":"Owned","slug":"owned","description":"x","books_count":0,"ranked":false,"updated_at":"2026-12-15T16:29:16.008504+00:00"}]}]}}`)
	case "BookServerFollowedLists":
		io.WriteString(w, `{"errors":[{"message":"field 'followed_lists' not found in type: 'query_root'","extensions":{"code":"validation-failed"}}]}`)
	case "BookServerListBooks":
		io.WriteString(w, `{"data":{"list_books":[{"book_id":175280,"position":0},{"book_id":427401,"position":1},{"book_id":37746,"position":2}]}}`)
	case "BookServerUserBooks":
		io.WriteString(w, `{"data":{"user_books":[
			{"id":5,"book_id":427401,"status_id":3,"rating":"4.5","date_added":"2026-12-15","review_raw":" Wise and strange.\n\nRead it twice. ","reviewed_at":"2026-12-10T00:00:00","review_has_spoilers":true,"updated_at":"2026-12-15T16:32:51.331274+00:00","user_book_reads":[{"started_at":"2026-11-01","finished_at":"2026-11-20","progress":100,"progress_pages":183}]},
			{"id":6,"book_id":37746,"status_id":2,"rating":null,"date_added":"2026-12-15","updated_at":"2026-12-15T16:32:50.900089+00:00","user_book_reads":[{"started_at":null,"finished_at":"2025-01-01","progress":100,"progress_pages":null},{"started_at":"2026-12-15","finished_at":null,"progress":40.5,"progress_pages":73}]},
			{"id":7,"book_id":99,"status_id":42,"rating":null,"user_book_reads":[]}]}}`)
	case "BookServerUserBooksSince":
		io.WriteString(w, `{"data":{"user_books":[]}}`)
	case "BookServerLinks":
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.linksAnswer != "" {
			io.WriteString(w, m.linksAnswer)
			return
		}
		var links []string
		for _, v := range req.Variables["ids"].([]any) {
			canonical, is := m.gone[int64(v.(float64))]
			switch {
			case !is:
				links = append(links, fmt.Sprintf(`{"id":%.0f,"canonical_id":null}`, v))
			case canonical != 0:
				links = append(links, fmt.Sprintf(`{"id":%.0f,"canonical_id":%d}`, v, canonical))
			}
		}
		fmt.Fprintf(w, `{"data":{"books":[%s]}}`, strings.Join(links, ","))
	case "BookServerBooks":
		m.mu.Lock()
		answer := m.booksAnswer
		m.mu.Unlock()
		if answer != "" {
			io.WriteString(w, answer)
			return
		}
		var parts []string
		for _, id := range req.Variables["ids"].([]any) {
			b, ok := mockBooks[int64(id.(float64))]
			m.mu.Lock()
			if changed, is := m.books[int64(id.(float64))]; is {
				b, ok = changed, true
			}
			if canonical, is := m.gone[int64(id.(float64))]; is {
				ok = canonical != 0
				b = strings.Replace(b, `{`, fmt.Sprintf(`{"canonical_id":%d,`, canonical), 1)
			}
			m.mu.Unlock()
			if ok {
				parts = append(parts, b)
			}
		}
		fmt.Fprintf(w, `{"data":{"books":[%s]}}`, strings.Join(parts, ","))
	case "BookServerCovers":
		b, _ := os.ReadFile("testdata/covers.json")
		w.Write(b)
	case "BookServerEditionsByISBN":
		isbns, _ := json.Marshal(req.Variables["isbns"])
		if strings.Contains(string(isbns), "9780547773742") {
			io.WriteString(w, `{"data":{"editions":[{"id":30636300,"book_id":427401,"isbn_13":"9780547773742","isbn_10":"0547773749"}]}}`)
		} else {
			io.WriteString(w, `{"data":{"editions":[]}}`)
		}
	case "BookServerSearch":
		q := strings.ToLower(req.Variables["q"].(string))
		switch {
		case strings.Contains(q, "piranesi"):
			b, _ := os.ReadFile("testdata/search_piranesi.json")
			w.Write(b)
		case strings.Contains(q, "earthsea"):
			b, _ := os.ReadFile("testdata/search_earthsea.json")
			w.Write(b)
		default:
			io.WriteString(w, `{"data":{"search":{"results":{"found":0,"hits":[]}}}}`)
		}
	case "BookServerGoals":
		io.WriteString(w, `{"data":{"me":[{"goals":[]}]}}`)
	case "BookServerJournal":
		io.WriteString(w, `{"data":{"reading_journals":[]}}`)
	default:
		m.mu.Lock()
		m.unknown = append(m.unknown, req.OperationName)
		m.mu.Unlock()
		http.Error(w, "unknown op "+req.OperationName, 400)
	}
}

// change makes Hardcover answer with old replaced by new in a book.
func (m *mockHardcover) change(t *testing.T, id int64, old, new string) {
	t.Helper()
	if !strings.Contains(mockBooks[id], old) {
		t.Fatalf("book %d has no %s", id, old)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.books = map[int64]string{id: strings.Replace(mockBooks[id], old, new, 1)}
}

func (m *mockHardcover) count(op string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[op]
}

type fixture struct {
	svc    *Service
	st     *store.Store
	jm     *jobs.Manager
	mock   *mockHardcover
	broker *events.Broker
	cancel context.CancelFunc
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	offline.Watch(t)
	fakeCovers(t)
	ctx, cancel := context.WithCancel(context.Background())
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	mock := &mockHardcover{user: 42}
	srv := httptest.NewServer(mock)
	client := NewClient(srv.URL)
	client.Limiter = NewLimiter(1000, time.Second, 100)
	broker := events.NewBroker()
	jm := jobs.NewManager(st, 2, nil)
	svc := New(st, client, jm, broker)
	done := make(chan struct{})
	go func() { jm.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		srv.Close()
		st.Close()
		if len(mock.unknown) > 0 {
			t.Errorf("operations the fake Hardcover does not know: %v", mock.unknown)
		}
	})
	return &fixture{svc: svc, st: st, jm: jm, mock: mock, broker: broker, cancel: cancel}
}

func (f *fixture) wait(t *testing.T, j dbq.Job) dbq.Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got, err := f.st.RQ.GetJob(context.Background(), j.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == "done" || got.Status == "failed" || got.Status == "canceled" {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %d did not finish", j.ID)
	return j
}

func (f *fixture) addBook(t *testing.T, id int64, title, author, isbn string) {
	t.Helper()
	now := time.Now().UTC()
	_, err := f.st.W.Exec(`INSERT INTO books (id, uuid, title, sort_title, isbn, added_at, updated_at) VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?)`,
		id, fmt.Sprintf("u%d", id), title, title, isbn, now, now)
	if err != nil {
		t.Fatal(err)
	}
	if author != "" {
		_, err = f.st.W.Exec(`INSERT INTO authors (name, sort_name) VALUES (?, ?) ON CONFLICT (name) DO NOTHING`, author, author)
		if err == nil {
			_, err = f.st.W.Exec(`INSERT INTO book_authors (book_id, author_id) SELECT ?, id FROM authors WHERE name = ?`, id, author)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRefreshCachesListsAndStatuses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	if _, err := f.svc.EnqueueRefresh(ctx, true); err != ErrNoToken {
		t.Fatalf("refresh without token: %v", err)
	}
	j, err := f.svc.SetToken(ctx, "Bearer good")
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(t, j); j.Status != "done" {
		t.Fatalf("refresh: %s %s", j.Status, j.Error.String)
	}

	st, err := f.svc.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Configured || st.TokenHint != "good" || st.User == nil || st.User.ID != 42 || st.LastRefreshAt == nil ||
		st.Lists != 2 || st.UserBooks != 2 || st.LastError != "" || st.Quota.DailyRemaining != 4990 {
		t.Fatalf("status: %+v", st)
	}

	lists, err := f.svc.Lists(ctx)
	if err != nil || len(lists) != 2 || lists[0].Name != "Up next" || !lists[0].Ranked || !lists[0].Own {
		t.Fatalf("lists: %v %+v", err, lists)
	}
	l, entries, err := f.svc.List(ctx, 10)
	if err != nil || l.BooksCount != 3 || len(entries) != 3 {
		t.Fatalf("list: %v %+v %d", err, l, len(entries))
	}
	if e := entries[0].Book; e.ID != 175280 || e.Title != "Piranesi" || e.Authors[0] != "Susanna Clarke" || *e.Rating != 4.2 {
		t.Fatalf("first entry: %+v", e)
	}
	if e := entries[1].Book; e.SeriesName != "Earthsea Cycle" || *e.SeriesPosition != 1 || e.ImageURL == "" || e.URL() != "https://hardcover.app/books/a-wizard-of-earthsea" {
		t.Fatalf("second entry: %+v", e)
	}

	ubs, err := f.svc.UserBooks(ctx, "")
	if err != nil || len(ubs) != 2 {
		t.Fatalf("user books: %v %d", err, len(ubs))
	}
	byBook := map[int64]UserBookView{}
	for _, u := range ubs {
		byBook[u.BookID] = u
	}
	read, reading := byBook[427401], byBook[37746]
	if read.Status != "read" || *read.Rating != 4.5 || *read.Progress != 1 || read.FinishedAt == nil || read.Book.Title != "A Wizard of Earthsea" {
		t.Fatalf("read: %+v", read)
	}
	if reading.Status != "reading" || *reading.Progress != 0.405 || *reading.ProgressPages != 73 || reading.StartedAt == nil || reading.FinishedAt != nil {
		t.Fatalf("reading (the open read wins): %+v", reading.UserBook)
	}
	if only, _ := f.svc.UserBooks(ctx, "reading"); len(only) != 1 {
		t.Fatalf("status filter: %d", len(only))
	}
	// The owner's review is kept for the book page (trimmed, with its date).
	var review string
	var reviewed time.Time
	var spoilers int
	if err := f.st.R.QueryRowContext(ctx, `SELECT review, reviewed_at, review_spoilers FROM hc_user_books WHERE hc_book_id = 427401`).Scan(&review, &reviewed, &spoilers); err != nil {
		t.Fatal(err)
	}
	if review != "Wise and strange.\n\nRead it twice." || reviewed.Format(time.DateOnly) != "2026-12-10" || spoilers != 1 {
		t.Errorf("review %q %v %d", review, reviewed, spoilers)
	}
	var none sql.NullString
	f.st.R.QueryRowContext(ctx, `SELECT review FROM hc_user_books WHERE hc_book_id = 37746`).Scan(&none)
	if none.Valid {
		t.Errorf("entry without a review got %q", none.String)
	}

	// A quick refresh asks only for lists and changed statuses: no account
	// check, no unchanged list, no book details.
	before := map[string]int{}
	for _, op := range []string{"BookServerMe", "BookServerListBooks", "BookServerBooks", "BookServerUserBooks"} {
		before[op] = f.mock.count(op)
	}
	j, _ = f.svc.EnqueueRefresh(ctx, false)
	if j = f.wait(t, j); j.Status != "done" || !strings.Contains(j.Result.String, `"full":false`) {
		t.Fatalf("quick refresh: %s %s %s", j.Status, j.Error.String, j.Result.String)
	}
	for op, n := range before {
		if f.mock.count(op) != n {
			t.Errorf("quick refresh called %s", op)
		}
	}
	if f.mock.count("BookServerUserBooksSince") != 1 {
		t.Errorf("quick refresh did not fetch changed statuses")
	}
	if ubs, _ := f.svc.UserBooks(ctx, ""); len(ubs) != 2 {
		t.Errorf("quick refresh dropped statuses: %d", len(ubs))
	}
	if _, entries, _ := f.svc.List(ctx, 10); len(entries) != 3 {
		t.Errorf("quick refresh dropped list books: %d", len(entries))
	}

	// Another account's token replaces the cache.
	f.mock.mu.Lock()
	f.mock.user = 43
	f.mock.mu.Unlock()
	j, _ = f.svc.EnqueueRefresh(ctx, true)
	f.wait(t, j)
	st, _ = f.svc.Status(ctx)
	if st.User.ID != 43 || st.Lists != 2 {
		t.Fatalf("after account switch: %+v", st)
	}
}

func TestRejectedToken(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	j, _ := f.svc.SetToken(ctx, "bad")
	if j = f.wait(t, j); j.Status != "failed" {
		t.Fatalf("job: %s", j.Status)
	}
	st, _ := f.svc.Status(ctx)
	if !st.TokenRejected || st.LastError == "" {
		t.Fatalf("status: %+v", st)
	}
	// A new token clears the flag.
	j, _ = f.svc.SetToken(ctx, "good")
	f.wait(t, j)
	if st, _ = f.svc.Status(ctx); st.TokenRejected {
		t.Fatalf("still rejected: %+v", st)
	}
	if err := f.svc.ClearToken(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ = f.svc.Status(ctx); st.Configured || f.svc.Client.HasToken() {
		t.Fatalf("after clear: %+v", st)
	}
}

func TestMatching(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.Client.SetToken("good")

	f.addBook(t, 1, "A Wizard of Earthsea", "Le Guin, Ursula K.", "978-0-547-77374-2") // by ISBN
	f.addBook(t, 2, "Piranesi", "Susanna Clarke", "")                                  // by search
	f.addBook(t, 3, "Earthsea", "", "")                                                // vague
	f.addBook(t, 4, "Some Unknown Zine", "Nobody", "")                                 // nothing

	_, _, ch, cancel := f.broker.Subscribe(0)
	defer cancel()

	j, err := f.svc.EnqueueMatch(ctx, MatchParams{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(t, j); j.Status != "done" {
		t.Fatalf("match job: %s %s", j.Status, j.Error.String)
	}
	var res matchResult
	_ = json.Unmarshal([]byte(j.Result.String), &res)
	if res.Matched != 2 || res.Review != 1 || res.None != 1 {
		t.Fatalf("result: %+v", res)
	}

	m, err := f.svc.Match(ctx, 1)
	if err != nil || m.State != "auto" || m.Method != "isbn" || *m.HCBookID != 427401 || !m.Candidates[0].ByISBN {
		t.Fatalf("book 1: %v %+v", err, m)
	}
	m, _ = f.svc.Match(ctx, 2)
	if m.State != "auto" || *m.HCBookID != 175280 || len(m.Candidates) < 2 {
		t.Fatalf("book 2: %+v", m)
	}
	m, _ = f.svc.Match(ctx, 3)
	if m.State != "review" || len(m.Candidates) == 0 || m.Candidates[0].Book.Title == "" {
		t.Fatalf("book 3: %+v", m)
	}
	m, _ = f.svc.Match(ctx, 4)
	if m.State != "none" {
		t.Fatalf("book 4: %+v", m)
	}
	var hcID *int64
	_ = f.st.R.QueryRow(`SELECT hardcover_id FROM books WHERE id = 1`).Scan(&hcID)
	if hcID == nil || *hcID != 427401 {
		t.Fatalf("book 1 not linked: %v", hcID)
	}

	// Library and matches events went out.
	sawLibrary := false
	for len(ch) > 0 {
		ev := <-ch
		if ev.Name == "library" && strings.Contains(string(ev.Data), `"updated"`) {
			sawLibrary = true
		}
	}
	if !sawLibrary {
		t.Fatalf("no library event")
	}

	// The review queue and the user's decisions.
	queue, err := f.svc.Matches(ctx, []string{"review"}, 50, 0)
	if err != nil || len(queue) != 1 || queue[0].BookID != 3 {
		t.Fatalf("queue: %v %+v", err, queue)
	}
	all, err := f.svc.Matches(ctx, []string{"auto", "review", "none"}, 2, 1)
	if err != nil || len(all) != 2 {
		t.Fatalf("several states with paging: %v %d", err, len(all))
	}
	m, err = f.svc.SetMatch(ctx, 3, 427401)
	if err != nil || m.State != "confirmed" || *m.HCBookID != 427401 {
		t.Fatalf("confirm: %v %+v", err, m)
	}
	m, err = f.svc.SetMatch(ctx, 4, 0)
	if err != nil || m.State != "rejected" || m.HCBookID != nil {
		t.Fatalf("reject: %v %+v", err, m)
	}
	// Linked library books show on the Hardcover book.
	bv, err := f.svc.Book(ctx, 427401)
	if err != nil || len(bv.LibraryBookIDs) != 2 {
		t.Fatalf("library links: %v %+v", err, bv.LibraryBookIDs)
	}
	// Re-running keeps the user's decisions.
	j, _ = f.svc.EnqueueMatch(ctx, MatchParams{BookIDs: []int64{3, 4}})
	f.wait(t, j)
	if m, _ = f.svc.Match(ctx, 3); m.State != "confirmed" {
		t.Fatalf("decision overwritten: %+v", m)
	}
}

func TestNewBooksAreMatchedAutomatically(t *testing.T) {
	old := matchDebounce
	matchDebounce = 50 * time.Millisecond
	defer func() { matchDebounce = old }()

	f := newFixture(t)
	f.svc.Client.SetToken("good")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.svc.watchLibrary(ctx)
	// Publish only once the watcher listens (an event before that is missed).
	for deadline := time.Now().Add(5 * time.Second); f.broker.Subscribers() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the library watcher never subscribed")
		}
	}

	f.addBook(t, 7, "Piranesi", "Susanna Clarke", "")
	f.broker.Publish("library", libraryEvent{Action: "added", BookIDs: []int64{7}})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if m, err := f.svc.Match(context.Background(), 7); err == nil && m.State == "auto" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("new book was not matched")
}

func TestSearchIsCached(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Search(ctx, "piranesi", 1); err != ErrNoToken {
		t.Fatalf("no token: %v", err)
	}
	f.svc.Client.SetToken("good")
	r1, err := f.svc.Search(ctx, "Piranesi", 1)
	if err != nil || len(r1) != 2 {
		t.Fatalf("search: %v %d", err, len(r1))
	}
	r2, err := f.svc.Search(ctx, "  piranesi ", 1)
	if err != nil || len(r2) != 2 || r2[1].ID != r1[1].ID || f.mock.count("BookServerSearch") != 1 {
		t.Fatalf("cached search: %v %d calls=%d", err, len(r2), f.mock.count("BookServerSearch"))
	}
	// An ISBN query looks up the edition.
	r3, err := f.svc.Search(ctx, "0547773749", 1)
	if err != nil || len(r3) != 1 || r3[0].ID != 427401 {
		t.Fatalf("isbn search: %v %+v", err, r3)
	}
}

func TestPrintedISBNIsUsedAndStored(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.Client.SetToken("good")
	f.svc.DataDir = t.TempDir()

	// No author and no ISBN in the metadata, but an ISBN on the copyright page.
	f.addBook(t, 1, "A Wizard of Earthsea", "", "")
	dir := filepath.Join(f.svc.DataDir, "books", "u1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(dir, "book.epub"))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(file)
	w, _ := zw.Create("OEBPS/copyright.xhtml")
	io.WriteString(w, `<html><body><p>Copyright 1968</p><p>ISBN: 0-547-77374-9</p></body></html>`)
	zw.Close()
	file.Close()
	_, err = f.st.W.Exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (1, 'epub', 'books/u1/book.epub', 1, 'x', ?)`, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	j, _ := f.svc.EnqueueMatch(ctx, MatchParams{BookIDs: []int64{1}})
	f.wait(t, j)
	f.idle(t) // the match queued a job that copies the details and the cover
	m, err := f.svc.Match(ctx, 1)
	if err != nil || m.State != "auto" || *m.HCBookID != 427401 || !m.Candidates[0].ByISBN {
		t.Fatalf("match: %v %+v", err, m)
	}
	var isbn string
	_ = f.st.R.QueryRow(`SELECT isbn FROM books WHERE id = 1`).Scan(&isbn)
	if isbn != "9780547773742" {
		t.Fatalf("stored isbn %q", isbn)
	}
	if _, err := os.Stat(config.NewPaths(f.svc.DataDir).CoverPath("u1", "full")); err != nil {
		t.Errorf("Hardcover's cover was not stored: %v", err)
	}
}
