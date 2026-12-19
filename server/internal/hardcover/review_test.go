package hardcover

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/review"
	"bookserver/internal/store/dbq"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testJPEG(w, h int, c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, nil)
	return buf.Bytes()
}

// fakeCovers answers cover downloads with a 400 x 600 picture. Linking a book
// starts one in the background, so it must outlast the fixture's workers:
// call it before the cleanup that stops them.
func fakeCovers(t *testing.T) {
	t.Helper()
	old := coverHTTP
	coverHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Host != "assets.hardcover.app" {
			t.Errorf("unexpected cover download: %s %s", r.Method, r.URL)
			return nil, errors.New("unexpected cover download")
		}
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(testJPEG(400, 600, color.RGBA{30, 60, 160, 255}))), Header: http.Header{}}, nil
	})}
	t.Cleanup(func() { coverHTTP = old })
}

// reviewFixture is a fixture with the review queue and a data folder.
func reviewFixture(t *testing.T) (*fixture, *review.Queue, config.Paths) {
	// Before newFixture, so it is put back only after the workers stopped.
	oldDebounce := applyDebounce
	applyDebounce = 0
	t.Cleanup(func() { applyDebounce = oldDebounce })
	f := newFixture(t)
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	f.svc.DataDir = paths.Root
	q := &review.Queue{Store: f.st}
	f.svc.Review = q
	q.Register(ReviewKind, f.svc.ReviewQueueKind())
	f.svc.Client.SetToken("good")
	return f, q, paths
}

