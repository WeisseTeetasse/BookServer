package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/events"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/store"
)

// Upload over HTTP, wait for the job, then read the book and its thumbnail
// through the API, as a UI would.
func TestUploadEndToEnd(t *testing.T) {
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := &Server{Store: st, Events: events.NewBroker(), Paths: paths, Version: "test", StartedAt: time.Now()}
	jm := jobs.NewManager(st, 1, srv.NotifyJob)
	srv.Jobs = jm
	srv.Importer = &importer.Importer{Store: st, Paths: paths, Library: srv.NotifyLibrary}
	jm.Register(importer.KindImport, srv.Importer.ImportKind())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { jm.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	w, _ := mw.CreateFormFile("files", "Kindred.epub")
	w.Write(epubtest.Make(epubtest.Book{Title: "Kindred", Authors: []string{"Octavia E. Butler"},
		Cover: epubtest.JPEG(300, 450, color.RGBA{90, 20, 20, 255})}))
	mw.Close()
	res, err := http.Post(ts.URL+"/api/uploads", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	var job Job
	json.NewDecoder(res.Body).Decode(&job)
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted || job.Kind != "import" || job.Title == nil || *job.Title != "Importing Kindred" {
		t.Fatalf("upload: %d %+v", res.StatusCode, job)
	}

	deadline := time.Now().Add(10 * time.Second)
	for job.Status != Done && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		r, _ := http.Get(ts.URL + "/api/jobs/" + itoa(job.Id))
		json.NewDecoder(r.Body).Decode(&job)
		r.Body.Close()
	}
	if job.Status != Done || job.Result == nil {
		t.Fatalf("job: %+v", job)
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

	// No files at all is a 400.
	var empty bytes.Buffer
	mw = multipart.NewWriter(&empty)
	mw.Close()
	res, _ = http.Post(ts.URL+"/api/uploads", mw.FormDataContentType(), &empty)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty upload: %d", res.StatusCode)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
