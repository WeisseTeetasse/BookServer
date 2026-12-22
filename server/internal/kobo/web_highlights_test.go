package kobo

// Highlights made in the web reader on their way to a Kobo. The Kobo here
// does what a real one was seen doing: it asks which books changed, fetches
// those lists, and has exactly what they say from then on.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/highlights"
	"bookserver/internal/kobo/kobotest"
	"bookserver/internal/readertype"
)

const (
	w1 = "0f8fad5b-d9cb-469f-a165-70867728950e"
	w2 = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	k1 = "7ef0f634-30ce-4d6e-8034-4d9a21b970f7"
	k2 = "171deef0-6bc7-49b9-86c7-1adb7d2c571d"

	lampFile = "OEBPS/ch1.xhtml"
	getList  = "GET"
	check    = "POST checkforchanges"
)

type webEnv struct {
	*env
	cloud *kobotest.Cloud
	hl    *highlights.Service
	dev   Device
	book  seeded
	now   time.Time // the server's clock

	etags map[string]string // the Kobo's
	has   map[string]string // the Kobo's highlights of each book, "id" or "id (note)"
}

// lamp is a KEPUB with these sentences in one chapter: kobo.1.1, kobo.2.1, ...
func lamp(sentences ...string) []byte { return lampIn("", sentences...) }

// lampIn is lamp with the chapter in a folder of its own ("" or "text/").
func lampIn(dir string, sentences ...string) []byte {
	body := ""
	for i, s := range sentences {
		body += fmt.Sprintf(`<p><span class="koboSpan" id="kobo.%d.1">%s</span></p>`, i+1, s)
	}
	return epubtest.Package(`<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><manifest>`+
		`<item id="a" href="`+dir+`ch1.xhtml" media-type="application/xhtml+xml"/>`+
		`<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>`+
		`</manifest><spine><itemref idref="a"/></spine></package>`, map[string]string{
		"OEBPS/nav.xhtml": `<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><body>` +
			`<nav epub:type="toc"><ol><li><a href="` + dir + `ch1.xhtml">The Lamp</a></li></ol></nav></body></html>`,
		"OEBPS/" + dir + "ch1.xhtml": `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>x</title></head><body>` + body + `</body></html>`,
	})
}

func newWebEnv(t *testing.T, setting string) *webEnv {
	t.Helper()
	w := &webEnv{env: newEnv(t), now: time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC), etags: map[string]string{}, has: map[string]string{}}
	w.cloud = kobotest.NewCloud(t, w.now.Add(time.Minute))
	if err := w.svc.putSetting(w.ctx, settingReadingServices, w.cloud.URL); err != nil {
		t.Fatal(err)
	}
	w.hl = &highlights.Service{Store: w.st, Paths: w.paths, Now: func() time.Time { return w.now }}
	w.svc.Highlights = w.hl
	w.dev = w.device("Libra")
	w.book = w.lampBook("The Lamp")
	w.choose(setting, 0)
	return w
}

func (w *webEnv) lampBook(title string) seeded {
	w.t.Helper()
	b := w.addBook(bookSpec{Title: title, Kepub: "pending"})
	w.putFile(b.ID, "kepub", "books/"+b.UUID+"/book.kepub.epub", lamp("The Lamp", "Über den Wäldern 🦊 stand der Mond.", "She said nothing."))
	return b
}

