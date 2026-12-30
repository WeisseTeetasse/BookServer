package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"bookserver/internal/kepub"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	legacyrouter "github.com/getkin/kin-openapi/routers/legacy"
)

// The contract test: every operation in api/openapi.yaml (the source of
// truth for any UI) is called through the real router and server, and every
// response, errors included, is checked against the spec: status code
// documented, body matches its schema. It ends by checking that no
// operation was left out.

type contract struct {
	t      *testing.T
	env    *apiEnv
	doc    *openapi3.T
	router routers.Router
	hit    map[string]bool // operationId -> answered with a documented 2xx
}

func newContract(t *testing.T, env *apiEnv) *contract {
	t.Helper()
	ctx := context.Background()
	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromFile(filepath.Join("..", "..", "..", "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(ctx); err != nil {
		t.Fatalf("api/openapi.yaml is not a valid OpenAPI document: %v", err)
	}
	// Route requests as http://host/api/... against the spec's /api server.
	doc.Servers = openapi3.Servers{{URL: "http://bookserver.test/api"}}
	router, err := legacyrouter.NewRouter(doc)
	if err != nil {
		t.Fatal(err)
	}
	openapi3filter.RegisterBodyDecoder("image/jpeg", openapi3filter.FileBodyDecoder)
	return &contract{t: t, env: env, doc: doc, router: router, hit: map[string]bool{}}
}

// call sends a JSON request (path relative to /api), requires the status and
// validates request and response against the spec. It returns the body.
func (c *contract) call(status int, method, path string, body any) []byte {
	c.t.Helper()
	var raw []byte
	ct := ""
	if body != nil {
		if s, ok := body.(string); ok {
			raw = []byte(s)
		} else {
			raw, _ = json.Marshal(body)
		}
		ct = "application/json"
	}
	return c.send(status, method, path, ct, raw)
}

// send is call with a raw body and content type.
func (c *contract) send(status int, method, path, ct string, raw []byte) []byte {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.env.ts.URL+"/api"+path, bytes.NewReader(raw))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	res.Body.Close()
	name := method + " " + path
	if res.StatusCode != status {
		c.t.Errorf("%s: status %d, want %d: %s", name, res.StatusCode, status, clip(data))
		return data
	}

	// Find the operation in the spec.
	vreq, _ := http.NewRequest(method, "http://bookserver.test/api"+path, bytes.NewReader(raw))
	if ct != "" {
		vreq.Header.Set("Content-Type", ct)
	}
	route, params, err := c.router.FindRoute(vreq)
	if err != nil {
		c.t.Errorf("%s: not in api/openapi.yaml: %v", name, err)
		return data
	}
	in := &openapi3filter.RequestValidationInput{Request: vreq, PathParams: params, Route: route,
		Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc}}
	// Our own requests must follow the spec too, except where a test sends
	// something invalid on purpose (a 4xx answer).
	if status < 400 && !strings.HasPrefix(ct, "multipart/") {
		if err := openapi3filter.ValidateRequest(context.Background(), in); err != nil {
			c.t.Errorf("%s: the test's request does not match the spec: %v", name, err)
		}
	}
	out := &openapi3filter.ResponseValidationInput{RequestValidationInput: in, Status: res.StatusCode,
		Header: res.Header, Body: io.NopCloser(bytes.NewReader(data)),
		Options: &openapi3filter.Options{IncludeResponseStatus: true}}
	if err := openapi3filter.ValidateResponse(context.Background(), out); err != nil {
		c.t.Errorf("%s -> %d: response does not match api/openapi.yaml: %v\nbody: %s", name, res.StatusCode, err, clip(data))
	} else if status < 300 {
		c.hit[route.Operation.OperationID] = true
	}
	return data
}

func clip(b []byte) string {
	if len(b) > 600 {
		return string(b[:600]) + "..."
	}
	return string(b)
}

func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("decode %T: %v: %s", v, err, clip(data))
	}
	return v
}

