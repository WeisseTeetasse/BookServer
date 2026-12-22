package kobo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/highlights"
)

// fakeAnnotations records what the Kobo protocol hands the highlights service.
type fakeAnnotations struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeAnnotations) add(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fakeAnnotations) list() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeAnnotations) reset() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

func (f *fakeAnnotations) Expect(context.Context, int64, string, []json.RawMessage, []string) error {
	return nil
}

func (f *fakeAnnotations) Arrived(context.Context, string) error { return nil }

func (f *fakeAnnotations) PartFromKobo(_ context.Context, deviceID, bookID int64, raws []json.RawMessage) (int, error) {
	f.add(fmt.Sprintf("part device=%d book=%d n=%d", deviceID, bookID, len(raws)))
	return len(raws), nil
}

func (f *fakeAnnotations) FromKobo(_ context.Context, deviceID, bookID int64, raws []json.RawMessage) (int, error) {
	f.add(fmt.Sprintf("from device=%d book=%d n=%d", deviceID, bookID, len(raws)))
	return len(raws), nil
}

func (f *fakeAnnotations) ReplaceFromKobo(_ context.Context, deviceID, bookID int64, raws []json.RawMessage) (int, error) {
	f.add(fmt.Sprintf("replace device=%d book=%d n=%d", deviceID, bookID, len(raws)))
	return len(raws), nil
}

func (f *fakeAnnotations) MergeFromKobo(_ context.Context, deviceID, bookID int64, raws []json.RawMessage) (int, error) {
	f.add(fmt.Sprintf("merge device=%d book=%d n=%d", deviceID, bookID, len(raws)))
	return len(raws), nil
}

func (f *fakeAnnotations) DeletedOnKobo(_ context.Context, bookID int64, ids []string) (int, error) {
	f.add(fmt.Sprintf("deleted book=%d ids=%s", bookID, strings.Join(ids, ",")))
	return len(ids), nil
}

func (f *fakeAnnotations) WaitingForKobo(context.Context) ([]int64, error) { return nil, nil }

func (f *fakeAnnotations) ToKobo(context.Context, int64) ([]highlights.KoboChange, error) {
	return nil, nil
}

func (f *fakeAnnotations) InCloud(context.Context, highlights.KoboChange) error { return nil }

func (f *fakeAnnotations) Refused(context.Context, highlights.KoboChange, string) error { return nil }

func (f *fakeAnnotations) OnKobo(context.Context, int64, []string) error { return nil }

func (f *fakeAnnotations) RetryToKobo(context.Context) error { return nil }

func sameCalls(t *testing.T, label string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s:\n got  %q\n want %q", label, got, want)
	}
}

// Without the store proxy, or from a Kobo without a Kobo account: uploads
// are kept, checkforchanges says nothing changed and downloads answer 401,
// and nothing goes to Kobo's reading services (architecture.md Highlights).
func TestHighlightsLocalMode(t *testing.T) {
	e := newEnv(t)
	hl := &fakeAnnotations{}
	e.svc.Highlights = hl
	rs := newFake(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `[]`) })
	if err := e.svc.putSetting(e.ctx, settingReadingServices, rs.URL); err != nil {
		t.Fatal(err)
	}
	a := e.addBook(bookSpec{Title: "Alpha"})
	dev := e.device("Libra")
	content := e.base(dev) + "/api/v3/content/"

	for _, mode := range []struct {
		name  string
		proxy bool
		hdr   []string
	}{
		{"store proxy off", false, []string{"Authorization", "Bearer device"}},
		{"no Kobo account", true, nil},
	} {
		e.settings(mode.proxy, true)
		hl.reset()
		res, body := e.do("PATCH", content+a.UUID+"/annotations",
			`{"updatedAnnotations":[{"id":"h1"},{"id":"h2"}],"deletedAnnotationIds":["h0"]}`, mode.hdr...)
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("%s: upload %d %s", mode.name, res.StatusCode, body)
		}
		sameCalls(t, mode.name+": upload", hl.list(),
			fmt.Sprintf("from device=%d book=%d n=2", dev.ID, a.ID), fmt.Sprintf("deleted book=%d ids=h0", a.ID))

		res, body = e.do("POST", content+"checkforchanges", `[{"ContentId":"`+a.UUID+`","etag":"x"}]`, mode.hdr...)
		var changed []any
		if res.StatusCode != 200 || json.Unmarshal(body, &changed) != nil || changed == nil || len(changed) != 0 {
			t.Fatalf("%s: checkforchanges %d %s", mode.name, res.StatusCode, body)
		}
		if res, _ = e.do("GET", content+a.UUID+"/annotations", "", mode.hdr...); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: download %d", mode.name, res.StatusCode)
		}
		if res, _ = e.do("PATCH", content+a.UUID+"/annotations", "{broken", mode.hdr...); res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: broken upload %d", mode.name, res.StatusCode)
		}
		hl.reset()
		if res, _ = e.do("PATCH", content+uuid.NewString()+"/annotations", `{"updatedAnnotations":[{"id":"s1"}]}`, mode.hdr...); res.StatusCode != http.StatusNoContent {
			t.Fatalf("%s: store book upload %d", mode.name, res.StatusCode)
		}
		sameCalls(t, mode.name+": store book", hl.list())
		if res, _ = e.do("GET", content+a.UUID+"/other", "", mode.hdr...); res.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: other path %d", mode.name, res.StatusCode)
		}
	}
	if c := rs.calls(); len(c) != 0 {
		t.Fatalf("local mode reached Kobo's reading services: %+v", c)
	}

	// Without a highlights service the upload is still accepted.
	e.svc.Highlights = nil
	if res, _ := e.do("PATCH", content+a.UUID+"/annotations", `{"updatedAnnotations":[]}`); res.StatusCode != http.StatusNoContent {
		t.Fatalf("no highlights service: %d", res.StatusCode)
	}
}

