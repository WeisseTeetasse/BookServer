package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/content"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/events"
	"bookserver/internal/hardcover"
	"bookserver/internal/highlights"
	"bookserver/internal/home"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/kepub"
	"bookserver/internal/kobo"
	"bookserver/internal/logs"
	"bookserver/internal/offline"
	"bookserver/internal/reader"
	"bookserver/internal/review"
	"bookserver/internal/search"
	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

// apiEnv is the whole server wired the way cmd/bookserver/main.go wires it,
// with Hardcover and the Kobo store replaced by local fakes, behind a real
// HTTP listener.
type apiEnv struct {
	t     *testing.T
	srv   *Server
	st    *store.Store
	paths config.Paths
	ts    *httptest.Server
	hc    *fakeHardcover
	kobo  *httptest.Server
}

func newAPIEnv(t *testing.T) *apiEnv {
	t.Helper()
	offline.Watch(t)
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	st, err := storetest.Open(ctx, paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	logger := logs.New(io.Discard, false)
	if err := logger.LoadLevel(ctx, st); err != nil {
		t.Fatal(err)
	}

	hc := &fakeHardcover{calls: map[string]int{}}
	hcSrv := httptest.NewServer(hc)
	koboStore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/initialization":
			io.WriteString(w, `{"Resources":{"library_sync":"http://`+r.Host+`/v1/library/sync"}}`)
		case "/v1/library/sync":
			io.WriteString(w, `[]`)
		default:
			http.NotFound(w, r)
		}
	}))

	broker := events.NewBroker()
	srv := &Server{Store: st, Events: broker, Paths: paths, Version: "test", StartedAt: time.Now().UTC(),
		Closing: ctx, Log: logger}
	jm := jobs.NewManager(st, 2, srv.NotifyJob)
	srv.Jobs = jm
	srv.Home = &home.Service{Store: st}
	jm.Register("demo", jobs.Demo)
	srv.Review = &review.Queue{Store: st, Notify: srv.NotifyReview}
	srv.Review.Register(review.KindRate, srv.Review.RateKind()) // finished books to rate
	srv.Importer = &importer.Importer{Store: st, Paths: paths, Library: srv.NotifyLibrary, Review: srv.Review}
	srv.Review.Register(importer.KindDuplicate, srv.Importer.DuplicateKind())
	jm.Register(importer.KindImport, srv.Importer.ImportKind())
	jm.Register(importer.KindThumbnails, srv.Importer.ThumbnailsKind())
	client := hardcover.NewClient(hcSrv.URL)
	client.Limiter = hardcover.NewLimiter(1000, time.Second, 100)
	srv.Hardcover = hardcover.New(st, client, jm, broker)
	srv.Hardcover.DataDir = paths.Root
	srv.Hardcover.Review = srv.Review
	srv.Review.Register(hardcover.ReviewKind, srv.Hardcover.ReviewQueueKind())
	srv.Review.Register(hardcover.KindConflict, srv.Hardcover.ConflictKind())
	if err := srv.Hardcover.LoadToken(ctx); err != nil {
		t.Fatal(err)
	}
	srv.Kepub = &kepub.Service{Store: st, Paths: paths, Jobs: jm, Events: broker, Library: srv.NotifyLibrary}
	jm.Register(kepub.KindKepubify, srv.Kepub.Kind())
	srv.Finder = &search.Service{Store: st}
	textIndex, err := content.Open(ctx, paths.ContentDB, false)
	if err != nil {
		t.Fatal(err)
	}
	srv.Content = &content.Service{Store: st, Paths: paths, Jobs: jm, Events: broker, Index: textIndex}
	jm.Register(content.KindIndex, srv.Content.Kind())
	srv.Kobo = &kobo.Service{Store: st, Paths: paths, Library: srv.NotifyLibrary, Changed: srv.NotifyKobo,
		ListenAddr: ":8200", StoreURL: koboStore.URL}
	srv.Kobo.Review = srv.Review
	srv.Review.Register(review.KindReread, srv.Kobo.RereadKind()) // read books open on a Kobo for longer
	srv.Kobo.ReadingChanged = srv.Hardcover.PushReading
	srv.Highlights = &highlights.Service{Store: st, Paths: paths, Changed: srv.NotifyHighlights,
		Quotes: hardcover.Quotes{S: srv.Hardcover}}
	srv.Kobo.Highlights = srv.Highlights
	srv.Reader = &reader.Service{Store: st, Paths: paths, Events: broker, Kobo: srv.Kobo, PlaceChanged: srv.NotifyPlace, Settle: textIndex.Settle}
	srv.Kobo.PlaceChanged = srv.NotifyPlace

	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Handler())
	mux.Handle(kobo.Prefix, srv.Kobo.Handler(kobo.Prefix))
	mux.Handle("/api/v3/content/", srv.Kobo.RootHandler())
	ts := httptest.NewServer(mux)

	var wg sync.WaitGroup
	wg.Add(5)
	go func() { defer wg.Done(); logger.Attach(st, srv.NotifyLog).Run(ctx) }()
	go func() { defer wg.Done(); jm.Run(ctx) }()
	go func() { defer wg.Done(); srv.Kepub.Start(ctx) }()
	go func() { defer wg.Done(); srv.Content.Start(ctx) }()
	go func() { defer wg.Done(); srv.Reader.Start(ctx) }()
	t.Cleanup(func() {
		ts.Close()
		cancel()
		wg.Wait()
		hcSrv.Close()
		koboStore.Close()
		textIndex.Close()
		st.Close()
		if len(hc.unknown) > 0 {
			t.Errorf("operations the fake Hardcover does not know: %v", hc.unknown)
		}
	})
	return &apiEnv{t: t, srv: srv, st: st, paths: paths, ts: ts, hc: hc, kobo: koboStore}
}