func (w *webEnv) choose(mode string, bookID int64) {
	w.t.Helper()
	st, err := w.svc.Settings(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	st.WebHighlights, st.WebHighlightsBook = mode, bookID
	if err := w.svc.SetSettings(w.ctx, st); err != nil {
		w.t.Fatal(err)
	}
}

func text(s string) *string { return &s }

// web makes a highlight in the web reader: "Wäldern 🦊 stand", from unit 9 to
// 25 of the second sentence.
func (w *webEnv) web(b seeded, id string, note *string) int64 {
	w.t.Helper()
	return w.mark(b, id, "Wäldern 🦊 stand", "kobo.2.1", 9, 25, note)
}

func (w *webEnv) mark(b seeded, id, words, span string, from, to int, note *string) int64 {
	w.t.Helper()
	h, err := w.hl.CreateWeb(w.ctx, b.ID, highlights.NewWebHighlight{ID: id, Text: words, Note: note, Range: readertype.Range{
		File: lampFile, Start: readertype.Spot{Span: span, Char: from}, End: readertype.Spot{Span: span, Char: to}}})
	if err != nil {
		w.t.Fatal(err)
	}
	return h.ID
}

// koboMade is a highlight as the Kobo sends it.
func koboMade(id, note, at string) string {
	a := map[string]any{"id": id, "type": "highlight", "highlightedText": "She said", "clientLastModifiedUtc": at,
		"location": map[string]any{"span": map[string]any{"chapterFilename": lampFile, "chapterProgress": 0.75, "chapterTitle": "The Lamp",
			"startPath": `span#kobo\.3\.1`, "startChar": 0, "endPath": `span#kobo\.3\.1`, "endChar": 8}}}
	if note != "" {
		a["type"], a["noteText"] = "note", note
	}
	data, _ := json.Marshal(a)
	return string(data)
}

func (w *webEnv) kobo(method, path, body string) (int, []byte, http.Header) {
	w.t.Helper()
	r, data := w.do(method, w.base(w.dev)+"/api/v3/content/"+path, body, "Authorization", kobotest.SignIn, "Content-Type", "application/json")
	return r.StatusCode, data, r.Header
}

// upload is the Kobo sending its own changes.
func (w *webEnv) upload(b seeded, body string) {
	w.t.Helper()
	if status, data, _ := w.kobo("PATCH", b.UUID+"/annotations", body); status != http.StatusNoContent {
		w.t.Fatalf("the Kobo's upload: %d %s", status, data)
	}
}

// sync is the Kobo asking about these books and fetching the changed ones.
// It returns what reached the cloud meanwhile.
func (w *webEnv) sync(books ...seeded) []string {
	w.t.Helper()
	w.now = w.now.Add(time.Hour)
	w.cloud.Calls()
	var ask []map[string]string
	for _, b := range books {
		etag := w.etags[b.UUID]
		if etag == "" {
			etag = `W/"0"`
		}
		ask = append(ask, map[string]string{"ContentId": b.UUID, "etag": etag})
	}
	body, _ := json.Marshal(ask)
	status, data, _ := w.kobo("POST", "checkforchanges", string(body))
	var changed []string
	if status != http.StatusOK || json.Unmarshal(data, &changed) != nil {
		w.t.Fatalf("checkforchanges: %d %s", status, data)
	}
	for _, id := range changed {
		var got []string
		token := ""
		for page := 0; page < 20; page++ {
			status, data, h := w.kobo("GET", id+"/annotations?limit=100"+token, "")
			var doc struct {
				Annotations []struct {
					ID       string `json:"id"`
					NoteText string `json:"noteText"`
				} `json:"annotations"`
				Next *string `json:"nextPageOffsetToken"`
			}
			if status != http.StatusOK || json.Unmarshal(data, &doc) != nil {
				w.t.Fatalf("list: %d %s", status, data)
			}
			for _, a := range doc.Annotations {
				if a.NoteText != "" {
					a.ID += " (" + a.NoteText + ")"
				}
				got = append(got, a.ID)
			}
			w.etags[id] = h.Get("ETag")
			if doc.Next == nil {
				break
			}
			token = "&pageOffsetToken=" + *doc.Next
		}
		w.has[id] = strings.Join(got, ", ")
	}
	return w.cloud.Calls()
}

func (w *webEnv) calls(label string, got []string, want ...string) {
	w.t.Helper()
	if !slices.Equal(got, want) {
		w.t.Errorf("%s: the cloud was asked\n  %q, want\n  %q", label, got, want)
	}
}

// everywhere checks the book's highlights in the cloud, on the Kobo and here.
func (w *webEnv) everywhere(label string, want string) {
	w.t.Helper()
	if got := w.cloud.Has(w.book.UUID); got != want {
		w.t.Errorf("%s: the cloud has %q, want %q", label, got, want)
	}
	if got := w.has[w.book.UUID]; got != want {
		w.t.Errorf("%s: the Kobo has %q, want %q", label, got, want)
	}
	w.here(label, want)
}

func (w *webEnv) here(label, want string) {
	w.t.Helper()
	var got string
	if err := w.st.R.QueryRow(`SELECT COALESCE(group_concat(x, ', '), '') FROM (SELECT kobo_id || COALESCE(' (' || note || ')', '') AS x
		FROM annotations WHERE book_id = ? AND deleted_at IS NULL ORDER BY id)`, w.book.ID).Scan(&got); err != nil {
		w.t.Fatal(err)
	}
	sorted := func(s string) []string { l := strings.Split(s, ", "); slices.Sort(l); return l }
	if !slices.Equal(sorted(got), sorted(want)) {
		w.t.Errorf("%s: the library has %q, want %q", label, got, want)
	}
}

func (w *webEnv) summary(label string, waiting, sent, onKobo, failed int) highlights.KoboSummary {
	w.t.Helper()
	s, err := w.hl.KoboSummary(w.ctx, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	if s.Waiting != waiting || s.Sent != sent || s.OnKobo != onKobo || s.Failed != failed {
		w.t.Errorf("%s: waiting %d, sent %d, on the Kobo %d, failed %d; want %d, %d, %d, %d", label,
			s.Waiting, s.Sent, s.OnKobo, s.Failed, waiting, sent, onKobo, failed)
	}
	return s
}

// withKobos puts a note made on the Kobo in the cloud and lets the Kobo and
// the server know it.
func (w *webEnv) withKobos() {
	w.t.Helper()
	w.upload(w.book, `{"updatedAnnotations":[`+koboMade(k1, "mine", "2026-12-20T10:00:00Z")+`]}`)
	w.sync(w.book)
	deadline := time.Now().Add(5 * time.Second)
	for !w.copied(w.book.ID) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond) // the one-time copy runs in the background
	}
	w.everywhere("the Kobo's own", k1+" (mine)")
}

