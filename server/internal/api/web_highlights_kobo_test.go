package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/kobo/kobotest"
	"bookserver/internal/kobosim"
)

// Highlights made in the web reader reach a signed-in Kobo through Kobo's
// cloud, follow later changes and come back as what they are, while the Kobo
// keeps every highlight of its own: the whole server, the pretend Kobo and a
// pretend cloud.
func TestWebHighlightsToKoboAndBack(t *testing.T) {
	e := newAPIEnv(t)
	cloud := kobotest.NewCloud(t, time.Now().UTC())
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/initialization":
			fmt.Fprintf(w, `{"Resources":{"reading_services_host":%q}}`, cloud.URL)
		case "/v1/auth/device":
			fmt.Fprintf(w, `{"AccessToken":%q}`, strings.TrimPrefix(kobotest.SignIn, "Bearer "))
		case "/v1/library/sync":
			io.WriteString(w, `[]`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(store.Close)
	e.srv.Kobo.StoreURL = store.URL
	book := e.uploadChapters("Two Lamps", 100)
	other := e.uploadChapters("Third Lamp", 100)

	dev, err := kobosim.NewDevice("Mock Kobo", t.TempDir(), e.ts.URL, &kobosim.Log{})
	if err != nil {
		t.Fatal(err)
	}
	sim := kobosim.New(dev)
	run := func(cmd string) {
		t.Helper()
		if _, err := sim.Exec(cmd, "you"); err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
	}
	// What the Kobo has: the words, where they begin, and the note.
	onKobo := func(label string, want ...string) {
		t.Helper()
		var got []string
		for _, a := range sim.Status().State.AnnotationsOf("") {
			got = append(got, fmt.Sprintf("%s:%d|%s|%s", a.StartPath, a.StartChar, a.Text, a.Note))
		}
		slices.Sort(got)
		want = slices.Sorted(slices.Values(want)) // a copy
		if !slices.Equal(got, want) {
			t.Errorf("%s: the Kobo has\n%q, want\n%q", label, got, want)
		}
	}
	// web highlights "lamp was lit" in a sentence of the second chapter.
	web := func(b Book, id, span string) (ReaderHighlight, string) {
		t.Helper()
		const words = "lamp was lit"
		var h ReaderHighlight
		e.must(200, "POST", fmt.Sprintf("/api/reader/%d/highlights", b.Id), map[string]any{"id": id, "text": words, "range": map[string]any{
			"file": "OEBPS/two.xhtml", "start": map[string]any{"span": span, "char": 4}, "end": map[string]any{"span": span, "char": 16}}}, &h)
		return h, fmt.Sprintf("span#%s:4|%s|", strings.ReplaceAll(span, ".", `\.`), words)
	}
	settings := func(more map[string]any) {
		t.Helper()
		body := map[string]any{"proxyStore": true}
		for k, v := range more {
			body[k] = v
		}
		e.must(200, "PUT", "/api/kobo/settings", body, nil)
	}
	counts := func(label string, waiting, sent, on, failed int) {
		t.Helper()
		var s KoboStatus
		e.must(200, "GET", "/api/kobo", nil, &s)
		w := s.WebHighlights
		if w.Waiting != waiting || w.Sent != sent || w.OnKobo != on || w.Failed != failed || w.Stopped != nil {
			t.Errorf("%s: %+v, want waiting %d, sent %d, on the Kobo %d, failed %d", label, w, waiting, sent, on, failed)
		}
	}

	run("sync")
	run("highlight 1 lamp")
	run("note 2 mine")
	run("sync")
	var own []string
	for _, a := range sim.Status().State.AnnotationsOf("") {
		own = append(own, fmt.Sprintf("%s:%d|%s|%s", a.StartPath, a.StartChar, a.Text, a.Note))
	}
	if len(own) != 2 {
		t.Fatalf("made on the Kobo: %q", own)
	}

	first, firstOnKobo := web(book, "3b241101-e2bb-4255-8caf-4136c566a962", "kobo.3.1")
	_, secondOnKobo := web(other, "3b241101-e2bb-4255-8caf-4136c566a963", "kobo.5.1")
	run("sync")
	onKobo("off", own...)
	counts("off", 2, 0, 0, 0)

	settings(map[string]any{"webHighlights": "book", "webHighlightsBookId": book.Id})
	run("sync")
	onKobo("one book", append(own, firstOnKobo)...)
	counts("one book", 0, 0, 1, 0) // of that book

	settings(map[string]any{"webHighlights": "all"})
	run("sync")
	onKobo("all books", append(own, firstOnKobo, secondOnKobo)...)
	counts("all books", 0, 0, 2, 0)

	// A note written here follows, and the highlight is still the same one.
	one := fmt.Sprintf("/api/reader/%d/highlights", book.Id)
	e.must(200, "PATCH", fmt.Sprintf("%s/%d", one, first.Id), map[string]any{"note": "look here"}, nil)
	run("sync")
	onKobo("a note", append(own, firstOnKobo+"look here", secondOnKobo)...)
	var list ReaderHighlightList
	e.must(200, "GET", one, nil, &list)
	i := slices.IndexFunc(list.Items, func(h ReaderHighlight) bool { return h.Id == first.Id })
	if len(list.Items) != 2 || i < 0 || list.Items[i].Source != ReadingSourceWeb || list.Items[i].Note == nil || *list.Items[i].Note != "look here" {
		t.Errorf("here: %+v", list.Items)
	}

	// Deleted here, it leaves the Kobo; nothing else does.
	e.must(204, "DELETE", fmt.Sprintf("/api/highlights/%d", first.Id), nil, nil)
	run("sync")
	onKobo("deleted here", append(own, secondOnKobo)...)
	// The pretend Kobo reports every highlight a list takes from it.
	lost := 0
	for _, l := range sim.Log.Last(0) {
		if l.Level == "error" {
			lost++
		}
	}
	if lost != 1 {
		t.Errorf("the Kobo dropped %d highlights, want only the one deleted here: %+v", lost, sim.Log.Last(0))
	}
}