// do sends a request with an optional JSON body and returns the response
// with its body read.
func (e *apiEnv) do(method, path string, body any) (*http.Response, []byte) {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		js, _ := json.Marshal(b)
		rd = bytes.NewReader(js)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, data
}

// must sends a request, requires the status and decodes the body into out.
func (e *apiEnv) must(status int, method, path string, body, out any) {
	e.t.Helper()
	res, data := e.do(method, path, body)
	if res.StatusCode != status {
		e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.StatusCode, status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatalf("%s %s: decode: %v: %s", method, path, err, data)
		}
	}
}

// multipart builds a multipart/form-data body with one file part.
func multipartBody(field string, files map[string][]byte) (string, []byte) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for name, data := range files {
		w, _ := mw.CreateFormFile(field, name)
		w.Write(data)
	}
	mw.Close()
	return mw.FormDataContentType(), b.Bytes()
}

// uploadBooks uploads EPUBs and waits for the import job to finish.
func (e *apiEnv) uploadBooks(files map[string][]byte) Job {
	e.t.Helper()
	ct, body := multipartBody("files", files)
	res, err := http.Post(e.ts.URL+"/api/uploads", ct, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	var job Job
	json.NewDecoder(res.Body).Decode(&job)
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		e.t.Fatalf("upload: status %d", res.StatusCode)
	}
	return e.waitJob(job.Id)
}

// waitJob polls a job until it has ended.
func (e *apiEnv) waitJob(id int64) Job {
	e.t.Helper()
	var job Job
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		e.must(200, "GET", fmt.Sprintf("/api/jobs/%d", id), nil, &job)
		if job.Status == Done || job.Status == Failed || job.Status == Canceled {
			return job
		}
	}
	e.t.Fatalf("job %d did not finish: %+v", id, job)
	return job
}

// waitFor polls cond until it holds.
func (e *apiEnv) waitFor(what string, cond func() bool) {
	e.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	e.t.Fatalf("timed out waiting for %s", what)
}

// sampleBook is a small synthetic EPUB.
func sampleBook(title, author, isbn string, rgb color.RGBA) []byte {
	return epubtest.Make(epubtest.Book{
		Title: title, Authors: []string{author}, ISBN: isbn, Language: "en", Date: "2001",
		Description: "<p>A made-up book for tests.</p>", Series: "Test Series", SeriesIndex: "1",
		Cover: epubtest.JPEG(300, 450, rgb),
		Extra: "The lighthouse keeper counted the waves. Another page of words about the sea.",
	})
}

// fakeHardcover answers the GraphQL operations the Hardcover client sends,
// with a tiny fixed account: one list, one book on the reading shelf.
type fakeHardcover struct {
	mu    sync.Mutex
	calls map[string]int
	// unknown: operations it has no answer for; they fail the test.
	unknown []string
}