// With the store proxy on and a signed-in Kobo every call goes on to Kobo's
// reading services and the server keeps a copy: uploads, full downloads
// (complete answers replace the book's set, pages only add) and a one-time
// copy of books never fetched (architecture.md Highlights, annotations.go doc).
func TestHighlightsCloudMode(t *testing.T) {
	e := newEnv(t)
	hl := &fakeAnnotations{}
	e.svc.Highlights = hl
	a := e.addBook(bookSpec{Title: "Alpha"})
	b := e.addBook(bookSpec{Title: "Beta"})
	c := e.addBook(bookSpec{Title: "Gamma"})
	rs := newCloud(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/content/checkforchanges":
			io.WriteString(w, `[]`)
		case r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, b.UUID):
			w.Header().Set("ETag", `"b1"`)
			io.WriteString(w, `{"annotations":[{"id":"p1"}],"nextPageOffsetToken":"more"}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/annotations"):
			w.Header().Set("ETag", `"v1"`)
			io.WriteString(w, `{"annotations":[{"id":"c1"},{"id":"c2"}],"nextPageOffsetToken":null}`)
		default:
			http.NotFound(w, r)
		}
	})
	if err := e.svc.putSetting(e.ctx, settingReadingServices, rs.URL+"/"); err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")
	content := e.base(dev) + "/api/v3/content/"
	auth := []string{"Authorization", "Bearer device", "Content-Type", "application/json"}
	etag := func(id int64) string {
		var v string
		_ = e.st.R.QueryRowContext(e.ctx, "SELECT COALESCE(kobo_etag, '') FROM annotation_books WHERE book_id = ?", id).Scan(&v)
		return v
	}

	// Upload: kept and passed on unchanged.
	patch := `{"updatedAnnotations":[{"id":"u1"}],"deletedAnnotationIds":[]}`
	res, _ := e.do("PATCH", content+a.UUID+"/annotations", patch, auth...)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("upload: %d", res.StatusCode)
	}
	if got := rs.last(); got.Method != "PATCH" || got.Path != "/api/v3/content/"+a.UUID+"/annotations" || got.Body != patch ||
		got.Header.Get("Authorization") != "Bearer device" {
		t.Fatalf("reading services got %+v", got)
	}
	sameCalls(t, "upload", hl.list(), fmt.Sprintf("from device=%d book=%d n=1", dev.ID, a.ID), fmt.Sprintf("deleted book=%d ids=", a.ID))

	// A complete download replaces the book's set here; the Kobo gets the answer as it was.
	hl.reset()
	res, body := e.do("GET", content+a.UUID+"/annotations", "", auth...)
	if res.StatusCode != 200 || !strings.Contains(string(body), `"c2"`) {
		t.Fatalf("download: %d %s", res.StatusCode, body)
	}
	sameCalls(t, "complete download", hl.list(), fmt.Sprintf("replace device=%d book=%d n=2", dev.ID, a.ID))
	if etag(a.ID) != `"v1"` {
		t.Fatalf("etag kept: %q", etag(a.ID))
	}
	// A later page of an unknown list only merges, and an answer with more
	// pages to come only adds.
	hl.reset()
	e.do("GET", content+a.UUID+"/annotations?pageOffsetToken=abc", "", auth...)
	e.do("GET", content+b.UUID+"/annotations", "", auth...)
	sameCalls(t, "pages", hl.list(), fmt.Sprintf("merge device=%d book=%d n=2", dev.ID, a.ID), fmt.Sprintf("part device=%d book=%d n=1", dev.ID, b.ID))
	if got := rs.last(); got.Query != "" || got.Path != "/api/v3/content/"+b.UUID+"/annotations" {
		t.Fatalf("reading services got %+v", got)
	}

	// checkforchanges goes on; a book never copied is fetched once, in the background.
	hl.reset()
	check := `[{"ContentId":"` + c.UUID + `","etag":"e"},{"ContentId":"` + a.UUID + `","etag":"e"}]`
	res, body = e.do("POST", content+"checkforchanges", check, auth...)
	if res.StatusCode != 200 || strings.TrimSpace(string(body)) != "[]" || rs.count("POST", "/api/v3/content/checkforchanges") != 1 {
		t.Fatalf("checkforchanges: %d %s", res.StatusCode, body)
	}
	for deadline := time.Now().Add(10 * time.Second); etag(c.ID) == "" && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond) // polling the background copy, with a deadline
	}
	if etag(c.ID) != `"v1"` {
		t.Fatalf("existing highlights of a new book not copied: %q", etag(c.ID))
	}
	sameCalls(t, "backfill", hl.list(), fmt.Sprintf("replace device=%d book=%d n=2", dev.ID, c.ID))
	if n := rs.count("GET", "/api/v3/content/"+a.UUID+"/annotations"); n != 2 {
		t.Fatalf("a book already copied was fetched again (%d GETs)", n)
	}

	// Other calls go on as they are; unreachable reading services give 502.
	e.do("GET", content+a.UUID+"/other", "", auth...)
	if got := rs.last(); got.Method != "GET" || got.Path != "/api/v3/content/"+a.UUID+"/other" {
		t.Fatalf("other call: %+v", got)
	}
	if err := e.svc.putSetting(e.ctx, settingReadingServices, deadURL(t)); err != nil {
		t.Fatal(err)
	}
	if res, _ = e.do("GET", content+a.UUID+"/annotations", "", auth...); res.StatusCode != http.StatusBadGateway {
		t.Fatalf("reading services down: %d", res.StatusCode)
	}
}

// A Kobo calling reading services at the server root is known by its
// x-kobo-deviceid (remembered from its calls with the sync link), or is the
// only Kobo there is (annotations.go RootHandler doc).
func TestRootHandlerFindsDevice(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	hl := &fakeAnnotations{}
	e.svc.Highlights = hl
	a := e.addBook(bookSpec{Title: "Alpha"})
	root := e.srv.URL + "/api/v3/content/"
	patch := func(label string, wantDevice int64, hdr ...string) {
		t.Helper()
		hl.reset()
		if res, _ := e.do("PATCH", root+a.UUID+"/annotations", `{"updatedAnnotations":[{"id":"x"}]}`, hdr...); res.StatusCode != http.StatusNoContent {
			t.Fatalf("%s: %d", label, res.StatusCode)
		}
		sameCalls(t, label, hl.list(), fmt.Sprintf("from device=%d book=%d n=1", wantDevice, a.ID), fmt.Sprintf("deleted book=%d ids=", a.ID))
	}

	d1 := e.device("One")
	patch("the only Kobo", d1.ID)
	d2 := e.device("Two")
	e.do("GET", e.base(d2)+"/v1/library/sync", "", "x-kobo-deviceid", "kobo-two")
	if got := e.reload(d2); got.KoboDeviceID != "kobo-two" {
		t.Fatalf("Kobo id not remembered: %+v", got)
	}
	patch("known by its id", d2.ID, "x-kobo-deviceid", "kobo-two")
	patch("unknown of two", 0, "x-kobo-deviceid", "kobo-three")

	res, body := e.do("POST", root+"checkforchanges", `["`+a.UUID+`"]`)
	if res.StatusCode != 200 || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("root checkforchanges: %d %s", res.StatusCode, body)
	}
	if res, _ = e.do("GET", root+a.UUID+"/annotations", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("root download: %d", res.StatusCode)
	}
}

// checkforchanges lists books as objects or as plain ids (annotations.go contentIDs doc).
func TestContentIDs(t *testing.T) {
	for in, want := range map[string][]string{
		`[{"ContentId":"a","etag":"x"},{"ContentId":"b"}]`: {"a", "b"},
		`["a","b"]`: {"a", "b"},
		`[]`:        nil,
		`garbage`:   nil,
	} {
		if got := contentIDs([]byte(in)); !slices.Equal(got, want) {
			t.Errorf("contentIDs(%s) = %q, want %q", in, got, want)
		}
	}
}
