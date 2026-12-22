package kobo

// Kobo highlight safety (pass-2 review P2-B: BS-19, BS-23). The first two
// tests are the review's reproductions.

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// newCloud is Kobo's reading services: like them it answers only a signed-in
// Kobo (the tests' Kobo signs in as "Bearer device").
func newCloud(t *testing.T, h http.HandlerFunc) *fakeServer {
	t.Helper()
	return newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer device" {
			http.Error(w, "sign in", http.StatusUnauthorized)
			return
		}
		h(w, r)
	})
}

// cloudEnv: a Kobo in cloud mode against fake reading services.
func cloudEnv(t *testing.T, h http.HandlerFunc) (*env, *fakeAnnotations, *fakeServer, Device) {
	t.Helper()
	e := newEnv(t)
	hl := &fakeAnnotations{}
	e.svc.Highlights = hl
	rs := newCloud(t, h)
	if err := e.svc.putSetting(e.ctx, settingReadingServices, rs.URL+"/"); err != nil {
		t.Fatal(err)
	}
	return e, hl, rs, e.device("Libra")
}

func (e *env) copied(bookID int64) bool {
	var n int
	_ = e.st.R.QueryRowContext(e.ctx, "SELECT COUNT(*) FROM annotation_books WHERE book_id = ?", bookID).Scan(&n)
	return n > 0
}

// An answer without an annotations array ({} or null) says nothing about the book: nothing is replaced (trashed) and the book is not marked as copied (BS-19).
func TestPass2BS19EmptyObjectReplacesSet(t *testing.T) {
	for _, answer := range []string{`{}`, `{"annotations":null}`, `{"nextPageOffsetToken":null}`} {
		t.Run(answer, func(t *testing.T) {
			e, hl, _, dev := cloudEnv(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/annotations") {
					io.WriteString(w, answer)
					return
				}
				http.NotFound(w, r)
			})
			a := e.addBook(bookSpec{Title: "Alpha"})
			res, body := e.do("GET", e.base(dev)+"/api/v3/content/"+a.UUID+"/annotations", "", "Authorization", "Bearer device")
			if res.StatusCode != http.StatusOK || string(body) != answer {
				t.Errorf("the Kobo did not get the answer as it was: %d %s", res.StatusCode, body)
			}
			if calls := hl.list(); len(calls) != 0 {
				t.Errorf("answer %s was used: %q", answer, calls)
			}
			if e.copied(a.ID) {
				t.Error("book marked as copied")
			}
		})
	}
}

