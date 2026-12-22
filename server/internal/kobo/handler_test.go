package kobo

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// An unknown or deleted sync link is refused and never reaches the Kobo
// store (architecture.md: one token per device; brief: unknown token refused).
func TestUnknownTokenRefused(t *testing.T) {
	e := newEnv(t)
	dev := e.device("Libra")
	for _, p := range []string{"nope/v1/initialization", "nope/v1/library/sync", "", "nope"} {
		if res, _ := e.do("GET", e.srv.URL+Prefix+p, ""); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%q: %d", p, res.StatusCode)
		}
	}
	if err := e.svc.DeleteDevice(e.ctx, dev.ID); err != nil {
		t.Fatal(err)
	}
	if res, _ := e.do("GET", e.base(dev)+"/v1/library/sync", ""); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("deleted device: %d", res.StatusCode)
	}
	if c := e.kstore.calls(); len(c) != 0 {
		t.Fatalf("refused calls reached the store: %+v", c)
	}
}

func initResources(t *testing.T, e *env, dev Device, hdr ...string) (*http.Response, map[string]any) {
	t.Helper()
	res, body := e.do("GET", e.base(dev)+"/v1/initialization", "", hdr...)
	var doc struct{ Resources map[string]any }
	if res.StatusCode != 200 || json.Unmarshal(body, &doc) != nil || doc.Resources == nil {
		t.Fatalf("initialization: %d %s", res.StatusCode, body)
	}
	return res, doc.Resources
}

