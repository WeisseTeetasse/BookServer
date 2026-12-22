package kobo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/offline"
	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

// ---- test environment ----

// env is a library served to Kobos over HTTP (the package's own handlers),
// with a fake Kobo store behind it.
type env struct {
	t      *testing.T
	ctx    context.Context
	paths  config.Paths
	st     *store.Store
	svc    *Service
	srv    *httptest.Server // Prefix and the root annotation path
	kstore *fakeServer      // the Kobo store

	mu             sync.Mutex
	library        []string  // Library calls, "updated [1 2]"
	readingChanged [][]int64 // ReadingChanged calls
	changed        int       // Changed calls
}

// fakeServer stands in for one of Kobo's servers and records what it gets.
type fakeServer struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []recorded
	handle http.HandlerFunc // nil: 404
}

type recorded struct {
	Method, Path, Query string
	Header              http.Header
	Body                string
}

func newFake(t *testing.T, h http.HandlerFunc) *fakeServer {
	t.Helper()
	f := &fakeServer{handle: h}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), string(body)})
		h := f.handle
		f.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		h(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) setHandler(h http.HandlerFunc) {
	f.mu.Lock()
	f.handle = h
	f.mu.Unlock()
}

func (f *fakeServer) calls() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

func (f *fakeServer) count(method, path string) int {
	n := 0
	for _, r := range f.calls() {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

func (f *fakeServer) last() recorded {
	c := f.calls()
	if len(c) == 0 {
		return recorded{}
	}
	return c[len(c)-1]
}

// deadURL is the address of a server that is no longer there.
func deadURL(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.NotFoundHandler())
	u := s.URL
	s.Close()
	return u
}

func newEnv(t *testing.T) *env {
	t.Helper()
	offline.Watch(t)
	e := &env{t: t, ctx: context.Background()}
	e.paths = config.NewPaths(t.TempDir())
	if err := e.paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := storetest.Open(e.ctx, e.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st

	e.kstore = newFake(t, nil)
	e.kstore.setHandler(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/initialization":
			fmt.Fprintf(w, `{"Resources":{"library_sync":%q,"user_profile":%q,"help":"https://help.example/kobo"}}`,
				e.kstore.URL+"/v1/library/sync", e.kstore.URL+"/v1/user/profile")
		case "/v1/library/sync":
			w.Header().Set("X-Kobo-SyncToken", "store-token")
			io.WriteString(w, `[]`)
		default:
			http.NotFound(w, r)
		}
	})

	e.svc = &Service{
		Store: st, Paths: e.paths, ListenAddr: ":8200", StoreURL: e.kstore.URL,
		Library: func(action string, ids []int64) {
			e.mu.Lock()
			e.library = append(e.library, fmt.Sprint(action, " ", ids))
			e.mu.Unlock()
		},
		Changed: func() {
			e.mu.Lock()
			e.changed++
			e.mu.Unlock()
		},
		ReadingChanged: func(_ context.Context, ids []int64) {
			e.mu.Lock()
			e.readingChanged = append(e.readingChanged, slices.Clone(ids))
			e.mu.Unlock()
		},
	}
	mux := http.NewServeMux()
	mux.Handle(Prefix, e.svc.Handler(Prefix))
	mux.Handle("/api/v3/content/", e.svc.RootHandler())
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) exec(q string, args ...any) sql.Result {
	e.t.Helper()
	res, err := e.st.W.ExecContext(e.ctx, q, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return res
}

func (e *env) settings(proxy, highlights bool) {
	e.t.Helper()
	if err := e.svc.SetSettings(e.ctx, Settings{ProxyStore: proxy, Highlights: highlights,
		ReadingMinutes: DefaultReadingMinutes, RereadMinutes: DefaultRereadMinutes}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) device(name string) Device {
	e.t.Helper()
	d, err := e.svc.CreateDevice(e.ctx, name)
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

func (e *env) reload(d Device) Device {
	e.t.Helper()
	d, err := e.svc.Device(e.ctx, d.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

func (e *env) base(d Device) string { return e.srv.URL + Prefix + d.Token }

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// do sends a request as a Kobo would; hdr are header name/value pairs.
func (e *env) do(method, url, body string, hdr ...string) (*http.Response, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := noRedirect.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, data
}

// sync runs one library sync round, as a Kobo does.
func (e *env) sync(d Device, token string, hdr ...string) (entries []map[string]any, next string, more bool) {
	e.t.Helper()
	if token != "" {
		hdr = append(hdr, "X-Kobo-SyncToken", token)
	}
	res, data := e.do("GET", e.base(d)+"/v1/library/sync", "", hdr...)
	if res.StatusCode != http.StatusOK {
		e.t.Fatalf("sync: %d %s", res.StatusCode, data)
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		e.t.Fatalf("sync answer: %v: %s", err, data)
	}
	return entries, res.Header.Get("X-Kobo-SyncToken"), strings.EqualFold(res.Header.Get("X-Kobo-Sync"), "continue")
}

func (e *env) readingCalls() [][]int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.readingChanged)
}

func (e *env) libraryCalls() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.library)
}

// libraryReading is a book's status and progress in the library.
func (e *env) libraryReading(id int64) (string, sql.NullFloat64) {
	e.t.Helper()
	status := "want"
	var p sql.NullFloat64
	err := e.st.R.QueryRowContext(e.ctx, "SELECT status, progress FROM reading_states WHERE book_id = ?", id).Scan(&status, &p)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		e.t.Fatal(err)
	}
	return status, p
}