func TestAPIContract(t *testing.T) {
	env := newAPIEnv(t)
	c := newContract(t, env)
	ctx := context.Background()
	firstEvent := env.srv.Events.LastID()
	defer c.checkEvents(firstEvent, "job", "library", "review", "prefs", "shelves", "hardcover", "kobo", "highlights")

	// ---- seed through the API, the way a UI would ----
	imp := env.uploadBooks(map[string][]byte{
		"lighthouse.epub": sampleBook("The Lighthouse", "Ada Example", "9780306406157", color.RGBA{30, 60, 120, 255}),
		"harbour.epub":    sampleBook("Harbour Lights", "Ben Sample", "", color.RGBA{120, 60, 30, 255}),
	})
	if imp.Status != Done {
		t.Fatalf("import: %+v", imp)
	}
	// The same ISBN again: imported and queued for review as a duplicate.
	env.uploadBooks(map[string][]byte{
		"lighthouse-2.epub": sampleBook("The Lighthouse", "Ada Example", "9780306406157", color.RGBA{10, 10, 10, 255}),
	})

	books := decode[BookPage](t, c.call(200, "GET", "/books?sort=title&order=asc", nil))
	if books.Total != 3 {
		t.Fatalf("books after import: %d", books.Total)
	}
	var lighthouse, harbour int64
	for _, b := range books.Items {
		switch b.Title {
		case "Harbour Lights":
			harbour = b.Id
		case "The Lighthouse":
			if lighthouse == 0 {
				lighthouse = b.Id
			}
		}
	}
	// Random: each page of one seed continues the last, so no book repeats or is skipped.
	drawn := map[int64]bool{}
	for off := range 3 {
		p := decode[BookPage](t, c.call(200, "GET", fmt.Sprintf("/books?sort=random&seed=7&limit=1&offset=%d", off), nil))
		if len(p.Items) != 1 || p.Total != 3 {
			t.Fatalf("random page %d: %d items, total %d", off, len(p.Items), p.Total)
		}
		drawn[p.Items[0].Id] = true
	}
	if len(drawn) != 3 {
		t.Fatalf("random pages showed %d different books, want 3", len(drawn))
	}
	// The seed reaches the query: some seeds start with another book.
	first := map[int64]bool{}
	for seed := range 20 {
		first[decode[BookPage](t, c.call(200, "GET", fmt.Sprintf("/books?sort=random&seed=%d&limit=1", seed), nil)).Items[0].Id] = true
	}
	if len(first) < 2 {
		t.Fatal("20 seeds all start with the same book")
	}
	c.call(200, "GET", "/books?sort=random", nil) // no seed: still a list
	book := decode[Book](t, c.call(200, "GET", fmt.Sprintf("/books/%d", lighthouse), nil))
	if len(book.Authors) == 0 || book.Series == nil {
		t.Fatalf("book: %+v", book)
	}
	authorID, seriesID := book.Authors[0].Id, book.Series.Id

	// ---- system, jobs ----
	c.call(200, "GET", "/health", nil)
	jobs := decode[struct{ Items []Job }](t, c.call(200, "GET", "/jobs?status=done,failed&limit=10", nil))
	if len(jobs.Items) == 0 {
		t.Fatal("no finished jobs listed")
	}
	c.call(200, "GET", "/jobs", nil)
	c.call(200, "GET", "/jobs/tasks", nil)
	c.call(200, "GET", fmt.Sprintf("/jobs/%d", jobs.Items[0].Id), nil)
	c.call(404, "GET", "/jobs/999999", nil)
	demo := decode[Job](t, c.call(202, "POST", "/jobs", map[string]any{"kind": "demo", "params": map[string]any{"steps": 1000, "delayMs": 1000}}))
	c.call(200, "POST", fmt.Sprintf("/jobs/%d/cancel", demo.Id), nil)
	c.call(404, "POST", "/jobs/999999/cancel", nil)
	c.call(400, "POST", "/jobs", map[string]any{"kind": "no-such-kind"})
	c.call(400, "POST", "/jobs", `{"kind": `) // broken JSON

	// ---- library ----
	c.call(200, "GET", "/books?q=lighthouse&status=want&limit=1&offset=0", nil)
	c.call(200, "GET", fmt.Sprintf("/books?authorId=%d&seriesId=%d&language=en&addedWithinDays=7&minRating=0", authorID, seriesID), nil)
	c.call(404, "GET", "/books/999999", nil)
	c.send(200, "GET", fmt.Sprintf("/books/%d/cover?size=thumb", lighthouse), "", nil)
	c.send(200, "GET", fmt.Sprintf("/books/%d/cover?size=full", lighthouse), "", nil)
	smallCover(t, c, lighthouse)
	c.send(404, "GET", "/books/999999/cover", "", nil)
	// Downloads: the uploaded EPUB, named after the book, as an attachment.
	if data := c.send(200, "GET", fmt.Sprintf("/books/%d/files/epub", lighthouse), "", nil); !bytes.HasPrefix(data, []byte("PK")) {
		t.Errorf("downloaded EPUB is not a zip: %q", clip(data))
	}
	if res, err := http.Get(fmt.Sprintf("%s/api/books/%d/files/epub", c.env.ts.URL, lighthouse)); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
		if cd := res.Header.Get("Content-Disposition"); !strings.Contains(cd, `filename="The Lighthouse - Ada Example.epub"`) || res.Header.Get("Content-Type") != "application/epub+zip" {
			t.Errorf("download headers: %q %q", cd, res.Header.Get("Content-Type"))
		}
	}
	c.send(404, "GET", "/books/999999/files/epub", "", nil)
	c.call(200, "GET", "/library/counts?q=light", nil)
	c.call(200, "GET", "/library/languages", nil)
	c.call(200, "GET", "/authors?sort=name", nil)
	c.call(200, "GET", fmt.Sprintf("/authors/%d", authorID), nil)
	c.call(404, "GET", "/authors/999999", nil)
	c.call(200, "GET", "/series?sort=books", nil)
	c.call(200, "GET", fmt.Sprintf("/series/%d", seriesID), nil)
	c.call(404, "GET", "/series/999999", nil)
	// Every change tells the open pages which book it was.
	lighthouseChanged := func(since int64) {
		t.Helper()
		c.sent(since, "library", `{"action":"updated","bookIds":[%d]}`, lighthouse)
	}
	onlyRead := func(since int64) {
		t.Helper()
		c.sent(since, "library", `{"action":"updated","bookIds":[%d],"reading":true}`, lighthouse)
	}
	at := c.mark()
	c.call(200, "PATCH", fmt.Sprintf("/books/%d/reading", lighthouse), map[string]any{"status": "reading"})
	onlyRead(at)
	at = c.mark()
	c.call(200, "PATCH", fmt.Sprintf("/books/%d/reading", lighthouse), map[string]any{"rating": 4.5})
	onlyRead(at)
	// The change is stored: a fresh read returns it.
	if b := decode[Book](t, c.call(200, "GET", fmt.Sprintf("/books/%d", lighthouse), nil)); b.Status != "reading" || b.Rating == nil || *b.Rating != 4.5 {
		t.Errorf("reading state after PATCH: status %q rating %v, want reading 4.5", b.Status, b.Rating)
	}
	c.call(400, "PATCH", fmt.Sprintf("/books/%d/reading", lighthouse), map[string]any{"progress": 0.5}) // progress only from the Kobo
	c.call(400, "PATCH", fmt.Sprintf("/books/%d/reading", lighthouse), map[string]any{"status": "finished"})
	// Refused requests change nothing.
	if b := decode[Book](t, c.call(200, "GET", fmt.Sprintf("/books/%d", lighthouse), nil)); b.Status != "reading" || b.Rating == nil || *b.Rating != 4.5 {
		t.Errorf("reading state after refused PATCHes: status %q rating %v", b.Status, b.Rating)
	}
	c.call(404, "PATCH", "/books/999999/reading", map[string]any{"status": "read"})
	// Stars and review need a Read book; this one is being read.
	c.call(200, "GET", fmt.Sprintf("/books/%d/review", lighthouse), nil)
	c.call(400, "PUT", fmt.Sprintf("/books/%d/review", lighthouse), map[string]any{"rating": 4})
	c.call(200, "PATCH", fmt.Sprintf("/books/%d/reading", lighthouse), map[string]any{"status": "read"})
	at = c.mark()
	c.call(200, "PUT", fmt.Sprintf("/books/%d/review", lighthouse), map[string]any{"rating": 4, "text": "Bright.", "hardcoverText": "", "hardcoverSpoilers": false})
	lighthouseChanged(at)
	if o := decode[OwnReview](t, c.call(200, "GET", fmt.Sprintf("/books/%d/review", lighthouse), nil)); o.Text != "Bright." || o.Rating == nil || *o.Rating != 4 {
		t.Errorf("review read back: %+v, want \"Bright.\" with 4 stars", o)
	}
	c.call(200, "PATCH", fmt.Sprintf("/books/%d/reading", lighthouse), map[string]any{"status": "reading"})
	// The book page's own data.
	if st := decode[BookStats](t, c.call(200, "GET", fmt.Sprintf("/books/%d/stats", lighthouse), nil)); st.Status != "reading" || st.Days == nil || *st.Days != 1 {
		t.Errorf("book stats: %+v", st)
	}
	c.call(404, "GET", "/books/999999/stats", nil)
	if rel := decode[BookRelated](t, c.call(200, "GET", fmt.Sprintf("/books/%d/related", lighthouse), nil)); rel.Series == nil || rel.Series.Position == nil || rel.Series.Books[*rel.Series.Position-1].Id != lighthouse {
		t.Errorf("related: %+v", rel)
	}
	c.call(404, "GET", "/books/999999/related", nil)

	// ---- prefs ----
	c.call(404, "GET", "/prefs/web.test.unset", nil)
	at = c.mark()
	c.call(200, "PUT", "/prefs/web.test.layout", map[string]any{"value": map[string]any{"widgets": []string{"a"}}})
	c.sent(at, "prefs", `{"key":"web.test.layout"}`)
	if p := decode[Pref](t, c.call(200, "GET", "/prefs/web.test.layout", nil)); fmt.Sprint(p.Value) != "map[widgets:[a]]" {
		t.Errorf("pref read back: %#v, want the stored {widgets: [a]}", p.Value)
	}

	// ---- review ----
	items := decode[struct{ Items []ReviewItem }](t, c.call(200, "GET", "/review", nil))
	var dupItem int64
	for _, it := range items.Items {
		if it.Kind == "duplicate" {
			dupItem = it.Id
		}
	}
	if dupItem == 0 {
		t.Fatalf("no duplicate review item: %+v", items)
	}
	c.call(200, "GET", "/review?kind=duplicate&limit=5", nil)
	if n := decode[ReviewCounts](t, c.call(200, "GET", "/review/counts", nil)); n.ByKind["duplicate"] < 1 || n.Total < n.ByKind["duplicate"] {
		t.Fatalf("review counts: %+v", n)
	}
	c.call(400, "POST", fmt.Sprintf("/review/%d/resolve", dupItem), map[string]any{"action": "noSuchAction"})
	at = c.mark()
	c.call(200, "POST", fmt.Sprintf("/review/%d/resolve", dupItem), map[string]any{"action": "keepBoth"})
	c.sent(at, "review", `{"action":"resolved","itemIds":[%d]}`, dupItem)
	// keepBoth: the item leaves the queue, both books stay.
	for _, it := range decode[struct{ Items []ReviewItem }](t, c.call(200, "GET", "/review", nil)).Items {
		if it.Id == dupItem {
			t.Errorf("review item %d still queued after keepBoth", dupItem)
		}
	}
	if n := decode[BookPage](t, c.call(200, "GET", "/books", nil)).Total; n != 3 {
		t.Errorf("books after keepBoth: %d, want 3", n)
	}
	c.call(404, "POST", "/review/999999/resolve", map[string]any{"action": "keepBoth"})

	// ---- shelves ----
	shelfSent := func(since int64, action string, ids ...int64) {
		t.Helper()
		list, _ := json.Marshal(ids)
		c.sent(since, "shelves", `{"action":%q,"shelfIds":%s}`, action, list)
	}
	at = c.mark()
	manual := decode[Shelf](t, c.call(201, "POST", "/shelves", map[string]any{"name": "Beach", "kind": "manual", "bookIds": []int64{harbour}}))
	shelfSent(at, "created", manual.Id)
	smart := decode[Shelf](t, c.call(201, "POST", "/shelves", map[string]any{"name": "Reading now", "kind": "smart",
		"filter": map[string]any{"status": "reading"}}))
	c.call(400, "POST", "/shelves", map[string]any{"name": "", "kind": "manual"})
	listed := decode[Shelf](t, c.call(201, "POST", "/shelves", map[string]any{"name": "Up next", "kind": "smart",
		"filter": map[string]any{"hardcoverListId": 999999}}))
	if listed.Filter == nil || listed.Filter.HardcoverListId == nil || *listed.Filter.HardcoverListId != 999999 || listed.BookCount != 0 {
		t.Errorf("shelf on an unknown Hardcover list: %+v", listed)
	}
	if got := decode[BookPage](t, c.call(200, "GET", "/books?hardcoverListId=999999", nil)); got.Total != 0 {
		t.Errorf("unknown Hardcover list matches %d books", got.Total)
	}
	c.call(200, "GET", "/library/counts?hardcoverListId=999999", nil)
	c.call(204, "DELETE", fmt.Sprintf("/shelves/%d", listed.Id), nil)
	c.call(400, "POST", "/shelves", map[string]any{"name": "Beach", "kind": "manual"}) // names are unique
	c.call(200, "GET", "/shelves", nil)
	shelfOrder := func() string {
		var names []string
		for _, s := range decode[struct{ Items []Shelf }](t, c.call(200, "GET", "/shelves", nil)).Items {
			names = append(names, s.Name)
		}
		return strings.Join(names, ", ")
	}
	if got := shelfOrder(); got != "Beach, Reading now" {
		t.Errorf("shelves as created: %s", got)
	}
	at = c.mark()
	c.call(200, "PUT", "/shelves/order", map[string]any{"shelfIds": []int64{smart.Id, manual.Id}})
	shelfSent(at, "order", smart.Id, manual.Id)
	if got := shelfOrder(); got != "Reading now, Beach" {
		t.Errorf("shelves after PUT order: %s, want Reading now, Beach", got)
	}
	c.call(200, "GET", fmt.Sprintf("/shelves/%d", smart.Id), nil)
	c.call(404, "GET", "/shelves/999999", nil)
	at = c.mark()
	c.call(200, "PATCH", fmt.Sprintf("/shelves/%d", manual.Id), map[string]any{"description": "Holiday reads", "sort": "shelf"})
	shelfSent(at, "updated", manual.Id)
	if sh := decode[Shelf](t, c.call(200, "GET", fmt.Sprintf("/shelves/%d", manual.Id), nil)); sh.Description == nil || *sh.Description != "Holiday reads" {
		t.Errorf("shelf description after PATCH: %v", sh.Description)
	}
	shelfBooks := func() []int64 {
		var ids []int64
		for _, b := range decode[BookPage](t, c.call(200, "GET", fmt.Sprintf("/books?shelfId=%d&sort=shelf", manual.Id), nil)).Items {
			ids = append(ids, b.Id)
		}
		return ids
	}
	c.call(404, "PATCH", "/shelves/999999", map[string]any{"name": "x"})
	at = c.mark()
	c.call(200, "POST", fmt.Sprintf("/shelves/%d/books", manual.Id), map[string]any{"bookIds": []int64{lighthouse}})
	shelfSent(at, "books", manual.Id)
	if got := fmt.Sprint(shelfBooks()); got != fmt.Sprint([]int64{harbour, lighthouse}) {
		t.Errorf("shelf after add: %s, want [harbour lighthouse] = %v", got, []int64{harbour, lighthouse})
	}
	at = c.mark()
	c.call(200, "POST", fmt.Sprintf("/shelves/%d/books/move", manual.Id), map[string]any{"bookIds": []int64{lighthouse}, "before": harbour})
	shelfSent(at, "books", manual.Id)
	if got := fmt.Sprint(shelfBooks()); got != fmt.Sprint([]int64{lighthouse, harbour}) {
		t.Errorf("shelf after move: %s, want lighthouse before harbour", got)
	}
	at = c.mark()
	c.call(200, "POST", fmt.Sprintf("/shelves/%d/books/remove", manual.Id), map[string]any{"bookIds": []int64{lighthouse}})
	shelfSent(at, "books", manual.Id)
	if got := fmt.Sprint(shelfBooks()); got != fmt.Sprint([]int64{harbour}) {
		t.Errorf("shelf after remove: %s, want only harbour", got)
	}
	c.call(400, "POST", fmt.Sprintf("/shelves/%d/books", smart.Id), map[string]any{"bookIds": []int64{lighthouse}}) // smart shelves have no manual books
	c.call(404, "POST", "/shelves/999999/books", map[string]any{"bookIds": []int64{lighthouse}})
	c.call(404, "POST", "/shelves/999999/books/remove", map[string]any{"bookIds": []int64{lighthouse}})
	c.call(404, "POST", "/shelves/999999/books/move", map[string]any{"bookIds": []int64{lighthouse}})
	c.call(200, "GET", fmt.Sprintf("/books/%d/shelves", harbour), nil)
	c.call(404, "GET", "/books/999999/shelves", nil)
	c.call(200, "GET", fmt.Sprintf("/books?shelfId=%d&sort=shelf", manual.Id), nil)

	// ---- Hardcover ----
	c.call(200, "GET", "/hardcover", nil)
	c.call(409, "POST", "/hardcover/refresh", nil) // no token yet
	c.call(409, "POST", fmt.Sprintf("/hardcover/duplicates/%d/check", lighthouse), nil)
	upNext := fmt.Sprintf("/books/%d/up-next", harbour)
	if u := decode[BookUpNext](t, c.call(200, "GET", upNext, nil)); u.On || u.Available {
		t.Errorf("up next without a token: %+v", u)
	}
	c.call(409, "PUT", upNext, nil)
	c.call(409, "DELETE", upNext, nil)
	c.call(400, "PUT", "/hardcover/token", map[string]any{"token": ""})
	at = c.mark()
	tokenJob := decode[Job](t, c.call(202, "PUT", "/hardcover/token", map[string]any{"token": "Bearer good-token"}))
	c.sent(at, "hardcover", `{"what":"status"}`)
	if j := env.waitJob(tokenJob.Id); j.Status != Done {
		t.Fatalf("Hardcover refresh after setting the token: %+v", j)
	}
	refresh := decode[Job](t, c.call(202, "POST", "/hardcover/refresh", nil))
	c.waitDone(refresh.Id, "Hardcover refresh")
	lists := decode[struct{ Items []HardcoverList }](t, c.call(200, "GET", "/hardcover/lists", nil))
	if len(lists.Items) == 0 {
		t.Fatal("no Hardcover lists cached after the refresh")
	}
	c.call(200, "GET", fmt.Sprintf("/hardcover/lists/%d", lists.Items[0].Id), nil)
	c.call(404, "GET", "/hardcover/lists/999999", nil)
	c.call(200, "GET", "/hardcover/user-books?status=reading", nil)
	c.call(200, "GET", "/hardcover/books/501", nil)
	c.call(404, "GET", "/hardcover/books/999999", nil)
	c.call(200, "GET", "/hardcover/search?q=lighthouse", nil)
	c.call(200, "GET", "/hardcover/matches", nil)
	c.call(200, "GET", "/hardcover/matches?state=linked&limit=10&offset=0", nil)
	match := decode[Job](t, c.call(202, "POST", "/hardcover/matches", map[string]any{"bookIds": []int64{lighthouse}}))
	c.waitDone(match.Id, "Hardcover match")
	c.call(200, "GET", fmt.Sprintf("/hardcover/matches/%d", lighthouse), nil)
	c.call(404, "GET", "/hardcover/matches/999999", nil)
	at = c.mark()
	c.call(200, "PUT", fmt.Sprintf("/hardcover/matches/%d", lighthouse), map[string]any{"hardcoverBookId": 501})
	c.sent(at, "hardcover", `{"what":"matches","bookIds":[%d]}`, lighthouse)
	lighthouseChanged(at)
	if m := decode[HardcoverMatch](t, c.call(200, "GET", fmt.Sprintf("/hardcover/matches/%d", lighthouse), nil)); m.State != "confirmed" || m.HardcoverBookId == nil || *m.HardcoverBookId != 501 {
		t.Errorf("match after choosing 501: state %q book %v, want confirmed 501", m.State, m.HardcoverBookId)
	}
	c.call(404, "PUT", "/hardcover/matches/999999", map[string]any{"hardcoverBookId": 501})

	// Up next by hand; this book is not on Hardcover, so it waits here.
	at = c.mark()
	if u := decode[BookUpNext](t, c.call(200, "PUT", upNext, nil)); !u.On || !u.Available || u.Waiting == nil || *u.Waiting != "link" {
		t.Errorf("up next before the book is linked: %+v", u)
	}
	c.sent(at, "hardcover", `{"what":"upNext","bookIds":[%d]}`, harbour)
	if u := decode[BookUpNext](t, c.call(200, "DELETE", upNext, nil)); u.On || u.Waiting != nil {
		t.Errorf("up next after taking it off: %+v", u)
	}
	c.call(404, "GET", "/books/999999/up-next", nil)
	c.call(404, "PUT", "/books/999999/up-next", nil)
	c.call(404, "DELETE", "/books/999999/up-next", nil)
	meta := c.call(200, "GET", "/hardcover/metadata", nil)
	c.call(200, "PUT", "/hardcover/metadata", json.RawMessage(meta))
	c.call(400, "PUT", "/hardcover/metadata", map[string]any{"title": "sometimes"})
	metaJob := decode[Job](t, c.call(202, "PUT", fmt.Sprintf("/books/%d/metadata", lighthouse), map[string]any{"source": "file"}))
	c.waitDone(metaJob.Id, "metadata source switch")
	if b := decode[Book](t, c.call(200, "GET", fmt.Sprintf("/books/%d", lighthouse), nil)); b.MetadataSource == nil || *b.MetadataSource != "file" {
		t.Errorf("metadata source after switching to file: %v", b.MetadataSource)
	}
	c.call(404, "PUT", "/books/999999/metadata", map[string]any{"source": "file"})

	// ---- details and covers set by hand ----
	detailsPath := fmt.Sprintf("/books/%d/details", lighthouse)
	before := decode[BookDetails](t, c.call(200, "GET", detailsPath, nil))
	if len(before.Edited) != 0 || before.Values.Title == nil {
		t.Errorf("details before any edit: %+v", before)
	}
	at = c.mark()
	edited := decode[BookDetails](t, c.call(200, "PATCH", detailsPath, map[string]any{"set": map[string]any{
		"title": "By Hand", "authors": []string{"Ada Example", "Ben Sample"}, "series": map[string]any{"name": "Coast", "index": 2.5}, "pageCount": 321,
		"subtitle": "Sub", "description": "<b>Bold</b>", "publishedDate": "1999-05", "publisher": "Pub", "language": "de", "isbn": "0547773749"}}))
	lighthouseChanged(at)
	if len(edited.Edited) != 10 || *edited.Automatic.Title != *before.Values.Title {
		t.Errorf("after an edit: %+v", edited)
	}
	if b := decode[Book](t, c.call(200, "GET", fmt.Sprintf("/books/%d", lighthouse), nil)); b.Title != "By Hand" || len(b.Authors) != 2 || b.Series == nil ||
		b.Series.Name != "Coast" || *b.Series.Index != 2.5 || *b.PageCount != 321 || *b.Isbn != "9780547773742" || *b.Language != "de" || *b.Publisher != "Pub" ||
		*b.PublishedDate != "1999-05" || *b.Subtitle != "Sub" || !strings.Contains(*b.Description, "<b>Bold</b>") {
		t.Errorf("book after an edit: %+v", b)
	}
	c.call(400, "PATCH", detailsPath, map[string]any{"set": map[string]any{"title": " "}})
	c.call(400, "PATCH", detailsPath, map[string]any{"reset": []string{"rating"}})
	after := decode[BookDetails](t, c.call(200, "PATCH", detailsPath, map[string]any{"reset": edited.Edited}))
	if fmt.Sprint(len(after.Edited), *after.Values.Title) != fmt.Sprint(0, *before.Values.Title) {
		t.Errorf("after the reset: %+v", after)
	}
	c.call(404, "GET", "/books/999999/details", nil)
	c.call(404, "PATCH", "/books/999999/details", map[string]any{"set": map[string]any{"title": "X"}})

	coversPath := fmt.Sprintf("/books/%d/covers", lighthouse)
	list := decode[BookCovers](t, c.call(200, "GET", coversPath, nil))
	if !list.Linked || list.Choice != "automatic" || len(list.Items) != 3 || list.Items[0].Source != "file" || !list.Items[0].Current ||
		*list.Items[2].EditionId != 9 || *list.Items[2].Language != "German" {
		t.Errorf("covers: %+v", list)
	}
	c.send(200, "GET", strings.TrimPrefix(list.Items[0].Url, "/api"), "", nil)
	fileCoverWhileAnotherIsShown(t, c, lighthouse, strings.TrimPrefix(list.Items[0].Url, "/api"))
	coverJob := decode[Job](t, c.call(202, "PUT", coversPath, map[string]any{"source": "file"}))
	c.waitDone(coverJob.Id, "choosing the file's cover")
	if got := decode[BookCovers](t, c.call(200, "GET", coversPath, nil)); got.Choice != "file" {
		t.Errorf("cover choice %q, want file", got.Choice)
	}
	c.waitDone(decode[Job](t, c.call(202, "PUT", coversPath, map[string]any{"source": "automatic"})).Id, "automatic cover")
	c.call(400, "PUT", coversPath, map[string]any{"source": "hardcover", "imageUrl": "https://example.com/x.jpg"})
	c.call(404, "GET", "/books/999999/covers", nil)
	c.call(404, "PUT", "/books/999999/covers", map[string]any{"source": "automatic"})
	c.call(200, "GET", "/hardcover/sync", nil)
	settings := c.call(200, "GET", "/hardcover/sync/settings", nil)
	c.call(200, "POST", "/hardcover/sync/preview", json.RawMessage(settings))
	var set map[string]any
	_ = json.Unmarshal(settings, &set)
	set["enabled"] = true
	set["push"] = "manual"
	at = c.mark()
	c.call(200, "PUT", "/hardcover/sync/settings", set)
	c.sent(at, "hardcover", `{"what":"sync"}`)
	if got := decode[HardcoverSyncSettings](t, c.call(200, "GET", "/hardcover/sync/settings", nil)); !got.Enabled || got.Push != "manual" {
		t.Errorf("sync settings after PUT: enabled %v push %q, want true manual", got.Enabled, got.Push)
	}
	set["push"] = "sometimes"
	c.call(400, "PUT", "/hardcover/sync/settings", set)
	c.call(400, "POST", "/hardcover/sync/preview", set)
	if got := decode[HardcoverSyncSettings](t, c.call(200, "GET", "/hardcover/sync/settings", nil)); got.Push != "manual" {
		t.Errorf("a refused PUT changed the stored push setting to %q", got.Push)
	}
	syncJob := decode[Job](t, c.call(202, "POST", "/hardcover/sync/run", nil))
	c.waitDone(syncJob.Id, "Hardcover sync run")
	c.call(200, "GET", "/hardcover/sync/log?limit=20", nil)
	// A conflict is decided on the values it was shown with.
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := env.srv.Store.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	var hcID int64
	if err := env.srv.Store.R.QueryRowContext(ctx, `SELECT coalesce(hardcover_id, 0) FROM books WHERE id = ?`, lighthouse).Scan(&hcID); err != nil || hcID == 0 {
		t.Fatalf("the book is not linked: %d %v", hcID, err)
	}
	exec(`INSERT INTO hc_sync_conflicts (book_id, field, library_value, hardcover_value, detected_at) VALUES (?, 'rating', 'old', 'old', ?)`, lighthouse, time.Now().UTC())
	exec(`INSERT INTO review_items (kind, book_id, reason, created_at) VALUES ('hardcover.conflict', ?, 'both', ?)`, lighthouse, time.Now().UTC())
	conflicts := decode[struct{ Items []HardcoverSyncConflict }](t, c.call(200, "GET", "/hardcover/sync/conflicts", nil)).Items
	waiting := decode[struct{ Items []ReviewItem }](t, c.call(200, "GET", "/review?kind=hardcover.conflict", nil)).Items
	if len(conflicts) != 1 || len(waiting) != 1 {
		t.Fatalf("conflicts %+v, review items %+v; want one each", conflicts, waiting)
	}
	c.call(409, "POST", fmt.Sprintf("/review/%d/resolve", waiting[0].Id), map[string]any{"action": "keepLibrary",
		"seen": []map[string]any{{"field": conflicts[0].Field, "libraryValue": conflicts[0].LibraryValue, "hardcoverValue": conflicts[0].HardcoverValue}}})
	c.call(200, "GET", "/hardcover/duplicates", nil)
	c.waitDone(decode[Job](t, c.call(202, "POST", fmt.Sprintf("/hardcover/duplicates/%d/check", lighthouse), nil)).Id, "duplicate check")
	c.call(404, "POST", "/hardcover/duplicates/999999/check", nil)
	c.call(200, "GET", "/hardcover/sync/one-sided?limit=10", nil)
	c.call(200, "GET", "/hardcover/goals", nil)

	// ---- home ----
	c.call(200, "GET", "/home/reading", nil)
	c.call(200, "GET", "/home/rediscover?count=3&offset=0", nil)
	c.call(200, "GET", "/home/on-this-day?yearsAgo=1", nil)
	c.call(200, "GET", "/home/finished?year=2026", nil)
	c.call(200, "GET", "/home/stats?days=30", nil)

	// ---- stats pages ----
	for _, path := range []string{"month", "month?month=2026-01", "year", "year?year=2025", "years", "habits", "habits?year=0",
		"books", "books?year=0", "taste", "taste?year=0", "goal", "goal?year=2025"} {
		c.call(200, "GET", "/stats/"+path, nil)
	}
	for _, path := range []string{"month?month=2026-13", "month?month=9999-01", "year?year=0", "year?year=9999", "habits?year=9999",
		"books?year=9999", "taste?year=9999", "goal?year=0"} {
		c.call(400, "GET", "/stats/"+path, nil)
	}
	mark := c.mark()
	c.call(204, "PUT", "/stats/listened", map[string]any{"bookId": lighthouse, "listened": true})
	c.sent(mark, "library", `{"action":"updated","bookIds":[%d],"reading":true}`, lighthouse)
	c.call(400, "PUT", "/stats/listened", map[string]any{"listened": true})
	c.call(400, "PUT", "/stats/listened", map[string]any{"bookId": lighthouse, "hardcoverBookId": hcID, "listened": true})
	c.call(404, "PUT", "/stats/listened", map[string]any{"bookId": 999999, "listened": true})
	c.call(404, "PUT", "/stats/listened", map[string]any{"hardcoverBookId": 999999, "listened": true})
	mark = c.mark()
	c.call(204, "PUT", "/stats/listened", map[string]any{"hardcoverBookId": hcID, "listened": false})
	c.sent(mark, "hardcover", `{"what":"userBooks"}`)

	c.call(200, "GET", "/home/streak?weeks=4", nil)
	sources := decode[ListHomeListSources200JSONResponse](t, c.call(200, "GET", "/home/hardcover-lists", nil))
	if len(sources.Items) == 0 {
		t.Fatalf("no home list sources: %+v", sources)
	}
	c.call(200, "GET", "/home/hardcover-list?source="+url.QueryEscape(sources.Items[0].Key)+"&limit=5", nil)
	c.call(404, "GET", "/home/hardcover-list?source=list:999999", nil)

	// ---- Kobo ----
	c.call(200, "GET", "/kobo", nil)
	// Away from the defaults (both on) first, then highlights on again.
	for _, highlights := range []bool{false, true} {
		at = c.mark()
		c.call(200, "PUT", "/kobo/settings", map[string]any{"proxyStore": false, "highlights": highlights})
		c.sent(at, "kobo", `{"what":"settings"}`)
		if ks := decode[KoboStatus](t, c.call(200, "GET", "/kobo", nil)).Settings; ks.ProxyStore || ks.Highlights == nil || *ks.Highlights != highlights {
			t.Errorf("kobo settings after PUT: %+v, want proxyStore false, highlights %v", ks, highlights)
		}
	}
	marks := func(want ...int) {
		t.Helper()
		ks := decode[KoboStatus](t, c.call(200, "GET", "/kobo", nil)).Settings
		if ks.ReadingMinutes == nil || ks.RereadMinutes == nil || *ks.ReadingMinutes != want[0] || *ks.RereadMinutes != want[1] {
			t.Errorf("minutes until a look is reading: %+v, want %v", ks, want)
		}
	}
	marks(5, 30)
	c.call(200, "PUT", "/kobo/settings", map[string]any{"proxyStore": false, "readingMinutes": 10, "rereadMinutes": 45})
	marks(10, 45)
	c.call(400, "PUT", "/kobo/settings", map[string]any{"proxyStore": false, "readingMinutes": 0})
	c.call(400, "PUT", "/kobo/settings", map[string]any{"proxyStore": false, "rereadMinutes": 241})
	c.call(200, "PUT", "/kobo/settings", map[string]any{"proxyStore": false}) // left out: unchanged
	marks(10, 45)
	webHighlights := func(mode string, book int64) {
		t.Helper()
		ks := decode[KoboStatus](t, c.call(200, "GET", "/kobo", nil)).Settings
		var id int64
		if ks.WebHighlightsBookId != nil {
			id = *ks.WebHighlightsBookId
		}
		if ks.WebHighlights == nil || string(*ks.WebHighlights) != mode || id != book {
			t.Errorf("web highlights to the Kobo: %v for book %d, want %s for %d", ks.WebHighlights, id, mode, book)
		}
	}
	webHighlights("off", 0)
	c.call(200, "PUT", "/kobo/settings", map[string]any{"proxyStore": true, "webHighlights": "all"})
	webHighlights("all", 0)
	for _, bad := range []map[string]any{{"webHighlights": "some"}, {"webHighlights": "book"}, {"webHighlights": "book", "webHighlightsBookId": 999999}} {
		bad["proxyStore"] = true
		c.call(400, "PUT", "/kobo/settings", bad)
	}
	webHighlights("all", 0)
	c.call(200, "PUT", "/kobo/settings", map[string]any{"proxyStore": true, "webHighlights": "book", "webHighlightsBookId": lighthouse})
	webHighlights("book", lighthouse)
	c.call(200, "PUT", "/kobo/settings", map[string]any{"proxyStore": false}) // left out: unchanged
	webHighlights("book", lighthouse)
	c.call(200, "PUT", "/kobo/settings", map[string]any{"proxyStore": false, "webHighlights": "off"})
	webHighlights("off", 0)

	// A longer look into a read book asks whether it is read again.
	exec(`UPDATE reading_states SET status = 'read', progress = 1, finished_at = '2026-06-01 10:00:00+00:00' WHERE book_id = ?`, lighthouse)
	exec(`INSERT INTO kobo_reading (book_id, status, progress_percent, last_modified) VALUES (?1, 'Reading', 20, ?2)
		ON CONFLICT (book_id) DO UPDATE SET status = 'Reading', progress_percent = 20, last_modified = ?2`, lighthouse, time.Now().UTC())
	exec(`INSERT INTO kobo_looks (book_id, at, minutes, progress) VALUES (?, ?, 50, 0.2)`, lighthouse, time.Date(2026, 12, 3, 15, 0, 0, 0, time.Local).UTC())
	exec(`INSERT INTO review_items (kind, book_id, created_at) VALUES ('reading.reread', ?, ?)`, lighthouse, time.Now().UTC())
	asked := decode[struct{ Items []ReviewItem }](t, c.call(200, "GET", "/review?kind=reading.reread", nil)).Items
	if len(asked) != 1 || asked[0].Look == nil || asked[0].Look.Day.String() != "2026-12-03" || asked[0].Look.Minutes != 50 ||
		!slices.Equal(asked[0].Actions, []string{"reread", "justLooking"}) {
		t.Fatalf("question about a reread: %+v", asked)
	}
	c.call(400, "POST", fmt.Sprintf("/review/%d/resolve", asked[0].Id), map[string]any{"action": "skip"})
	c.call(200, "POST", fmt.Sprintf("/review/%d/resolve", asked[0].Id), map[string]any{"action": "reread"})
	if b := decode[Book](t, c.call(200, "GET", fmt.Sprintf("/books/%d", lighthouse), nil)); b.Status != "reading" || b.Progress == nil || *b.Progress != 0.2 {
		t.Errorf("after yes: status %v at %v, want reading at 0.2", b.Status, b.Progress)
	}

	devicesSent := func(since int64) {
		t.Helper()
		c.sent(since, "kobo", `{"what":"devices"}`)
	}
	at = c.mark()
	dev := decode[KoboDevice](t, c.call(201, "POST", "/kobo/devices", map[string]any{"name": "Test Kobo"}))
	devicesSent(at)
	at = c.mark()
	c.call(200, "PATCH", fmt.Sprintf("/kobo/devices/%d", dev.Id), map[string]any{"name": "Renamed Kobo"})
	devicesSent(at)
	if ds := decode[KoboStatus](t, c.call(200, "GET", "/kobo", nil)).Devices; len(ds) != 1 || ds[0].Name != "Renamed Kobo" {
		t.Errorf("kobo devices after rename: %+v", ds)
	}
	c.call(404, "PATCH", "/kobo/devices/999999", map[string]any{"name": "x"})
	at = c.mark()
	c.call(200, "POST", fmt.Sprintf("/kobo/devices/%d/reset", dev.Id), nil)
	devicesSent(at)
	c.call(404, "POST", "/kobo/devices/999999/reset", nil)
	c.call(200, "GET", "/kobo/activity?books=5&log=5", nil)
	c.call(200, "GET", "/system/info", nil)
	c.call(200, "GET", "/system/processor", nil)
	c.call(202, "POST", "/kobo/kepub/convert", map[string]any{"force": false})

	// ---- highlights ----
	note := "a note"
	raw, _ := json.Marshal(map[string]any{"id": "contract-1", "type": "note", "highlightedText": "counted the waves",
		"noteText": note, "clientLastModifiedUtc": "2026-12-01T10:00:00Z",
		"location": map[string]any{"span": map[string]any{"chapterFilename": "OEBPS/text.xhtml", "startPath": "span#kobo\\.1\\.1"}}})
	if _, err := env.srv.Highlights.FromKobo(ctx, dev.Id, lighthouse, []json.RawMessage{raw}); err != nil {
		t.Fatal(err)
	}
	hl := decode[struct{ Items []Highlight }](t, c.call(200, "GET", fmt.Sprintf("/highlights?bookId=%d&sort=newest&limit=10", lighthouse), nil))
	if len(hl.Items) != 1 {
		t.Fatalf("highlights: %+v", hl)
	}
	hid := hl.Items[0].Id
	if src := hl.Items[0].Source; src != ReadingSourceKobo {
		t.Errorf("source of a highlight from the Kobo: %q", src)
	}
	c.call(200, "GET", "/highlights?kinds=note&kinds=highlight&starred=false&q=waves", nil)
	c.call(200, "GET", "/highlights/summary", nil)
	c.call(200, "GET", "/highlights/widget?mode=quote", nil)
	c.call(200, "GET", "/highlights/widget?mode=stats", nil)
	c.call(200, "GET", "/highlights/settings", nil)
	// Away from the defaults (off, private), and back before a highlight is
	// starred, so that nothing is sent by itself below.
	hlSettings := func(quotes, privacy string) {
		t.Helper()
		if hs := decode[HighlightSettings](t, c.call(200, "GET", "/highlights/settings", nil)); string(hs.HardcoverQuotes) != quotes || string(hs.HardcoverPrivacy) != privacy {
			t.Errorf("highlight settings: %+v, want %s/%s", hs, quotes, privacy)
		}
	}
	hlSettings("off", "private")
	at = c.mark()
	c.call(200, "PUT", "/highlights/settings", map[string]any{"hardcoverQuotes": "starred", "hardcoverPrivacy": "followers"})
	c.sent(at, "highlights", `{"bookIds":[]}`)
	hlSettings("starred", "followers")
	c.call(400, "PUT", "/highlights/settings", map[string]any{"hardcoverQuotes": "loud", "hardcoverPrivacy": "public"})
	hlSettings("starred", "followers")
	c.call(200, "PUT", "/highlights/settings", map[string]any{"hardcoverQuotes": "off", "hardcoverPrivacy": "private"})
	hlSettings("off", "private")
	highlightSent := func(since int64) {
		t.Helper()
		c.sent(since, "highlights", `{"bookIds":[%d]}`, lighthouse)
	}
	listHL := func(query string) []Highlight {
		return decode[struct{ Items []Highlight }](t, c.call(200, "GET", "/highlights"+query, nil)).Items
	}
	at = c.mark()
	c.call(200, "PATCH", fmt.Sprintf("/highlights/%d", hid), map[string]any{"starred": true})
	highlightSent(at)
	if h := listHL(fmt.Sprintf("?bookId=%d", lighthouse)); len(h) != 1 || !h[0].Starred {
		t.Errorf("highlight after starring: %+v", h)
	}
	c.call(404, "PATCH", "/highlights/999999", map[string]any{"starred": true})
	at = c.mark()
	c.call(204, "DELETE", fmt.Sprintf("/highlights/%d", hid), nil)
	highlightSent(at)
	if h := listHL(fmt.Sprintf("?bookId=%d", lighthouse)); len(h) != 0 {
		t.Errorf("deleted highlight still listed: %+v", h)
	}
	if h := listHL("?trash=true"); len(h) != 1 || h[0].Id != hid {
		t.Errorf("trash after delete: %+v, want the deleted highlight", h)
	}
	at = c.mark()
	c.call(200, "POST", fmt.Sprintf("/highlights/%d/restore", hid), nil)
	highlightSent(at)
	if h := listHL(fmt.Sprintf("?bookId=%d", lighthouse)); len(h) != 1 || h[0].Id != hid {
		t.Errorf("highlight not back after restore: %+v", h)
	}
	c.call(404, "POST", "/highlights/999999/restore", nil)
	// One highlight to Hardcover by hand, and off again.
	onHC := fmt.Sprintf("/highlights/%d/hardcover", hid)
	for range 2 { // the second changes nothing
		if h := decode[Highlight](t, c.call(200, "POST", onHC, nil)); !h.OnHardcover || !h.HardcoverLinked || h.HardcoverSentAt == nil {
			t.Errorf("after sending to Hardcover: %+v", h)
		}
	}
	env.hc.mu.Lock()
	added := env.hc.calls["AddQuote"]
	env.hc.mu.Unlock()
	if added != 1 {
		t.Errorf("sent to Hardcover %d times, want once", added)
	}
	if h := decode[Highlight](t, c.call(200, "DELETE", onHC, nil)); h.OnHardcover || h.HardcoverSentAt != nil {
		t.Errorf("after taking it off Hardcover: %+v", h)
	}
	c.call(404, "POST", "/highlights/999999/hardcover", nil)
	c.call(404, "DELETE", "/highlights/999999/hardcover", nil)
	// A new token whose account was not fetched yet: quotes wait (409).
	env.srv.Hardcover.Client.SetToken("another-token")
	c.call(409, "POST", onHC, nil)
	c.call(409, "DELETE", onHC, nil)
	env.srv.Hardcover.Client.SetToken("good-token")
	setLink := func(hcID any) {
		if _, err := env.srv.Store.W.ExecContext(ctx, `UPDATE books SET hardcover_id = ? WHERE id = ?`, hcID, lighthouse); err != nil {
			t.Fatal(err)
		}
	}
	setLink(nil)
	c.call(409, "POST", onHC, nil)
	setLink(502) // the fake Hardcover refuses this one
	c.call(502, "POST", onHC, nil)
	setLink(501)
	c.call(404, "DELETE", "/highlights/999999", nil)
	koboDB := filepath.Join(t.TempDir(), "KoboReader.sqlite")
	makeKoboDB(t, koboDB, "file:///mnt/onboard/nothing.kepub.epub")
	dbBytes, _ := os.ReadFile(koboDB)
	ct, body := multipartBody("file", map[string][]byte{"KoboReader.sqlite": dbBytes})
	c.send(200, "POST", "/highlights/import", ct, body)
	ct, body = multipartBody("file", map[string][]byte{"KoboReader.sqlite": []byte("not a database")})
	c.send(400, "POST", "/highlights/import", ct, body)

	// ---- search ----
	c.waitIndexed(lighthouse)
	c.call(200, "GET", "/search?q=light", nil)
	c.call(200, "GET", "/search?q=ada&kind=author&limit=3", nil)
	c.call(200, "GET", "/search/text?q=waves&offset=0&limit=5", nil)
	c.call(200, "GET", fmt.Sprintf("/books/%d/text-search?q=lighthouse&limit=5", lighthouse), nil)
	c.call(404, "GET", "/books/999999/text-search?q=x", nil)
	c.call(400, "GET", "/search", nil) // q is required
	c.call(400, "GET", "/search/text", nil)
	c.call(400, "GET", fmt.Sprintf("/books/%d/text-search", lighthouse), nil)
	c.call(400, "GET", "/hardcover/search", nil)

	// ---- logs ----
	c.call(200, "GET", "/logs?limit=20", nil)
	c.call(200, "GET", "/logs?level=info&area=IMP&q=Imported", nil)
	c.call(200, "GET", "/logs/settings", nil)
	c.call(200, "PUT", "/logs/settings", map[string]any{"level": "debug"})
	c.call(400, "PUT", "/logs/settings", map[string]any{"level": "chatty"})
	if ls := decode[LogSettings](t, c.call(200, "GET", "/logs/settings", nil)); ls.Level != "debug" {
		t.Errorf("log level after PUT debug (and a refused PUT): %q", ls.Level)
	}

	// ---- uploads (multipart) ----
	at = c.mark()
	env.uploadBooks(map[string][]byte{"tide.epub": sampleBook("Tide Tables", "Cara Case", "", color.RGBA{5, 90, 90, 255})})
	var uploaded BookPage
	env.must(200, "GET", "/api/books?q=Tide", nil, &uploaded)
	if len(uploaded.Items) != 1 {
		t.Fatalf("the new upload: %+v", uploaded)
	}
	c.sent(at, "library", `{"action":"added","bookIds":[%d]}`, uploaded.Items[0].Id)
	ct, body = multipartBody("files", map[string][]byte{"notes.txt": []byte("plain text")})
	c.send(202, "POST", "/uploads?duplicates=review", ct, body)
	c.send(400, "POST", "/uploads", "multipart/form-data; boundary=x", []byte("--x--\r\n"))

	// ---- deletions last ----
	at = c.mark()
	c.call(204, "DELETE", fmt.Sprintf("/shelves/%d", manual.Id), nil)
	shelfSent(at, "deleted", manual.Id)
	c.call(404, "GET", fmt.Sprintf("/shelves/%d", manual.Id), nil)
	c.call(404, "DELETE", fmt.Sprintf("/shelves/%d", manual.Id), nil)
	at = c.mark()
	c.call(204, "DELETE", fmt.Sprintf("/kobo/devices/%d", dev.Id), nil)
	devicesSent(at)
	c.call(404, "DELETE", fmt.Sprintf("/kobo/devices/%d", dev.Id), nil)
	c.call(200, "DELETE", "/hardcover/token", nil)
	c.call(409, "POST", "/hardcover/refresh", nil) // the token is gone
	at = c.mark()
	c.call(204, "DELETE", fmt.Sprintf("/books/%d", harbour), nil)
	c.sent(at, "library", `{"action":"removed","bookIds":[%d]}`, harbour)
	c.call(404, "DELETE", fmt.Sprintf("/books/%d", harbour), nil)
	c.call(200, "POST", "/books/delete-preview", map[string]any{"bookIds": []int64{lighthouse, 999999}})
	c.call(200, "POST", "/books/delete", map[string]any{"bookIds": []int64{lighthouse, 999999}})
	c.call(400, "POST", "/books/delete", map[string]any{"bookIds": []int64{}})

	// ---- everything in the spec was exercised ----
	c.readerContent()
	c.readerPlace()
	c.readerHighlights()
	c.requireAllOperations("streamEvents") // the SSE stream has its own test
}