// Start-up: the store's addresses go through the sync link, library sync,
// covers and (with highlights on) reading services are the server's; the
// store's last answer is used when it is down, and without any store the
// Kobo still gets a working answer (kobo.go package doc, architecture.md Highlights).
func TestInitialization(t *testing.T) {
	const rsURL = "https://reading.example"
	storeInit := func(e *env) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"Resources":{"user_profile":%q,"library_sync":%q,"help":"https://help.example/kobo","reading_services_host":%q,"image_host":"https://images.example"}}`,
				e.kstore.URL+"/v1/user/profile", e.kstore.URL+"/v1/library/sync", rsURL)
		}
	}
	ours := func(t *testing.T, base string, res map[string]any) {
		t.Helper()
		for k, want := range map[string]string{
			"library_sync":               base + "/v1/library/sync",
			"image_host":                 base,
			"image_url_template":         base + "/{ImageId}/{width}/{height}/false/image.jpg",
			"image_url_quality_template": base + "/{ImageId}/{width}/{height}/{Quality}/{IsGreyscale}/image.jpg",
		} {
			if res[k] != want {
				t.Errorf("%s = %v, want %s", k, res[k], want)
			}
		}
	}

	t.Run("store proxy on", func(t *testing.T) {
		e := newEnv(t)
		e.kstore.setHandler(storeInit(e))
		dev := e.device("Libra")
		base := e.base(dev)
		res, rs := initResources(t, e, dev, "Authorization", "Bearer device")
		ours(t, base, rs)
		if rs["user_profile"] != base+"/v1/user/profile" || rs["help"] != "https://help.example/kobo" || rs["reading_services_host"] != base {
			t.Fatalf("resources: %v", rs)
		}
		if res.Header.Get("x-kobo-apitoken") == "" {
			t.Error("no x-kobo-apitoken")
		}
		// Kobo's own reading services are kept for cloud mode.
		if got := e.svc.readingServicesURL(e.ctx); got != rsURL {
			t.Fatalf("reading services = %q", got)
		}
	})

	t.Run("highlights off", func(t *testing.T) {
		e := newEnv(t)
		e.settings(true, false)
		e.kstore.setHandler(storeInit(e))
		dev := e.device("Libra")
		_, rs := initResources(t, e, dev)
		ours(t, e.base(dev), rs)
		if rs["reading_services_host"] != rsURL {
			t.Fatalf("highlights off, reading services = %v", rs["reading_services_host"])
		}
	})

	t.Run("store down: last answer", func(t *testing.T) {
		e := newEnv(t)
		e.kstore.setHandler(storeInit(e))
		dev := e.device("Libra")
		initResources(t, e, dev)
		e.kstore.setHandler(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusServiceUnavailable) })
		_, rs := initResources(t, e, dev)
		ours(t, e.base(dev), rs)
		if rs["user_profile"] != e.base(dev)+"/v1/user/profile" || rs["help"] != "https://help.example/kobo" {
			t.Fatalf("saved answer not used: %v", rs)
		}
		e.svc.StoreURL = deadURL(t)
		if _, rs = initResources(t, e, dev); rs["help"] != "https://help.example/kobo" {
			t.Fatalf("unreachable store, saved answer not used: %v", rs)
		}
	})

	t.Run("no store at all, proxy off", func(t *testing.T) {
		e := newEnv(t)
		e.settings(false, true)
		e.svc.StoreURL = deadURL(t)
		dev := e.device("Libra")
		_, rs := initResources(t, e, dev)
		ours(t, e.base(dev), rs)
		if rs["reading_services_host"] != e.base(dev) {
			t.Fatalf("reading services: %v", rs)
		}
	})
}

// The store proxy: calls the server does not answer go to the Kobo store
// with their headers (hop-by-hop ones dropped), the answer comes back, store
// redirects stay with the server; with the proxy off they get an empty
// success and the store hears nothing (kobo.go package doc).
func TestStoreProxy(t *testing.T) {
	e := newEnv(t)
	dev := e.device("Libra")
	base := e.base(dev)
	e.kstore.setHandler(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/user/profile":
			w.Header().Set("X-Store", "yes")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTeapot)
			io.WriteString(w, `{"profile":"store"}`)
		case "/v1/user/move":
			http.Redirect(w, r, e.kstore.URL+"/v1/user/moved", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})

	res, body := e.do("GET", base+"/v1/user/profile?lang=en", "", "Authorization", "Bearer device",
		"X-Kobo-Custom", "1", "X-Forwarded-For", "192.0.2.7", "Proxy-Authorization", "secret")
	if res.StatusCode != http.StatusTeapot || string(body) != `{"profile":"store"}` || res.Header.Get("X-Store") != "yes" {
		t.Fatalf("relayed answer: %d %s %v", res.StatusCode, body, res.Header)
	}
	got := e.kstore.last()
	if got.Method != "GET" || got.Path != "/v1/user/profile" || got.Query != "lang=en" ||
		got.Header.Get("Authorization") != "Bearer device" || got.Header.Get("X-Kobo-Custom") != "1" {
		t.Fatalf("store got %+v", got)
	}
	if got.Header.Get("X-Forwarded-For") != "" || got.Header.Get("Proxy-Authorization") != "" {
		t.Fatalf("hop-by-hop headers passed on: %v", got.Header)
	}

	// A body goes on too.
	e.do("POST", base+"/v1/analytics/event", `{"Events":[1]}`, "Content-Type", "application/json")
	if got := e.kstore.last(); got.Method != "POST" || got.Body != `{"Events":[1]}` {
		t.Fatalf("store got %+v", got)
	}

	res, _ = e.do("GET", base+"/v1/user/move", "")
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != base+"/v1/user/moved" {
		t.Fatalf("redirect: %d %q", res.StatusCode, res.Header.Get("Location"))
	}

	e.svc.StoreURL = deadURL(t)
	if res, _ = e.do("GET", base+"/v1/user/profile", ""); res.StatusCode != http.StatusBadGateway {
		t.Fatalf("store unreachable: %d", res.StatusCode)
	}
	e.svc.StoreURL = e.kstore.URL

	e.settings(false, true)
	n := len(e.kstore.calls())
	res, body = e.do("GET", base+"/v1/user/profile", "", "Authorization", "Bearer device")
	if res.StatusCode != 200 || strings.TrimSpace(string(body)) != "{}" {
		t.Fatalf("proxy off: %d %s", res.StatusCode, body)
	}
	// The book metadata of a book that is not the server's: also empty.
	if res, body = e.do("GET", base+"/v1/library/"+uuid.NewString()+"/metadata", ""); res.StatusCode != 200 || strings.TrimSpace(string(body)) != "{}" {
		t.Fatalf("proxy off, store book metadata: %d %s", res.StatusCode, body)
	}
	if len(e.kstore.calls()) != n {
		t.Fatalf("proxy off, yet the store was asked: %+v", e.kstore.calls()[n:])
	}
}

// Library sync with the store proxy: the store's entries come after the
// server's, its "continue" and its own token are kept (the store never sees
// the server's token), an expired store sign-in is passed to the Kobo with
// nothing recorded as sent, and a store that is down still lets the
// server's books through (kobo.go package doc, architecture.md "Kobo protocol").
func TestSyncWithStore(t *testing.T) {
	e := newEnv(t)
	e.addBook(bookSpec{Title: "Alpha"})
	dev := e.device("Libra")
	e.kstore.setHandler(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/library/sync" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") == "Bearer expired" {
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		switch r.Header.Get("X-Kobo-SyncToken") {
		case "":
			w.Header().Set("X-Kobo-SyncToken", "store-1")
			w.Header().Set("X-Kobo-Sync", "continue")
			io.WriteString(w, `[{"NewEntitlement":{"BookEntitlement":{"Id":"store-book-1"}}}]`)
		case "store-1":
			w.Header().Set("X-Kobo-SyncToken", "store-2")
			io.WriteString(w, `[{"NewEntitlement":{"BookEntitlement":{"Id":"store-book-2"}}}]`)
		default:
			w.Header().Set("X-Kobo-SyncToken", "store-2")
			io.WriteString(w, `[]`)
		}
	})

	res, _ := e.do("GET", e.base(dev)+"/v1/library/sync", "", "Authorization", "Bearer expired")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired sign-in: %d", res.StatusCode)
	}
	if d := e.reload(dev); d.BookCount != 0 {
		t.Fatalf("books recorded as sent on a failed sync: %d", d.BookCount)
	}

	auth := []string{"Authorization", "Bearer fine"}
	entries, tok, more := e.sync(dev, "", auth...)
	expect(t, "round 1", entries, "new Alpha", "store store-book-1")
	if get(entries[len(entries)-1], "NewEntitlement", "BookEntitlement", "Id") != "store-book-1" || !more {
		t.Fatalf("store entries last and continue: more=%v %v", more, what(entries))
	}
	entries, tok, more = e.sync(dev, tok, auth...)
	expect(t, "round 2", entries, "store store-book-2")
	if more {
		t.Fatal("continue after the store finished")
	}
	entries, _, _ = e.sync(dev, tok, auth...)
	expect(t, "round 3", entries)

	var tokens []string
	for _, c := range e.kstore.calls() {
		if c.Path == "/v1/library/sync" && c.Header.Get("Authorization") == "Bearer fine" {
			tokens = append(tokens, c.Header.Get("X-Kobo-SyncToken"))
		}
	}
	if strings.Join(tokens, ",") != ",store-1,store-2" {
		t.Fatalf("tokens the store got: %q", tokens)
	}

	e.addBook(bookSpec{Title: "Beta"})
	e.svc.StoreURL = deadURL(t)
	entries, _, _ = e.sync(dev, tok, auth...)
	expect(t, "store down", entries, "new Beta")
}

// Sign-in: passed to the store with the proxy on; answered by the server
// itself when the store fails or the proxy is off (kobo.go package doc).
func TestAuth(t *testing.T) {
	e := newEnv(t)
	dev := e.device("Libra")
	url := e.base(dev) + "/v1/auth/device"
	body := `{"UserKey":"user-1","DeviceId":"dev-1"}`
	e.kstore.setHandler(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"AccessToken":"from-store","TokenType":"Bearer"}`)
	})
	res, data := e.do("POST", url, body)
	if res.StatusCode != 200 || !strings.Contains(string(data), "from-store") || e.kstore.last().Body != body {
		t.Fatalf("proxied sign-in: %d %s", res.StatusCode, data)
	}

	own := func(label string) string {
		t.Helper()
		res, data := e.do("POST", url, body)
		var out map[string]any
		if res.StatusCode != 200 || json.Unmarshal(data, &out) != nil || out["UserKey"] != "user-1" || out["TokenType"] != "Bearer" ||
			out["AccessToken"] == "" || out["AccessToken"] == "from-store" || out["RefreshToken"] == "" {
			t.Fatalf("%s: %d %s", label, res.StatusCode, data)
		}
		return fmt.Sprint(out["AccessToken"])
	}
	e.kstore.setHandler(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", 500) })
	own("store failing")
	e.settings(false, true)
	n := len(e.kstore.calls())
	if own("proxy off") == own("proxy off again") {
		t.Fatal("two sign-ins got the same token")
	}
	if len(e.kstore.calls()) != n {
		t.Fatal("proxy off, yet the store was asked")
	}
}