// idle waits until no Hardcover job is queued or running.
func (f *fixture) idle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := f.st.RQ.ListJobsByStatus(context.Background(), dbq.ListJobsByStatusParams{Statuses: []string{"queued", "running"}, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("jobs did not finish")
}

type shown struct {
	title, authors, series, published, desc string
	index                                   float64
	pages, coverVersion                     int64
}

func (f *fixture) shown(t *testing.T, id int64) shown {
	t.Helper()
	var s shown
	var series, pub, desc sql.NullString
	var idx sql.NullFloat64
	var pages sql.NullInt64
	err := f.st.R.QueryRow(`SELECT b.title, s.name, b.series_index, b.published_date, b.description, b.page_count, b.cover_version,
		COALESCE((SELECT group_concat(a.name, ' & ') FROM book_authors ba JOIN authors a ON a.id = ba.author_id WHERE ba.book_id = b.id ORDER BY ba.position), '')
		FROM books b LEFT JOIN series s ON s.id = b.series_id WHERE b.id = ?`, id).
		Scan(&s.title, &series, &idx, &pub, &desc, &pages, &s.coverVersion, &s.authors)
	if err != nil {
		t.Fatal(err)
	}
	s.series, s.index, s.published, s.desc, s.pages = series.String, idx.Float64, pub.String, desc.String, pages.Int64
	return s
}

func TestReviewQueueAndMetadata(t *testing.T) {
	f, q, paths := reviewFixture(t)
	ctx := context.Background()

	f.addBook(t, 1, "A Wizard of Earthsea", "Le Guin, Ursula K.", "978-0-547-77374-2") // by ISBN
	f.addBook(t, 2, "Piranesi", "Susanna Clarke", "")                                  // by search
	f.addBook(t, 3, "Earthsea", "", "")                                                // vague
	f.addBook(t, 4, "Some Unknown Zine", "Nobody", "")                                 // nothing
	if _, err := f.st.W.Exec(`UPDATE books SET published_date = '2020-09-15', description = '<p>Own.</p>' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}

	j, err := f.svc.EnqueueMatch(ctx, MatchParams{All: true})
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, j)
	f.idle(t)

	// Uncertain and missing matches wait in the review queue.
	items, err := f.st.RQ.ListReviewItems(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[int64]string{}
	for _, it := range items {
		if it.Kind != ReviewKind {
			t.Fatalf("kind %q", it.Kind)
		}
		reasons[it.BookID] = it.Reason
	}
	if len(items) != 2 || reasons[3] != ReasonUncertain || reasons[4] != ReasonNotFound {
		t.Fatalf("review items: %+v", items)
	}

	// Confident matches show Hardcover's details.
	b1 := f.shown(t, 1)
	if b1.title != "A Wizard of Earthsea" || b1.authors != "Ursula K. Le Guin" || b1.series != "Earthsea Cycle" || b1.index != 1 ||
		b1.pages != 183 || b1.published != "1968" || b1.desc != "<p>Ged&#39;s story.</p>" || b1.coverVersion != 1 {
		t.Fatalf("book 1 after match: %+v", b1)
	}
	if _, err := os.Stat(paths.CoverPath("u1", "thumb")); err != nil {
		t.Fatalf("Hardcover cover not stored: %v", err)
	}
	if f.svc.MetadataSource(ctx, 1) != "hardcover" {
		t.Fatal("book 1 source")
	}
	// Hardcover has no description for Piranesi: the file's stays, and so
	// does its fuller date of the same year. Details are fetched in full
	// (the search result had no page count).
	if b2 := f.shown(t, 2); b2.desc != "<p>Own.</p>" || b2.published != "2020-09-15" || b2.pages != 272 {
		t.Fatalf("book 2: %+v", b2)
	}

	// Picking a candidate in review links the book and applies its details.
	itemFor := func(book int64) int64 {
		for _, it := range items {
			if it.BookID == book {
				return it.ID
			}
		}
		t.Fatalf("no item for %d", book)
		return 0
	}
	if _, err := q.Resolve(ctx, itemFor(3), ActionLink, nil); err == nil {
		t.Fatal("link without a choice accepted")
	}
	choice := int64(37746)
	if _, err := q.Resolve(ctx, itemFor(3), ActionLink, &choice); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Resolve(ctx, itemFor(4), ActionNoMatch, nil); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	if left, _ := f.st.RQ.ListReviewItems(ctx, 10); len(left) != 0 {
		t.Fatalf("items left: %+v", left)
	}
	if b3 := f.shown(t, 3); b3.title != "The Tombs of Atuan" || b3.series != "Earthsea Cycle" || b3.index != 2 || b3.authors != "Ursula K. Le Guin" {
		t.Fatalf("book 3 after link: %+v", b3)
	}
	if m, _ := f.svc.Match(ctx, 4); m.State != "rejected" {
		t.Fatalf("book 4: %s", m.State)
	}
	// A rerun leaves the user's decisions (and the queue) alone.
	j, _ = f.svc.EnqueueMatch(ctx, MatchParams{All: true, BookIDs: []int64{3, 4}})
	f.wait(t, j)
	f.idle(t)
	if left, _ := f.st.RQ.ListReviewItems(ctx, 10); len(left) != 0 {
		t.Fatalf("rerun queued again: %+v", left)
	}

	// Settings: keep the file's titles. Book 3 goes back to its own.
	set := DefaultMetadataSettings()
	set.Title = Off
	if _, err := f.svc.SetMetadataSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	if b3 := f.shown(t, 3); b3.title != "Earthsea" || b3.index != 2 {
		t.Fatalf("book 3 with titles off: %+v", b3)
	}
	if _, err := f.svc.SetMetadataSettings(ctx, MetadataSettings{Title: "nope"}); err == nil {
		t.Fatal("bad settings accepted")
	}
	if _, err := f.svc.SetMetadataSettings(ctx, DefaultMetadataSettings()); err != nil {
		t.Fatal(err)
	}
	f.idle(t)

	// The file's details on request, kept while linked.
	if _, err := f.svc.SetMetadataSource(ctx, 3, "file"); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	if b3 := f.shown(t, 3); b3.title != "Earthsea" || b3.series != "" || b3.authors != "" || f.svc.MetadataSource(ctx, 3) != "file" {
		t.Fatalf("book 3 with file details: %+v", b3)
	}
	j, _ = f.svc.EnqueueApply(ctx, ApplyParams{All: true, Force: true})
	f.wait(t, j)
	if b3 := f.shown(t, 3); b3.title != "Earthsea" {
		t.Fatalf("file choice not kept: %+v", b3)
	}
	if _, err := f.svc.SetMetadataSource(ctx, 3, "hardcover"); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	if b3 := f.shown(t, 3); b3.title != "The Tombs of Atuan" {
		t.Fatalf("back to Hardcover: %+v", b3)
	}

	// Unlinking puts everything back, cover included.
	if _, err := f.svc.SetMatch(ctx, 1, 0); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	b1 = f.shown(t, 1)
	if b1.title != "A Wizard of Earthsea" || b1.authors != "Le Guin, Ursula K." || b1.series != "" || b1.pages != 0 || b1.published != "" || b1.coverVersion != 0 {
		t.Fatalf("book 1 after unlink: %+v", b1)
	}
	if _, err := f.st.RQ.GetBookMetadata(ctx, 1); err != sql.ErrNoRows {
		t.Fatalf("metadata row kept: %v", err)
	}
	if _, err := os.Stat(paths.CoverPath("u1", "full")); !os.IsNotExist(err) {
		t.Fatalf("Hardcover cover kept: %v", err)
	}
	// Authors and series nobody uses any more are gone.
	var n int
	f.st.R.QueryRow(`SELECT COUNT(*) FROM authors WHERE name = 'Ursula K. Le Guin'`).Scan(&n)
	if n != 1 { // still used by book 3
		t.Fatalf("authors: %d", n)
	}
}

func TestCoverKeptWhenSharper(t *testing.T) {
	f, _, paths := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "9780547773742")
	// The file's cover is far larger than Hardcover's 400x600.
	own := testJPEG(1200, 1800, color.RGBA{200, 40, 40, 255})
	if err := os.MkdirAll(strings.TrimSuffix(paths.CoverPath("u1", "full"), "/full.jpg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.CoverPath("u1", "full"), own, 0o644); err != nil {
		t.Fatal(err)
	}
	f.st.W.Exec(`UPDATE books SET cover_version = 1, cover_color = '#c82828' WHERE id = 1`)
	j, _ := f.svc.EnqueueMatch(ctx, MatchParams{BookIDs: []int64{1}})
	f.wait(t, j)
	f.idle(t)
	if b := f.shown(t, 1); b.coverVersion != 1 || b.series != "Earthsea Cycle" {
		t.Fatalf("book: %+v", b)
	}
	got, _ := os.ReadFile(paths.CoverPath("u1", "full"))
	if !bytes.Equal(got, own) {
		t.Fatal("the sharper file cover was replaced")
	}
}

func TestMergeGuards(t *testing.T) {
	fv := fileValues{Title: "The Dread Wyrm", Authors: []string{"Margaret Weis", "Tracy Hickman"}}
	d := merge(fv, Book{Title: "Straszny Smok", Authors: []string{"Margaret Weis"}}, DefaultMetadataSettings(), false)
	if d.Title != "The Dread Wyrm" || len(d.Authors) != 2 {
		t.Fatalf("guards: %+v", d)
	}
	d = merge(fileValues{Title: "Ender’s Game", Authors: []string{"J. S. Dewes"}}, Book{Title: "Ender's Game", Authors: []string{"J.S.  Dewes"}}, DefaultMetadataSettings(), false)
	if d.Title != "Ender's Game" || d.Authors[0] != "J. S. Dewes" {
		t.Fatalf("normalize: %+v", d)
	}
	if got := normalizeAuthors([]string{"M.R.  Carey", "qntm", "A.G.R. Martin"}); got[0] != "M. R. Carey" || got[1] != "qntm" || got[2] != "A. G. R. Martin" {
		t.Fatalf("names: %v", got)
	}
}