func (f *fakeHardcover) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OperationName string         `json:"operationName"`
		Variables     map[string]any `json:"variables"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	f.mu.Lock()
	f.calls[req.OperationName]++
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer good-token" {
		io.WriteString(w, `{"errors":[{"message":"Could not verify JWT","extensions":{"code":"invalid-jwt"}}]}`)
		return
	}
	w.Header().Set("X-Ratelimit-Daily-Limit", "5000")
	w.Header().Set("X-Ratelimit-Daily-Remaining", "4990")
	book := `{"id":501,"title":"The Lighthouse","subtitle":null,"slug":"the-lighthouse","release_year":2001,"pages":200,` +
		`"description":"Waves.","rating":4.1,"users_count":10,"image":null,` +
		`"contributions":[{"contribution":"Author","author":{"name":"Ada Example"}}],"book_series":[]}`
	switch req.OperationName {
	case "BookServerMe":
		io.WriteString(w, `{"data":{"me":[{"id":42,"username":"tester"}]}}`)
	case "BookServerMyLists":
		io.WriteString(w, `{"data":{"me":[{"lists":[{"id":10,"name":"Up next","slug":"up-next","description":"",`+
			`"books_count":1,"ranked":true,"updated_at":"2026-12-15T16:32:56+00:00"}]}]}}`)
	case "BookServerInsertListBook":
		io.WriteString(w, `{"data":{"insert_list_book":{"id":71,"list_book":{"position":0}}}}`)
	case "BookServerListBookIds":
		io.WriteString(w, `{"data":{"list_books":[{"id":71}]}}`)
	case "BookServerDeleteListBook":
		io.WriteString(w, `{"data":{"delete_list_book":{"id":71}}}`)
	case "BookServerFollowedLists":
		io.WriteString(w, `{"data":{"followed_lists":[]}}`)
	case "BookServerListBooks":
		io.WriteString(w, `{"data":{"list_books":[{"book_id":501,"position":0}]}}`)
	case "BookServerUserBooks":
		io.WriteString(w, `{"data":{"user_books":[{"id":5,"book_id":501,"status_id":2,"rating":null,`+
			`"date_added":"2026-12-15","updated_at":"2026-12-15T16:32:51+00:00","user_book_reads":[]}]}}`)
	case "BookServerUserBooksSince", "BookServerUserBook", "BookServerUserBookByBook":
		io.WriteString(w, `{"data":{"user_books":[]}}`)
	case "BookServerLinks":
		io.WriteString(w, `{"data":{"books":[{"id":501,"canonical_id":null}]}}`)
	case "BookServerBooks":
		io.WriteString(w, `{"data":{"books":[`+book+`]}}`)
	case "BookServerCovers":
		io.WriteString(w, `{"data":{"books":[{"image":{"url":"https://assets.hardcover.app/main.jpg","width":400,"height":600}}],`+
			`"editions":[{"id":9,"release_date":"1999-01-01","edition_format":"Paperback","image":{"url":"https://assets.hardcover.app/nine.jpg","width":300,"height":450},`+
			`"language":{"language":"German","code2":"de"},"publisher":{"name":"Heyne"}}]}}`)
	case "BookServerEditionsByISBN":
		io.WriteString(w, `{"data":{"editions":[]}}`)
	case "BookServerSearch":
		io.WriteString(w, `{"data":{"search":{"results":{"found":0,"hits":[]}}}}`)
	case "BookServerGoals":
		io.WriteString(w, `{"data":{"me":[{"goals":[]}]}}`)
	case "BookServerJournal":
		io.WriteString(w, `{"data":{"reading_journals":[]}}`)
	case "FindQuotes":
		io.WriteString(w, `{"data":{"reading_journals":[]}}`)
	case "AddQuote":
		if o, _ := req.Variables["o"].(map[string]any); o["book_id"] != 501.0 {
			io.WriteString(w, `{"errors":[{"message":"no such book"}]}`)
			return
		}
		io.WriteString(w, `{"data":{"res":{"id":7001,"errors":null}}}`)
	case "DeleteQuote":
		io.WriteString(w, `{"data":{"res":{"id":7001}}}`)
	case "BookServerInsertUserBook":
		io.WriteString(w, `{"data":{"insert_user_book":{"id":900,"error":null}}}`)
	case "BookServerUpdateUserBook":
		io.WriteString(w, `{"data":{"update_user_book":{"id":900,"error":null}}}`)
	case "BookServerInsertRead", "BookServerUpdateRead":
		io.WriteString(w, `{"data":{"x":{"id":901,"error":null}}}`)
	case "BookServerDeleteUserBook":
		io.WriteString(w, `{"data":{"delete_user_book":{"id":900}}}`)
	default:
		f.mu.Lock()
		f.unknown = append(f.unknown, req.OperationName)
		f.mu.Unlock()
		http.Error(w, "unknown op "+req.OperationName, http.StatusBadRequest)
	}
}