// Downloads serve the book's own files; covers come as the thumbnail for
// small sizes and the original otherwise; a book without a cover has none,
// and covers of store books come from Kobo's image server when the proxy is
// on (architecture.md data folder, kobo.go package doc).
func TestDownloadsAndCovers(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	f := e.addBook(bookSpec{Title: "Failed", Kepub: "failed"})
	dev := e.device("Libra")
	base := e.base(dev)

	for _, c := range []struct {
		path string
		want []byte
	}{
		{"/download/" + a.UUID + "/kepub", a.KEPUB},
		{"/download/" + a.UUID + "/epub", a.EPUB},
		{"/download/" + f.UUID + "/epub", f.EPUB},
		{"/" + a.UUID + "/355/530/false/image.jpg", a.ThumbJPG},
		{"/" + a.UUID + "/355/530/85/false/image.jpg", a.ThumbJPG},
		{"/" + a.UUID + "/1072/1448/false/image.jpg", a.FullJPEG},
	} {
		res, body := e.do("GET", base+c.path, "")
		if res.StatusCode != 200 || !bytes.Equal(body, c.want) {
			t.Errorf("%s: %d, %d bytes (want %d)", c.path, res.StatusCode, len(body), len(c.want))
		}
		ct := res.Header.Get("Content-Type")
		if strings.Contains(c.path, "download") && ct != "application/epub+zip" || strings.HasSuffix(c.path, ".jpg") && ct != "image/jpeg" {
			t.Errorf("%s: content type %q", c.path, ct)
		}
	}
	unknown := uuid.NewString()
	for _, p := range []string{
		"/download/" + f.UUID + "/kepub", "/download/" + unknown + "/kepub",
		"/" + f.UUID + "/355/530/false/image.jpg", "/" + unknown + "/355/530/false/image.jpg",
	} {
		if res, _ := e.do("GET", base+p, ""); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}

	// The metadata of one book.
	res, body := e.do("GET", base+"/v1/library/"+a.UUID+"/metadata", "")
	var md []map[string]any
	if res.StatusCode != 200 || json.Unmarshal(body, &md) != nil || len(md) != 1 || md[0]["Title"] != "Alpha" || md[0]["EntitlementId"] != a.UUID {
		t.Fatalf("metadata: %d %s", res.StatusCode, body)
	}

	e.settings(true, true)
	res, _ = e.do("GET", base+"/"+unknown+"/355/530/false/image.jpg", "")
	if res.StatusCode != http.StatusTemporaryRedirect || res.Header.Get("Location") != "https://cdn.kobo.com/book-images/"+unknown+"/355/530/false/image.jpg" {
		t.Fatalf("store book cover: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ = e.do("GET", base+"/"+f.UUID+"/355/530/false/image.jpg", ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("own book without cover, proxy on: %d", res.StatusCode)
	}
}

// Reading state from the Kobo updates the library (Finished -> read,
// Reading -> reading with its progress, unread -> want) and goes on
// (ReadingChanged); an older report is ignored, a repeat changes nothing,
// and the Kobo gets its exact position back (architecture.md "Reading state rules").
func TestReadingStateFromKobo(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	other := e.addBook(bookSpec{Title: "Other"})
	dev := e.device("Libra")
	e.sync(dev, "")
	spent, last := 0, ""
	put := func(status string, pct float64, lm string) map[string]any {
		t.Helper()
		if lm != last {
			spent, last = spent+12, lm // the Kobo's running total
		}
		return putState(t, e, dev, a.UUID, `{"ReadingStates":[{"EntitlementId":"`+a.UUID+`","LastModified":"`+lm+`",
			"StatusInfo":{"Status":"`+status+`","LastModified":"`+lm+`","TimesStartedReading":1},
			"Statistics":{"SpentReadingMinutes":`+fmt.Sprint(spent)+`,"RemainingTimeMinutes":200,"LastModified":"`+lm+`"},
			"CurrentBookmark":{"ProgressPercent":`+fmt.Sprint(pct)+`,"LastModified":"`+lm+`",
				"Location":{"Value":"kobo.3.`+fmt.Sprint(pct)+`","Type":"KoboSpan","Source":"ch2.xhtml"}}}]}`)
	}
	check := func(label, status string, progress float64, pushes int) {
		t.Helper()
		st, p := e.libraryReading(a.ID)
		if st != status || (progress >= 0 && (!p.Valid || p.Float64 != progress)) {
			t.Fatalf("%s: library %q %v, want %q %v", label, st, p, status, progress)
		}
		if calls := e.readingCalls(); len(calls) != pushes {
			t.Fatalf("%s: ReadingChanged %v, want %d calls", label, calls, pushes)
		}
	}

	out := put("Reading", 42, "2026-12-15T10:00:00Z")
	results, _ := out["UpdateResults"].([]any)
	if len(results) != 1 || get(results[0], "EntitlementId") != a.UUID || get(results[0], "StatusInfoResult", "Result") != "Success" {
		t.Fatalf("update results: %v", out)
	}
	check("reading", "reading", 0.42, 1)
	if calls := e.readingCalls(); len(calls[0]) != 1 || calls[0][0] != a.ID {
		t.Fatalf("ReadingChanged ids: %v", calls)
	}
	if lib := e.libraryCalls(); len(lib) != 1 || lib[0] != fmt.Sprint("updated ", []int64{a.ID}) {
		t.Fatalf("library events: %v", lib)
	}

	put("Reading", 60, "2026-12-15T11:00:00Z")
	check("more progress", "reading", 0.6, 2)
	put("Reading", 60, "2026-12-15T11:00:00Z")
	check("same again", "reading", 0.6, 2)
	put("ReadyToRead", 0, "2026-12-14T10:00:00Z")
	check("older report", "reading", 0.6, 2)
	put("Finished", 100, "2026-12-15T12:00:00Z")
	check("finished", "read", -1, 3)
	put("ReadyToRead", 0, "2026-12-15T13:00:00Z")
	check("marked unread", "want", -1, 4)
	put("Reading", 30, "2026-12-15T14:00:00Z")
	check("reading again", "reading", 0.3, 5)

	res, body := e.do("GET", e.base(dev)+"/v1/library/"+a.UUID+"/state", "")
	var states []map[string]any
	if res.StatusCode != 200 || json.Unmarshal(body, &states) != nil || len(states) != 1 {
		t.Fatalf("get state: %d %s", res.StatusCode, body)
	}
	s := states[0]
	if s["EntitlementId"] != a.UUID || get(s, "StatusInfo", "Status") != "Reading" || get(s, "CurrentBookmark", "ProgressPercent") != 30.0 ||
		get(s, "CurrentBookmark", "Location", "Value") != "kobo.3.30" || get(s, "Statistics", "SpentReadingMinutes") != 72.0 {
		t.Fatalf("state for the Kobo: %v", s)
	}

	// A report for another book in the body is not applied to this one.
	out = putState(t, e, dev, a.UUID, `{"ReadingStates":[{"EntitlementId":"`+other.UUID+`","StatusInfo":{"Status":"Finished"}}]}`)
	if results, _ := out["UpdateResults"].([]any); len(results) != 0 {
		t.Fatalf("foreign entry applied: %v", out)
	}
	if st, _ := e.libraryReading(other.ID); st != "want" {
		t.Fatalf("other book changed: %q", st)
	}
	if res, _ := e.do("PUT", e.base(dev)+"/v1/library/"+a.UUID+"/state", "not json"); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad body: %d", res.StatusCode)
	}
	if res, body := e.do("PUT", e.base(dev)+"/v1/library/"+uuid.NewString()+"/state", `{"ReadingStates":[]}`); res.StatusCode != 200 || strings.TrimSpace(string(body)) != "{}" {
		t.Fatalf("store book, proxy off: %d %s", res.StatusCode, body)
	}
}

