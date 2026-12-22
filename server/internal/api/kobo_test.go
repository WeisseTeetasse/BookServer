package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/events"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/kepub"
	"bookserver/internal/kobo"
	"bookserver/internal/offline"
	"bookserver/internal/review"
	"bookserver/internal/store/storetest"
)

// A Kobo's whole life against the server, with a fake Kobo store: upload,
// KEPUB conversion, device setup, sync (ours + the store's), download,
// cover, reading progress back into the library, "read" elsewhere going to
// the Kobo, removal on the device, deletion from the library.
func TestKoboEndToEnd(t *testing.T) {
	offline.Watch(t)
	// Fake Kobo store.
	var storeMu sync.Mutex
	var storeSeen []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		storeMu.Lock()
		storeSeen = append(storeSeen, r.Method+" "+r.URL.Path+" token="+r.Header.Get("X-Kobo-SyncToken")+" auth="+r.Header.Get("Authorization"))
		storeMu.Unlock()
		switch r.URL.Path {
		case "/v1/initialization":
			u := "http://" + r.Host
			io.WriteString(w, `{"Resources":{"library_sync":"`+u+`/v1/library/sync","user_profile":"`+u+`/v1/user/profile","help":"https://help.kobo.com/x"}}`)
		case "/v1/library/sync":
			w.Header().Set("X-Kobo-SyncToken", "STORE-TOKEN-2")
			if r.Header.Get("X-Kobo-SyncToken") == "STORE-TOKEN-2" {
				io.WriteString(w, `[]`)
				return
			}
			io.WriteString(w, `[{"NewEntitlement":{"BookEntitlement":{"Id":"store-book"}}}]`)
		case "/v1/user/profile":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"profile":"from store"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()

	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := storetest.Open(context.Background(), paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := &Server{Store: st, Events: events.NewBroker(), Paths: paths, Version: "test", StartedAt: time.Now()}
	jm := jobs.NewManager(st, 1, srv.NotifyJob)
	srv.Jobs = jm
	srv.Review = &review.Queue{Store: st, Notify: srv.NotifyReview}
	srv.Importer = &importer.Importer{Store: st, Paths: paths, Library: srv.NotifyLibrary, Review: srv.Review}
	srv.Review.Register(importer.KindDuplicate, srv.Importer.DuplicateKind())
	jm.Register(importer.KindImport, srv.Importer.ImportKind())
	srv.Kepub = &kepub.Service{Store: st, Paths: paths, Jobs: jm, Events: srv.Events, Library: srv.NotifyLibrary}
	jm.Register(kepub.KindKepubify, srv.Kepub.Kind())
	var pushed []int64
	srv.Kobo = &kobo.Service{Store: st, Paths: paths, Library: srv.NotifyLibrary, ListenAddr: ":8200", StoreURL: fake.URL,
		ReadingChanged: func(_ context.Context, ids []int64) { pushed = append(pushed, ids...) }}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { jm.Run(ctx); close(done) }()
	go srv.Kepub.Start(ctx)
	defer func() { cancel(); <-done }()

	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Handler())
	mux.Handle(kobo.Prefix, srv.Kobo.Handler(kobo.Prefix))
	ts := httptest.NewServer(mux)
	defer ts.Close()

	upload(t, ts.URL, "Kindred.epub", epubtest.Make(epubtest.Book{Title: "Kindred", Authors: []string{"Octavia E. Butler"},
		Series: "Standalones", SeriesIndex: "2", Extra: "Some text. More text.",
		Cover: epubtest.JPEG(300, 450, color.RGBA{90, 20, 20, 255})}))

	// The KEPUB appears on its own.
	var status KoboStatus
	deadline := time.Now().Add(15 * time.Second)
	for {
		getJSON(t, ts.URL+"/api/kobo", &status)
		if status.Kepub.Ready == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status.Kepub.Ready != 1 || status.Kepub.Books != 1 || !status.Settings.ProxyStore || len(status.SetupSteps) == 0 {
		t.Fatalf("kobo status: %+v", status)
	}

	// Add a Kobo.
	var dev KoboDevice
	res := doJSON(t, "POST", ts.URL+"/api/kobo/devices", `{"name":"Libra"}`, &dev)
	if res.StatusCode != http.StatusCreated || len(dev.ApiEndpoints) == 0 || !strings.Contains(dev.ApiEndpoints[0], "/kobo-sync/") {
		t.Fatalf("create device: %d %+v", res.StatusCode, dev)
	}
	token := dev.ApiEndpoints[0][strings.LastIndex(dev.ApiEndpoints[0], "/")+1:]
	base := ts.URL + "/kobo-sync/" + token

	// Unknown token.
	if r, _ := http.Get(ts.URL + "/kobo-sync/nope/v1/initialization"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown token: %d", r.StatusCode)
	}

	// Initialization: store resources, store addresses rewritten to us.
	var initRes struct{ Resources map[string]string }
	getJSON(t, base+"/v1/initialization", &initRes)
	if initRes.Resources["library_sync"] != base+"/v1/library/sync" ||
		initRes.Resources["image_url_template"] != base+"/{ImageId}/{width}/{height}/false/image.jpg" ||
		initRes.Resources["help"] != "https://help.kobo.com/x" {
		t.Fatalf("resources: %+v", initRes.Resources)
	}

	// First sync: our book (new, with metadata and reading state) and the store's.
	entries, tok, more := koboSync(t, base, "")
	if more || len(entries) != 2 {
		t.Fatalf("sync 1: more=%v %s", more, js(entries))
	}
	ne := entries[0]["NewEntitlement"].(map[string]any)
	md := ne["BookMetadata"].(map[string]any)
	bookUUID := md["EntitlementId"].(string)
	urls := md["DownloadUrls"].([]any)
	dl := urls[0].(map[string]any)
	if md["Title"] != "Kindred" || dl["Format"] != "KEPUB" || md["Series"].(map[string]any)["Name"] != "Standalones" ||
		ne["ReadingState"].(map[string]any)["StatusInfo"].(map[string]any)["Status"] != "ReadyToRead" {
		t.Fatalf("new entitlement: %s", js(ne))
	}
	if _, ok := entries[1]["NewEntitlement"].(map[string]any)["BookEntitlement"].(map[string]any)["Id"]; !ok {
		t.Fatalf("store entry missing: %s", js(entries))
	}

	// The Kobo page's activity: the book just sent, with its device.
	var act KoboActivity
	getJSON(t, ts.URL+"/api/kobo/activity", &act)
	if len(act.RecentBooks) != 1 || act.RecentBooks[0].Title != "Kindred" || act.RecentBooks[0].DeviceName != "Libra" ||
		act.RecentBooks[0].BookId == nil || act.RecentBooks[0].RemovedOnKobo || !act.RecentBooks[0].Waiting {
		t.Fatalf("activity: %s", js(act))
	}
	getJSON(t, ts.URL+"/api/kobo", &status)
	if len(status.Devices) != 1 || status.Devices[0].BookCount != 1 {
		t.Fatalf("device before the Kobo confirmed the book: %+v", status.Devices)
	}

	// Download and cover.
	r, err := http.Get(dl["Url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || int64(len(data)) != int64(dl["Size"].(float64)) || !bytes.HasPrefix(data, []byte("PK")) {
		t.Fatalf("download: %d %d bytes, size %v", r.StatusCode, len(data), dl["Size"])
	}
	if r, _ := http.Get(base + "/" + bookUUID + "/355/530/false/image.jpg"); r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("cover: %d", r.StatusCode)
	}

	// Second sync: nothing new from us; the store gets its own token back.
	entries, _, _ = koboSync(t, base, tok)
	if len(entries) != 0 {
		t.Fatalf("sync 2: %s", js(entries))
	}
	getJSON(t, ts.URL+"/api/kobo/activity", &act) // the second sync confirmed the book
	if len(act.RecentBooks) != 1 || act.RecentBooks[0].Waiting {
		t.Fatalf("activity after sync 2: %s", js(act))
	}
	storeMu.Lock()
	last := storeSeen[len(storeSeen)-1]
	storeMu.Unlock()
	if !strings.Contains(last, "token=STORE-TOKEN-2") {
		t.Fatalf("store token not passed on: %s", last)
	}

	// Unknown endpoints go to the store, headers included.
	req, _ := http.NewRequest("GET", base+"/v1/user/profile", nil)
	req.Header.Set("Authorization", "Bearer device")
	r, _ = http.DefaultClient.Do(req)
	data, _ = io.ReadAll(r.Body)
	if !strings.Contains(string(data), "from store") {
		t.Fatalf("proxy: %d %s", r.StatusCode, data)
	}

	// Reading on the Kobo: progress lands in the library and goes on.
	var book Book
	getJSON(t, ts.URL+"/api/books/1", &book)
	putState := func(status string, pct float64, lm string) {
		body := `{"ReadingStates":[{"EntitlementId":"` + bookUUID + `","LastModified":"` + lm + `",
			"StatusInfo":{"Status":"` + status + `","LastModified":"` + lm + `","TimesStartedReading":1},
			"Statistics":{"SpentReadingMinutes":3000,"LastModified":"` + lm + `"},
			"CurrentBookmark":{"ProgressPercent":` + js(pct) + `,"LastModified":"` + lm + `","Location":{"Value":"kobo.12.3","Type":"KoboSpan","Source":"ch3.xhtml"}}}]}`
		var out map[string]any
		if res := doJSON(t, "PUT", base+"/v1/library/"+bookUUID+"/state", body, &out); res.StatusCode != 200 || out["RequestResult"] != "Success" {
			t.Fatalf("put state: %d %v", res.StatusCode, out)
		}
	}
	putState("Reading", 42, "2026-12-15T10:00:00Z")
	getJSON(t, ts.URL+"/api/books/1", &book)
	if book.Status != "reading" || book.Progress == nil || *book.Progress != 0.42 || len(pushed) != 1 {
		t.Fatalf("after Kobo progress: status %v progress %v pushed %v", book.Status, book.Progress, pushed)
	}
	// An older report (another Kobo that was offline) is ignored.
	putState("ReadyToRead", 0, "2026-12-14T10:00:00Z")
	getJSON(t, ts.URL+"/api/books/1", &book)
	if book.Status != "reading" {
		t.Fatalf("older report applied: %v", book.Status)
	}
	// The Kobo asks for the state: it gets its exact position back.
	var states []map[string]any
	getJSON(t, base+"/v1/library/"+bookUUID+"/state", &states)
	if len(states) != 1 || states[0]["CurrentBookmark"].(map[string]any)["Location"] == nil {
		t.Fatalf("get state: %s", js(states))
	}

	// Progress in the library does not go to the Kobo, "read" does.
	// Progress cannot be changed in the library at all: it comes only from the Kobo.
	if res := doJSON(t, "PATCH", ts.URL+"/api/books/1/reading", `{"progress":0.5}`, nil); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("progress edit accepted: %d", res.StatusCode)
	}
	getJSON(t, ts.URL+"/api/books/1", &book)
	if book.Progress == nil || *book.Progress != 0.42 {
		t.Fatalf("progress changed: %v", book.Progress)
	}
	entries, tok, _ = koboSync(t, base, tok)
	if len(entries) != 0 {
		t.Fatalf("unexpected entries: %s", js(entries))
	}
	doJSON(t, "PATCH", ts.URL+"/api/books/1/reading", `{"status":"read"}`, &book)
	entries, tok, _ = koboSync(t, base, tok)
	if len(entries) != 1 || entries[0]["ChangedReadingState"] == nil {
		t.Fatalf("read did not go to the Kobo: %s", js(entries))
	}
	if entries, tok, _ = koboSync(t, base, tok); len(entries) != 0 {
		t.Fatalf("Finished sent twice: %s", js(entries))
	}

	// A second Kobo starts where the first one is (Finished).
	var dev2 KoboDevice
	doJSON(t, "POST", ts.URL+"/api/kobo/devices", `{"name":"Clara"}`, &dev2)
	base2 := ts.URL + "/kobo-sync/" + dev2.ApiEndpoints[0][strings.LastIndex(dev2.ApiEndpoints[0], "/")+1:]
	entries, _, _ = koboSync(t, base2, "")
	rs := entries[0]["NewEntitlement"].(map[string]any)["ReadingState"].(map[string]any)
	if rs["StatusInfo"].(map[string]any)["Status"] != "Finished" {
		t.Fatalf("seed on second Kobo: %s", js(rs))
	}

	// Removed on the first Kobo: stays in the library, not sent again.
	req, _ = http.NewRequest("DELETE", base+"/v1/library/"+bookUUID, nil)
	if r, _ := http.DefaultClient.Do(req); r.StatusCode != http.StatusNoContent {
		t.Fatalf("archive: %d", r.StatusCode)
	}
	if entries, tok, _ = koboSync(t, base, tok); len(entries) != 0 {
		t.Fatalf("archived book sent again: %s", js(entries))
	}
	getJSON(t, ts.URL+"/api/books/1", &book)
	if book.Title != "Kindred" {
		t.Fatalf("book gone from the library")
	}

	// Reset sends it again.
	doJSON(t, "POST", ts.URL+"/api/kobo/devices/"+itoa(dev.Id)+"/reset", "", &dev)
	if entries, tok, _ = koboSync(t, base, tok); len(entries) != 1 || entries[0]["NewEntitlement"] == nil {
		t.Fatalf("after reset: %s", js(entries))
	}

	// Deleted from the library: removed from the Kobo.
	if err := srv.Importer.DeleteBook(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	entries, _, _ = koboSync(t, base, tok)
	if len(entries) != 1 || entries[0]["ChangedEntitlement"].(map[string]any)["BookEntitlement"].(map[string]any)["IsRemoved"] != true {
		t.Fatalf("deleted book not removed: %s", js(entries))
	}
}

func koboSync(t *testing.T, base, token string) ([]map[string]any, string, bool) {
	t.Helper()
	req, _ := http.NewRequest("GET", base+"/v1/library/sync", nil)
	if token != "" {
		req.Header.Set("X-Kobo-SyncToken", token)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var out []map[string]any
	if err := json.NewDecoder(r.Body).Decode(&out); err != nil || r.StatusCode != 200 {
		t.Fatalf("sync: %d %v", r.StatusCode, err)
	}
	return out, r.Header.Get("X-Kobo-SyncToken"), r.Header.Get("X-Kobo-Sync") == "continue"
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	r, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		t.Fatalf("GET %s: %d %v", url, r.StatusCode, err)
	}
}

func doJSON(t *testing.T, method, url, body string, v any) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if v != nil {
		json.NewDecoder(r.Body).Decode(v)
	}
	return r
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

// Finishing a book on the Kobo, over the API a UI uses: the rating prompt
// waits in the review queue and its count, answering it takes it away, and
// rating the book on its page settles a prompt too.
func TestRateFinishedBook(t *testing.T) {
	c := newContract(t, newAPIEnv(t))
	e := c.env
	ctx := context.Background()
	now := time.Now().UTC()
	for id := 1; id <= 3; id++ {
		if _, err := e.st.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, 'B', 'B', ?, ?)`,
			id, fmt.Sprintf("00000000-0000-4000-8000-%012d", id), now, now); err != nil {
			t.Fatal(err)
		}
		if id == 3 {
			break
		}
		c.call(200, "PATCH", fmt.Sprintf("/books/%d/reading", id), map[string]any{"status": "read"})
		if _, err := e.srv.Review.Add(ctx, review.Item{Kind: review.KindRate, BookID: int64(id)}); err != nil {
			t.Fatal(err)
		}
	}
	waiting := func(want int) ReviewPage {
		t.Helper()
		p := decode[ReviewPage](t, c.call(200, "GET", "/review", nil))
		if p.Total != want || p.ByKind["reading.rate"] != want || len(p.Items) != want {
			t.Fatalf("queue %+v, want %d to rate", p, want)
		}
		return p
	}
	if a := waiting(2).Items[0].Actions; len(a) != 1 || a[0] != "skip" {
		t.Fatalf("actions %v", a)
	}
	if o := decode[OwnReview](t, c.call(200, "GET", "/books/1/review", nil)); o.State != "none" || o.Rating != nil || o.Linked {
		t.Fatalf("empty form: %+v", o)
	}
	for _, body := range []map[string]any{{"text": "no stars"}, {"rating": 4.2}, {"rating": 6}} {
		c.call(400, "PUT", "/books/1/review", body)
	}
	c.call(400, "PUT", "/books/3/review", map[string]any{"rating": 4}) // not read
	c.call(404, "PUT", "/books/999999/review", map[string]any{"rating": 4})
	c.call(404, "GET", "/books/999999/review", nil)
	waiting(2)

	o := decode[OwnReview](t, c.call(200, "PUT", "/books/1/review", map[string]any{"rating": 3.5, "text": "Good.", "spoilers": true}))
	if o.State != "pending" || o.Text != "Good." || !o.Spoilers || o.Rating == nil || *o.Rating != 3.5 {
		t.Fatalf("saved: %+v", o)
	}
	waiting(1)
	if st := decode[BookStats](t, c.call(200, "GET", "/books/1/stats", nil)); st.Review == nil || st.Review.Text != "Good." {
		t.Fatalf("book page: %+v", st.Review)
	}
	c.call(200, "PATCH", "/books/2/reading", map[string]any{"rating": 4})
	waiting(0)
}
