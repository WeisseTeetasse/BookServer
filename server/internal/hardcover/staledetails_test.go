package hardcover

import (
	"bytes"
	"context"
	"image/color"
	"os"
	"testing"
	"time"

	"bookserver/internal/store/dbq"
)

// Details that changed on Hardcover, or were found later, and must reach
// the library book (bug hunt pass 6: points 7, 9, 10 and 14).

// "Check again" linking a book to another record brings that record's details.
func TestRecheckAppliesNewDetails(t *testing.T) {
	f, _, _ := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "978-0-547-77374-2")
	if err := f.svc.saveBooks(ctx, []Book{{ID: 600, Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, Pages: 999}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetToken(ctx, "good"); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	f.link(t, 1, 600)
	if s := f.shown(t, 1); s.pages != 999 {
		t.Fatalf("setup: %+v", s)
	}
	j, err := f.svc.EnqueueRecheck(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(t, j); j.Status != "done" {
		t.Fatalf("recheck: %s %s", j.Status, j.Error.String)
	}
	f.idle(t)
	if s := f.shown(t, 1); s.pages != 183 || s.series != "Earthsea Cycle" || s.coverVersion == 0 {
		t.Fatalf("the new record's details did not come: %+v", s)
	}
}

func (f *fixture) isbn(t *testing.T) string {
	t.Helper()
	var s string
	if err := f.st.R.QueryRow(`SELECT COALESCE(isbn, '') FROM books WHERE id = 1`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

const foundISBN = "9781234567897"

// An ISBN found inside the book after details were applied stays when they
// are applied again, also with the file's details and unlinked.
func TestFoundISBNStays(t *testing.T) {
	f, _, _ := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "Wizard", "Ursula K. Le Guin", "")
	f.link(t, 1, earthsea)
	if err := f.svc.foundISBN(ctx, 1, foundISBN); err != nil {
		t.Fatal(err)
	}
	f.applyAll(t)
	if s := f.isbn(t); s != foundISBN {
		t.Fatalf("after applying again: %q", s)
	}
	if d, _ := f.svc.Details(ctx, 1); d.Automatic.ISBN != foundISBN {
		t.Fatalf("automatic: %q", d.Automatic.ISBN)
	}
	f.link(t, 1, 0)
	if s := f.isbn(t); s != foundISBN {
		t.Fatalf("after unlinking: %q", s)
	}
}

// Found while a cover downloads (another job lane): not overwritten with
// what was read before the download.
func TestFoundISBNDuringApply(t *testing.T) {
	f, _, _ := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "Wizard", "Ursula K. Le Guin", "")
	b, meta, _, fv, _, err := f.svc.readDetails(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	meta = dbq.BookMetadatum{BookID: 1, Source: "file", FileValues: `{"title":"Wizard","authors":[]}`}
	if err := f.svc.foundISBN(ctx, 1, foundISBN); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.write(ctx, b, meta, details{fileValues: fv, cover: "file"}, false); err != nil {
		t.Fatal(err)
	}
	if d, _ := f.svc.Details(ctx, 1); d.Values.ISBN != foundISBN || d.Automatic.ISBN != foundISBN {
		t.Fatalf("shown %q, automatic %q", d.Values.ISBN, d.Automatic.ISBN)
	}
}

// The owner's own ISBN, or none, wins over the one found; resetting it shows the found one.
func TestFoundISBNRespectsEdit(t *testing.T) {
	f, _, _ := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "Wizard", "Ursula K. Le Guin", "9780547773742")
	f.edit(t, 1, Edits{ISBN: ptr("")})
	// Another edition's file without an ISBN took the first one's place.
	if _, err := f.st.W.Exec(`UPDATE book_metadata SET file_values = json_set(file_values, '$.isbn', '')`); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.foundISBN(ctx, 1, foundISBN); err != nil {
		t.Fatal(err)
	}
	if s := f.isbn(t); s != "" {
		t.Fatalf("cleared by hand, now %q", s)
	}
	if d := f.edit(t, 1, Edits{}, "isbn"); d.Values.ISBN != foundISBN {
		t.Fatalf("after the reset: %q", d.Values.ISBN)
	}
}

// A series number stays with its series; a book taken out of its series on
// Hardcover leaves it here too, but a search result without one says nothing.
func TestSeriesChangedOnHardcover(t *testing.T) {
	f, _, _ := reviewFixture(t)
	ctx := context.Background()
	series := func(b Book) (string, bool) {
		t.Helper()
		if err := f.svc.saveBooks(ctx, []Book{b}); err != nil {
			t.Fatal(err)
		}
		row, err := f.st.RQ.GetHCBook(ctx, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row.SeriesName.String, row.SeriesPosition.Valid
	}
	for _, c := range []struct {
		when string
		b    Book
		name string
		pos  bool
	}{
		{"numbered", Book{SeriesName: "Old", SeriesPosition: ptr(3.0), Complete: true}, "Old", true},
		{"search result without a series", Book{}, "Old", true},
		{"search result without the number", Book{SeriesName: "Old"}, "Old", true},
		{"another series, no number", Book{SeriesName: "New"}, "New", false},
		{"numbered there", Book{SeriesName: "New", SeriesPosition: ptr(1.0), Complete: true}, "New", true},
		{"number removed", Book{SeriesName: "New", Complete: true}, "New", false},
		{"series removed", Book{Complete: true}, "", false},
	} {
		c.b.ID, c.b.Title = 9, "A"
		if name, pos := series(c.b); name != c.name || pos != c.pos {
			t.Errorf("%s: %q, number %v; want %q, %v", c.when, name, pos, c.name, c.pos)
		}
	}

	// All the way to the library, where the owner's own series stays.
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	f.addBook(t, 2, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	f.link(t, 1, earthsea)
	f.link(t, 2, earthsea)
	f.edit(t, 2, Edits{Series: &SeriesEdit{Name: "Erdsee", Index: ptr(7.0)}})
	const was = `[{"position":1,"series":{"name":"Earthsea Cycle"}}]`
	for _, c := range []struct{ now, series string }{
		{`[{"position":null,"series":{"name":"Hainish"}}]`, "Hainish"},
		{`[]`, ""},
	} {
		f.mock.change(t, earthsea, was, c.now)
		f.applyAll(t)
		if s := f.shown(t, 1); s.series != c.series || s.index != 0 {
			t.Errorf("%s: series %q number %v", c.now, s.series, s.index)
		}
		if s := f.shown(t, 2); s.series != "Erdsee" || s.index != 7 {
			t.Errorf("%s: the owner's series became %q %v", c.now, s.series, s.index)
		}
	}
}

// coverFixture: book 1 shows w.jpg, the main cover of its Hardcover book.
func coverFixture(t *testing.T, ownCover []byte, pics map[string][]byte) (*fixture, func(when string, want []byte, changed bool)) {
	t.Helper()
	f, _, paths := reviewFixture(t)
	coverPics(t, pics)
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	if ownCover != nil {
		giveCover(t, f, paths, ownCover)
	}
	version := f.shown(t, 1).coverVersion
	f.link(t, 1, earthsea)
	return f, func(when string, want []byte, changed bool) {
		t.Helper()
		if got, _ := os.ReadFile(paths.CoverPath("u1", "full")); !bytes.Equal(got, want) {
			t.Fatalf("%s: another cover is shown", when)
		}
		v := f.shown(t, 1).coverVersion
		if (v > version) != changed {
			t.Fatalf("%s: cover version %d after %d", when, v, version)
		}
		version = v
	}
}

func pic(r, g, b uint8, h int) []byte { return testJPEG(h*2/3, h, color.RGBA{r, g, b, 255}) }

// A new main cover on Hardcover comes when details are applied again.
func TestMainCoverChangedOnHardcover(t *testing.T) {
	own, first, second := pic(200, 0, 0, 600), pic(0, 200, 0, 600), pic(0, 0, 200, 600)
	f, shows := coverFixture(t, own, map[string][]byte{"w.jpg": first, "new.jpg": second, "moved.jpg": second, "small.jpg": pic(9, 9, 9, 90)})
	shows("linked", first, true)
	f.applyAll(t)
	shows("nothing changed", first, false)

	f.mock.change(t, earthsea, "/w.jpg", "/gone.jpg")
	f.applyAll(t)
	shows("the new one cannot be fetched", first, false)
	f.mock.change(t, earthsea, "/w.jpg", "/new.jpg")
	f.applyAll(t)
	shows("a new main cover", second, true)
	f.mock.change(t, earthsea, "/w.jpg", "/moved.jpg")
	f.applyAll(t)
	shows("the same picture at another address", second, false)
	f.mock.change(t, earthsea, "/w.jpg", "/small.jpg")
	f.applyAll(t)
	shows("a tiny one: the file's own", own, true)
}

// It also comes by itself after a full refresh, which leaves chosen covers,
// and books whose cover did not change, alone.
func TestMainCoverAfterFullRefresh(t *testing.T) {
	own, first, second := pic(200, 0, 0, 600), pic(0, 200, 0, 600), pic(0, 0, 200, 600)
	f, shows := coverFixture(t, own, map[string][]byte{"w.jpg": first, "new.jpg": second, "de.jpg": pic(5, 5, 5, 600)})
	ctx := context.Background()
	shows("linked", first, true)
	refresh := func() (applies int) {
		t.Helper()
		// Hardcover's details are fetched again when they are old.
		if _, err := f.st.W.Exec(`UPDATE hc_books SET fetched_at = ?`, time.Now().UTC().Add(-2*bookDetailsTTL)); err != nil {
			t.Fatal(err)
		}
		f.st.R.QueryRow(`SELECT -count(*) FROM jobs WHERE kind = ?`, KindApply).Scan(&applies)
		j, err := f.svc.EnqueueRefresh(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if j = f.wait(t, j); j.Status != "done" {
			t.Fatalf("refresh: %s %s", j.Status, j.Error.String)
		}
		f.idle(t)
		var after int
		f.st.R.QueryRow(`SELECT count(*) FROM jobs WHERE kind = ?`, KindApply).Scan(&after)
		return applies + after
	}
	if n := refresh(); n != 0 {
		t.Errorf("%d jobs although no cover changed", n)
	}
	shows("nothing changed", first, false)

	f.mock.change(t, earthsea, "/w.jpg", "/new.jpg")
	refresh()
	shows("changed on Hardcover", second, true)
	if n := refresh(); n != 0 {
		t.Errorf("%d jobs although the new cover is there", n)
	}

	const de = "https://assets.hardcover.app/de.jpg"
	for _, c := range []struct {
		source, url string
		want        []byte
	}{{CoverHardcover, de, pic(5, 5, 5, 600)}, {CoverFile, "", own}} {
		f.choose(t, 1, c.source, c.url)
		shows("chosen: "+c.source, c.want, true)
		f.mock.change(t, earthsea, "/w.jpg", "/w.jpg?"+c.source)
		if n := refresh(); n != 0 {
			t.Errorf("%s: %d jobs for a book with a chosen cover", c.source, n)
		}
		shows("chosen, main cover changed: "+c.source, c.want, false)
	}
	f.choose(t, 1, CoverAutomatic, "")
	shows("automatic again", first, true)
}

// Where the picture shown is not on record (before the migration), it is
// fetched once and the book stays as it is when it is the same.
func TestMainCoverUnknownIsCompared(t *testing.T) {
	first := pic(0, 200, 0, 600)
	f, shows := coverFixture(t, nil, map[string][]byte{"w.jpg": first})
	shows("linked", first, true)
	if _, err := f.st.W.Exec(`UPDATE book_metadata SET auto_cover_url = NULL`); err != nil {
		t.Fatal(err)
	}
	f.svc.refreshAppliedDetails(context.Background())
	f.idle(t)
	shows("compared", first, false)
	if needed, err := f.svc.appliedDetailsChanged(t.Context(), 1, f.svc.MetadataSettings(t.Context())); err != nil || needed {
		t.Fatalf("still to compare: %v %v", needed, err)
	}
}

// fullRefresh runs a full refresh for which every cached detail is old, and
// returns how many jobs to apply details it caused.
func (f *fixture) fullRefresh(t *testing.T) int {
	t.Helper()
	applies := func() (n int) {
		if err := f.st.R.QueryRow(`SELECT count(*) FROM jobs WHERE kind = ?`, KindApply).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := applies()
	if _, err := f.st.W.Exec(`UPDATE hc_books SET fetched_at = ?`, time.Now().UTC().Add(-2*bookDetailsTTL)); err != nil {
		t.Fatal(err)
	}
	j, err := f.svc.EnqueueRefresh(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(t, j); j.Status != "done" {
		t.Fatalf("refresh: %s %s", j.Status, j.Error.String)
	}
	f.idle(t)
	return applies() - before
}

// A detail changed on Hardcover reaches the library with a full refresh,
// also when the cover stayed the same. The owner's own details stay, and a
// refresh with nothing new writes nothing.
func TestDetailsFollowAFullRefresh(t *testing.T) {
	f, _, _ := reviewFixture(t)
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	f.addBook(t, 2, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	f.link(t, 1, earthsea)
	f.link(t, 2, earthsea)
	f.edit(t, 2, Edits{Series: &SeriesEdit{Name: "Erdsee", Index: ptr(7.0)}})
	if n := f.fullRefresh(t); n != 0 {
		t.Errorf("%d jobs although nothing changed", n)
	}
	const was = `[{"position":1,"series":{"name":"Earthsea Cycle"}}]`
	for _, c := range []struct {
		now, series string
		index       float64
	}{
		{`[{"position":2,"series":{"name":"Earthsea Cycle"}}]`, "Earthsea Cycle", 2},
		{`[{"position":null,"series":{"name":"Hainish"}}]`, "Hainish", 0},
		{`[]`, "", 0},
	} {
		f.mock.change(t, earthsea, was, c.now)
		if n := f.fullRefresh(t); n != 1 {
			t.Errorf("%s: %d jobs, want 1", c.now, n)
		}
		if s := f.shown(t, 1); s.series != c.series || s.index != c.index {
			t.Errorf("%s: series %q number %v", c.now, s.series, s.index)
		}
		if s := f.shown(t, 2); s.series != "Erdsee" || s.index != 7 {
			t.Errorf("%s: the owner's series became %q %v", c.now, s.series, s.index)
		}
		if n := f.fullRefresh(t); n != 0 {
			t.Errorf("%s: %d jobs although the change is there", c.now, n)
		}
	}
}

// Names of series and authors are one entry however they are capitalised, so
// a book can show another spelling than Hardcover's. That is not a change:
// it would be applied again with every refresh, for ever.
func TestOtherCapitalsAreNoChange(t *testing.T) {
	f, _, _ := reviewFixture(t)
	f.addBook(t, 1, "A Wizard of Earthsea", "ursula k. le guin", "")
	if _, err := f.st.W.Exec(`INSERT INTO series (name, sort_name) VALUES ('earthsea cycle', 'earthsea cycle')`); err != nil {
		t.Fatal(err)
	}
	f.addBook(t, 2, "Another", "ursula k. le guin", "") // keeps the author's entry
	if _, err := f.st.W.Exec(`UPDATE books SET series_id = (SELECT id FROM series) WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	f.link(t, 1, earthsea)
	if s := f.shown(t, 1).series; s != "earthsea cycle" {
		t.Fatalf("series %q: the test needs the other spelling", s)
	}
	if n := f.fullRefresh(t); n != 0 {
		t.Errorf("%d jobs although nothing changed", n)
	}
}

// A linked book that is on no Hardcover shelf or list follows it as well.
func TestDetailsOfABookOnNoShelf(t *testing.T) {
	f, _, _ := reviewFixture(t)
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	f.link(t, 1, earthsea)
	if _, err := f.st.W.Exec(`UPDATE hc_books SET fetched_at = ?`, time.Now().UTC().Add(-2*bookDetailsTTL)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM hc_user_books`, `DELETE FROM hc_list_books`} {
		if _, err := f.st.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := f.st.RQ.HCBookIDsMissingDetails(context.Background(), dbq.HCBookIDsMissingDetailsParams{
		StaleBefore: time.Now().UTC().Add(-bookDetailsTTL), Lim: 10})
	if err != nil || len(ids) != 1 || ids[0] != earthsea {
		t.Fatalf("details to fetch again: %v %v", ids, err)
	}
}

// A cover turned down before the migration has no record of which picture it
// was: a better one there is noticed all the same.
func TestCoverDeclinedBeforeTheMigration(t *testing.T) {
	own, small, better := pic(200, 0, 0, 600), pic(0, 200, 0, 90), pic(0, 0, 200, 900)
	f, shows := coverFixture(t, own, map[string][]byte{"w.jpg": small, "better.jpg": better})
	shows("turned down", own, false)
	if _, err := f.st.W.Exec(`UPDATE book_metadata SET auto_cover_url = NULL`); err != nil {
		t.Fatal(err)
	}
	f.fullRefresh(t)
	shows("turned down again", own, false)
	if n := f.fullRefresh(t); n != 0 {
		t.Errorf("%d jobs although the picture is decided", n)
	}
	f.mock.change(t, earthsea, "/w.jpg", "/better.jpg")
	f.fullRefresh(t)
	shows("better one", better, true)
}

// A first cover that could not be downloaded is tried again.
func TestFirstCoverIsTriedAgain(t *testing.T) {
	pics := map[string][]byte{}
	f, shows := coverFixture(t, nil, pics)
	if v := f.shown(t, 1).coverVersion; v != 0 {
		t.Fatalf("cover version %d without a picture", v)
	}
	first := pic(0, 200, 0, 600)
	pics["w.jpg"] = first
	f.fullRefresh(t)
	shows("downloaded later", first, true)
}

// When the full details cannot be fetched, what a search left in the cache
// does not replace the details already applied.
func TestIncompleteDetailsAreNotApplied(t *testing.T) {
	f, _, _ := reviewFixture(t)
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	f.link(t, 1, earthsea)
	if _, err := f.st.W.Exec(`UPDATE hc_books SET series_name = 'Partial' WHERE id = ?`, earthsea); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if did, err := f.svc.applyFetched(ctx, 1, f.svc.MetadataSettings(ctx), false, map[int64]bool{}); err != nil || did {
		t.Fatalf("applied: %v %v", did, err)
	}
	if got := f.shown(t, 1).series; got != "Earthsea Cycle" {
		t.Fatalf("series %q", got)
	}
}

// extras are the details a book can lose on Hardcover besides its series.
type extras struct {
	subtitle, desc string
	pages          int64
}

func (f *fixture) extras(t *testing.T, id int64) (e extras) {
	t.Helper()
	if err := f.st.R.QueryRow(`SELECT COALESCE(subtitle, ''), COALESCE(description, ''), COALESCE(page_count, 0) FROM books WHERE id = ?`, id).
		Scan(&e.subtitle, &e.desc, &e.pages); err != nil {
		t.Fatal(err)
	}
	return e
}

const (
	extrasWere = `"subtitle":null,"slug":"a-wizard-of-earthsea","release_year":1968,"pages":183,"description":"Ged's story."`
	extrasFull = `"subtitle":"Book One","slug":"a-wizard-of-earthsea","release_year":1968,"pages":183,"description":"Ged's story."`
	extrasGone = `"subtitle":null,"slug":"a-wizard-of-earthsea","release_year":1968,"pages":null,"description":null`
)

// A subtitle, description and page count removed on Hardcover leave the
// library with the next full refresh: the file's values show again, or none.
// What the owner set, and a book kept on its file's details, stay.
func TestDetailsRemovedOnHardcover(t *testing.T) {
	f, _, _ := reviewFixture(t)
	const plain, withFile, edited, onFile = 1, 2, 3, 4
	full, file := extras{"Book One", "<p>Ged&#39;s story.</p>", 183}, extras{"From the file", "The file's text.", 200}
	own := extras{"Mine", "<p>My text.</p>", 210}
	for id := int64(plain); id <= onFile; id++ {
		f.addBook(t, id, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	}
	for _, id := range []int64{withFile, edited, onFile} {
		if _, err := f.st.W.Exec(`UPDATE books SET subtitle = ?, description = ?, page_count = ? WHERE id = ?`, file.subtitle, file.desc, file.pages, id); err != nil {
			t.Fatal(err)
		}
	}
	f.mock.change(t, earthsea, extrasWere, extrasFull)
	for id := int64(plain); id <= onFile; id++ {
		f.link(t, id, earthsea)
	}
	f.edit(t, edited, Edits{Subtitle: &own.subtitle, Description: &own.desc, Pages: &own.pages})
	if _, err := f.svc.SetMetadataSource(context.Background(), onFile, "file"); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	check := func(when string, want map[int64]extras) {
		t.Helper()
		for id, w := range want {
			if got := f.extras(t, id); got != w {
				t.Errorf("%s: book %d shows %+v, want %+v", when, id, got, w)
			}
		}
	}
	check("linked", map[int64]extras{plain: full, withFile: full, edited: own, onFile: file})

	f.mock.change(t, earthsea, extrasWere, extrasGone)
	if n := f.fullRefresh(t); n != 1 {
		t.Errorf("%d jobs, want 1", n)
	}
	gone := map[int64]extras{plain: {}, withFile: file, edited: own, onFile: file}
	check("removed", gone)
	if n := f.fullRefresh(t); n != 0 {
		t.Errorf("%d jobs although the removal is there", n)
	}
	check("refreshed again", gone)
	f.edit(t, edited, Edits{}, "subtitle", "description", "pageCount")
	check("the owner's reset", map[int64]extras{edited: file})

	f.mock.change(t, earthsea, extrasWere, extrasFull)
	f.fullRefresh(t)
	check("back on Hardcover", map[int64]extras{plain: full, withFile: full, edited: full, onFile: file})
}

// Only a full answer takes details away: not a search result without them,
// not an answer with an error in it, and not one without the book.
func TestOnlyAFullAnswerRemovesDetails(t *testing.T) {
	f, _, _ := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	f.mock.change(t, earthsea, extrasWere, extrasFull)
	f.link(t, 1, earthsea)
	full := extras{"Book One", "<p>Ged&#39;s story.</p>", 183}
	if got := f.extras(t, 1); got != full {
		t.Fatalf("setup: %+v", got)
	}

	if err := f.svc.saveBooks(ctx, []Book{{ID: earthsea, Title: "A Wizard of Earthsea"}}); err != nil {
		t.Fatal(err)
	}
	f.svc.refreshAppliedDetails(ctx)
	f.idle(t)
	if got := f.extras(t, 1); got != full {
		t.Errorf("after a search result: %+v", got)
	}

	for when, answer := range map[string]string{
		"an answer with an error": `{"data":{"books":[{"id":427401,"title":"A Wizard of Earthsea",` + extrasGone + `}]},"errors":[{"message":"timeout"}]}`,
		"an answer without it":    `{"data":{"books":[]}}`,
	} {
		f.mock.mu.Lock()
		f.mock.booksAnswer = answer
		f.mock.mu.Unlock()
		if _, err := f.st.W.Exec(`UPDATE hc_books SET fetched_at = ?`, time.Now().UTC().Add(-2*bookDetailsTTL)); err != nil {
			t.Fatal(err)
		}
		j, err := f.svc.EnqueueRefresh(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		f.wait(t, j)
		f.idle(t)
		f.applyAll(t) // forced: with what is in the cache
		if got := f.extras(t, 1); got != full {
			t.Errorf("after %s: %+v", when, got)
		}
	}
}