// A Kobo with its clock far ahead must not lock a book: a time in the
// future counts as now, so the next normal report still applies, and a
// future time stored earlier does not block either.
func TestReadingStateFutureClock(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	dev := e.device("Libra")
	e.sync(dev, "")
	put := func(pct float64, lm time.Time) {
		t.Helper()
		ts := lm.UTC().Format(time.RFC3339)
		putState(t, e, dev, a.UUID, `{"ReadingStates":[{"EntitlementId":"`+a.UUID+`","LastModified":"`+ts+`",
			"StatusInfo":{"Status":"Reading","LastModified":"`+ts+`"},
			"Statistics":{"SpentReadingMinutes":30,"LastModified":"`+ts+`"},
			"CurrentBookmark":{"ProgressPercent":`+fmt.Sprint(pct)+`,"LastModified":"`+ts+`"}}]}`)
	}
	progress := func() float64 {
		t.Helper()
		_, p := e.libraryReading(a.ID)
		return p.Float64
	}

	put(20, time.Now().AddDate(1, 0, 0)) // clock a year ahead
	if progress() != 0.2 {
		t.Fatalf("future report not applied: %v", progress())
	}
	put(35, time.Now())
	if progress() != 0.35 {
		t.Fatalf("report after a future one was ignored: %v", progress())
	}

	// A future time already in the database (from before this check).
	if _, err := e.st.W.Exec("UPDATE kobo_reading SET last_modified = ? WHERE book_id = ?", time.Now().AddDate(2, 0, 0).UTC(), a.ID); err != nil {
		t.Fatal(err)
	}
	put(50, time.Now())
	if progress() != 0.5 {
		t.Fatalf("stored future time still blocks: %v", progress())
	}
	// Ordinary ordering still holds: an older report loses.
	put(10, time.Now().Add(-time.Hour))
	if progress() != 0.5 {
		t.Fatalf("older report applied: %v", progress())
	}
}

