package hardcover

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image/color"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bookserver/internal/config"
)

// coverPics answers cover downloads per file name; a missing name is a 404.
func coverPics(t *testing.T, pics map[string][]byte) {
	t.Helper()
	old := coverHTTP
	coverHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		data, ok := pics[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			return &http.Response{StatusCode: 404, Status: "404 Not Found", Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		}
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(data)), Header: http.Header{}}, nil
	})}
	t.Cleanup(func() { coverHTTP = old })
}

func (f *fixture) edit(t *testing.T, id int64, e Edits, reset ...string) BookDetails {
	t.Helper()
	d, err := f.svc.EditDetails(context.Background(), id, e, reset)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (f *fixture) link(t *testing.T, id, hc int64) {
	t.Helper()
	if _, err := f.svc.SetMatch(context.Background(), id, hc); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
}

func (f *fixture) applyAll(t *testing.T) {
	t.Helper()
	j, err := f.svc.EnqueueApply(context.Background(), ApplyParams{All: true, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if j = f.wait(t, j); j.Status != "done" {
		t.Fatalf("apply: %s %s", j.Status, j.Error.String)
	}
	f.idle(t)
}

const earthsea, atuan = 427401, 37746

func TestEditsWinOverHardcover(t *testing.T) {
	f, _, _ := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "earthsea one", "U. Le Guin", "")
	if _, err := f.st.W.Exec(`INSERT INTO hc_books (id, title, authors, isbns, fetched_at) VALUES (427401, 'x', '[]', '[]', '2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	f.link(t, 1, earthsea)

	d := f.edit(t, 1, Edits{
		Title: ptr("  My   Wizard "), Authors: &[]string{"Ursula Le Guin", "J.R. Artist"},
		Series: &SeriesEdit{Name: "Erdsee", Index: ptr(1.5)}, Description: ptr(`<p onclick="x()">Mine.</p><script>bad()</script>`),
		Publisher: ptr("Heyne"), Language: ptr("de"), ISBN: ptr("0-547-77374-9"), Published: ptr("1979-03"), Pages: ptr(int64(200)),
	})
	want := []string{"title", "authors", "series", "description", "publishedDate", "pageCount", "publisher", "language", "isbn"}
	if !reflect.DeepEqual(d.Edited, want) {
		t.Fatalf("edited: %v", d.Edited)
	}
	if d.Automatic.Title != "A Wizard of Earthsea" || d.Automatic.Pages != 183 || d.Automatic.Series != "Earthsea Cycle" || d.Automatic.Publisher != "" {
		t.Fatalf("automatic: %+v", d.Automatic)
	}
	check := func(when string) {
		t.Helper()
		d, err := f.svc.Details(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		v := d.Values
		if v.Title != "My Wizard" || !reflect.DeepEqual(v.Authors, []string{"Ursula Le Guin", "J. R. Artist"}) || v.Series != "Erdsee" ||
			v.SeriesIndex == nil || *v.SeriesIndex != 1.5 || v.Description != "<p>Mine.</p>" || v.Published != "1979-03" || v.Pages != 200 ||
			v.Publisher != "Heyne" || v.Language != "de" || v.ISBN != "9780547773742" {
			t.Fatalf("%s: %+v", when, v)
		}
		if !reflect.DeepEqual(d.Edited, want) {
			t.Fatalf("%s: edited %v", when, d.Edited)
		}
	}
	check("after the edit")

	f.applyAll(t)
	check("after applying Hardcover's details again")
	f.link(t, 1, atuan)
	check("after linking another Hardcover book")
	if d, _ := f.svc.Details(ctx, 1); d.Automatic.Title != "The Tombs of Atuan" {
		t.Fatalf("automatic after the new link: %+v", d.Automatic)
	}
	if _, err := f.svc.SetMetadataSource(ctx, 1, "file"); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	check("with the file's details")
	if d, _ := f.svc.Details(ctx, 1); d.Automatic.Title != "earthsea one" {
		t.Fatalf("automatic with the file's details: %+v", d.Automatic)
	}
	if _, err := f.svc.SetMetadataSource(ctx, 1, "hardcover"); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	f.link(t, 1, 0)
	check("after unlinking")

	// Reset brings back the file's details, which the edits never replaced.
	d = f.edit(t, 1, Edits{}, want...)
	if v := d.Values; v.Title != "earthsea one" || !reflect.DeepEqual(v.Authors, []string{"U. Le Guin"}) || v.Series != "" || v.SeriesIndex != nil ||
		v.Description != "" || v.Published != "" || v.Pages != 0 || v.Publisher != "" || v.Language != "" || v.ISBN != "" || len(d.Edited) != 0 {
		t.Fatalf("after the reset: %+v %v", v, d.Edited)
	}
	if _, err := f.st.RQ.GetBookEdits(ctx, 1); err != sql.ErrNoRows {
		t.Fatalf("edits kept after the reset: %v", err)
	}
	var n int
	f.st.R.QueryRow(`SELECT COUNT(*) FROM authors`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d authors left, want only the file's", n)
	}
}

// A book edited before it is linked still gets Hardcover's other details,
// and keeps what its file had.
func TestEditThenLink(t *testing.T) {
	f, _, _ := reviewFixture(t)
	f.addBook(t, 1, "Wizard", "U. Le Guin", "")
	f.edit(t, 1, Edits{Title: ptr("Mine")})
	f.link(t, 1, earthsea)
	d, err := f.svc.Details(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if d.Values.Title != "Mine" || d.Values.Series != "Earthsea Cycle" || d.Values.Pages != 183 || !reflect.DeepEqual(d.Edited, []string{"title"}) {
		t.Fatalf("details: %+v %v", d.Values, d.Edited)
	}
	if b := f.shown(t, 1); b.coverVersion != 1 {
		t.Fatalf("Hardcover's cover not applied: %+v", b)
	}
	f.link(t, 1, 0)
	if d := f.edit(t, 1, Edits{}, "title"); d.Values.Title != "Wizard" {
		t.Fatalf("the file's title was lost: %+v", d.Values)
	}
}

func TestEditClearsAndDropsAutomatic(t *testing.T) {
	f, _, _ := reviewFixture(t)
	f.addBook(t, 1, "Wizard", "ursula k. le guin", "")
	f.link(t, 1, earthsea)

	// Emptied by hand stays empty.
	d := f.edit(t, 1, Edits{Series: &SeriesEdit{Name: " ", Index: ptr(3.0)}, Description: ptr(""), Pages: ptr(int64(0)), Authors: &[]string{}})
	f.applyAll(t)
	d, _ = f.svc.Details(context.Background(), 1)
	if d.Values.Series != "" || d.Values.SeriesIndex != nil || d.Values.Description != "" || d.Values.Pages != 0 || len(d.Values.Authors) != 0 || len(d.Edited) != 4 {
		t.Fatalf("cleared: %+v %v", d.Values, d.Edited)
	}
	// Typing Hardcover's value again is no edit.
	d = f.edit(t, 1, Edits{Pages: ptr(int64(183)), Title: ptr("A Wizard of Earthsea"), Series: &SeriesEdit{Name: "Earthsea Cycle", Index: ptr(1.0)}})
	if !reflect.DeepEqual(d.Edited, []string{"authors", "description"}) || d.Values.Pages != 183 {
		t.Fatalf("edited: %v %+v", d.Edited, d.Values)
	}
	// Only the case of a name: the author there is gets the new spelling.
	d = f.edit(t, 1, Edits{Authors: &[]string{"Ursula K. LE GUIN"}})
	if !reflect.DeepEqual(d.Values.Authors, []string{"Ursula K. LE GUIN"}) {
		t.Fatalf("spelling: %v", d.Values.Authors)
	}
}

func TestEditSortTitle(t *testing.T) {
	f, _, _ := reviewFixture(t)
	f.addBook(t, 1, "Wizard", "", "")
	f.st.W.Exec(`UPDATE books SET sort_title = 'own sort' WHERE id = 1`)
	sorts := func() (s string) {
		f.st.R.QueryRow(`SELECT sort_title FROM books WHERE id = 1`).Scan(&s)
		return
	}
	f.edit(t, 1, Edits{Title: ptr("Die Stadt"), Language: ptr("de")})
	if s := sorts(); s != "Stadt, Die" {
		t.Fatalf("sort title %q", s)
	}
	f.edit(t, 1, Edits{}, "title")
	if s := sorts(); s != "own sort" {
		t.Fatalf("sort title after the reset %q", s)
	}
}

func TestEditRefusals(t *testing.T) {
	f, _, _ := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "Wizard", "A", "")
	for name, e := range map[string]Edits{
		"no title":       {Title: ptr("  ")},
		"bad date":       {Published: ptr("March 1979")},
		"no such day":    {Published: ptr("1979-02-30")},
		"negative pages": {Pages: ptr(int64(-1))},
		"bad language":   {Language: ptr("German!")},
		"bad ISBN":       {ISBN: ptr("9780547773743")},
		"negative index": {Series: &SeriesEdit{Name: "S", Index: ptr(-1.0)}},
	} {
		e.Subtitle = ptr("must not be saved")
		if _, err := f.svc.EditDetails(ctx, 1, e, nil); !errors.Is(err, ErrBadEdit) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.svc.EditDetails(ctx, 1, Edits{Title: ptr("X")}, []string{"title"}); !errors.Is(err, ErrBadEdit) {
		t.Errorf("set and reset: %v", err)
	}
	if _, err := f.svc.EditDetails(ctx, 1, Edits{}, []string{"rating"}); !errors.Is(err, ErrBadEdit) {
		t.Errorf("unknown field: %v", err)
	}
	if _, err := f.svc.EditDetails(ctx, 9, Edits{Title: ptr("X")}, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("unknown book: %v", err)
	}
	if d, _ := f.svc.Details(ctx, 1); d.Values.Title != "Wizard" || d.Values.Subtitle != "" || len(d.Edited) != 0 {
		t.Fatalf("a refused edit changed the book: %+v", d)
	}
}

// ---- covers ----

func (f *fixture) choose(t *testing.T, id int64, source, url string) string {
	t.Helper()
	j, err := f.svc.ChooseCover(context.Background(), id, source, url)
	if err != nil {
		t.Fatal(err)
	}
	j = f.wait(t, j)
	f.idle(t)
	return j.Status
}

func giveCover(t *testing.T, f *fixture, paths config.Paths, data []byte) {
	t.Helper()
	p := paths.CoverPath("u1", "full")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.W.Exec(`UPDATE books SET cover_version = 1, cover_serial = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
}

func TestChooseCover(t *testing.T) {
	f, _, paths := reviewFixture(t)
	ctx := context.Background()
	pic := func(r, g, b uint8, w, h int) []byte { return testJPEG(w, h, color.RGBA{r, g, b, 255}) }
	own, hcMain, german := pic(200, 0, 0, 400, 600), pic(0, 200, 0, 400, 600), pic(0, 0, 200, 100, 150)
	coverPics(t, map[string][]byte{"w.jpg": hcMain, "de.jpg": german, "text.jpg": []byte("no picture")})
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	giveCover(t, f, paths, own)
	f.link(t, 1, earthsea)

	version := int64(0)
	shows := func(when string, want []byte, choice string, changed bool) {
		t.Helper()
		if got, _ := os.ReadFile(paths.CoverPath("u1", "full")); !bytes.Equal(got, want) {
			t.Fatalf("%s: another cover is shown", when)
		}
		v := f.shown(t, 1).coverVersion
		if (v > version) != changed {
			t.Fatalf("%s: cover version %d after %d", when, v, version)
		}
		version = v
		c, err := f.svc.Covers(ctx, 1)
		if err != nil || c.Choice != choice {
			t.Fatalf("%s: choice %q %v, want %q", when, c.Choice, err, choice)
		}
		current := 0
		for _, o := range c.Options {
			if o.Current {
				current++
			}
		}
		if current != 1 {
			t.Fatalf("%s: %d covers marked as shown: %+v", when, current, c.Options)
		}
	}
	const de = "https://assets.hardcover.app/de.jpg"
	shows("linked", hcMain, CoverAutomatic, true)

	// Smaller than the file's: the owner's choice counts, not the size.
	if s := f.choose(t, 1, CoverHardcover, de); s != "done" {
		t.Fatal(s)
	}
	shows("chosen", german, CoverHardcover, true)
	f.applyAll(t)
	shows("after applying again", german, CoverHardcover, false)
	f.link(t, 1, atuan)
	shows("after a new link", german, CoverHardcover, false)
	f.link(t, 1, earthsea)
	f.edit(t, 1, Edits{Title: ptr("Mine")})
	shows("after an edit", german, CoverHardcover, false)

	// A picture that is gone or broken: the job fails, nothing changes.
	for _, name := range []string{"gone.jpg", "text.jpg"} {
		if s := f.choose(t, 1, CoverHardcover, "https://assets.hardcover.app/"+name); s != "failed" {
			t.Fatalf("%s: job %s", name, s)
		}
		shows("after "+name, german, CoverHardcover, false)
	}

	if s := f.choose(t, 1, CoverFile, ""); s != "done" {
		t.Fatal(s)
	}
	shows("the file's", own, CoverFile, true)
	f.applyAll(t)
	shows("the file's, after applying again", own, CoverFile, false)

	if s := f.choose(t, 1, CoverHardcover, de); s != "done" {
		t.Fatal(s)
	}
	shows("chosen again", german, CoverHardcover, true)
	if s := f.choose(t, 1, CoverAutomatic, ""); s != "done" {
		t.Fatal(s)
	}
	shows("automatic", hcMain, CoverAutomatic, true)

	// Unlinked with a chosen cover: it stays, and automatic is the file's.
	f.choose(t, 1, CoverHardcover, de)
	version = f.shown(t, 1).coverVersion
	f.link(t, 1, 0)
	if got, _ := os.ReadFile(paths.CoverPath("u1", "full")); !bytes.Equal(got, german) {
		t.Fatal("unlinking dropped the chosen cover")
	}
	f.choose(t, 1, CoverAutomatic, "")
	shows("unlinked, automatic", own, CoverAutomatic, true)
}

func TestChooseCoverWithoutOwn(t *testing.T) {
	f, _, paths := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "Zine", "Nobody", "")
	if _, err := f.svc.ChooseCover(ctx, 1, CoverFile, ""); !errors.Is(err, ErrBadEdit) {
		t.Errorf("the file has no cover: %v", err)
	}
	for _, u := range []string{"", "http://assets.hardcover.app/a.jpg", "https://example.com/a.jpg", "https://hardcover.app.example.com/a.jpg",
		"https://nothardcover.app/a.jpg", "https://assets.hardcover.app:8443/a.jpg", "https://x@assets.hardcover.app/a.jpg", "file:///etc/passwd"} {
		if _, err := f.svc.ChooseCover(ctx, 1, CoverHardcover, u); !errors.Is(err, ErrBadEdit) {
			t.Errorf("%q accepted: %v", u, err)
		}
	}
	if _, err := f.svc.ChooseCover(ctx, 1, "shelf", ""); !errors.Is(err, ErrBadEdit) {
		t.Errorf("unknown source: %v", err)
	}
	if _, err := f.svc.ChooseCover(ctx, 9, CoverAutomatic, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("unknown book: %v", err)
	}
	f.choose(t, 1, CoverHardcover, "https://assets.hardcover.app/any.jpg")
	if f.shown(t, 1).coverVersion != 1 {
		t.Fatal("cover not shown")
	}
	f.choose(t, 1, CoverAutomatic, "")
	if _, err := os.Stat(paths.CoverPath("u1", "full")); !os.IsNotExist(err) || f.shown(t, 1).coverVersion != 0 {
		t.Fatalf("the chosen cover stayed: %v", err)
	}
}

func TestCoverOptions(t *testing.T) {
	f, _, paths := reviewFixture(t)
	ctx := context.Background()
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	giveCover(t, f, paths, testJPEG(40, 60, color.White))
	c, err := f.svc.Covers(ctx, 1)
	if err != nil || c.Linked || len(c.Options) != 1 || c.Options[0].Source != CoverFile || !c.Options[0].Current || c.Options[0].Width != 40 || c.Options[0].Height != 60 {
		t.Fatalf("unlinked: %+v %v", c, err)
	}
	if f.mock.count("BookServerCovers") != 0 {
		t.Fatal("asked Hardcover for an unlinked book")
	}
	f.link(t, 1, earthsea)
	order := func(language string) string {
		t.Helper()
		f.st.W.Exec(`UPDATE books SET language = NULLIF(?, '') WHERE id = 1`, language)
		c, err := f.svc.Covers(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, o := range c.Options {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(o.URL, "https://assets.hardcover.app/"), ".jpg"))
		}
		return strings.Join(out, " ")
	}
	// The file's, the main one, then the book's language; audiobooks last; each picture once.
	for lang, want := range map[string]string{"": " w de en audio", "en-GB": " w en audio de", "de": " w de en audio"} {
		if got := order(lang); got != want {
			t.Errorf("language %q: %q, want %q", lang, got, want)
		}
	}
	c, _ = f.svc.Covers(ctx, 1)
	if m := c.Options[1]; !m.Main || !m.Current || m.EditionID != 2 || m.Format != "Paperback" || m.Publisher != "Bantam" || m.Year != "2004" || m.Language != "English" {
		t.Fatalf("main cover: %+v", m)
	}
	f.svc.Client.SetToken("")
	if _, err := f.svc.Covers(ctx, 1); !errors.Is(err, ErrNoToken) {
		t.Fatalf("without a token: %v", err)
	}
}
