package hardcover

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Client error handling (docs/hardcover.md "Limits"; client.go): token
// refusals, 429 and Retry-After, GraphQL errors, broken answers, timeouts,
// the daily quota guard and the request spacing.

// countingClient is a client against h that counts the requests.
func countingClient(t *testing.T, h http.HandlerFunc) (*Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	})
	return c, &n
}

// An expired or invalid token is ErrUnauthorized however Hardcover says it, and is not retried.
func TestClientTokenRefusals(t *testing.T) {
	gql := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }
	}
	cases := map[string]http.HandlerFunc{
		"401":                 func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"expired jwt":         gql(`{"errors":[{"message":"Could not verify JWT: JWTExpired","extensions":{"code":"invalid-jwt"}}]}`),
		"bad jwt":             gql(`{"errors":[{"message":"Could not verify JWT: JWSError","extensions":{"code":"invalid-jwt"}}]}`),
		"bad header":          gql(`{"errors":[{"message":"Malformed Authorization header","extensions":{"code":"invalid-headers"}}]}`),
		"access denied":       gql(`{"errors":[{"message":"not allowed","extensions":{"code":"access-denied"}}]}`),
		"message only":        gql(`{"errors":[{"message":"Unauthorized"}]}`),
		"no account (me: [])": gql(`{"data":{"me":[]}}`),
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			c, n := countingClient(t, h)
			if _, err := c.Me(context.Background()); !errors.Is(err, ErrUnauthorized) {
				t.Errorf("err %v, want ErrUnauthorized", err)
			}
			if n.Load() != 1 {
				t.Errorf("%d requests, want 1 (no retry)", n.Load())
			}
		})
	}
}

// A 403 refuses one request, not the token (Hardcover's API docs): it is an
// error with Hardcover's reason in it, not retried, and the sync goes on.
func TestClientForbiddenIsNotTheToken(t *testing.T) {
	for name, body := range map[string]string{
		"missing scope": `{"error":"insufficient_scope","error_description":"needs another scope"}`,
		"a proxy":       `<html>Attention required</html>`,
	} {
		t.Run(name, func(t *testing.T) {
			c, n := countingClient(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, body, http.StatusForbidden) })
			_, err := c.Me(context.Background())
			if err == nil || errors.Is(err, ErrUnauthorized) || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), body) {
				t.Errorf("err %v", err)
			}
			if n.Load() != 1 {
				t.Errorf("%d requests, want 1", n.Load())
			}
		})
	}
}

// HTTP 429 is retried after the delay Retry-After names.
func TestClientRetryAfterIsWaited(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var times []time.Time
	c, _ := countingClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		first := len(times) == 1
		mu.Unlock()
		if first {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `{"data":{"me":[{"id":7,"username":"x"}]}}`)
	})
	u, err := c.Me(context.Background())
	if err != nil || u.ID != 7 {
		t.Fatalf("me: %v %+v", err, u)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(times) != 2 {
		t.Fatalf("%d requests, want 2", len(times))
	}
	if gap := times[1].Sub(times[0]); gap < 950*time.Millisecond {
		t.Errorf("retried after %v, want about 1 s", gap)
	}
}

// A server that keeps answering 429 ends in ErrRateLimited after maxAttempts requests.
func TestClientGivesUpOnPersistent429(t *testing.T) {
	t.Parallel()
	c, n := countingClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	if _, err := c.Me(context.Background()); !errors.Is(err, ErrRateLimited) {
		t.Errorf("err %v, want ErrRateLimited", err)
	}
	if int(n.Load()) != maxAttempts {
		t.Errorf("%d requests, want %d", n.Load(), maxAttempts)
	}
}

// A GraphQL throttle error pauses the limiter about 10 s before the next try.
func TestClientThrottleErrorBacksOff(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{"Throttled: slow down", "Rate limit exceeded", "Too Many Requests"} {
		t.Run(msg, func(t *testing.T) {
			c, n := countingClient(t, func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, `{"errors":[{"message":"`+msg+`"}]}`)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, err := c.Books(ctx, Interactive, []int64{1})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("err %v, want the deadline (waiting to retry)", err)
			}
			if time.Since(start) > 5*time.Second || n.Load() != 1 {
				t.Errorf("%d requests in %v", n.Load(), time.Since(start))
			}
			if d := c.Limiter.take(Interactive); d < 9*time.Second {
				t.Errorf("limiter paused for %v, want about 10 s", d)
			}
		})
	}
}

// Other GraphQL errors come back as *GraphQLError with all messages and the code, not retried.
func TestClientGraphQLErrorIsReturned(t *testing.T) {
	c, n := countingClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"errors":[{"message":"field 'x' not found","extensions":{"code":"validation-failed"}},{"message":"second problem"}]}`)
	})
	_, err := c.Books(context.Background(), Background, []int64{1})
	var ge *GraphQLError
	if !errors.As(err, &ge) || ge.Code != "validation-failed" || len(ge.Messages) != 2 ||
		!strings.Contains(err.Error(), "field 'x' not found") || !strings.Contains(err.Error(), "second problem") {
		t.Errorf("err %#v", err)
	}
	if n.Load() != 1 {
		t.Errorf("%d requests", n.Load())
	}
}

// Broken answers are errors (not silently empty results) and are not retried.
func TestClientMalformedAnswers(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"not json": func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `<html>oops</html>`) },
		"empty":    func(w http.ResponseWriter, r *http.Request) {},
		"wrong shape": func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"data":{"books":{"id":1}}}`)
		},
		"404": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no such endpoint", http.StatusNotFound) },
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			c, n := countingClient(t, h)
			books, err := c.Books(context.Background(), Background, []int64{1})
			if err == nil || errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrRateLimited) {
				t.Errorf("err %v (books %+v)", err, books)
			}
			if n.Load() != 1 {
				t.Errorf("%d requests, want 1", n.Load())
			}
		})
	}
}