// finishedOnKobo is a book the Kobo finished on 18 December at 10:00, after
// reporting it as being read.
func finishedOnKobo(t *testing.T) (*env, Device, seeded) {
	t.Helper()
	e := newEnv(t)
	e.settings(false, true)
	e.svc.Review = &review.Queue{Store: e.st}
	b := e.addBook(bookSpec{Title: "Reread"})
	e.exec("UPDATE books SET added_at = ?", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	dev := e.device("Libra")
	e.sync(dev, "")
	putState(t, e, dev, b.UUID, stateBody(b, "Reading", "2026-12-17T10:00:00Z", 40))
	putState(t, e, dev, b.UUID, stateBody(b, "Finished", "2026-12-18T10:00:00Z", 100))
	if st, _ := e.libraryReading(b.ID); st != "read" {
		t.Fatalf("after Finished: %q", st)
	}
	return e, dev, b
}

// stateBody is a Kobo's report; an empty status leaves StatusInfo out, an
// empty time leaves the times out.
func stateBody(b seeded, status, lm string, pct float64) string {
	at := ""
	if lm != "" {
		at = `"LastModified":"` + lm + `",`
	}
	info := ""
	if status != "" {
		info = `"StatusInfo":{` + at + `"Status":"` + status + `"},`
	}
	return `{"ReadingStates":[{"EntitlementId":"` + b.UUID + `",` + at + info +
		`"CurrentBookmark":{` + at + `"ProgressPercent":` + fmt.Sprint(pct) + `}}]}`
}

func (e *env) koboState(bookID int64) (status string, pct float64) {
	e.t.Helper()
	if err := e.st.R.QueryRowContext(e.ctx, "SELECT status, progress_percent FROM kobo_reading WHERE book_id = ?", bookID).Scan(&status, &pct); err != nil {
		e.t.Fatal(err)
	}
	return status, pct
}

func (e *env) startedAt(bookID int64) sql.NullTime {
	e.t.Helper()
	var at sql.NullTime
	if err := e.st.R.QueryRowContext(e.ctx, "SELECT started_at FROM reading_states WHERE book_id = ?", bookID).Scan(&at); err != nil {
		e.t.Fatal(err)
	}
	return at
}

func (e *env) finishedAt(bookID int64) sql.NullTime {
	e.t.Helper()
	var at sql.NullTime
	if err := e.st.R.QueryRowContext(e.ctx, "SELECT finished_at FROM reading_states WHERE book_id = ?", bookID).Scan(&at); err != nil {
		e.t.Fatal(err)
	}
	return at
}

// A Finished the Kobo only repeats, or that is merely stored because the
// update has no StatusInfo, leaves the status set in the library since then
// alone and pushes nothing on; the position is still saved (owner,
// 2026-12-19). An update without StatusInfo does not crash either (BS-05).
func TestReadingStateWithoutStatusInfo(t *testing.T) {
	for _, status := range []string{"reading", "dnf", "want"} {
		for _, c := range []struct{ name, koboStatus, lastModified string }{
			{"no StatusInfo", "", "2026-12-18T11:00:00Z"},
			{"no StatusInfo, no time", "", ""},
			{"Finished repeated", "Finished", "2026-12-18T11:00:00Z"},
		} {
			t.Run(status+"/"+c.name, func(t *testing.T) {
				e, dev, b := finishedOnKobo(t)
				e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo(status)})
				pushes := len(e.readingCalls())
				putState(t, e, dev, b.UUID, stateBody(b, c.koboStatus, c.lastModified, 3))
				if st, _ := e.libraryReading(b.ID); st != status {
					t.Errorf("library %q, want %q", st, status)
				}
				if at := e.finishedAt(b.ID); at.Valid {
					t.Errorf("finish date %v made up", at.Time)
				}
				if n := len(e.readingCalls()); n != pushes {
					t.Errorf("%d pushes, want %d", n, pushes)
				}
				if st, pct := e.koboState(b.ID); st != "Finished" || pct != 3 {
					t.Errorf("stored Kobo state %q %v, want Finished 3", st, pct)
				}
			})
		}
	}
}