// eventSchemas maps the SSE event names to their payload schemas
// (EventEnvelope in the spec; `ping` has no schema, data {}).
var eventSchemas = map[string]string{
	"hello": "HelloEvent", "job": "JobEvent", "library": "LibraryEvent", "prefs": "PrefsEvent",
	"review": "ReviewEvent", "resync": "ResyncEvent", "hardcover": "HardcoverEvent", "kobo": "KoboEvent",
	"shelves": "ShelfEvent", "log": "LogEvent", "highlights": "HighlightsEvent", "place": "PlaceEvent",
}

// checkEvents validates every event published since `since` against its
// schema, and requires the named events to have been sent at least once:
// the UI never polls, so a change it is not told about stays stale.
func (c *contract) checkEvents(since int64, required ...string) {
	c.t.Helper()
	replay, resync, _, cancel := c.env.srv.Events.Subscribe(since)
	cancel()
	if resync {
		c.t.Fatal("too many events to check them all (the replay buffer overflowed)")
	}
	seen := map[string]int{}
	for _, ev := range replay {
		seen[ev.Name]++
		name, ok := eventSchemas[ev.Name]
		if !ok {
			c.t.Errorf("event %q is not one of the events in api/openapi.yaml", ev.Name)
			continue
		}
		sref := c.doc.Components.Schemas[name]
		if sref == nil {
			c.t.Fatalf("schema %s missing from the spec", name)
		}
		var v any
		if err := json.Unmarshal(ev.Data, &v); err != nil {
			c.t.Errorf("event %s: data is not JSON: %s", ev.Name, ev.Data)
			continue
		}
		if err := sref.Value.VisitJSON(v); err != nil {
			c.t.Errorf("event %s does not match %s: %v\ndata: %s", ev.Name, name, err, clip(ev.Data))
		}
	}
	c.t.Logf("checked %d events: %v", len(replay), seen)
	for _, name := range required {
		if seen[name] == 0 {
			c.t.Errorf("no %q event was published during the contract run", name)
		}
	}
}