// Off until turned on: nothing leaves the server.
func TestWebHighlightsStayByDefault(t *testing.T) {
	w := newWebEnv(t, "")
	w.withKobos()
	w.web(w.book, w1, nil)
	w.calls("off", w.sync(w.book), check)
	if got := w.cloud.Has(w.book.UUID); got != k1+" (mine)" {
		t.Errorf("the cloud has %q", got)
	}
	w.summary("off", 1, 0, 0, 0)
}

// The way there: the list first, then one upload that names only the web
// highlight, then the list again, all before the Kobo's question goes on, so
// that it fetches the book in the same sync. Once is enough.
func TestWebHighlightReachesTheKobo(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withKobos()
	before := w.cloud.Raw(w.book.UUID, k1)
	w.web(w.book, w1, text("Ein Fuchs & „Mond“"))
	w.summary("made", 1, 0, 0, 0)
	w.calls("first sync", w.sync(w.book), getList, "PATCH +"+w1, getList, check, getList)
	w.everywhere("first sync", k1+" (mine), "+w1+" (Ein Fuchs & „Mond“)")
	w.summary("first sync", 0, 0, 1, 0)
	if got := w.cloud.Raw(w.book.UUID, k1); got != before {
		t.Errorf("the Kobo's own highlight changed in the cloud:\n%s\nwas\n%s", got, before)
	}

	// What went there is what a Kobo would have sent. The 17th of 59 characters.
	var got, want map[string]any
	_ = json.Unmarshal([]byte(w.cloud.Raw(w.book.UUID, w1)), &got)
	_ = json.Unmarshal([]byte(`{"id":"`+w1+`","type":"note","highlightedText":"Wäldern 🦊 stand","noteText":"Ein Fuchs & „Mond“",
		"clientLastModifiedUtc":"2026-12-22T18:01:02.0000000Z","context":null,"attachments":{},
		"location":{"span":{"chapterFilename":"OEBPS/ch1.xhtml","chapterTitle":"The Lamp","chapterProgress":0.288135593220339,
		"startPath":"span#kobo\\.2\\.1","startChar":9,"endPath":"span#kobo\\.2\\.1","endChar":25}}}`), &want)
	if g, x := fmt.Sprint(got), fmt.Sprint(want); g != x {
		t.Errorf("in the cloud:\n%s\nwant\n%s", g, x)
	}

	// It came back with the cloud's own time and is still a web highlight.
	var source, words string
	if err := w.st.R.QueryRow(`SELECT source, text FROM annotations WHERE kobo_id = ?`, w1).Scan(&source, &words); err != nil {
		t.Fatal(err)
	}
	if source != "web" || words != "Wäldern 🦊 stand" {
		t.Errorf("after it came back: made on %q, words %q", source, words)
	}
	w.calls("second sync", w.sync(w.book), check)
	w.everywhere("second sync", k1+" (mine), "+w1+" (Ein Fuchs & „Mond“)")
}