// The Kobo going from Reading to Finished makes the book Read at 100 % since
// the Kobo's time, the first time and after a reread.
func TestKoboChangeToFinishedMarksRead(t *testing.T) {
	e, dev, b := finishedOnKobo(t)
	check := func(label string, want time.Time) {
		t.Helper()
		st, p := e.libraryReading(b.ID)
		if st != "read" || !p.Valid || p.Float64 != 1 {
			t.Fatalf("%s: library %q %v, want read 1", label, st, p)
		}
		if at := e.finishedAt(b.ID); !at.Valid || !at.Time.Equal(want) {
			t.Fatalf("%s: finished at %v, want %v", label, at, want)
		}
	}
	check("first read", time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))

	e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo("reading")})
	e.exec("UPDATE reading_states SET started_at = ? WHERE book_id = ?", time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC), b.ID)
	putState(t, e, dev, b.UUID, stateBody(b, "Reading", "2026-12-18T12:00:00Z", 10))
	if st, p := e.libraryReading(b.ID); st != "reading" || p.Float64 != 0.1 {
		t.Fatalf("rereading: %q %v", st, p)
	}
	putState(t, e, dev, b.UUID, stateBody(b, "Finished", "2026-12-18T13:00:00Z", 100))
	check("reread", time.Date(2026, 12, 18, 13, 0, 0, 0, time.UTC))
}

