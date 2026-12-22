package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/events"
	"bookserver/internal/highlights"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/kepub"
	"bookserver/internal/kobo"
	"bookserver/internal/kobosim"
	"bookserver/internal/offline"
	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

const sampleText = "It was a bright cold day in April, and the clocks were striking thirteen. " +
	"The hallway smelt of boiled cabbage and old rag mats, and nobody had swept it for a week. " +
	"Outside, even through the shut window-pane, the world looked cold and colourless to him."

// Highlights from the pretend Kobo: local mode (no Kobo account), the
// highlights API, deletes both ways, the root path, cloud mode copying
// through to Kobo's reading services, and a KoboReader.sqlite import.
func TestKoboHighlights(t *testing.T) {
	offline.Watch(t)
	// Kobo's reading services, for cloud mode.
	var rsMu sync.Mutex
	var rsCalls []string
	rsSet := map[string]string{} // book uuid -> GET answer
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rsMu.Lock()
		defer rsMu.Unlock()
		rsCalls = append(rsCalls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer real-kobo" { // only a signed-in Kobo
			http.Error(w, "sign in", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/api/v3/content/checkforchanges":
			io.WriteString(w, `[]`)
		case r.Method == http.MethodGet:
			id := strings.Split(r.URL.Path, "/")[4]
			w.Header().Set("ETag", `W/"cloud-1"`)
			io.WriteString(w, rsSet[id])
		case r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer rs.Close()
	// A Kobo store that refuses the pretend sign-in, and names the reading services.
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/initialization":
			fmt.Fprintf(w, `{"Resources":{"reading_services_host":%q}}`, rs.URL)
		case "/v1/library/sync":
			io.WriteString(w, `[]`)
		default:
			http.Error(w, "no", http.StatusUnauthorized)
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
	srv.Highlights = &highlights.Service{Store: st, Paths: paths, Changed: srv.NotifyHighlights}
	srv.Kobo = &kobo.Service{Store: st, Paths: paths, Library: srv.NotifyLibrary, ListenAddr: ":8200", StoreURL: fake.URL, Highlights: srv.Highlights}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { jm.Run(ctx); close(done) }()
	go srv.Kepub.Start(ctx)
	defer func() { cancel(); <-done }()

	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Handler())
	mux.Handle(kobo.Prefix, srv.Kobo.Handler(kobo.Prefix))
	mux.Handle("/api/v3/content/", srv.Kobo.RootHandler())
	ts := httptest.NewServer(mux)
	defer ts.Close()

	const count = 3
	for i := 1; i <= count; i++ {
		upload(t, ts.URL, fmt.Sprintf("h%d.epub", i), epubtest.Make(epubtest.Book{Title: fmt.Sprintf("Novel %d", i),
			Authors: []string{"George Writer"}, Extra: fmt.Sprintf("%s Marker %d.", sampleText, i)}))
	}
	var status KoboStatus
	for deadline := time.Now().Add(60 * time.Second); ; {
		getJSON(t, ts.URL+"/api/kobo", &status)
		if status.Kepub.Ready == count || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status.Kepub.Ready != count || status.Settings.Highlights == nil || !*status.Settings.Highlights {
		t.Fatalf("kobo status: %+v %+v", status.Kepub, status.Settings)
	}

	lg := &kobosim.Log{}
	var lines []string
	var linesMu sync.Mutex
	lg.Watch(func(l kobosim.Line) { linesMu.Lock(); lines = append(lines, l.Level+": "+l.Text); linesMu.Unlock() })
	logText := func() string { linesMu.Lock(); defer linesMu.Unlock(); return strings.Join(lines, "\n") }
	dev, err := kobosim.NewDevice("Mock Kobo", t.TempDir(), ts.URL, lg)
	if err != nil {
		t.Fatal(err)
	}
	sim := kobosim.New(dev)
	run := func(cmd string) []string {
		t.Helper()
		out, err := sim.Exec(cmd, "test")
		if err != nil {
			t.Fatalf("%s: %v\nlog:\n%s", cmd, err, logText())
		}
		return out
	}
	run("sync")
	if rh, _ := sim.Status().State.Resources["reading_services_host"].(string); !strings.HasPrefix(rh, ts.URL+kobo.Prefix) {
		t.Fatalf("reading_services_host = %q", rh)
	}

	// Highlights, a note and a bookmark made on the Kobo reach the library.
	run("highlight 1 clocks were striking")
	run("note 1 What a first line")
	run("bookmark 2")
	run("sync")
	var page HighlightPage
	getJSON(t, ts.URL+"/api/highlights", &page)
	if page.Total != 2 {
		t.Fatalf("highlights: %+v\n%s", page, logText())
	}
	var hl, note Highlight
	for _, h := range page.Items {
		if h.Kind == "note" {
			note = h
		} else {
			hl = h
		}
	}
	if !strings.Contains(hl.Text, "clocks were striking thirteen") || hl.BookTitle != "Novel 1" || len(hl.Authors) != 1 ||
		hl.Authors[0] != "George Writer" || hl.Position == nil || hl.DeviceName == nil || *hl.DeviceName != "Mock Kobo" {
		t.Fatalf("highlight: %+v", hl)
	}
	if note.Note == nil || *note.Note != "What a first line" {
		t.Fatalf("note: %+v", note)
	}
	getJSON(t, ts.URL+"/api/highlights?bookId=2&kinds=bookmark", &page)
	if page.Total != 1 || page.Items[0].Kind != "bookmark" {
		t.Fatalf("bookmarks: %+v", page)
	}
	getJSON(t, ts.URL+"/api/highlights?q=writer", &page)
	if page.Total != 2 {
		t.Fatalf("search by author: %d", page.Total)
	}

	// Star, then delete here: in the trash, still on the Kobo, and the Kobo
	// never loses anything.
	doJSON(t, "PATCH", fmt.Sprintf("%s/api/highlights/%d", ts.URL, hl.Id), `{"starred":true}`, &hl)
	if !hl.Starred {
		t.Fatal("not starred")
	}
	doJSON(t, "DELETE", fmt.Sprintf("%s/api/highlights/%d", ts.URL, note.Id), "", nil)
	getJSON(t, ts.URL+"/api/highlights?trash=true", &page)
	if page.Total != 1 || page.Items[0].DeletedBy == nil || *page.Items[0].DeletedBy != "user" {
		t.Fatalf("trash: %+v", page)
	}
	run("sync")
	if n := len(sim.Status().State.AnnotationsOf("")); n != 3 {
		t.Fatalf("device has %d annotations\n%s", n, logText())
	}
	doJSON(t, "POST", fmt.Sprintf("%s/api/highlights/%d/restore", ts.URL, note.Id), "", &note)
	if note.DeletedAt != nil {
		t.Fatal("not restored")
	}

	// Deleted on the Kobo: in the trash here.
	run("unhighlight " + firstID(sim, "highlight"))
	run("sync")
	getJSON(t, ts.URL+"/api/highlights?trash=true", &page)
	if page.Total != 1 || *page.Items[0].DeletedBy != "kobo" {
		t.Fatalf("trash after Kobo delete: %+v", page)
	}
	var sum HighlightSummary
	getJSON(t, ts.URL+"/api/highlights/summary", &sum)
	if sum.Highlights != 1 || sum.Books != 1 || sum.Trash != 1 {
		t.Fatalf("summary: %+v", sum)
	}
	if strings.Contains(logText(), "LOST") {
		t.Fatalf("the Kobo lost highlights:\n%s", logText())
	}

	// A Kobo that calls the server root (no token) is still heard; it is
	// never handed a set it could take as complete.
	b1 := sim.Status().State.ByN(1).UUID
	r := doJSON(t, "POST", ts.URL+"/api/v3/content/checkforchanges", `[{"ContentId":"`+b1+`","etag":"W/\"0\""}]`, nil)
	if r.StatusCode != 200 {
		t.Fatalf("root checkforchanges: %d", r.StatusCode)
	}
	if r := doJSON(t, "GET", ts.URL+"/api/v3/content/"+b1+"/annotations", "", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("root GET: %d", r.StatusCode)
	}

	// Cloud mode: a signed-in Kobo (Authorization) with the store proxy on.
	// Calls go on to Kobo's reading services; the server keeps a copy.
	b3 := sim.Status().State.ByN(3).UUID
	getJSON(t, ts.URL+"/api/kobo", &status)
	base := status.Devices[0].ApiEndpoints[0]
	base = ts.URL + base[strings.Index(base, kobo.Prefix):]
	cloud := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer real-kobo")
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res
	}
	ann := func(id, text string) string {
		return `{"id":"` + id + `","type":"highlight","highlightedText":"` + text + `","clientLastModifiedUtc":"2026-12-16T10:00:00Z",` +
			`"location":{"span":{"chapterFilename":"OEBPS/text.xhtml","chapterProgress":0.5,"startPath":"span#kobo\\.1\\.1","startChar":0}}}`
	}
	if r := cloud("PATCH", "/api/v3/content/"+b3+"/annotations", `{"updatedAnnotations":[`+ann("c-1", "From the cloud one")+`,`+ann("c-2", "From the cloud two")+`],"deletedAnnotationIds":[]}`); r.StatusCode != 204 {
		t.Fatalf("cloud PATCH: %d", r.StatusCode)
	}
	// Kobo's cloud has only c-1 (c-2 was deleted on another Kobo) and an old one.
	rsMu.Lock()
	rsSet[b3] = `{"annotations":[` + ann("c-1", "From the cloud one") + `,` + ann("c-0", "Older one") + `],"nextPageOffsetToken":null}`
	rsMu.Unlock()
	if r := cloud("GET", "/api/v3/content/"+b3+"/annotations", ""); r.StatusCode != 200 {
		t.Fatalf("cloud GET: %d", r.StatusCode)
	}
	getJSON(t, fmt.Sprintf("%s/api/highlights?bookId=%d&sort=book", ts.URL, bookID(t, st, b3)), &page)
	got := []string{}
	for _, h := range page.Items {
		got = append(got, h.Text)
	}
	if strings.Join(got, "|") != "From the cloud one|Older one" && strings.Join(got, "|") != "Older one|From the cloud one" {
		t.Fatalf("cloud copy: %v", got)
	}
	rsMu.Lock()
	calls := strings.Join(rsCalls, "\n")
	rsMu.Unlock()
	if !strings.Contains(calls, "PATCH /api/v3/content/"+b3+"/annotations Bearer real-kobo") || !strings.Contains(calls, "GET /api/v3/content/"+b3) {
		t.Fatalf("reading services calls:\n%s", calls)
	}

	// The one-time import from a Kobo's database.
	dbPath := filepath.Join(t.TempDir(), "KoboReader.sqlite")
	makeKoboDB(t, dbPath, sim.Status().State.ByN(2).UUID)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "KoboReader.sqlite")
	data, _ := os.ReadFile(dbPath)
	fw.Write(data)
	mw.Close()
	res, err := http.Post(ts.URL+"/api/highlights/import", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	var imp HighlightImportResult
	json.NewDecoder(res.Body).Decode(&imp)
	res.Body.Close()
	if res.StatusCode != 200 || imp.Imported != 2 || imp.Books != 1 || imp.UnmatchedBooks != 1 {
		t.Fatalf("import: %d %+v", res.StatusCode, imp)
	}
	getJSON(t, fmt.Sprintf("%s/api/highlights?bookId=%d&kinds=highlight&kinds=note&kinds=bookmark", ts.URL, bookID(t, st, sim.Status().State.ByN(2).UUID)), &page)
	if page.Total != 3 { // the bookmark synced earlier, plus 2 imported
		t.Fatalf("after import: %+v", page)
	}
}

func firstID(sim *kobosim.Sim, kind string) string {
	for _, a := range sim.Status().State.AnnotationsOf("") {
		if a.Type == kind {
			return a.ID[:8]
		}
	}
	return "none"
}

func bookID(t *testing.T, st *store.Store, uuid string) int64 {
	t.Helper()
	var id int64
	if err := st.R.QueryRow("SELECT id FROM books WHERE uuid = ?", uuid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func makeKoboDB(t *testing.T, path, volume string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE Bookmark (BookmarkID TEXT, VolumeID TEXT, ContentID TEXT, StartContainerPath TEXT, StartOffset INT,
			EndContainerPath TEXT, EndOffset INT, Text TEXT, Annotation TEXT, DateCreated TEXT, DateModified TEXT,
			ChapterProgress REAL, Hidden TEXT, Type TEXT)`,
		`CREATE TABLE content (ContentID TEXT, Title TEXT)`,
		`INSERT INTO Bookmark VALUES ('imp-1', '` + volume + `', '` + volume + `!OEBPS!text.xhtml', 'span#kobo\.1\.1', 0, 'span#kobo\.1\.1', 20,
			'An imported highlight', NULL, '2026-01-02T03:04:05.000', '2026-01-02T03:04:05.000', 0.1, 'false', 'highlight')`,
		`INSERT INTO Bookmark VALUES ('imp-2', '` + volume + `', '` + volume + `!OEBPS!text.xhtml', 'span#kobo\.1\.2', 0, 'span#kobo\.1\.2', 20,
			'An imported note', 'my thought', '2026-01-02T03:04:05.000', '2026-01-03T03:04:05.000', 0.2, 'false', 'note')`,
		`INSERT INTO Bookmark VALUES ('imp-3', 'file:///mnt/onboard/other.epub', 'x', '', 0, '', 0,
			'Not ours', NULL, '2026-01-02T03:04:05.000', '', 0.2, 'false', 'highlight')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}