// Changes made here afterwards follow: a note, its removal, a deletion, and
// the highlight taken out of the trash again. A Kobo's own highlight deleted
// here stays where it is.
func TestWebHighlightChangesFollow(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withKobos()
	id := w.web(w.book, w1, nil)
	w.sync(w.book)
	w.everywhere("sent", k1+" (mine), "+w1)

	note := func(n *string) {
		t.Helper()
		if _, err := w.hl.SetWebNote(w.ctx, w.book.ID, id, n); err != nil {
			t.Fatal(err)
		}
	}
	note(text("first"))
	note(text("second"))
	w.summary("note changed", 1, 0, 0, 0)
	w.calls("note", w.sync(w.book), getList, "PATCH +"+w1, getList, check, getList)
	w.everywhere("note", k1+" (mine), "+w1+" (second)")
	note(nil)
	w.sync(w.book)
	w.everywhere("no note", k1+" (mine), "+w1)
	if raw := w.cloud.Raw(w.book.UUID, w1); !strings.Contains(raw, `"type":"highlight"`) {
		t.Errorf("without its note it is no highlight: %s", raw)
	}

	if err := w.hl.Delete(w.ctx, id); err != nil {
		t.Fatal(err)
	}
	var kobos int64
	if err := w.st.R.QueryRow(`SELECT id FROM annotations WHERE kobo_id = ?`, k1).Scan(&kobos); err != nil {
		t.Fatal(err)
	}
	if err := w.hl.Delete(w.ctx, kobos); err != nil {
		t.Fatal(err)
	}
	w.calls("deleted", w.sync(w.book), getList, "PATCH -"+w1, getList, check, getList)
	if got := w.has[w.book.UUID]; got != k1+" (mine)" {
		t.Errorf("deleted: the Kobo has %q, want only its own", got)
	}
	w.here("deleted", "")
	w.calls("nothing left to do", w.sync(w.book), check)

	if _, err := w.hl.Restore(w.ctx, id); err != nil {
		t.Fatal(err)
	}
	w.sync(w.book)
	if got := w.has[w.book.UUID]; got != k1+" (mine), "+w1 {
		t.Errorf("restored: the Kobo has %q", got)
	}
}

// One that was made and deleted between two syncs never goes anywhere.
func TestDeletedBeforeItWasSent(t *testing.T) {
	w := newWebEnv(t, "all")
	id := w.web(w.book, w1, nil)
	if err := w.hl.Delete(w.ctx, id); err != nil {
		t.Fatal(err)
	}
	w.summary("deleted", 0, 0, 0, 0)
	w.withoutBackfill(w.book)
	w.calls("sync", w.sync(w.book), check)
}

// withoutBackfill marks the book as copied before, so that only what the test
// is about reaches the cloud.
func (w *webEnv) withoutBackfill(books ...seeded) {
	w.t.Helper()
	for _, b := range books {
		if err := w.svc.markCopied(w.ctx, b.ID, ""); err != nil {
			w.t.Fatal(err)
		}
	}
}