func (e *env) setReading(id int64, u store.ReadingUpdate) {
	e.t.Helper()
	if err := e.st.UpdateReadingState(e.ctx, id, u, time.Now().UTC()); err != nil {
		e.t.Fatal(err)
	}
}

// ---- books ----

type bookSpec struct {
	Title, Subtitle, Author, Series string
	SeriesIndex                     float64 // 0 = none
	Language, ISBN, Publisher, Date string
	Kepub                           string // "ready" (default), "failed" or "pending"
	Cover                           bool
	Status                          string // library reading status; "" = none
	Progress                        float64
}

type seeded struct {
	ID                 int64
	UUID, Title        string
	EPUB, KEPUB        []byte
	ThumbJPG, FullJPEG []byte
}

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func nullIf[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

func (e *env) id(q string, args ...any) int64 {
	e.t.Helper()
	var id int64
	if err := e.st.W.QueryRowContext(e.ctx, q, args...).Scan(&id); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return id
}

// addBook puts a book in the library, with its files on disk.
func (e *env) addBook(s bookSpec) seeded {
	e.t.Helper()
	b := seeded{UUID: uuid.NewString(), Title: s.Title}
	now := time.Now().UTC()
	var series any
	if s.Series != "" {
		e.exec("INSERT INTO series (name, sort_name) VALUES (?, ?) ON CONFLICT (name) DO NOTHING", s.Series, s.Series)
		series = e.id("SELECT id FROM series WHERE name = ?", s.Series)
	}
	cover := 0
	if s.Cover {
		cover = 1
	}
	res := e.exec(`INSERT INTO books (uuid, title, sort_title, subtitle, language, publisher, published_date, isbn,
			series_id, series_index, cover_version, added_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.UUID, s.Title, s.Title, nullIf(s.Subtitle), nullIf(s.Language), nullIf(s.Publisher), nullIf(s.Date), nullIf(s.ISBN),
		series, nullIf(s.SeriesIndex), cover, now, now)
	b.ID, _ = res.LastInsertId()
	if s.Author != "" {
		e.exec("INSERT INTO authors (name, sort_name) VALUES (?, ?) ON CONFLICT (name) DO NOTHING", s.Author, s.Author)
		e.exec("INSERT INTO book_authors (book_id, author_id) VALUES (?, ?)", b.ID, e.id("SELECT id FROM authors WHERE name = ?", s.Author))
	}
	b.EPUB = epubtest.Make(epubtest.Book{Title: s.Title, Extra: "epub " + b.UUID})
	e.putFile(b.ID, "epub", "books/"+b.UUID+"/book.epub", b.EPUB)
	switch s.Kepub {
	case "", "ready":
		b.KEPUB = e.makeKepub(b)
	case "failed":
		e.exec(`INSERT INTO kepub_status (book_id, source_sha256, meta_hash, converter, error, updated_at)
			VALUES (?, ?, 'meta', 'conv', 'kepubify: broken file', ?)`, b.ID, sha(b.EPUB), now)
	case "pending":
	default:
		e.t.Fatalf("kepub %q", s.Kepub)
	}
	if s.Cover {
		b.ThumbJPG = epubtest.JPEG(36, 54, color.RGBA{10, 20, 30, 255})
		b.FullJPEG = epubtest.JPEG(120, 180, color.RGBA{200, 20, 30, 255})
		for size, data := range map[string][]byte{"thumb": b.ThumbJPG, "full": b.FullJPEG} {
			p := e.paths.CoverPath(b.UUID, size)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				e.t.Fatal(err)
			}
			if err := os.WriteFile(p, data, 0o644); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	if s.Status != "" {
		e.exec("INSERT INTO reading_states (book_id, status, progress, updated_at) VALUES (?, ?, ?, ?)",
			b.ID, s.Status, nullIf(s.Progress), now)
	}
	return b
}

func (e *env) putFile(bookID int64, format, rel string, data []byte) {
	e.t.Helper()
	p := filepath.Join(e.paths.Root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		e.t.Fatal(err)
	}
	e.exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (book_id, format) DO UPDATE SET path = excluded.path, size = excluded.size, sha256 = excluded.sha256`,
		bookID, format, rel, len(data), sha(data), time.Now().UTC())
}

// makeKepub gives a book its KEPUB, as a finished conversion does.
func (e *env) makeKepub(b seeded) []byte {
	e.t.Helper()
	data := epubtest.Make(epubtest.Book{Title: b.Title, Extra: "kepub " + b.UUID})
	e.putFile(b.ID, "kepub", "books/"+b.UUID+"/book.kepub.epub", data)
	e.exec(`INSERT INTO kepub_status (book_id, source_sha256, meta_hash, converter, error, updated_at)
		VALUES (?, ?, 'meta', 'conv', NULL, ?)
		ON CONFLICT (book_id) DO UPDATE SET error = NULL, updated_at = excluded.updated_at`, b.ID, sha(b.EPUB), time.Now().UTC())
	return data
}

// shelf makes a manual shelf with these books.
func (e *env) shelf(name string, books ...seeded) int64 {
	e.t.Helper()
	ids := []int64{}
	for _, b := range books {
		ids = append(ids, b.ID)
	}
	id, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: name, BookIDs: ids}, time.Now().UTC())
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// removeOnKobo removes a book on the device, as its owner does there.
func (e *env) removeOnKobo(d Device, b seeded) {
	e.t.Helper()
	if res, body := e.do("DELETE", e.base(d)+"/v1/library/"+b.UUID, ""); res.StatusCode != http.StatusNoContent {
		e.t.Fatalf("remove %s on the Kobo: %d %s", b.Title, res.StatusCode, body)
	}
}

