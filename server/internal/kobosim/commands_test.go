package kobosim

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
)

// offline is a server address nothing listens on; the commands tested here
// never reach it.
const offline = "http://127.0.0.1:1"

// newSim makes a pretend Kobo that already holds st (written as its saved
// state), not linked to any BookServer unless st has a token.
func newSim(t *testing.T, st State) *Sim {
	t.Helper()
	dir := t.TempDir()
	st.Server = offline
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	dev, err := NewDevice("Test Kobo", dir, offline, &Log{})
	if err != nil {
		t.Fatal(err)
	}
	s := New(dev)
	t.Cleanup(func() { s.setAuto(0) })
	return s
}

// The pretend Kobo keeps its state between runs; pointed at another
// server it drops its sync link; a broken state file is an error.
func TestNewDeviceState(t *testing.T) {
	dir := t.TempDir()
	write := func(st State) {
		data, _ := json.Marshal(st)
		if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(State{Server: "http://a.example", Token: "tok", Books: map[string]*Book{"u": {N: 1, UUID: "u", Title: "Kept"}}})
	d, err := NewDevice("k", dir, "http://a.example/", &Log{})
	if err != nil {
		t.Fatal(err)
	}
	if st := d.Snapshot(); st.Token != "tok" || st.Server != "http://a.example" || st.ByN(1) == nil || st.DeviceID == "" || st.UserKey == "" || st.NextN != 1 {
		t.Fatalf("same server: %+v", st)
	}
	d, err = NewDevice("k", dir, "http://b.example", &Log{})
	if err != nil {
		t.Fatal(err)
	}
	if st := d.Snapshot(); st.Token != "" || st.Server != "http://b.example" || st.ByN(1) == nil {
		t.Fatalf("other server: %+v", st)
	}
	again, err := NewDevice("k", dir, "", &Log{})
	if err != nil {
		t.Fatal(err)
	}
	if again.Snapshot().DeviceID != d.Snapshot().DeviceID || again.Snapshot().Server != "http://b.example" {
		t.Fatal("state not kept between runs")
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewDevice("k", dir, "", &Log{}); err == nil {
		t.Fatal("broken state file: no error")
	}
}

// Screen commands move between screens; numbers may be written "#3";
// pages never go below 1; next/prev only page the library and collections.
func TestExecScreens(t *testing.T) {
	s := newSim(t, testState())
	changes := 0
	s.OnChange(func() { changes++ })
	steps := []struct {
		cmd  string
		want View
	}{
		{"library", View{"library", 1, 0}},
		{"LIBRARY 3", View{"library", 3, 0}},
		{"next", View{"library", 4, 0}},
		{"prev", View{"library", 3, 0}},
		{"l 0", View{"library", 1, 0}},
		{"p", View{"library", 1, 0}},
		{"collections", View{"collections", 1, 0}},
		{"n", View{"library", 1, 0}},
		{"collection 2", View{"collection", 1, 2}},
		{"next", View{"collection", 2, 2}},
		{"book #3", View{"book", 0, 3}},
		{"prev", View{"library", 1, 0}},
		{"home", View{"home", 1, 0}},
	}
	for _, st := range steps {
		if out, err := s.Exec(st.cmd, "you"); err != nil || out != nil {
			t.Fatalf("%q: %v %v", st.cmd, out, err)
		}
		if got := s.Status().View; got != st.want {
			t.Fatalf("%q: view %+v, want %+v", st.cmd, got, st.want)
		}
	}
	if changes < len(steps) {
		t.Errorf("screen changed %d times, told %d times", len(steps), changes)
	}
}

// Wrong commands give a clear error and change nothing.
func TestExecErrors(t *testing.T) {
	s := newSim(t, testState())
	cases := map[string]string{
		"frobnicate":   `unknown command "frobnicate"; type help`,
		"library x":    `"x" is not a number`,
		"collection":   "collection needs a number",
		"collection 3": "there is no collection 3",
		"collection 0": "there is no collection 0",
		"book 99":      "there is no book 99",
		"book":         "book needs a number",
		"read":         "read needs a number",
		"read x 5":     `"x" is not a number`,
		"read 3":       "read needs a book number and a percent, e.g. read 3 42",
		"read 3 half":  "read needs a book number and a percent, e.g. read 3 42",
		"read 3 101":   "percent must be 0 to 100",
		"read 3 -1":    "percent must be 0 to 100",
		"read 99 5":    "there is no book 99",
		"read 3 5 -1":  "the minutes must be a number, e.g. read 3 42 4",
		"read 3 5 few": "the minutes must be a number, e.g. read 3 42 4",
		"finish 99":    "there is no book 99",
		"unread":       "unread needs a number",
		"remove 99":    "there is no book 99",
		"remove 3":     "not linked to BookServer yet; run sync first",
		"read 5 10":    "that is a Kobo store book",
		"highlight":    "highlight needs a number",
		"note 1":       "note needs a book number and your note, e.g. note 3 so true",
		"highlight 3":  "the book is not downloaded yet; run sync first",
		"unhighlight":  "unhighlight needs the start of an id (see highlights)",
		"unhl zzzz":    `no highlight with id "zzzz"`,
		"highlights 9": "there is no book 9",
		"auto 0":       "auto needs minutes (1 or more) or off",
		"auto soon":    "auto needs minutes (1 or more) or off",
		"reset":        `type "reset yes" to forget every book on the pretend Kobo`,
		"reset now":    `type "reset yes" to forget every book on the pretend Kobo`,
	}
	before := s.Status()
	for cmd, want := range cases {
		out, err := s.Exec(cmd, "you")
		if err == nil || err.Error() != want || out != nil {
			t.Errorf("%q: %v, %v; want error %q", cmd, out, err, want)
		}
	}
	after := s.Status()
	if after.View != before.View || len(after.State.Books) != 7 || after.State.ByN(3) == nil {
		t.Errorf("a failed command changed the device: %+v", after.View)
	}
	if out, err := s.Exec("   ", "you"); out != nil || err != nil {
		t.Errorf("empty line: %v %v", out, err)
	}
	for _, q := range []string{"quit", "EXIT"} {
		if _, err := s.Exec(q, "you"); !errors.Is(err, ErrQuit) {
			t.Errorf("%s: %v", q, err)
		}
	}
}

// help lists every command; status describes the device; auto turns
// automatic sync on and off; reset forgets the books but keeps the link.
func TestExecInfoAutoReset(t *testing.T) {
	st := testState()
	st.Token = "abcdefghijk"
	s := newSim(t, st)
	out, err := s.Exec("help", "you")
	if err != nil || !reflect.DeepEqual(out, strings.Split(Help, "\n")) || len(out) != len(Commands)+2 {
		t.Fatalf("help: %v %v", out, err)
	}
	out, err = s.Exec("status", "you")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Device:    Test Kobo (" + DeviceModel + ", firmware " + AppVersion + ")",
		"Server:    " + offline,
		"Sync link: /kobo-sync/abcdef…",
		"Books:     7, collections: 2",
		"Last sync: 2026-03-14 20:01:00",
		"Data:      " + s.Dev.Dir,
	}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("status:\n%q\nwant\n%q", out, want)
	}

	if _, err := s.Exec("auto 5", "you"); err != nil || s.Status().AutoSync != 5*time.Minute {
		t.Fatalf("auto 5: %v %v", s.Status().AutoSync, err)
	}
	if _, err := s.Exec("auto off", "you"); err != nil || s.Status().AutoSync != 0 {
		t.Fatalf("auto off: %v %v", s.Status().AutoSync, err)
	}
	if _, err := s.Exec("auto", "you"); err != nil || s.Status().AutoSync != 0 {
		t.Fatalf("auto: %v %v", s.Status().AutoSync, err)
	}

	book := filepath.Join(s.Dev.Dir, "books", "u1.kepub.epub")
	if err := os.WriteFile(book, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Exec("library 2", "you")
	if _, err := s.Exec("reset yes", "you"); err != nil {
		t.Fatal(err)
	}
	after := s.Status()
	if len(after.State.Books) != 0 || len(after.State.Tags) != 0 || len(after.State.Annotations) != 0 || after.State.Token != st.Token ||
		after.State.Server != offline || after.View != (View{"home", 1, 0}) {
		t.Fatalf("after reset: %+v", after)
	}
	if _, err := os.Stat(book); !os.IsNotExist(err) {
		t.Fatalf("book file kept: %v", err)
	}
	if out, _ := s.Exec("status", "you"); out[4] != "Last sync: never" {
		t.Fatalf("status after reset: %q", out)
	}
}

// Commands from elsewhere than the console are written to the log.
func TestExecLogsOtherSources(t *testing.T) {
	s := newSim(t, testState())
	s.Exec("  library   2 ", "api")
	s.Exec("home", "you")
	s.Exec("home", "")
	var cmds []string
	for _, l := range s.Log.Last(0) {
		if l.Level == "cmd" {
			cmds = append(cmds, l.Text)
		}
	}
	if !reflect.DeepEqual(cmds, []string{"api: library 2"}) {
		t.Fatalf("logged %q", cmds)
	}
}

// kepubWith makes a KEPUB whose one chapter holds the given kobo spans.
func kepubWith(spans ...string) []byte {
	var b strings.Builder
	b.WriteString(`<html><body><h1>Chapter <i>One</i></h1><p>`)
	for i, s := range spans {
		b.WriteString(`<span class="koboSpan" id="kobo.1.` + string(rune('1'+i)) + `">` + s + `</span> `)
	}
	b.WriteString(`</p></body></html>`)
	return epubtest.Zip(map[string]string{"mimetype": "application/epub+zip", "OEBPS/ch1.xhtml": b.String(), "OEBPS/style.css": "p{}"})
}

// Highlights pick the sentence holding the words (case ignored), notes and
// bookmarks too; they wait for the next sync; the list shows them; delete
// by the start of the id remembers the deletion for the next sync.
func TestHighlightCommands(t *testing.T) {
	s := newSim(t, State{Books: map[string]*Book{"u1": {N: 1, UUID: "u1", Title: "Kept", Status: "Reading"}}})
	if err := os.WriteFile(filepath.Join(s.Dev.Dir, "books", "u1.kepub.epub"),
		kepubWith("A first short line.", "The sea &amp;  the <b>ship</b>."), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := s.Exec("highlights", "you"); err != nil || !reflect.DeepEqual(out, []string{"No highlights yet."}) {
		t.Fatalf("none: %v %v", out, err)
	}
	if _, err := s.Exec("highlight 1 SEA & THE", "you"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("highlight 1 whale", "you"); err == nil || err.Error() != `"whale" is not in the book` {
		t.Fatalf("missing words: %v", err)
	}
	list := s.Dev.Snapshot().AnnotationsOf("u1")
	if len(list) != 1 {
		t.Fatalf("%d annotations", len(list))
	}
	a := list[0]
	want := Annotation{ID: a.ID, Book: "u1", Type: "highlight", Text: "The sea & the ship.", ChapterFile: "OEBPS/ch1.xhtml", ChapterTitle: "Chapter One",
		ChapterProgress: a.ChapterProgress, StartPath: `span#kobo\.1\.2`, EndPath: `span#kobo\.1\.2`, EndChar: 19, Modified: a.Modified, Dirty: true}
	if !reflect.DeepEqual(*a, want) || a.ChapterProgress <= 0 || a.ChapterProgress >= 1 || a.Modified.IsZero() {
		t.Fatalf("highlight %+v", *a)
	}

	if _, err := s.Exec("note 1 so true", "you"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("bookmark 1", "you"); err != nil {
		t.Fatal(err)
	}
	var note, mark *Annotation
	for _, x := range s.Dev.Snapshot().AnnotationsOf("") {
		switch x.Type {
		case "note":
			note = x
		case "dogear":
			mark = x
		}
	}
	texts := []string{"A first short line.", "The sea & the ship."}
	if note == nil || note.Note != "so true" || !contains(texts, note.Text) || !note.Dirty {
		t.Fatalf("note %+v", note)
	}
	if mark == nil || mark.Text != "" || mark.EndChar != 0 || mark.EndPath != mark.StartPath ||
		!contains([]string{"OEBPS/ch1.xhtml#kobo.1.1", "OEBPS/ch1.xhtml#kobo.1.2"}, mark.StartPath) {
		t.Fatalf("bookmark %+v", mark)
	}

	out, err := s.Exec("highlights 1", "you")
	if err != nil || len(out) != 3 {
		t.Fatalf("list: %q %v", out, err)
	}
	for _, l := range out {
		if !strings.Contains(l, " #1 ") || !strings.HasSuffix(l, "  (not synced)") {
			t.Errorf("line %q", l)
		}
	}
	if !strings.Contains(strings.Join(out, "\n"), short(a.ID)+" #1 highlight The sea & the ship.  (not synced)") ||
		!strings.Contains(strings.Join(out, "\n"), "  — so true  (not synced)") {
		t.Errorf("list %q", out)
	}

	if _, err := s.Dev.Unannotate(""); err == nil || !strings.Contains(err.Error(), "matches more than one") {
		t.Fatalf("ambiguous id: %v", err)
	}
	if _, err := s.Exec("unhighlight "+short(a.ID), "you"); err != nil {
		t.Fatal(err)
	}
	st := s.Dev.Snapshot()
	if _, ok := st.Annotations[a.ID]; ok || !reflect.DeepEqual(st.DeletedAnnotations["u1"], []string{a.ID}) || len(st.Annotations) != 2 {
		t.Fatalf("after delete: %+v %+v", st.Annotations, st.DeletedAnnotations)
	}

	// A file without Kobo spans cannot be highlighted.
	if err := os.WriteFile(filepath.Join(s.Dev.Dir, "books", "u1.kepub.epub"),
		epubtest.Zip(map[string]string{"OEBPS/ch1.xhtml": "<p>plain</p>"}), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("highlight 1", "you"); err == nil || err.Error() != "no Kobo spans in the book (not a KEPUB?)" {
		t.Fatalf("no spans: %v", err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Annotations come out in the order made (ties by id), for one book or all.
func TestAnnotationsOf(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	st := State{Annotations: map[string]*Annotation{
		"c": {ID: "c", Book: "x", Modified: at},
		"a": {ID: "a", Book: "y", Modified: at.Add(time.Minute)},
		"b": {ID: "b", Book: "x", Modified: at},
		"d": {ID: "d", Book: "x", Modified: at.Add(-time.Minute)},
	}}
	ids := func(list []*Annotation) (out []string) {
		for _, a := range list {
			out = append(out, a.ID)
		}
		return out
	}
	if got := ids(st.AnnotationsOf("")); !reflect.DeepEqual(got, []string{"d", "b", "c", "a"}) {
		t.Errorf("all: %v", got)
	}
	if got := ids(st.AnnotationsOf("x")); !reflect.DeepEqual(got, []string{"d", "b", "c"}) {
		t.Errorf("book x: %v", got)
	}
	if got := st.AnnotationsOf("none"); got != nil {
		t.Errorf("none: %v", got)
	}
}

// An annotation sent in the Kobo reading-services shape reads back the
// same (type case ignored, time to the second); answers without an id are
// ignored.
func TestAnnotationJSON(t *testing.T) {
	a := &Annotation{ID: "id-1", Book: "b1", Type: "note", Text: "Words.", Note: "mine", ChapterFile: "ch.xhtml", ChapterTitle: "One",
		ChapterProgress: 0.25, StartPath: `span#kobo\.1\.1`, StartChar: 2, EndPath: `span#kobo\.1\.3`, EndChar: 7,
		Modified: time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)}
	raw, err := json.Marshal(a.json())
	if err != nil {
		t.Fatal(err)
	}
	back, ok := fromJSON("b1", raw)
	if !ok || !reflect.DeepEqual(back, a) {
		t.Fatalf("round trip:\n%+v\n%+v", back, a)
	}
	if !strings.Contains(string(raw), `"clientLastModifiedUtc":"2026-02-03T04:05:06Z"`) || !strings.Contains(string(raw), `"noteText":"mine"`) {
		t.Errorf("wire form %s", raw)
	}
	a.Note = ""
	raw, _ = json.Marshal(a.json())
	if strings.Contains(string(raw), "noteText") {
		t.Errorf("empty note sent: %s", raw)
	}
	if h, ok := fromJSON("b", json.RawMessage(`{"id":"x","type":"Highlight","noteText":null}`)); !ok || h.Type != "highlight" || h.Note != "" {
		t.Errorf("type case: %+v", h)
	}
	for _, bad := range []string{`{}`, `{"type":"highlight"}`, `[1]`, `nope`} {
		if _, ok := fromJSON("b", json.RawMessage(bad)); ok {
			t.Errorf("accepted %s", bad)
		}
	}
}

// The checkforchanges answer lists content ids as strings or as
// {"ContentId": ...} objects (kobo/annotations.go contentIDs); both give
// just the ids.
func TestContentIDList(t *testing.T) {
	for body, want := range map[string][]string{
		`["a","b"]`:                             {"a", "b"},
		`[{"ContentId":"a"},{"ContentId":"b"}]`: {"a", "b"},
		`[]`:                                    nil,
		`oops`:                                  nil,
	} {
		if got := contentIDList([]byte(body)); !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Errorf("contentIDList(%s) = %q", body, got)
		}
	}
}

// The control API runs commands given as text or JSON, refuses quit and
// bad JSON, answers 422 with the error for a failed command, and serves
// the status and the newest log lines.
func TestControlAPI(t *testing.T) {
	s := newSim(t, testState())
	h := Control(s)
	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("content type %q", ct)
		}
		return rec.Code, out
	}
	if code, out := call("POST", "/cmd", "library 2"); code != http.StatusOK || !reflect.DeepEqual(out["output"], []any{}) || out["error"] != nil {
		t.Fatalf("text: %d %v", code, out)
	}
	if v := s.Status().View; v != (View{"library", 2, 0}) {
		t.Fatalf("view %+v", v)
	}
	if code, out := call("POST", "/cmd", `{"cmd": "help"}`); code != http.StatusOK || len(out["output"].([]any)) != len(Commands)+2 {
		t.Fatalf("json: %d %v", code, out)
	}
	if code, out := call("POST", "/cmd", `{"cmd": `); code != http.StatusBadRequest || out["error"] != "bad JSON" {
		t.Fatalf("bad json: %d %v", code, out)
	}
	for _, q := range []string{"quit", `{"cmd":"exit now"}`} {
		if code, out := call("POST", "/cmd", q); code != http.StatusBadRequest || out["error"] != "quit only works in the console" {
			t.Fatalf("%s: %d %v", q, code, out)
		}
	}
	if code, out := call("POST", "/cmd", "book 99"); code != http.StatusUnprocessableEntity || out["error"] != "there is no book 99" {
		t.Fatalf("failed command: %d %v", code, out)
	}
	code, out := call("GET", "/status", "")
	if code != http.StatusOK || out["view"].(map[string]any)["screen"] != "library" || len(out["state"].(map[string]any)["books"].(map[string]any)) != 7 {
		t.Fatalf("status: %d %v", code, out["view"])
	}

	for i := 0; i < 150; i++ {
		s.Log.Infof("line %d", i)
	}
	logLines := func(q string) []any {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/log"+q, nil))
		var lines []any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &lines) != nil {
			t.Fatalf("log%s: %d %s", q, rec.Code, rec.Body.String())
		}
		return lines
	}
	if l := logLines("?n=2"); len(l) != 2 || l[1].(map[string]any)["text"] != "line 149" {
		t.Fatalf("log n=2: %v", l)
	}
	for _, q := range []string{"", "?n=0", "?n=x", "?n=-4"} {
		if l := logLines(q); len(l) != 100 {
			t.Errorf("log%s: %d lines, want 100", q, len(l))
		}
	}
}