// The Kobo changes or deletes a web highlight: that counts, and it is neither
// sent again nor brought back.
func TestKoboChangesAWebHighlight(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withKobos()
	w.web(w.book, w1, text("from the web"))
	w.sync(w.book)
	w.upload(w.book, `{"updatedAnnotations":[`+koboMade(w1, "from the Kobo", "2026-12-23T10:00:00Z")+`]}`)
	w.calls("changed on the Kobo", w.sync(w.book), check, getList)
	w.everywhere("changed on the Kobo", k1+" (mine), "+w1+" (from the Kobo)")
	var source string
	if err := w.st.R.QueryRow(`SELECT source FROM annotations WHERE kobo_id = ?`, w1).Scan(&source); err != nil || source != "web" {
		t.Errorf("changed on the Kobo: made on %q (%v), want web", source, err)
	}

	w.upload(w.book, `{"deletedAnnotationIds":["`+w1+`"]}`)
	w.calls("deleted on the Kobo", w.sync(w.book), check, getList)
	w.everywhere("deleted on the Kobo", k1+" (mine)")
	w.calls("once more", w.sync(w.book), check)

	// Taken out of the trash here, it goes to the Kobo again.
	var id int64
	if err := w.st.R.QueryRow(`SELECT id FROM annotations WHERE kobo_id = ?`, w1).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := w.hl.Restore(w.ctx, id); err != nil {
		t.Fatal(err)
	}
	w.sync(w.book)
	w.sync(w.book)
	w.everywhere("restored here", k1+" (mine), "+w1+" (from the Kobo)")
}

// The note was changed on the Kobo first and here after that, but the Kobo
// sent its change last. The newer note, the one from here, wins; the cloud's
// time, which is later than both, does not decide.
func TestNewerWebNoteWins(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withKobos()
	id := w.web(w.book, w1, text("first"))
	w.sync(w.book)
	w.now = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	if _, err := w.hl.SetWebNote(w.ctx, w.book.ID, id, text("newer")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // the cloud's clock moves on past the note's time
		w.cloud.Put(t, "another book", koboMade(k2, "", ""))
	}
	w.upload(w.book, `{"updatedAnnotations":[`+strings.Replace(koboMade(w1, "older", "2026-12-23T11:00:00Z"), "She said", "Wäldern 🦊 stand", 1)+`]}`)
	w.now = time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC) // any copy from the cloud looks newer now
	w.exec(`UPDATE annotations SET kobo_modified_at = ? WHERE id = ?`, w.now, id)
	w.sync(w.book)
	w.everywhere("both changed", k1+" (mine), "+w1+" (newer)")
	w.calls("settled", w.sync(w.book), check)
}

// The cloud turns one highlight down: the others go, and it is offered five
// times, then only after a change. It costs the Kobo's own sync nothing.
func TestCloudTurnsAHighlightDown(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withKobos()
	id := w.web(w.book, w1, nil)
	w.mark(w.book, w2, "She said nothing.", "kobo.3.1", 0, 17, nil)
	bad := true
	w.cloud.Refuse = func(change string) int {
		if bad && change == "+"+w1 {
			return http.StatusBadRequest
		}
		return 0
	}
	w.calls("first", w.sync(w.book), getList, "PATCH +"+w1, "PATCH +"+w2, getList, check, getList)
	if got := w.has[w.book.UUID]; got != k1+" (mine), "+w2 {
		t.Errorf("the Kobo has %q", got)
	}
	if s := w.summary("first", 0, 0, 1, 1); s.Problem != "Kobo's cloud turned it down (answer 400)" {
		t.Errorf("problem %q", s.Problem)
	}
	for i := 2; i <= 5; i++ {
		w.calls(fmt.Sprint("try ", i), w.sync(w.book), getList, "PATCH +"+w1, check)
	}
	w.calls("given up", w.sync(w.book), check)
	w.summary("given up", 0, 0, 1, 1)
	w.here("given up", k1+" (mine), "+w1+", "+w2)

	if _, err := w.hl.SetWebNote(w.ctx, w.book.ID, id, text("other")); err != nil {
		t.Fatal(err)
	}
	w.calls("after a change", w.sync(w.book), getList, "PATCH +"+w1, check)
	for i := 0; i < 5; i++ {
		w.sync(w.book)
	}
	bad = false
	w.calls("given up again", w.sync(w.book), check)
	w.choose("off", 0)
	w.choose("all", 0)
	w.sync(w.book)
	w.everywhere("setting turned off and on", k1+" (mine), "+w2+", "+w1+" (other)")
	w.summary("in the end", 0, 0, 2, 0)
}

