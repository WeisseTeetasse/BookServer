package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/events"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/review"
	"bookserver/internal/store/storetest"
)

// Upload over HTTP, wait for the job, then read the book and its thumbnail
// through the API, as a UI would.
func TestUploadEndToEnd(t *testing.T) {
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
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { jm.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	job := upload(t, ts.URL, "Kindred.epub", epubtest.Make(epubtest.Book{Title: "Kindred", Authors: []string{"Octavia E. Butler"},
		Cover: epubtest.JPEG(300, 450, color.RGBA{90, 20, 20, 255})}))
	if job.Title == nil || *job.Title != "Importing Kindred" {
		t.Fatalf("upload: %+v", job)
	}

	r, _ := http.Get(ts.URL + "/api/books")
	var page BookPage
	json.NewDecoder(r.Body).Decode(&page)
	r.Body.Close()
	if page.Total != 1 || page.Items[0].Title != "Kindred" || page.Items[0].CoverUrl == nil || page.Items[0].CoverColor == nil {
		t.Fatalf("books: %+v", page)
	}
	r, _ = http.Get(ts.URL + *page.Items[0].CoverUrl)
	r.Body.Close()
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumbnail: %d %s", r.StatusCode, r.Header.Get("Content-Type"))
	}

	// Another edition goes into the review queue; keepOld removes it.
	upload(t, ts.URL, "Kindred (2).epub", epubtest.Make(epubtest.Book{Title: "Kindred", Authors: []string{"Octavia E. Butler"}, Extra: "x"}))
	r, _ = http.Get(ts.URL + "/api/review")
	var queue ReviewPage
	json.NewDecoder(r.Body).Decode(&queue)
	r.Body.Close()
	if queue.Total != 1 || queue.ByKind["duplicate"] != 1 || len(queue.Items) != 1 || queue.Items[0].OtherBook == nil ||
		queue.Items[0].OtherBook.Id != page.Items[0].Id || len(queue.Items[0].Actions) != 3 {
		t.Fatalf("review queue: %+v", queue)
	}
	res, _ := http.Post(ts.URL+"/api/review/"+itoa(queue.Items[0].Id)+"/resolve", "application/json", strings.NewReader(`{"action":"bogus"}`))
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bogus action: %d", res.StatusCode)
	}
	res, _ = http.Post(ts.URL+"/api/review/"+itoa(queue.Items[0].Id)+"/resolve", "application/json", strings.NewReader(`{"action":"keepOld"}`))
	var resolved ReviewResolved
	json.NewDecoder(res.Body).Decode(&resolved)
	res.Body.Close()
	if res.StatusCode != 200 || resolved.BookId == nil || *resolved.BookId != page.Items[0].Id {
		t.Fatalf("resolve: %d %+v", res.StatusCode, resolved)
	}
	r, _ = http.Get(ts.URL + "/api/books")
	json.NewDecoder(r.Body).Decode(&page)
	r.Body.Close()
	if page.Total != 1 {
		t.Fatalf("books after keepOld: %d", page.Total)
	}

	// No files at all is a 400.
	var empty bytes.Buffer
	mw := multipart.NewWriter(&empty)
	mw.Close()
	res, _ = http.Post(ts.URL+"/api/uploads", mw.FormDataContentType(), &empty)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty upload: %d", res.StatusCode)
	}
}

// upload sends one file and waits for its import job to finish.
func upload(t *testing.T, base, name string, data []byte) Job {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	w, _ := mw.CreateFormFile("files", name)
	w.Write(data)
	mw.Close()
	res, err := http.Post(base+"/api/uploads", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	var job Job
	json.NewDecoder(res.Body).Decode(&job)
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted || job.Kind != "import" {
		t.Fatalf("upload: %d %+v", res.StatusCode, job)
	}
	deadline := time.Now().Add(10 * time.Second)
	for job.Status != Done && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		r, _ := http.Get(base + "/api/jobs/" + itoa(job.Id))
		json.NewDecoder(r.Body).Decode(&job)
		r.Body.Close()
	}
	if job.Status != Done || job.Result == nil {
		t.Fatalf("job: %+v", job)
	}
	return job
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
