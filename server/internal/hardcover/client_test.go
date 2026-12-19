package hardcover

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL)
	c.Limiter = NewLimiter(1000, time.Second, 100)
	c.SetToken("Bearer  hc_pat_test ")
	return c
}

func TestClientAuthAndQuota(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer hc_pat_test" {
			t.Errorf("auth header %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"operationName":"BookServerMe"`) {
			t.Errorf("body %s", body)
		}
		w.Header().Set("X-Ratelimit-Daily-Limit", "5000")
		w.Header().Set("X-Ratelimit-Daily-Remaining", "4321")
		w.Header().Set("X-Ratelimit-Daily-Reset", "1797379200")
		io.WriteString(w, `{"data":{"me":[{"id":100001,"username":"tester"}]}}`)
	})
	u, err := c.Me(context.Background())
	if err != nil || u.ID != 100001 || u.Username != "tester" {
		t.Fatalf("me: %v %+v", err, u)
	}
	q := c.Quota()
	if !q.Known || q.DailyRemaining != 4321 || q.DailyReset.Unix() != 1797379200 {
		t.Fatalf("quota: %+v", q)
	}
}

// Without a token the client sends nothing and says so.
func TestClientNeedsToken(t *testing.T) {
	c := NewClient("http://127.0.0.1:1")
	if _, err := c.Me(context.Background()); !errors.Is(err, ErrNoToken) {
		t.Errorf("no token: %v", err)
	}
}

func TestClientRetriesRateLimit(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `{"data":{"me":{"id":1,"username":"x"}}}`)
	})
	u, err := c.Me(context.Background())
	if err != nil || u.ID != 1 || calls.Load() != 2 {
		t.Fatalf("retry: %v %+v calls=%d", err, u, calls.Load())
	}
}

func TestClientDailyQuotaStopsBackgroundWork(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-Ratelimit-Daily-Limit", "5000")
		w.Header().Set("X-Ratelimit-Daily-Remaining", "10")
		w.Header().Set("X-Ratelimit-Daily-Reset", "4102444800") // 2100
		io.WriteString(w, `{"data":{"me":{"id":1,"username":"x"},"books":[]}}`)
	})
	ctx := context.Background()
	if _, err := c.Me(ctx); err != nil { // interactive, learns the quota
		t.Fatal(err)
	}
	if _, err := c.Books(ctx, Background, []int64{1}); !errors.Is(err, ErrDailyQuota) {
		t.Fatalf("background under reserve: %v", err)
	}
	if _, err := c.Books(ctx, Interactive, []int64{1}); err != nil {
		t.Fatalf("interactive still allowed: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLimiter(60, time.Minute, 5) // 1 per second, burst 5, background keeps 2
	l.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if d := l.take(Background); d != 0 {
			t.Fatalf("background %d waited %v", i, d)
		}
	}
	if d := l.take(Background); d <= 0 {
		t.Fatalf("background should wait to leave the reserve")
	}
	for i := 0; i < 2; i++ {
		if d := l.take(Interactive); d != 0 {
			t.Fatalf("interactive %d waited %v", i, d)
		}
	}
	if d := l.take(Interactive); d <= 0 || d > time.Second {
		t.Fatalf("empty bucket wait %v", d)
	}
	now = now.Add(time.Second)
	if d := l.take(Interactive); d != 0 {
		t.Fatalf("refilled: %v", d)
	}
	l.Backoff(5 * time.Second)
	if d := l.take(Interactive); d < 4*time.Second {
		t.Fatalf("backoff: %v", d)
	}
}

func TestNormalizeToken(t *testing.T) {
	for in, want := range map[string]string{
		"hc_pat_x":          "hc_pat_x",
		" Bearer hc_pat_x ": "hc_pat_x",
		"bearer   abc":      "abc",
		"":                  "",
	} {
		if got := NormalizeToken(in); got != want {
			t.Errorf("NormalizeToken(%q) = %q", in, got)
		}
	}
}

// BS-22: a read whose answer is lost (server error after Hardcover added
// it) is not sent again, so Hardcover never gets it twice.
func TestInsertReadNotRepeatedAfterLostAnswer(t *testing.T) {
	var inserts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if inserts.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		io.WriteString(w, `{"data":{"insert_user_book_read":{"id":7,"error":null}}}`)
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	c.Limiter = NewLimiter(1000, time.Second, 100)
	c.SetToken("good")
	if _, err := c.InsertUserBookRead(context.Background(), 1, map[string]any{"started_at": "2026-12-01"}); err == nil {
		t.Error("a lost answer was taken for success")
	}
	if n := inserts.Load(); n != 1 {
		t.Errorf("the insert was sent %d times", n)
	}
}