// mark waits until no job is waiting or running and every KEPUB is current,
// so that background work cannot send the message a change should send, and
// returns the id of the newest live event.
func (c *contract) mark() int64 {
	c.t.Helper()
	ctx := context.Background()
	c.env.waitFor("the background work to end", func() bool {
		var jobs struct{ Items []Job }
		c.env.must(200, "GET", "/api/jobs?status=queued,running", nil, &jobs)
		if len(jobs.Items) > 0 {
			return false
		}
		ids, err := c.env.st.BookIDs(ctx)
		if err != nil {
			c.t.Fatal(err)
		}
		books, err := c.env.st.LoadBookMeta(ctx, ids)
		if err != nil {
			c.t.Fatal(err)
		}
		return !slices.ContainsFunc(books, kepub.Stale)
	})
	return c.env.srv.Events.LastID()
}

// sent requires a live event with this name and data since mark: the UI never
// polls, so a change it is not told about stays stale on every open page.
func (c *contract) sent(mark int64, name, data string, args ...any) {
	c.t.Helper()
	data = fmt.Sprintf(data, args...)
	replay, _, _, cancel := c.env.srv.Events.Subscribe(mark)
	cancel()
	var want any
	if err := json.Unmarshal([]byte(data), &want); err != nil {
		c.t.Fatalf("expected event data %s: %v", data, err)
	}
	var got []string
	for _, ev := range replay {
		if ev.Name != name {
			continue
		}
		var v any
		if err := json.Unmarshal(ev.Data, &v); err == nil && reflect.DeepEqual(v, want) {
			return
		}
		got = append(got, string(ev.Data))
	}
	c.t.Errorf("no %q event %s; %q events sent: %s", name, data, name, got)
}

