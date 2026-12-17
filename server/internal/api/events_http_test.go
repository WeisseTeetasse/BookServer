package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"bookserver/internal/events"
)

// sseEvent is one parsed Server-Sent Event.
type sseEvent struct {
	ID   string
	Name string
	Data string
}

// sseStream reads events from GET /api/events.
type sseStream struct {
	t      *testing.T
	res    *http.Response
	events chan sseEvent
	cancel context.CancelFunc
}

func openStream(t *testing.T, base string, lastID string) *sseStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/events", nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	s := &sseStream{t: t, res: res, events: make(chan sseEvent, 64), cancel: cancel}
	go func() {
		defer close(s.events)
		sc := bufio.NewScanner(res.Body)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.Name != "" {
					s.events <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, "id: "):
				ev.ID = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				ev.Name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.Data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	t.Cleanup(func() { cancel(); res.Body.Close() })
	return s
}

func (s *sseStream) next() sseEvent {
	s.t.Helper()
	select {
	case ev, ok := <-s.events:
		if !ok {
			s.t.Fatal("event stream ended")
		}
		return ev
	case <-time.After(5 * time.Second):
		s.t.Fatal("no event within 5 s")
	}
	return sseEvent{}
}

func newStreamServer(t *testing.T) (*Server, *httptest.Server, context.CancelFunc) {
	t.Helper()
	closing, stop := context.WithCancel(context.Background())
	srv := &Server{Events: events.NewBroker(), Version: "test", Closing: closing}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { stop(); ts.Close() })
	return srv, ts, stop
}

// GET /api/events (spec): text/event-stream; a `hello` first with the last
// event id; each event has an increasing id, its name and JSON data.
func TestEventStreamDeliversEvents(t *testing.T) {
	srv, ts, _ := newStreamServer(t)
	s := openStream(t, ts.URL, "")
	if ct := s.res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	hello := s.next()
	if hello.Name != "hello" {
		t.Fatalf("first event %q, want hello", hello.Name)
	}
	var h HelloEvent
	if err := json.Unmarshal([]byte(hello.Data), &h); err != nil || h.Version != "test" || h.LastEventId != srv.Events.LastID() {
		t.Fatalf("hello data %s (%v)", hello.Data, err)
	}

	srv.Events.Publish("library", LibraryEvent{Action: LibraryEventActionAdded, BookIds: []int64{7}})
	srv.Events.Publish("review", map[string]any{"action": "added"})
	a, b := s.next(), s.next()
	if a.Name != "library" || b.Name != "review" {
		t.Fatalf("events %q, %q", a.Name, b.Name)
	}
	var lib LibraryEvent
	if err := json.Unmarshal([]byte(a.Data), &lib); err != nil || lib.Action != LibraryEventActionAdded || len(lib.BookIds) != 1 || lib.BookIds[0] != 7 {
		t.Fatalf("library event data %s", a.Data)
	}
	idA, _ := strconv.ParseInt(a.ID, 10, 64)
	idB, _ := strconv.ParseInt(b.ID, 10, 64)
	if idA <= h.LastEventId || idB <= idA {
		t.Fatalf("ids not increasing: hello %d, %d, %d", h.LastEventId, idA, idB)
	}
}

// Spec: on reconnect the browser sends Last-Event-ID and the server replays
// what was missed (and nothing it already had).
func TestEventStreamReplaysAfterLastEventID(t *testing.T) {
	srv, ts, _ := newStreamServer(t)
	srv.Events.Publish("job", map[string]any{"n": 1})
	seen := srv.Events.LastID()
	srv.Events.Publish("job", map[string]any{"n": 2})
	srv.Events.Publish("library", map[string]any{"n": 3})

	s := openStream(t, ts.URL, strconv.FormatInt(seen, 10))
	if ev := s.next(); ev.Name != "hello" {
		t.Fatalf("first %q", ev.Name)
	}
	a, b := s.next(), s.next()
	if a.Data != `{"n":2}` || b.Data != `{"n":3}` || a.Name != "job" || b.Name != "library" {
		t.Fatalf("replay: %+v %+v", a, b)
	}
}

// Spec: if the server can no longer replay (the client was away too long,
// or the id is from an earlier run), it sends `resync`.
func TestEventStreamResyncWhenTooOld(t *testing.T) {
	srv, ts, _ := newStreamServer(t)
	srv.Events.Publish("job", map[string]any{"n": 1})
	s := openStream(t, ts.URL, "1") // an id far below anything this run made
	if ev := s.next(); ev.Name != "hello" {
		t.Fatalf("first %q", ev.Name)
	}
	if ev := s.next(); ev.Name != "resync" {
		t.Fatalf("second event %q, want resync", ev.Name)
	}
}

// Shutdown: open streams end when the server starts closing, so they do not
// hold up the shutdown.
func TestEventStreamEndsOnShutdown(t *testing.T) {
	_, ts, stop := newStreamServer(t)
	s := openStream(t, ts.URL, "")
	s.next() // hello
	stop()
	select {
	case _, ok := <-s.events:
		if ok {
			t.Fatal("got an event instead of the end of the stream")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream still open after shutdown began")
	}
}

// Everything under /api/ answers JSON, also for paths the API does not have,
// and malformed parameters are a 400 with the Error schema.
func TestUnknownAndMalformedRequests(t *testing.T) {
	env := newAPIEnv(t)
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/no-such-thing", 404},
		{"GET", "/api/books/not-a-number", 400},
		{"GET", "/api/books?limit=abc", 400},
		{"GET", "/api/books/1/cover?size=huge", 400},
	} {
		res, body := env.do(tc.method, tc.path, nil)
		if res.StatusCode != tc.status {
			t.Errorf("%s %s: %d, want %d: %s", tc.method, tc.path, res.StatusCode, tc.status, body)
			continue
		}
		var e Error
		if json.Unmarshal(body, &e) != nil || e.Error == "" {
			t.Errorf("%s %s: body is not an Error: %s", tc.method, tc.path, body)
		}
	}
}

// The spec is served at /api/openapi.json, for other UIs.
func TestSpecIsServed(t *testing.T) {
	env := newAPIEnv(t)
	var spec struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	env.must(200, "GET", "/api/openapi.json", nil, &spec)
	if !strings.HasPrefix(spec.OpenAPI, "3.") || spec.Paths["/books"] == nil || spec.Paths["/events"] == nil {
		t.Fatalf("spec: openapi %q, %d paths", spec.OpenAPI, len(spec.Paths))
	}
}