// A cloud that is busy or refuses the sign-in says nothing about the
// highlight: it waits, however often that happens, and no more are tried in
// that sync.
func TestCloudTakesNothingNow(t *testing.T) {
	for _, status := range []int{401, 403, 408, 429, 500, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			w := newWebEnv(t, "all")
			w.withKobos()
			w.web(w.book, w1, nil)
			w.mark(w.book, w2, "She said nothing.", "kobo.3.1", 0, 17, nil)
			w.cloud.Refuse = func(string) int { return status }
			for i := 0; i < 7; i++ {
				w.calls("busy", w.sync(w.book), getList, "PATCH +"+w1, check)
			}
			w.summary("busy", 2, 0, 0, 0)
			w.cloud.Refuse = nil
			w.sync(w.book)
			w.everywhere("back", k1+" (mine), "+w1+", "+w2)
		})
	}
}

// The cloud took the highlight but its answer never came, or came too late.
// The Kobo's sync goes on, and the next one sees that it is there instead of
// sending it again.
func TestCloudAnswerLost(t *testing.T) {
	for name, after := range map[string]func(http.ResponseWriter, *http.Request) bool{
		"cut off": func(http.ResponseWriter, *http.Request) bool { panic(http.ErrAbortHandler) },
		"late":    func(_ http.ResponseWriter, r *http.Request) bool { <-r.Context().Done(); return true },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWebEnv(t, "all")
			w.withKobos()
			w.svc.WebSendTime = 300 * time.Millisecond
			id := w.web(w.book, w1, nil)
			w.cloud.After = after
			began := time.Now()
			w.calls("no answer", w.sync(w.book), getList, "PATCH +"+w1, check, getList)
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("the Kobo waited %v", took)
			}
			w.everywhere("no answer", k1+" (mine), "+w1)
			w.cloud.After = nil
			w.svc.WebSendTime = 0
			w.calls("next sync", w.sync(w.book), check)
			w.summary("next sync", 0, 0, 1, 0)

			// The same with a deletion: the list shows that it is through.
			w.cloud.After = after
			w.svc.WebSendTime = 300 * time.Millisecond
			if err := w.hl.Delete(w.ctx, id); err != nil {
				t.Fatal(err)
			}
			w.sync(w.book)
			w.cloud.After = nil
			w.svc.WebSendTime = 0
			for i := 0; i < 2; i++ {
				w.sync(w.book)
			}
			w.calls("deletion settled", w.sync(w.book), check)
			w.everywhere("deletion", k1+" (mine)")
		})
	}
}

// Without the book's whole list nothing is sent.
func TestNothingSentWithoutTheList(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"busy":        func(rw http.ResponseWriter) { http.Error(rw, "busy", http.StatusServiceUnavailable) },
		"sign-in":     func(rw http.ResponseWriter) { http.Error(rw, "sign in", http.StatusUnauthorized) },
		"no list":     func(rw http.ResponseWriter) { fmt.Fprint(rw, `{}`) },
		"not JSON":    func(rw http.ResponseWriter) { fmt.Fprint(rw, `<html>`) },
		"never ends":  func(rw http.ResponseWriter) { fmt.Fprint(rw, `{"annotations":[],"nextPageOffsetToken":"more"}`) },
		"hangs up":    func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
		"broken page": func(rw http.ResponseWriter) { fmt.Fprint(rw, `{"annotations":[{"id":"a"`) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWebEnv(t, "all")
			w.withKobos()
			w.web(w.book, w1, nil)
			w.cloud.Before = func(rw http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet {
					answer(rw)
					return true
				}
				return false
			}
			for _, c := range w.sync(w.book) {
				if strings.HasPrefix(c, "PATCH") {
					t.Errorf("sent anyway: %s", c)
				}
			}
			w.here("after", k1+" (mine), "+w1)
			w.summary("after", 1, 0, 0, 0)
			w.cloud.Before = nil
			w.sync(w.book)
			w.everywhere("later", k1+" (mine), "+w1)
		})
	}
}