// A server error (5xx) is retried.
func TestClientRetriesServerError(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	c, n := countingClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		io.WriteString(w, `{"data":{"me":[{"id":9,"username":"x"}]}}`)
	})
	u, err := c.Me(context.Background())
	if err != nil || u.ID != 9 || n.Load() != 2 {
		t.Errorf("me: %v %+v after %d requests", err, u, n.Load())
	}
}

// A hanging server is bounded by the context deadline.
func TestClientHangingServerEndsAtDeadline(t *testing.T) {
	t.Parallel()
	stop := make(chan struct{})
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) }) // runs before srv.Close
	c := NewClient(srv.URL)
	c.Limiter = NewLimiter(1000, time.Second, 100)
	c.SetToken("x")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Me(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err %v, want the deadline", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v", d)
	}
	if n.Load() != 1 {
		t.Errorf("%d requests", n.Load())
	}
}

// Retry-After in seconds or as an HTTP date, capped at 5 minutes; unreadable values use the default.
func TestParseRetryAfter(t *testing.T) {
	def := 10 * time.Second
	for in, want := range map[string]time.Duration{
		"7": 7 * time.Second, "0": 0, " 3 ": 3 * time.Second, "600": 5 * time.Minute,
		"": def, "soon": def, "-5": def,
	} {
		if got := parseRetryAfter(in, def); got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
	future := time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(future, def); got < 28*time.Second || got > 31*time.Second {
		t.Errorf("date 30 s ahead: %v", got)
	}
	if got := parseRetryAfter(time.Now().Add(time.Hour).UTC().Format(http.TimeFormat), def); got != 5*time.Minute {
		t.Errorf("date an hour ahead: %v", got)
	}
	if got := parseRetryAfter(time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat), def); got != time.Second {
		t.Errorf("date in the past: %v", got)
	}
}

// Background work stops below 250 requests left, interactive work at 0; a passed reset lifts the guard.
func TestDailyQuotaGuard(t *testing.T) {
	future := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		remaining int
		reset     time.Time
		prio      Priority
		stopped   bool
	}{
		{251, future, Background, false},
		{249, future, Background, true},
		{0, future, Background, true},
		{1, future, Interactive, false},
		{0, future, Interactive, true},
		{0, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Background, false}, // the day is over
	}
	for _, c := range cases {
		cl := NewClient("")
		cl.quota = Quota{DailyLimit: 5000, DailyRemaining: c.remaining, DailyReset: c.reset, Known: true}
		if got := cl.quotaExhausted(c.prio); got != c.stopped {
			t.Errorf("remaining %d prio %d reset %v: stopped %v, want %v", c.remaining, c.prio, c.reset.Year(), got, c.stopped)
		}
	}
	if cl := NewClient(""); cl.quotaExhausted(Background) {
		t.Error("unknown quota stops work")
	}
}

// The limiter never overdraws Hardcover's bucket (60 a minute, bursts of 10).
func TestClientLimiterStaysUnderHardcoverLimit(t *testing.T) {
	for _, prio := range []Priority{Interactive, Background} {
		l := NewClient("").Limiter
		now := time.Unix(1_000_000, 0)
		l.now = func() time.Time { return now }
		hc, last, sent := 10.0, now, 0
		for now.Before(time.Unix(1_000_000, 0).Add(5 * time.Minute)) {
			if d := l.take(prio); d > 0 {
				now = now.Add(d + time.Microsecond) // a timer fires a little after d
				continue
			}
			hc = min(10, hc+now.Sub(last).Seconds())
			last = now
			hc--
			sent++
			if hc < -1e-9 {
				t.Fatalf("prio %d: request %d at +%v exceeds Hardcover's limit", prio, sent, now.Sub(time.Unix(1_000_000, 0)))
			}
		}
		if sent < 5*50 { // and it is not needlessly slow
			t.Errorf("prio %d: only %d requests in 5 minutes", prio, sent)
		}
	}
}

// Waiting for the limiter ends with the context.
func TestLimiterWaitEndsWithContext(t *testing.T) {
	t.Parallel()
	l := NewLimiter(1, time.Hour, 1)
	if err := l.Wait(context.Background(), Interactive); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := l.Wait(ctx, Interactive); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err %v", err)
	}
}

// take either consumes a token and says go (0) or says how long to wait, per its doc comment.
func TestLimiterTakeConsumesWhenItSaysGo(t *testing.T) {
	l := NewLimiter(55, time.Minute, 8)
	start := time.Unix(1_000_000, 0)
	now := start
	l.now = func() time.Time { return now }
	sent := 0
	for i := 0; i < 1000 && now.Before(start.Add(10*time.Second)); i++ {
		if d := l.take(Interactive); d > 0 {
			now = now.Add(d)
			continue
		}
		sent++
	}
	if limit := 8 + 10*55/60 + 1; sent > limit { // the burst plus 55 a minute
		t.Errorf("%d requests let through in 10 s, at most %d allowed", sent, limit)
	}
}
