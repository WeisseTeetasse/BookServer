package hardcover

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Adding a quote is not repeated when its answer is lost (Hardcover may have it), but is after a rate limit.
func TestAddQuoteNotRepeated(t *testing.T) {
	t.Parallel()
	var n, status atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(int(status.Load()))
			return
		}
		io.WriteString(w, `{"data":{"res":{"id":88,"errors":null}}}`)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL)
	c.Limiter = NewLimiter(1000, time.Second, 100)
	c.SetToken("x")
	q := Quotes{S: &Service{Client: c}}

	status.Store(502)
	if _, err := q.SaveQuote(context.Background(), 0, 300, "Line", 0, 3); err == nil || n.Load() != 1 {
		t.Errorf("after a server error: %v, %d requests, want an error after one", err, n.Load())
	}
	n.Store(0)
	status.Store(429)
	if id, err := q.SaveQuote(context.Background(), 0, 300, "Line", 0, 3); err != nil || id != 88 || n.Load() != 2 {
		t.Errorf("after a rate limit: %d %v, %d requests", id, err, n.Load())
	}
}

// Only the account's own quotes of that book with that text are looked up.
func TestFindQuotes(t *testing.T) {
	f := newSyncFixture(t)
	execSQL(t, f.st, `INSERT INTO settings (key, value, updated_at) VALUES (?, '{"id":42,"username":"reader"}', ?)`, keyUser, t0)
	var vars map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		vars = req.Variables
		io.WriteString(w, `{"data":{"reading_journals":[{"id":5},{"id":6}]}}`)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL)
	c.SetToken("x")
	f.svc.Client = c
	ids, err := Quotes{S: f.svc}.FindQuotes(context.Background(), 300, "Line")
	if err != nil || fmt.Sprint(ids) != "[5 6]" {
		t.Fatalf("%v %v", ids, err)
	}
	if vars["uid"] != 42.0 || vars["book"] != 300.0 || vars["text"] != "Line" {
		t.Errorf("asked for %v", vars)
	}
}

// A change Hardcover does not confirm adds the quote again only when the entry is really gone.
func TestChangedQuoteNotAddedTwice(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		update, exists string
		added          bool
	}{
		"error without id":     {`{"id":0,"errors":"invalid input"}`, `[{"id":11}]`, false},
		"no answer, still on":  {`null`, `[{"id":11}]`, false},
		"no answer, gone":      {`null`, `[]`, true},
		"null lookup":          {`null`, `null`, false},
		"no answer, no lookup": {`null`, ``, false},
	} {
		var adds atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				OperationName string `json:"operationName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch {
			case req.OperationName == "UpdateQuote":
				fmt.Fprintf(w, `{"data":{"res":%s}}`, tc.update)
			case req.OperationName == "AddQuote":
				adds.Add(1)
				io.WriteString(w, `{"data":{"res":{"id":12,"errors":null}}}`)
			case tc.exists != "":
				fmt.Fprintf(w, `{"data":{"reading_journals":%s}}`, tc.exists)
			default:
				io.WriteString(w, `{"errors":[{"message":"test: no answer"}]}`)
			}
		}))
		t.Cleanup(srv.Close)
		c := NewClient(srv.URL)
		c.Limiter = NewLimiter(1000, time.Second, 100)
		c.SetToken("x")
		id, err := Quotes{S: &Service{Client: c}}.SaveQuote(context.Background(), 11, 300, "Line", 0, 3)
		if tc.added && (err != nil || id != 12 || adds.Load() != 1) || !tc.added && (err == nil || adds.Load() != 0) {
			t.Errorf("%s: id %d err %v, added %d times", name, id, err, adds.Load())
		}
	}
}