// Reading around midnight and New Year keeps the time the Kobo gives, not the
// time of the sync, so the day it belongs to can be told later.
func TestReadingAtNewYearKeepsKoboTimes(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	b := e.addBook(bookSpec{Title: "Midnight"})
	e.exec("UPDATE books SET added_at = ?", time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC))
	dev := e.device("Libra")
	e.sync(dev, "")
	report := func(status, lm string, pct float64, minutes int) {
		t.Helper()
		putState(t, e, dev, b.UUID, `{"ReadingStates":[{"EntitlementId":"`+b.UUID+`","LastModified":"`+lm+`",
			"StatusInfo":{"Status":"`+status+`","LastModified":"`+lm+`"},
			"Statistics":{"SpentReadingMinutes":`+fmt.Sprint(minutes)+`,"LastModified":"`+lm+`"},
			"CurrentBookmark":{"ProgressPercent":`+fmt.Sprint(pct)+`,"LastModified":"`+lm+`"}}]}`)
	}
	report("Reading", "2025-12-30T20:00:00Z", 40, 100)
	report("Reading", "2025-12-31T22:30:00Z", 60, 130)        // 31 December 23:30 in Vienna
	report("Finished", "2026-01-01T00:30:00+01:00", 100, 170) // an hour later, with an offset

	rows, err := e.st.R.QueryContext(e.ctx, "SELECT at, COALESCE(minutes, 0), progress IS NOT NULL FROM reading_log WHERE book_id = ? ORDER BY at, minutes", b.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	minutes, steps := map[string]int{}, map[string]int{}
	for rows.Next() {
		var at time.Time
		var m, step int
		if err := rows.Scan(&at, &m, &step); err != nil {
			t.Fatal(err)
		}
		k := at.UTC().Format(time.RFC3339)
		minutes[k] += m
		steps[k] += step
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	const before, after = "2025-12-31T22:30:00Z", "2025-12-31T23:30:00Z"
	if len(minutes) != 2 || minutes[before] != 30 || minutes[after] != 40 || steps[before] != 1 || steps[after] != 1 {
		t.Errorf("logged minutes %v and steps %v, want 30 at %s and 40 at %s, a step each", minutes, steps, before, after)
	}
	if at := e.finishedAt(b.ID); !at.Valid || at.Time.UTC().Format(time.RFC3339) != after {
		t.Errorf("finished at %v, want %s", at.Time, after)
	}
}

// A book is started when the Kobo says, however late it syncs; a finish before
// the sync keeps its time too.
func TestStartDateIsTheKobosTime(t *testing.T) {
	day := func(d, h, min int) time.Time { return time.Date(2025, 12, d, h, min, 0, 0, time.UTC) }
	type rep struct{ status, lm, statusAt string }
	for _, c := range []struct {
		name            string
		reports         []rep
		started, finish time.Time // zero started: the time of the sync
	}{
		{"23:30 in Vienna, synced after midnight",
			[]rep{{"Reading", "2025-12-18T22:50:00Z", "2025-12-18T22:30:00Z"}}, day(18, 22, 30), time.Time{}},
		{"read offline for days",
			[]rep{{"Reading", "2025-12-18T20:00:00Z", "2025-12-15T19:00:00Z"}}, day(15, 19, 0), time.Time{}},
		{"later reports leave the start alone",
			[]rep{{"Reading", "2025-12-15T19:00:00Z", "2025-12-15T19:00:00Z"}, {"Reading", "2025-12-17T19:00:00Z", "2025-12-17T19:00:00Z"}}, day(15, 19, 0), time.Time{}},
		{"finished before the next sync",
			[]rep{{"Reading", "2025-12-15T19:00:00Z", "2025-12-15T19:00:00Z"}, {"Finished", "2025-12-18T08:00:00Z", "2025-12-17T22:30:00Z"}}, day(15, 19, 0), day(17, 22, 30)},
		{"no time for the status: the report's",
			[]rep{{"Reading", "2025-12-16T19:00:00Z", ""}}, day(16, 19, 0), time.Time{}},
		{"clock never set",
			[]rep{{"Reading", "2000-01-01T00:05:00Z", "2000-01-01T00:05:00Z"}}, time.Time{}, time.Time{}},
		{"clock a year ahead",
			[]rep{{"Reading", "2999-01-01T00:05:00Z", "2999-01-01T00:05:00Z"}}, time.Time{}, time.Time{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.settings(false, true)
			b := e.addBook(bookSpec{Title: "Late"})
			e.exec("UPDATE books SET added_at = ?", day(1, 0, 0))
			dev := e.device("Libra")
			e.sync(dev, "")
			before := time.Now().Add(-time.Second) // a time in the future is cut to whole seconds
			for _, r := range c.reports {
				putState(t, e, dev, b.UUID, `{"ReadingStates":[{"EntitlementId":"`+b.UUID+`","LastModified":"`+r.lm+`",
					"StatusInfo":{"Status":"`+r.status+`","LastModified":"`+r.statusAt+`"},
					"Statistics":{"SpentReadingMinutes":3000,"LastModified":"`+r.lm+`"},
					"CurrentBookmark":{"ProgressPercent":20,"LastModified":"`+r.lm+`"}}]}`)
			}
			at := e.startedAt(b.ID)
			if c.started.IsZero() {
				if !at.Valid || at.Time.Before(before) || at.Time.After(time.Now()) {
					t.Errorf("started %v, want the time of the sync", at)
				}
			} else if !at.Valid || !at.Time.Equal(c.started) {
				t.Errorf("started %v, want %v", at, c.started)
			}
			if fin := e.finishedAt(b.ID); fin.Valid != !c.finish.IsZero() || (fin.Valid && !fin.Time.Equal(c.finish)) {
				t.Errorf("finished %v, want %v", fin, c.finish)
			}
		})
	}
}

// Put back to want here while the Kobo still has it as Reading: the new
// reading starts with the 20 minutes the Kobo reports next, not at the old start.
func TestStartDateAfterBackToWant(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	b := e.addBook(bookSpec{Title: "Again"})
	e.exec("UPDATE books SET added_at = ?", time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC))
	dev := e.device("Libra")
	e.sync(dev, "")
	report := func(lm string, minutes int) {
		t.Helper()
		putState(t, e, dev, b.UUID, `{"ReadingStates":[{"EntitlementId":"`+b.UUID+`","LastModified":"`+lm+`",
			"StatusInfo":{"Status":"Reading","LastModified":"2025-12-10T19:00:00Z"},
			"Statistics":{"SpentReadingMinutes":`+fmt.Sprint(minutes)+`,"LastModified":"`+lm+`"}}]}`)
	}
	report("2025-12-10T19:00:00Z", 100)
	e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo("want")})
	report("2025-12-16T19:20:00Z", 120)
	if at, want := e.startedAt(b.ID), time.Date(2025, 12, 16, 19, 0, 0, 0, time.UTC); !at.Valid || !at.Time.Equal(want) {
		t.Errorf("started %v, want %v", at, want)
	}
}

