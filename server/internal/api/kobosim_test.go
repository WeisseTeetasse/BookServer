package api

import (
	"context"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/events"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/kepub"
	"bookserver/internal/kobo"
	"bookserver/internal/kobosim"
	"bookserver/internal/offline"
	"bookserver/internal/review"
	"bookserver/internal/store/storetest"
)

// The pretend Kobo against a whole BookServer: link, paged first sync with
// downloads and covers, a collection, reading on the device, "read"
// elsewhere, removal on the device and in the library, a factory reset.
func TestKoboSimulator(t *testing.T) {
	offline.Watch(t)
	// A Kobo store that knows nothing (and refuses the pretend sign-in).
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/initialization":
			io.WriteString(w, `{"Resources":{"help":"https://help.kobo.com/x"}}`)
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
	srv.Kobo = &kobo.Service{Store: st, Paths: paths, Library: srv.NotifyLibrary, ListenAddr: ":8200", StoreURL: fake.URL}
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

	// Enough books for more than one sync round.
	const count = 130 // more than one sync batch (100)
	for i := 1; i <= count; i++ {
		b := epubtest.Book{Title: fmt.Sprintf("Book %03d", i), Authors: []string{"Author " + fmt.Sprint(i%7)}, Extra: "Text."}
		if i == 1 {
			b.Cover = epubtest.JPEG(300, 450, color.RGBA{20, 40, 90, 255})
		}
		upload(t, ts.URL, fmt.Sprintf("b%03d.epub", i), epubtest.Make(b))
	}
	var status KoboStatus
	for deadline := time.Now().Add(60 * time.Second); ; {
		getJSON(t, ts.URL+"/api/kobo", &status)
		if status.Kepub.Ready == count || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status.Kepub.Ready != count {
		t.Fatalf("kepubs: %+v", status.Kepub)
	}
	var shelf map[string]any
	if r := doJSON(t, "POST", ts.URL+"/api/shelves", `{"name":"Favourites","bookIds":[1,2,3]}`, &shelf); r.StatusCode != http.StatusCreated {
		t.Fatalf("shelf: %d %v", r.StatusCode, shelf)
	}

	// Progress taken over from Hardcover: a percentage without a place.
	if _, err := st.W.ExecContext(context.Background(), `INSERT INTO reading_states (book_id, status, progress, progress_seed, updated_at)
		SELECT id, 'reading', 0.4, 0.4, ?1 FROM books WHERE title = 'Book 120'
		ON CONFLICT (book_id) DO UPDATE SET status = 'reading', progress = 0.4, progress_seed = 0.4, updated_at = ?1`, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	lg := &kobosim.Log{}
	var lines []string
	lg.Watch(func(l kobosim.Line) { lines = append(lines, l.Level+": "+l.Text) })
	dev, err := kobosim.NewDevice("Mock Kobo", t.TempDir(), ts.URL, lg)
	if err != nil {
		t.Fatal(err)
	}
	sim := kobosim.New(dev)
	run := func(cmd string) []string {
		t.Helper()
		out, err := sim.Exec(cmd, "test")
		if err != nil {
			t.Fatalf("%s: %v\nlog:\n%s", cmd, err, strings.Join(lines, "\n"))
		}
		return out
	}
	noProblems := func(since time.Time) {
		t.Helper()
		if w, b := lg.Problems(since); b > 0 || w > 1 { // one warning: the store refuses the sign-in
			t.Fatalf("%d warnings, %d errors:\n%s", w, b, strings.Join(lines, "\n"))
		}
	}

	// First sync: everything arrives, in more than one round.
	start := time.Now()
	run("sync")
	s := sim.Status().State
	if len(s.Books) != count || len(s.Tags) != 1 {
		t.Fatalf("after sync: %d books, %d tags\n%s", len(s.Books), len(s.Tags), strings.Join(lines, "\n"))
	}
	for _, b := range s.Books {
		if b.Title == "Book 120" && (b.Status != "Reading" || b.Progress != 40 || b.Place != "OEBPS/text.xhtml#kobo.1.1") {
			t.Fatalf("the Kobo does not open the book at its progress: %+v", b)
		}
	}
	rounds := 0
	for _, l := range lines {
		if strings.Contains(l, "Sync round") {
			rounds++
		}
	}
	if rounds < 2 {
		t.Fatalf("expected paged sync, got %d rounds\n%s", rounds, strings.Join(lines, "\n"))
	}
	for _, b := range s.Books {
		if b.FileSize == 0 || b.NeedsFile {
			t.Fatalf("not downloaded: %+v", b)
		}
	}
	if b := s.ByN(1); b == nil || b.Title != "Book 001" || !b.CoverOK {
		t.Fatalf("book 1: %+v", b)
	}
	if tg := s.SortedTags()[0]; tg.Name != "Favourites" || len(tg.Items) != 3 {
		t.Fatalf("collection: %+v", tg)
	}
	noProblems(start)

	// Nothing new the second time.
	before := len(lines)
	run("sync")
	if !strings.Contains(strings.Join(lines[before:], "\n"), "nothing new") {
		t.Fatalf("second sync:\n%s", strings.Join(lines[before:], "\n"))
	}

	// Reading on the device reaches the library.
	var book Book
	run("read 1 2 4") // a look of four minutes changes nothing
	getJSON(t, ts.URL+"/api/books/1", &book)
	if book.Status != "want" || book.Progress != nil {
		t.Fatalf("after a look: %v %v", book.Status, book.Progress)
	}
	run("read 1 42")
	getJSON(t, ts.URL+"/api/books/1", &book)
	if book.Status != "reading" || book.Progress == nil || *book.Progress != 0.42 {
		t.Fatalf("after read: %v %v", book.Status, book.Progress)
	}
	run("finish 2")
	getJSON(t, ts.URL+"/api/books/2", &book)
	if book.Status != "read" {
		t.Fatalf("after finish: %v", book.Status)
	}

	// Marked read in the library: the device hears it on the next sync.
	doJSON(t, "PATCH", ts.URL+"/api/books/3/reading", `{"status":"read"}`, &book)
	run("sync")
	if b := sim.Status().State.ByN(3); b.Status != "Finished" {
		t.Fatalf("book 3 on device: %+v", b)
	}

	// Removed on the device: gone there, still in the library, not sent back.
	run("remove 4")
	if r, _ := http.Get(ts.URL + "/api/books/4"); r.StatusCode != 200 {
		t.Fatalf("book 4 gone from library: %d", r.StatusCode)
	}
	run("sync")
	if len(sim.Status().State.Books) != count-1 {
		t.Fatalf("removed book came back")
	}

	// Deleted in the library: removed from the device.
	if err := srv.Importer.DeleteBook(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	run("sync")
	if len(sim.Status().State.Books) != count-2 {
		t.Fatalf("deleted book still on the device: %d", len(sim.Status().State.Books))
	}

	// The screens draw.
	for _, c := range []string{"home", "library 2", "collections", "collection 1", "book 1"} {
		run(c)
		screen := strings.Join(kobosim.Render(sim.Status(), 30, time.Now()), "\n")
		if !strings.Contains(screen, "Home") || strings.Count(screen, "\n") != 29 {
			t.Fatalf("%s screen:\n%s", c, screen)
		}
	}

	// Through the control API.
	api := httptest.NewServer(kobosim.Control(sim))
	defer api.Close()
	out, err := kobosim.Send(strings.TrimPrefix(api.URL, "http://"), "status")
	if err != nil || len(out) == 0 || !strings.Contains(out[0], "Mock Kobo") {
		t.Fatalf("api status: %v %v", out, err)
	}
	if _, err := kobosim.Send(strings.TrimPrefix(api.URL, "http://"), "read 999 5"); err == nil {
		t.Fatal("api: no error for a missing book")
	}

	noProblems(start)

	// Factory reset: the device is empty (and signs in to the store again).
	start = time.Now()
	run("reset yes")
	if len(sim.Status().State.Books) != 0 {
		t.Fatal("reset kept books")
	}

	// Wi-Fi drops before the covers: the Kobo never asks again by itself, so
	// BookServer offers the missing one under a new id (kobo/covers.go).
	dev.LoseCovers = true
	run("sync")
	dev.LoseCovers = false
	run("sync")
	byTitle := func(title string) *kobosim.Book {
		for _, b := range sim.Status().State.Books {
			if b.Title == title {
				return b
			}
		}
		t.Fatalf("%s is not on the device", title)
		return nil
	}
	if b := byTitle("Book 001"); b.CoverOK {
		t.Fatalf("a lost cover arrived: %+v", b)
	}
	if _, err := st.W.ExecContext(context.Background(), "UPDATE kobo_device_covers SET offered_at = ?", time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	run("sync")
	if b := byTitle("Book 001"); !b.CoverOK || b.CoverID != b.ImageID {
		t.Fatalf("the missed cover did not come: %+v", b)
	}

	// A changed cover comes without downloading the book again.
	changed := *byTitle("Book 001")
	if _, err := st.W.ExecContext(context.Background(), "UPDATE books SET cover_version = cover_version + 1 WHERE uuid = ?", changed.UUID); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dev.Dir, "books", changed.UUID+".kepub.epub")); err != nil {
		t.Fatal(err)
	}
	run("sync")
	if b := byTitle("Book 001"); b.CoverID == changed.CoverID || b.CoverID != b.ImageID || !b.CoverOK || b.NeedsFile {
		t.Fatalf("the changed cover did not come: %+v", b)
	}
	if _, err := os.Stat(filepath.Join(dev.Dir, "books", changed.UUID+".kepub.epub")); err == nil {
		t.Fatal("a changed cover made the Kobo download the book again")
	}
	noProblems(start)
}