// Nothing like it was ever seen, but a cloud that drops the Kobo's highlights
// when a web one arrives would take them off the Kobo too. They are put back
// before the Kobo asks, and nothing more is sent.
func TestCloudLosesAHighlight(t *testing.T) {
	w := newWebEnv(t, "all")
	w.cloud.PageSize = 2 // the list comes in pages, as a long one does
	w.upload(w.book, `{"updatedAnnotations":[`+koboMade(k1, "mine", "2026-12-20T10:00:00Z")+`,`+koboMade(k2, "", "2026-12-20T11:00:00Z")+`]}`)
	w.withoutBackfill(w.book)
	w.sync(w.book)
	w.web(w.book, w1, nil)
	w.mark(w.book, w2, "She said nothing.", "kobo.3.1", 0, 17, nil)
	lost := false
	w.cloud.After = func(http.ResponseWriter, *http.Request) bool {
		if !lost {
			lost = true
			w.cloud.Lose(w.book.UUID, k1)
		}
		return false
	}
	w.sync(w.book)
	w.everywhere("lost and put back", k2+", "+w1+", "+w2+", "+k1+" (mine)")
	st, err := w.svc.Settings(w.ctx)
	if err != nil || st.WebHighlights != WebHighlightsOff {
		t.Errorf("web highlights are %q (%v), want off", st.WebHighlights, err)
	}
	const why = "Kobo's cloud lost 1 other highlight(s) of a book while web highlights were sent. They were put back there."
	if got, _ := w.svc.WebHighlightsStopped(w.ctx); got != why {
		t.Errorf("stopped: %q, want %q", got, why)
	}
	w.choose("all", 0)
	if got, _ := w.svc.WebHighlightsStopped(w.ctx); got != "" {
		t.Errorf("turned on again: still %q", got)
	}
}

// Another Kobo deletes one of its highlights while a web highlight is sent:
// that is no loss, and it is not put back.
func TestAnotherKoboDeletesMeanwhile(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withKobos()
	w.web(w.book, w1, nil)
	done := false
	w.cloud.After = func(http.ResponseWriter, *http.Request) bool {
		if !done {
			done = true
			w.upload(w.book, `{"deletedAnnotationIds":["`+k1+`"]}`)
		}
		return false
	}
	w.sync(w.book)
	w.everywhere("meanwhile", w1)
	if st, _ := w.svc.Settings(w.ctx); st.WebHighlights != WebHighlightsAll {
		t.Errorf("web highlights are %q, want still all", st.WebHighlights)
	}
}

// An upload of the Kobo that overlaps with the first list makes that list
// worthless: the web highlight waits for the next sync.
func TestUploadDuringTheFirstList(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withKobos()
	w.web(w.book, w1, nil)
	done := false
	w.cloud.Before = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && !done {
			done = true
			w.upload(w.book, `{"updatedAnnotations":[`+koboMade(k2, "", "2026-12-23T10:00:00Z")+`]}`)
		}
		return false
	}
	w.calls("overlap", w.sync(w.book), getList, "PATCH +"+k2, check, getList)
	w.sync(w.book)
	w.everywhere("next sync", k1+" (mine), "+k2+", "+w1)
}

// A cloud that says yes and keeps nothing, or keeps the old note: that counts
// as turned down, and does not go on for ever.
func TestCloudSaysYesButDoesNot(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withKobos()
	w.web(w.book, w1, nil)
	w.cloud.Refuse = func(string) int { return http.StatusNoContent }
	for i := 0; i < 5; i++ {
		w.calls("yes, but", w.sync(w.book), getList, "PATCH +"+w1, getList, check)
	}
	w.calls("given up", w.sync(w.book), check)
	if s := w.summary("given up", 0, 0, 0, 1); s.Problem != "Kobo's cloud did not keep it" {
		t.Errorf("problem %q", s.Problem)
	}
}

// Only the chosen book's, and only of books the Kobo has.
func TestWebHighlightsOfOneBook(t *testing.T) {
	w := newWebEnv(t, "off")
	other := w.lampBook("Another Lamp")
	w.withoutBackfill(w.book, other)
	w.web(w.book, w1, nil)
	w.mark(other, w2, "She said nothing.", "kobo.3.1", 0, 17, nil)
	w.choose("book", other.ID)
	w.calls("the Kobo does not have it", w.sync(w.book), check)
	w.calls("both", w.sync(w.book, other), getList, "PATCH +"+w2, getList, check, getList)
	if a, b := w.cloud.Has(w.book.UUID), w.cloud.Has(other.UUID); a != "" || b != w2 {
		t.Errorf("the cloud has %q and %q, want only the chosen book's", a, b)
	}
	s, err := w.hl.KoboSummary(w.ctx, other.ID)
	if err != nil || s.Waiting != 0 || s.OnKobo != 1 {
		t.Errorf("the chosen book: %+v %v", s, err)
	}
	want := []highlights.WebBook{{ID: other.ID, Title: "Another Lamp", Highlights: 1}, {ID: w.book.ID, Title: "The Lamp", Highlights: 1}}
	if !slices.Equal(s.Books, want) {
		t.Errorf("books with web highlights: %+v, want %+v", s.Books, want)
	}
	w.choose("all", 0)
	w.calls("all", w.sync(w.book, other), getList, "PATCH +"+w1, getList, check, getList)
}