// Each Kobo's own status counts: a Finished sent to it by a sync is no change
// when it comes back, and a second Kobo can finish a book the first one
// finished before.
func TestFinishedIsPerKobo(t *testing.T) {
	t.Run("echo of a synced Finished", func(t *testing.T) {
		e := newEnv(t)
		e.settings(false, true)
		b := e.addBook(bookSpec{Title: "Echo"})
		dev := e.device("Libra")
		_, tok, _ := e.sync(dev, "")
		putState(t, e, dev, b.UUID, stateBody(b, "Reading", "2026-12-17T10:00:00Z", 40))
		e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo("read")})
		entries, _, _ := e.sync(dev, tok)
		expect(t, "read in the library", entries, "finished "+b.UUID)
		e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo("reading")})
		putState(t, e, dev, b.UUID, stateBody(b, "Finished", "2026-12-18T10:00:00Z", 100))
		if st, _ := e.libraryReading(b.ID); st != "reading" {
			t.Fatalf("library %q, want reading", st)
		}
	})
	t.Run("second Kobo", func(t *testing.T) {
		e, _, b := finishedOnKobo(t)
		e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo("reading")})
		dev2 := e.device("Clara")
		e.sync(dev2, "") // arrives there as Reading
		putState(t, e, dev2, b.UUID, stateBody(b, "", "2026-12-18T11:00:00Z", 50))
		if st, _ := e.libraryReading(b.ID); st != "reading" {
			t.Fatalf("after a bookmark: library %q, want reading", st)
		}
		putState(t, e, dev2, b.UUID, stateBody(b, "Finished", "2026-12-18T12:00:00Z", 100))
		if st, _ := e.libraryReading(b.ID); st != "read" {
			t.Fatalf("finished on the second Kobo: library %q, want read", st)
		}
	})
}

// When marking the book Read fails, the Kobo's Finished is not stored either:
// its next try is still a change.
func TestFinishedIsNotLostOnError(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	b := e.addBook(bookSpec{Title: "Retry"})
	dev := e.device("Libra")
	e.sync(dev, "")
	putState(t, e, dev, b.UUID, stateBody(b, "Reading", "2026-12-17T10:00:00Z", 40))
	e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo("reading")})
	e.exec("CREATE TRIGGER broken BEFORE UPDATE ON reading_states BEGIN SELECT RAISE(ABORT, 'broken'); END")
	body := stateBody(b, "Finished", "2026-12-18T10:00:00Z", 100)
	if res, _ := e.do("PUT", e.base(dev)+"/v1/library/"+b.UUID+"/state", body); res.StatusCode < 500 {
		t.Fatalf("broken database: %d", res.StatusCode)
	}
	e.exec("DROP TRIGGER broken")
	putState(t, e, dev, b.UUID, body)
	if st, _ := e.libraryReading(b.ID); st != "read" {
		t.Fatalf("after the retry: library %q, want read", st)
	}
}

// A book finished on the Kobo is read since the moment the Kobo says, and
// leaves one rating prompt; marking a book read elsewhere leaves none. A
// reread asks again; reading again takes an open prompt away.
func TestFinishedOnKoboAsksForRating(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	e.svc.Review = &review.Queue{Store: e.st}
	a := e.addBook(bookSpec{Title: "Alpha"})
	b := e.addBook(bookSpec{Title: "Beta"})
	e.exec("UPDATE books SET added_at = ?", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	dev := e.device("Libra")
	_, tok, _ := e.sync(dev, "")
	put := func(status, lm, statusAt string) {
		t.Helper()
		putState(t, e, dev, a.UUID, `{"ReadingStates":[{"EntitlementId":"`+a.UUID+`","LastModified":"`+lm+`",
			"StatusInfo":{"Status":"`+status+`","LastModified":"`+statusAt+`","TimesStartedReading":1}}]}`)
	}
	prompts := func(label string, want ...int64) {
		t.Helper()
		items, err := e.st.RQ.ListReviewItemsByKind(e.ctx, dbq.ListReviewItemsByKindParams{Kinds: []string{review.KindRate}, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, it := range items {
			got = append(got, it.BookID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: prompts for %v, want %v", label, got, want)
		}
	}
	finished := func() time.Time {
		t.Helper()
		var at time.Time
		if err := e.st.R.QueryRowContext(e.ctx, "SELECT finished_at FROM reading_states WHERE book_id = ?", a.ID).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at.UTC()
	}

	// Finished offline on the 14th, synced later.
	put("Finished", "2026-12-15T08:00:00Z", "2026-12-14T21:30:00Z")
	prompts("finished", a.ID)
	if want := time.Date(2026, 12, 14, 21, 30, 0, 0, time.UTC); !finished().Equal(want) {
		t.Fatalf("finished at %v, want %v", finished(), want)
	}
	put("Finished", "2026-12-15T09:00:00Z", "2026-12-14T21:30:00Z")
	prompts("reported again", a.ID)

	put("Reading", "2026-12-16T08:00:00Z", "2026-12-16T08:00:00Z")
	prompts("only opened again", a.ID)
	e.setReading(a.ID, store.ReadingUpdate{Status: ptrTo("reading")})
	e.svc.Review.CloseRated(e.ctx, a.ID)
	prompts("reading again")

	// A clock that was never set: the server's time counts.
	put("Finished", "2026-12-17T08:00:00Z", "2000-01-01T00:00:00Z")
	prompts("reread", a.ID)
	if time.Since(finished()) > time.Minute {
		t.Fatalf("finish time from an unset clock: %v", finished())
	}

	read := "read"
	e.setReading(b.ID, store.ReadingUpdate{Status: &read})
	e.sync(dev, tok)
	prompts("read by hand", a.ID)
}