// An empty list is a real answer: the book has no highlights in the cloud.
func TestEmptyAnnotationListReplaces(t *testing.T) {
	e, hl, _, dev := cloudEnv(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"annotations":[],"nextPageOffsetToken":null}`)
	})
	a := e.addBook(bookSpec{Title: "Alpha"})
	e.do("GET", e.base(dev)+"/api/v3/content/"+a.UUID+"/annotations", "", "Authorization", "Bearer device")
	sameCalls(t, "empty list", hl.list(), fmt.Sprintf("replace device=%d book=%d n=0", dev.ID, a.ID))
	if !e.copied(a.ID) {
		t.Error("book not marked as copied")
	}
}

// The background copy follows every page and replaces the book's set only with all of them together (BS-23).
func TestPass2BS23BackfillStopsAfterPageOne(t *testing.T) {
	var mu sync.Mutex
	var tokens []string
	e, hl, rs, dev := cloudEnv(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/content/checkforchanges":
			io.WriteString(w, `[]`)
		case r.Method == http.MethodGet && r.URL.Query().Get("pageOffsetToken") == "":
			w.Header().Set("ETag", `"p1"`)
			io.WriteString(w, `{"annotations":[{"id":"a1"}],"nextPageOffsetToken":"page 2"}`)
		case r.Method == http.MethodGet:
			mu.Lock()
			tokens = append(tokens, r.URL.Query().Get("pageOffsetToken"))
			mu.Unlock()
			io.WriteString(w, `{"annotations":[{"id":"a2"},{"id":"a3"}],"nextPageOffsetToken":null}`)
		default:
			http.NotFound(w, r)
		}
	})
	c := e.addBook(bookSpec{Title: "Gamma"})
	check := `[{"ContentId":"` + c.UUID + `","etag":"e"}]`
	e.do("POST", e.base(dev)+"/api/v3/content/checkforchanges", check, "Authorization", "Bearer device", "Content-Type", "application/json")
	for deadline := time.Now().Add(5 * time.Second); !e.copied(c.ID) && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond) // polling the background copy, with a deadline
	}
	if !e.copied(c.ID) {
		t.Fatal("book never marked as copied")
	}
	if gets := rs.count("GET", "/api/v3/content/"+c.UUID+"/annotations"); gets != 2 {
		t.Errorf("%d GETs, want both pages", gets)
	}
	mu.Lock()
	if len(tokens) != 1 || tokens[0] != "page 2" {
		t.Errorf("page tokens sent %q", tokens)
	}
	mu.Unlock()
	sameCalls(t, "backfill", hl.list(), fmt.Sprintf("replace device=%d book=%d n=3", dev.ID, c.ID))
	var etag string
	_ = e.st.R.QueryRowContext(e.ctx, "SELECT kobo_etag FROM annotation_books WHERE book_id = ?", c.ID).Scan(&etag)
	if etag != `"p1"` {
		t.Errorf("etag %q, want the first page's", etag)
	}
}

// A page that fails, or an answer without a list, leaves the book as it was and not marked, so a later sync tries again.
func TestBackfillFailedPageKeepsBook(t *testing.T) {
	for name, second := range map[string]func(http.ResponseWriter){
		"error":   func(w http.ResponseWriter) { http.Error(w, "busy", http.StatusServiceUnavailable) },
		"no list": func(w http.ResponseWriter) { io.WriteString(w, `{}`) },
	} {
		t.Run(name, func(t *testing.T) {
			e, hl, rs, dev := cloudEnv(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v3/content/checkforchanges":
					io.WriteString(w, `[]`)
				case r.URL.Query().Get("pageOffsetToken") == "":
					io.WriteString(w, `{"annotations":[{"id":"a1"}],"nextPageOffsetToken":"p2"}`)
				default:
					second(w)
				}
			})
			c := e.addBook(bookSpec{Title: "Gamma"})
			check := `[{"ContentId":"` + c.UUID + `","etag":"e"}]`
			e.do("POST", e.base(dev)+"/api/v3/content/checkforchanges", check, "Authorization", "Bearer device", "Content-Type", "application/json")
			for deadline := time.Now().Add(5 * time.Second); rs.count("GET", "/api/v3/content/"+c.UUID+"/annotations") < 2 && time.Now().Before(deadline); {
				time.Sleep(10 * time.Millisecond) // polling the background copy, with a deadline
			}
			time.Sleep(100 * time.Millisecond) // the copy finishes after its last request
			if calls := hl.list(); len(calls) != 0 {
				t.Errorf("highlights changed: %q", calls)
			}
			if e.copied(c.ID) {
				t.Error("book marked as copied")
			}
		})
	}
}

// When the Kobo itself pages through a book, the first page only adds and the book counts as copied only after the last page.
func TestKoboPagingMarksAfterLastPage(t *testing.T) {
	e, hl, _, dev := cloudEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pageOffsetToken") == "" {
			io.WriteString(w, `{"annotations":[{"id":"a1"}],"nextPageOffsetToken":"p2"}`)
			return
		}
		io.WriteString(w, `{"annotations":[{"id":"a2"}],"nextPageOffsetToken":""}`)
	})
	a := e.addBook(bookSpec{Title: "Alpha"})
	url := e.base(dev) + "/api/v3/content/" + a.UUID + "/annotations"
	e.do("GET", url, "", "Authorization", "Bearer device")
	if e.copied(a.ID) {
		t.Fatal("marked as copied after page 1 of 2")
	}
	e.do("GET", url+"?pageOffsetToken=p2", "", "Authorization", "Bearer device")
	if !e.copied(a.ID) {
		t.Fatal("not marked as copied after the last page")
	}
	sameCalls(t, "pages", hl.list(), fmt.Sprintf("part device=%d book=%d n=1", dev.ID, a.ID), fmt.Sprintf("part device=%d book=%d n=1", dev.ID, a.ID))
}

func TestParseAnnotationPage(t *testing.T) {
	for in, want := range map[string]string{
		`{"annotations":[{"id":"x"}],"nextPageOffsetToken":"t"}`: "1 t <nil>",
		`{"annotations":[]}`: "0  <nil>",
		`{}`:                 "0  " + errNoAnnotationList.Error(),
		`null`:               "0  " + errNoAnnotationList.Error(),
		`{"annotations":null,"nextPageOffsetToken":"t"}`: "0  " + errNoAnnotationList.Error(),
	} {
		p, err := parseAnnotationPage([]byte(in))
		got := fmt.Sprintf("%d %s %v", len(p.annotations), p.next, err)
		if got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
	if _, err := parseAnnotationPage([]byte(`[`)); err == nil {
		t.Error("broken JSON accepted")
	}
}
