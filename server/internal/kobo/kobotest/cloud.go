// Package kobotest has a pretend Kobo cloud for tests.
package kobotest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// SignIn is the only sign-in the cloud takes.
const SignIn = "Bearer device"

// Cloud keeps highlights as Kobo's reading services were seen to (firmware
// 4.38, 2026-12): an upload adds and changes only what it names, a deletion
// goes by id, everything taken gets the cloud's own time, a book's ETag
// changes with its highlights (W/"0" without any), checkforchanges names the
// books whose ETag is not the Kobo's, and lists come in pages.
type Cloud struct {
	*httptest.Server
	// Before is called ahead of every request but checkforchanges. true: it
	// answered in the cloud's place. After is called once the cloud has done
	// what was asked, before it answers; true: it answered.
	Before, After func(w http.ResponseWriter, r *http.Request) bool
	// Refuse gives the answer to an upload ("+id" or "-id") that the cloud
	// does not act on; 0: it does.
	Refuse func(change string) int
	// PageSize is the most highlights in one answer; 0: as many as asked for.
	PageSize int

	mu       sync.Mutex
	books    map[string][]map[string]any // by book uuid, in the order made
	versions map[string]int
	clock    time.Time
	log      []string
}

// NewCloud starts a cloud whose clock stands at now.
func NewCloud(t *testing.T, now time.Time) *Cloud {
	t.Helper()
	c := &Cloud{books: map[string][]map[string]any{}, versions: map[string]int{}, clock: now}
	c.Server = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.Close)
	return c
}

func (c *Cloud) serve(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v3/content/"), "/"), "/")
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	line := r.Method + " " + parts[0]
	if len(parts) == 2 {
		line = r.Method + " " + c.name(body)
	}
	c.log = append(c.log, strings.TrimSpace(line))
	c.mu.Unlock()
	if r.Header.Get("Authorization") != SignIn {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if parts[0] == "checkforchanges" {
		c.check(w, body)
		return
	}
	if c.Before != nil && c.Before(w, r) {
		return
	}
	switch r.Method {
	case http.MethodPatch:
		if c.Refuse != nil {
			c.mu.Lock()
			change := c.name(body)
			c.mu.Unlock()
			if status := c.Refuse(change); status != 0 {
				w.WriteHeader(status)
				return
			}
		}
		status := c.patch(parts[0], body)
		if c.After != nil && c.After(w, r) {
			return
		}
		w.WriteHeader(status)
	case http.MethodGet:
		c.list(w, r, parts[0])
	default:
		http.NotFound(w, r)
	}
}

// name sums an upload up: +id for a new or changed highlight, -id for a deletion.
func (c *Cloud) name(body []byte) string {
	var p upload
	_ = json.Unmarshal(body, &p)
	var out []string
	for _, a := range p.Updated {
		out = append(out, "+"+fmt.Sprint(a["id"]))
	}
	for _, id := range p.Deleted {
		out = append(out, "-"+id)
	}
	return strings.Join(out, " ")
}

type upload struct {
	Updated []map[string]any `json:"updatedAnnotations"`
	Deleted []string         `json:"deletedAnnotationIds"`
}

func (c *Cloud) check(w http.ResponseWriter, body []byte) {
	var asked []struct {
		ContentID string `json:"ContentId"`
		ETag      string `json:"etag"`
	}
	if json.Unmarshal(body, &asked) != nil {
		http.Error(w, "bad", http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := []string{}
	for _, a := range asked {
		if a.ETag != c.etag(a.ContentID) {
			changed = append(changed, a.ContentID)
		}
	}
	_ = json.NewEncoder(w).Encode(changed)
}

func (c *Cloud) etag(book string) string { return fmt.Sprintf(`W/"%d"`, c.versions[book]) }

func (c *Cloud) patch(book string, body []byte) int {
	var p upload
	if json.Unmarshal(body, &p) != nil {
		return http.StatusBadRequest
	}
	for _, a := range p.Updated {
		if id, _ := a["id"].(string); id == "" {
			return http.StatusBadRequest
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clock = c.clock.Add(time.Second)
	for _, a := range p.Updated {
		a["clientLastModifiedUtc"] = c.clock.UTC().Format("2006-01-02T15:04:05.0000000Z")
		a["context"], a["attachments"] = nil, map[string]any{}
		if i := c.find(book, a["id"]); i >= 0 {
			c.books[book][i] = a
		} else {
			c.books[book] = append(c.books[book], a)
		}
	}
	for _, id := range p.Deleted {
		if i := c.find(book, id); i >= 0 {
			c.books[book] = slices.Delete(c.books[book], i, i+1)
		}
	}
	c.versions[book]++
	return http.StatusNoContent
}

func (c *Cloud) find(book string, id any) int {
	return slices.IndexFunc(c.books[book], func(a map[string]any) bool { return a["id"] == id })
}

func (c *Cloud) list(w http.ResponseWriter, r *http.Request, book string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	from, _ := strconv.Atoi(r.URL.Query().Get("pageOffsetToken"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if c.PageSize > 0 {
		limit = min(limit, c.PageSize)
	}
	all := c.books[book]
	to := min(from+max(limit, 1), len(all))
	doc := map[string]any{"annotations": append([]map[string]any{}, all[from:to]...), "nextPageOffsetToken": nil}
	if to < len(all) {
		doc["nextPageOffsetToken"] = strconv.Itoa(to)
	}
	w.Header().Set("ETag", c.etag(book))
	_ = json.NewEncoder(w).Encode(doc)
}

// Put makes a highlight in the cloud, as if a Kobo had sent it earlier.
func (c *Cloud) Put(t *testing.T, book, annotation string) {
	t.Helper()
	if s := c.patch(book, []byte(`{"updatedAnnotations":[`+annotation+`]}`)); s != http.StatusNoContent {
		t.Fatalf("the cloud answered %d to %s", s, annotation)
	}
}

// Lose drops a highlight without anybody having deleted it.
func (c *Cloud) Lose(book, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := c.find(book, id); i >= 0 {
		c.books[book] = slices.Delete(c.books[book], i, i+1)
		c.versions[book]++
	}
}

// Raw is a highlight as the cloud has it, as JSON; "" when it has none such.
func (c *Cloud) Raw(book, id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := c.find(book, id)
	if i < 0 {
		return ""
	}
	out, _ := json.Marshal(c.books[book][i])
	return string(out)
}

// Has lists the book's highlights as "id" or "id (note)", in the order made.
func (c *Cloud) Has(book string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, a := range c.books[book] {
		s := fmt.Sprint(a["id"])
		if n, _ := a["noteText"].(string); n != "" {
			s += " (" + n + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// Calls lists the requests since the last time it was asked, such as "GET",
// "PATCH +id" and "POST checkforchanges".
func (c *Cloud) Calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.log
	c.log = nil
	return out
}