// The book's file was replaced. Words that moved are marked where they are
// now; words that are gone are not sent, as they would mark others.
func TestWebHighlightInAnotherFile(t *testing.T) {
	w := newWebEnv(t, "all")
	w.withoutBackfill(w.book)
	w.web(w.book, w1, nil)
	w.mark(w.book, w2, "She said nothing.", "kobo.3.1", 0, 17, nil)
	w.putFile(w.book.ID, "kepub", "books/"+w.book.UUID+"/book.kepub.epub", lampIn("text/", "The Lamp", "Foreword.", "Über den Wäldern 🦊 stand der Mond."))
	w.calls("moved", w.sync(w.book), getList, "PATCH +"+w1, getList, check, getList)
	raw := w.cloud.Raw(w.book.UUID, w1)
	for _, want := range []string{`"chapterFilename":"OEBPS/text/ch1.xhtml"`, `"startPath":"span#kobo\\.3\\.1"`, `"startChar":9`, `"endPath":"span#kobo\\.3\\.1"`, `"endChar":25`} {
		if !strings.Contains(raw, want) {
			t.Errorf("moved: no %s in %s", want, raw)
		}
	}
	if s := w.summary("moved", 0, 0, 1, 1); s.Problem != "its words are not in the book's file any more" {
		t.Errorf("problem %q", s.Problem)
	}
	w.calls("nothing to send", w.sync(w.book), check)
}

// A Kobo without a Kobo account has no cloud, and gets no list.
func TestWebHighlightsWithoutAnAccount(t *testing.T) {
	w := newWebEnv(t, "all")
	w.web(w.book, w1, nil)
	r, body := w.do("POST", w.base(w.dev)+"/api/v3/content/checkforchanges", `[{"ContentId":"`+w.book.UUID+`","etag":"x"}]`)
	if r.StatusCode != 200 || strings.TrimSpace(string(body)) != "[]" {
		t.Errorf("checkforchanges: %d %s, want []", r.StatusCode, body)
	}
	w.calls("no account", w.cloud.Calls())
	w.summary("no account", 1, 0, 0, 0)
}

// The Kobo's sign-in goes to the cloud and nowhere else: not into the log,
// also when things go wrong, and not into the database.
func TestSignInIsNotKept(t *testing.T) {
	w := newWebEnv(t, "all")
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	w.withKobos()
	w.web(w.book, w1, nil)
	for _, status := range []int{400, 401, 503, 0} {
		w.cloud.Refuse = func(string) int { return status }
		w.sync(w.book)
	}
	w.everywhere("sent", k1+" (mine), "+w1)
	if !strings.Contains(log.String(), "KOB-163") || !strings.Contains(log.String(), "KOB-262") {
		t.Errorf("the log lacks what happened:\n%s", &log)
	}
	secret := []byte(strings.TrimPrefix(kobotest.SignIn, "Bearer "))
	for _, line := range strings.Split(log.String(), "\n") {
		if strings.Contains(line, "Bearer") || strings.Contains(line, "Authorization") {
			t.Errorf("the sign-in is in the log: %s", line)
		}
	}
	files := 0
	_ = filepath.WalkDir(filepath.Dir(w.paths.DB), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(p, w.paths.DB) {
			return err
		}
		files++
		if data, _ := os.ReadFile(p); bytes.Contains(data, append([]byte("Bearer "), secret...)) {
			t.Errorf("the sign-in is in %s", filepath.Base(p))
		}
		return nil
	})
	if files == 0 {
		t.Error("no database file looked at")
	}
}