// ---- reading sync answers ----

// get walks nested JSON objects.
func get(v any, path ...string) any {
	for _, k := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// what lists a sync answer in short, sorted: "new <title>", "changed
// <title>" (its details), "newfile <title>", "removed <uuid>", "finished <uuid>", "newtag <name>",
// "changedtag <name>", "deletedtag <id>", "store <id>".
func what(entries []map[string]any) []string {
	out := []string{}
	for _, en := range entries {
		switch {
		case en["NewEntitlement"] != nil && get(en, "NewEntitlement", "BookMetadata") == nil:
			out = append(out, fmt.Sprint("store ", get(en, "NewEntitlement", "BookEntitlement", "Id")))
		case en["NewEntitlement"] != nil:
			out = append(out, fmt.Sprint("new ", get(en, "NewEntitlement", "BookMetadata", "Title")))
		case en["ChangedEntitlement"] != nil:
			if get(en, "ChangedEntitlement", "BookEntitlement", "IsRemoved") == true {
				out = append(out, fmt.Sprint("removed ", get(en, "ChangedEntitlement", "BookEntitlement", "Id")))
			} else {
				out = append(out, fmt.Sprint("newfile ", get(en, "ChangedEntitlement", "BookMetadata", "Title")))
			}
		case en["ChangedProductMetadata"] != nil:
			out = append(out, fmt.Sprint("changed ", get(en, "ChangedProductMetadata", "BookMetadata", "Title")))
		case en["ChangedReadingState"] != nil:
			out = append(out, fmt.Sprint(strings.ToLower(fmt.Sprint(get(en, "ChangedReadingState", "ReadingState", "StatusInfo", "Status"))),
				" ", get(en, "ChangedReadingState", "ReadingState", "EntitlementId")))
		case en["NewTag"] != nil:
			out = append(out, fmt.Sprint("newtag ", get(en, "NewTag", "Tag", "Name")))
		case en["ChangedTag"] != nil:
			out = append(out, fmt.Sprint("changedtag ", get(en, "ChangedTag", "Tag", "Name")))
		case en["DeletedTag"] != nil:
			out = append(out, fmt.Sprint("deletedtag ", get(en, "DeletedTag", "Tag", "Id")))
		default:
			b, _ := json.Marshal(en)
			out = append(out, "other "+string(b))
		}
	}
	slices.Sort(out)
	return out
}

func expect(t *testing.T, label string, entries []map[string]any, want ...string) {
	t.Helper()
	want = slices.Clone(want)
	slices.Sort(want)
	if got := what(entries); !slices.Equal(got, want) {
		t.Fatalf("%s:\n got  %q\n want %q", label, got, want)
	}
}

// entry finds the entry of a kind for a book uuid (books) or a name (tags).
func entry(entries []map[string]any, kind, key string) map[string]any {
	for _, en := range entries {
		v, ok := en[kind].(map[string]any)
		if !ok {
			continue
		}
		for _, k := range [][]string{{"BookEntitlement", "Id"}, {"ReadingState", "EntitlementId"}, {"Tag", "Name"}, {"Tag", "Id"}} {
			if get(v, k...) == key {
				return v
			}
		}
	}
	return nil
}

// expectCollection checks the books, in order, of a collection in a sync
// answer; kind is "NewTag" or "ChangedTag".
func expectCollection(t *testing.T, label string, entries []map[string]any, kind, name string, want ...seeded) {
	t.Helper()
	v := entry(entries, kind, name)
	if v == nil {
		t.Fatalf("%s: no %s %q in %q", label, kind, name, what(entries))
	}
	uuids := []string{}
	for _, b := range want {
		uuids = append(uuids, b.UUID)
	}
	if got := tagItems(v); !slices.Equal(got, uuids) {
		t.Fatalf("%s: collection %q names %v, want %v", label, name, got, uuids)
	}
}

// tagItems are the book uuids of a collection entry.
func tagItems(v map[string]any) []string {
	out := []string{}
	items, _ := get(v, "Tag", "Items").([]any)
	for _, it := range items {
		out = append(out, fmt.Sprint(get(it, "RevisionId")))
	}
	return out
}

// ---- settings and devices ----

// Settings: the store proxy and highlight sync are on until turned off, web
// highlights stay off the Kobo until turned on (kobo.go Settings docs).
func TestSettingsDefaults(t *testing.T) {
	e := newEnv(t)
	st, err := e.svc.Settings(e.ctx)
	if err != nil || st != (Settings{ProxyStore: true, Highlights: true, ReadingMinutes: 5, RereadMinutes: 30, WebHighlights: "off"}) {
		t.Fatalf("defaults: %+v %v", st, err)
	}
	book := e.addBook(bookSpec{Title: "Alpha"})
	for _, want := range []Settings{{false, false, 1, 240, "all", 0}, {true, false, 5, 30, "off", 0}, {false, true, 240, 1, "book", book.ID}, {true, true, 10, 45, "all", 0}} {
		if err := e.svc.SetSettings(e.ctx, want); err != nil {
			t.Fatal(err)
		}
		if got, err := e.svc.Settings(e.ctx); err != nil || got != want {
			t.Fatalf("set %+v, got %+v %v", want, got, err)
		}
	}
	// A mark of no minutes, or one no day reaches, is refused and changes nothing.
	for _, bad := range []Settings{{true, true, 0, 30, "off", 0}, {true, true, 5, 0, "off", 0}, {true, true, 241, 30, "off", 0}, {true, true, 5, -1, "off", 0}} {
		if err := e.svc.SetSettings(e.ctx, bad); !errors.Is(err, ErrBadMinutes) {
			t.Errorf("set %+v: %v, want ErrBadMinutes", bad, err)
		}
	}
	// So is a choice of web highlights that names no book here.
	for _, bad := range []Settings{{true, true, 7, 7, "some", 0}, {true, true, 7, 7, "book", 0}, {true, true, 7, 7, "book", book.ID + 1}} {
		if err := e.svc.SetSettings(e.ctx, bad); !errors.Is(err, ErrBadWebHighlights) {
			t.Errorf("set %+v: %v, want ErrBadWebHighlights", bad, err)
		}
	}
	if got, _ := e.svc.Settings(e.ctx); got != (Settings{true, true, 10, 45, "all", 0}) {
		t.Errorf("after refused ones: %+v", got)
	}
	// The chosen book was deleted since: other settings can still be changed.
	if err := e.svc.SetSettings(e.ctx, Settings{true, true, 10, 45, "book", book.ID}); err != nil {
		t.Fatal(err)
	}
	e.exec("DELETE FROM books WHERE id = ?", book.ID)
	want := Settings{true, true, 20, 45, "book", book.ID}
	if err := e.svc.SetSettings(e.ctx, want); err != nil {
		t.Errorf("another setting while the chosen book is gone: %v", err)
	}
	if got, _ := e.svc.Settings(e.ctx); got != want {
		t.Errorf("with the chosen book gone: %+v, want %+v", got, want)
	}
}

// Each Kobo is a device with its own secret sync link; devices can be
// renamed, reset and deleted (kobo.go devices, architecture.md).
func TestDeviceManagement(t *testing.T) {
	e := newEnv(t)
	d1, err := e.svc.CreateDevice(e.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if d1.Name != "Kobo" || len(d1.Token) != 32 || d1.LastSyncAt != nil || d1.BookCount != 0 || d1.CreatedAt.IsZero() {
		t.Fatalf("new device: %+v", d1)
	}
	if _, err := hex.DecodeString(d1.Token); err != nil {
		t.Fatalf("token %q is not hex", d1.Token)
	}
	d2 := e.device("Clara")
	if d2.Token == d1.Token || d2.Name != "Clara" {
		t.Fatalf("second device: %+v", d2)
	}
	if got, err := e.svc.DeviceByToken(e.ctx, d2.Token); err != nil || got.ID != d2.ID {
		t.Fatalf("by token: %+v %v", got, err)
	}
	if _, err := e.svc.DeviceByToken(e.ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown token: %v", err)
	}

	name, empty := "Libra", ""
	d, err := e.svc.UpdateDevice(e.ctx, d1.ID, DeviceUpdate{Name: &name})
	if err != nil || d.Name != "Libra" {
		t.Fatalf("update: %+v %v", d, err)
	}
	if d, _ = e.svc.UpdateDevice(e.ctx, d1.ID, DeviceUpdate{Name: &empty}); d.Name != "Libra" {
		t.Fatalf("empty name applied: %+v", d)
	}
	if _, err := e.svc.UpdateDevice(e.ctx, 999, DeviceUpdate{Name: &name}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update unknown: %v", err)
	}
	if _, err := e.svc.ResetDevice(e.ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset unknown: %v", err)
	}
	if devs, err := e.svc.Devices(e.ctx); err != nil || len(devs) != 2 || devs[0].ID != d1.ID || devs[1].ID != d2.ID {
		t.Fatalf("devices: %+v %v", devs, err)
	}

	// The Kobo's user agent is remembered from its calls.
	ua := "Mozilla/5.0 (Kobo Touch 0390/4.38.23852)"
	e.do("GET", e.base(d1)+"/v1/library/sync", "", "User-Agent", ua)
	if got := e.reload(d1); got.UserAgent != ua || got.LastSyncAt == nil {
		t.Fatalf("after sync: %+v", got)
	}

	if err := e.svc.DeleteDevice(e.ctx, d2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Device(e.ctx, d2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted device: %v", err)
	}
	if err := e.svc.DeleteDevice(e.ctx, d2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

// The sync address is http://<host>:<port>/kobo-sync/<token> for every
// address the server is reachable at; the port defaults to 8200 (kobo.go Prefix, architecture.md).
func TestEndpoints(t *testing.T) {
	for _, c := range []struct{ listen, port string }{{":9123", "9123"}, {"127.0.0.1:8300", "8300"}, {"", "8200"}} {
		s := &Service{ListenAddr: c.listen}
		eps := s.Endpoints("tok123")
		if len(eps) == 0 {
			t.Fatalf("%q: no endpoints", c.listen)
		}
		for _, ep := range eps {
			if !strings.HasPrefix(ep, "http://") || !strings.HasSuffix(ep, ":"+c.port+Prefix+"tok123") {
				t.Errorf("%q: endpoint %q", c.listen, ep)
			}
		}
	}
	steps := strings.Join(SetupSteps(), "\n")
	if !strings.Contains(steps, "api_endpoint") {
		t.Errorf("setup steps do not say what to change:\n%s", steps)
	}
}