// waitDone waits for a job and requires it to have succeeded: a job that
// ended in failed or canceled is a broken feature, not a finished one.
func (c *contract) waitDone(id int64, what string) {
	c.t.Helper()
	if j := c.env.waitJob(id); j.Status != Done {
		c.t.Errorf("%s: job ended %s, want done: %+v", what, j.Status, j)
	}
}

// waitIndexed waits until the text index has the book (search inside books).
func (c *contract) waitIndexed(bookID int64) {
	c.t.Helper()
	c.env.waitFor("the text index", func() bool {
		ok, err := c.env.srv.Content.Indexed(context.Background(), bookID)
		return err == nil && ok
	})
}

func (c *contract) requireAllOperations(elsewhere ...string) {
	c.t.Helper()
	var missing []string
	for _, p := range c.doc.Paths.InMatchingOrder() {
		for _, op := range c.doc.Paths.Value(p).Operations() {
			if !c.hit[op.OperationID] && !contains(elsewhere, op.OperationID) {
				missing = append(missing, op.OperationID)
			}
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		c.t.Errorf("operations without a successful, spec-conforming call in the contract test: %s", strings.Join(missing, ", "))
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

// smallCover: size=small is a smaller picture; while it is not made yet the
// thumbnail stands in, and no browser keeps that one.
func smallCover(t *testing.T, c *contract, book int64) {
	t.Helper()
	info, err := c.env.st.RQ.GetBookCoverInfo(context.Background(), book)
	if err != nil {
		t.Fatal(err)
	}
	get := func() (string, string) {
		res, err := http.Get(fmt.Sprintf("%s/api/books/%d/cover?v=%d&size=small", c.env.ts.URL, book, info.CoverVersion))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b), res.Header.Get("Cache-Control")
	}
	small, thumb := c.env.paths.CoverPath(info.Uuid, "small"), c.env.paths.CoverPath(info.Uuid, "thumb")
	want, err := os.ReadFile(small)
	if err != nil {
		t.Fatal(err)
	}
	if got, cache := get(); got != string(want) || !strings.Contains(cache, "immutable") {
		t.Errorf("small cover: %d bytes, want %d; Cache-Control %q", len(got), len(want), cache)
	}
	if err := os.Remove(small); err != nil {
		t.Fatal(err)
	}
	standIn, err := os.ReadFile(thumb)
	if err != nil {
		t.Fatal(err)
	}
	if got, cache := get(); got != string(standIn) || cache != "no-cache" {
		t.Errorf("small cover not made yet: %d bytes, want the thumbnail's %d; Cache-Control %q", len(got), len(standIn), cache)
	}
	if err := os.WriteFile(small, want, 0o644); err != nil {
		t.Fatal(err)
	}
}

// fileCoverWhileAnotherIsShown: size=file is the picture kept from the book
// file, not the one shown.
func fileCoverWhileAnotherIsShown(t *testing.T, c *contract, book int64, url string) {
	t.Helper()
	ctx := context.Background()
	info, err := c.env.st.RQ.GetBookCoverInfo(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	kept := c.env.paths.CoverPath(info.Uuid, "file")
	old, readErr := os.ReadFile(kept)
	if err := os.WriteFile(kept, []byte("the file's own"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := func(on int) {
		if _, err := c.env.st.W.ExecContext(ctx, "UPDATE book_metadata SET hc_cover = ? WHERE book_id = ?", on, book); err != nil {
			t.Fatal(err)
		}
	}
	set(1)
	if got := c.send(200, "GET", url, "", nil); string(got) != "the file's own" {
		t.Errorf("size=file while Hardcover's cover is shown: %d bytes, want the file's own", len(got))
	}
	set(0)
	if got := c.send(200, "GET", url, "", nil); string(got) == "the file's own" {
		t.Error("size=file while the file's cover is shown: want the shown one")
	}
	if readErr == nil {
		err = os.WriteFile(kept, old, 0o644)
	} else {
		err = os.Remove(kept)
	}
	if err != nil {
		t.Fatal(err)
	}
}
