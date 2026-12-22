package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"bookserver/internal/content"
	"bookserver/internal/highlights"
	"bookserver/internal/reader"
	"bookserver/internal/readertype"
)

// The reader's parts report failures as errors; the API gives each its status
// and says what happened. Anything else is the server's own failure, whose
// cause is not sent out.
func TestReaderErrorAnswers(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		body   string
	}{
		{readertype.ErrNotBuilt, 501, "not built yet"},
		{fmt.Errorf("%w: book 7 has no KEPUB", readertype.ErrNotFound), 404, "not found: book 7 has no KEPUB"},
		{highlights.ErrNotFound, 404, "not found"},
		{fmt.Errorf("%w: no session", readertype.ErrInvalid), 400, "invalid: no session"},
		{fmt.Errorf("%w: made on a Kobo", readertype.ErrConflict), 409, "conflict: made on a Kobo"},
		{errors.New("disk on fire"), 500, "internal error"},
	} {
		w := httptest.NewRecorder()
		(&Server{}).answerError(w, httptest.NewRequest(http.MethodGet, "/api/reader/7", nil), tc.err)
		var e Error
		if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || e.Error != tc.body {
			t.Errorf("%v: %d %q, want %d %q", tc.err, w.Code, e.Error, tc.status, tc.body)
		}
	}
}

// What the reader's parts return arrives in the answers as the spec says:
// every value kept, and null where there is none.
func TestReaderAnswerValues(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile(filepath.Join("..", "..", "..", "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(schema string, v any, want string) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if err := doc.Components.Schemas[schema].Value.VisitJSON(decoded); err != nil {
			t.Errorf("%s does not match the spec: %v\n%s", schema, err, raw)
		}
		var w any
		if err := json.Unmarshal([]byte(want), &w); err != nil {
			t.Fatal(err)
		}
		wantRaw, _ := json.Marshal(w)
		gotRaw, _ := json.Marshal(decoded)
		if string(gotRaw) != string(wantRaw) {
			t.Errorf("%s:\n got %s\nwant %s", schema, gotRaw, wantRaw)
		}
	}
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	ptr := func(f float64) *float64 { return &f }
	str := func(s string) *string { return &s }

	check("ReaderBook", bookOut(&reader.Book{Title: "Quiet Harbour", SHA: "ab12",
		Chapters: []reader.Chapter{{File: "OEBPS/a.xhtml", MediaType: "application/xhtml+xml", Size: 1200, Start: 0.25, Share: 0.75}},
		Contents: []reader.Entry{{Title: "Part one", Depth: 0}, {Title: "Tides", Depth: 1, File: "OEBPS/a.xhtml", ID: "t"}}}),
		`{"title":"Quiet Harbour","sha":"ab12",
		  "chapters":[{"file":"OEBPS/a.xhtml","mediaType":"application/xhtml+xml","size":1200,"start":0.25,"share":0.75}],
		  "contents":[{"title":"Part one","depth":0,"file":null,"id":null},
		              {"title":"Tides","depth":1,"file":"OEBPS/a.xhtml","id":"t"}]}`)

	check("ReaderPlaces", placesOut(reader.Places{LookupMinutes: 5,
		Place: &reader.Place{File: "OEBPS/a.xhtml", Span: "kobo.29.5", Percent: ptr(58), At: at, From: reader.SourceWeb},
		Other: &reader.Place{File: "OEBPS/b.xhtml", Share: ptr(0.5), At: at.Add(-time.Hour), From: reader.SourceKobo}}),
		`{"lookupMinutes":5,
		  "place":{"file":"OEBPS/a.xhtml","span":"kobo.29.5","share":null,"percent":58,"at":"2026-03-04T05:06:07Z","from":"web"},
		  "otherPlace":{"file":"OEBPS/b.xhtml","span":"","share":0.5,"percent":null,"at":"2026-03-04T04:06:07Z","from":"kobo"}}`)
	check("ReaderPlaces", placesOut(reader.Places{LookupMinutes: 1}), `{"lookupMinutes":1,"place":null,"otherPlace":null}`)

	rng := readertype.Range{File: "OEBPS/a.xhtml", Start: readertype.Spot{Span: "kobo.1.1", Char: 3}, End: readertype.Spot{Span: "kobo.1.2", Char: 9}}
	wantRange := `{"file":"OEBPS/a.xhtml","start":{"span":"kobo.1.1","char":3},"end":{"span":"kobo.1.2","char":9}}`
	check("ReaderRange", rangeOut(rng), wantRange)
	if back := rangeIn(rangeOut(rng)); back != rng {
		t.Errorf("a range sent in is %+v, want %+v", back, rng)
	}
	check("ReaderHighlight", readerHighlightOut(highlights.ReaderHighlight{ID: 4, Kind: "note", Source: "web", Range: &rng,
		Text: "the lamp", Note: str("why?"), ChapterTitle: str("Tides"), Position: ptr(0.4), CreatedAt: at}),
		`{"id":4,"kind":"note","source":"web","range":`+wantRange+`,"text":"the lamp","note":"why?",
		  "chapterTitle":"Tides","position":0.4,"createdAt":"2026-03-04T05:06:07Z"}`)
	check("ReaderHighlight", readerHighlightOut(highlights.ReaderHighlight{ID: 5, Kind: "highlight", Source: "kobo", CreatedAt: at}),
		`{"id":5,"kind":"highlight","source":"kobo","range":null,"text":"","note":null,
		  "chapterTitle":null,"position":null,"createdAt":"2026-03-04T05:06:07Z"}`)
}

// A search hit the reader can open carries its chapter file and match number,
// the first match (0) included; one without them leaves both out.
func TestSnippetReaderPlace(t *testing.T) {
	got, err := json.Marshal(snippetsOut([]content.Snippet{
		{Page: 2, File: "OEBPS/a.xhtml", Match: 0, Parts: []content.Part{{Text: "tide", Hit: true}}},
		{Page: 3, Parts: []content.Part{{Text: "tide"}}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"file":"OEBPS/a.xhtml","match":0,"page":2,"parts":[{"hit":true,"text":"tide"}]},{"page":3,"parts":[{"text":"tide"}]}]`
	if strings.TrimSpace(string(got)) != want {
		t.Errorf("snippets:\n got %s\nwant %s", got, want)
	}
}
