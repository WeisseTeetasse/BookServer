package hardcover

// hcGate sits between the sync and the fake Hardcover shelf in every
// syncFixture (f.gate). It does nothing until a test asks, and then makes
// Hardcover's timing exact instead of hoping for it:
//
//   - Hold: an answer worked out now (from the shelf as it is now) reaches
//     the server only when the test says so: a slow or late answer that
//     arrives after other work.
//   - LoseAnswer: the shelf applies a change, but the server gets an error
//     back, as when an answer is lost on the way.
//   - Rewrite: change what the shelf is asked (how Hardcover would store it).
//   - Replace: answer something else entirely.
//
// Old answers after a change (Hardcover showing an entry as it was for a
// while) are the shelf's own: set f.shelf.stale to the number of fetches of
// an entry that still show it as before the last update.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type hcGate struct {
	inner http.Handler

	mu      sync.Mutex
	holds   map[string]*heldAnswer // by operation name, for its next call
	rewrite func(op string, vars map[string]any)
	replace func(op string, vars map[string]any) (answer string, ok bool)
}

type heldAnswer struct {
	held    chan struct{} // closed when the answer is worked out and waiting
	release chan struct{} // closed by the test to let it go
}

func newGate(inner http.Handler) *hcGate {
	return &hcGate{inner: inner, holds: map[string]*heldAnswer{}}
}

// Hold holds the answer to the next call of op. held is closed once the
// shelf has answered (the answer reflects the shelf at that moment);
// release sends it on. release must be called (t.Cleanup does it too).
func (g *hcGate) Hold(t *testing.T, op string) (held <-chan struct{}, release func()) {
	t.Helper()
	h := &heldAnswer{held: make(chan struct{}), release: make(chan struct{})}
	g.mu.Lock()
	g.holds[op] = h
	g.mu.Unlock()
	var once sync.Once
	release = func() { once.Do(func() { close(h.release) }) }
	t.Cleanup(release)
	return h.held, release
}

// Rewrite changes the variables of each request before the shelf sees it;
// nil stops rewriting.
func (g *hcGate) Rewrite(fn func(op string, vars map[string]any)) {
	g.mu.Lock()
	g.rewrite = fn
	g.mu.Unlock()
}

// Replace answers a request with answer instead of the shelf's, when ok;
// the shelf still handles the request. nil stops replacing.
func (g *hcGate) Replace(fn func(op string, vars map[string]any) (answer string, ok bool)) {
	g.mu.Lock()
	g.replace = fn
	g.mu.Unlock()
}

// LoseAnswer: the next call of op for which match says yes is applied by
// the shelf, but the server gets an error answer instead of the result.
func (g *hcGate) LoseAnswer(op string, match func(vars map[string]any) bool) {
	lost := false
	g.Replace(func(o string, vars map[string]any) (string, bool) {
		if lost || o != op || (match != nil && !match(vars)) {
			return "", false
		}
		lost = true
		return `{"errors":[{"message":"test: answer lost on the way"}]}`, true
	})
}

func (g *hcGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	_ = json.Unmarshal(body, &req)
	op, _ := req["operationName"].(string)
	vars, _ := req["variables"].(map[string]any)

	g.mu.Lock()
	hold := g.holds[op]
	delete(g.holds, op)
	rewrite, replace := g.rewrite, g.replace
	g.mu.Unlock()

	if rewrite != nil && vars != nil {
		rewrite(op, vars)
		body, _ = json.Marshal(req)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	rec := httptest.NewRecorder()
	g.inner.ServeHTTP(rec, r)
	if hold != nil {
		close(hold.held)
		<-hold.release
	}
	if replace != nil {
		g.mu.Lock() // replace may keep state of its own
		out, ok := replace(op, vars)
		g.mu.Unlock()
		if ok {
			io.WriteString(w, out)
			return
		}
	}
	w.WriteHeader(rec.Code)
	w.Write(rec.Body.Bytes())
}

// newGatedFixture is a syncFixture and its gate.
func newGatedFixture(t *testing.T) (*syncFixture, *hcGate) {
	t.Helper()
	f := newSyncFixture(t)
	return f, f.gate
}
