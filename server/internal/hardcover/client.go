// Package hardcover talks to Hardcover (hardcover.app) and keeps a local
// cache of what BookServer needs from it: the user's lists, reading statuses
// and ratings, book details, and the matching of library books to Hardcover
// books. All network work runs in background jobs; API requests read the
// cache (interactive search is the one exception, and it is cached too).
//
// Layers:
//
//	client.go   GraphQL transport: auth, rate limit, retries, error mapping
//	remote.go   the queries we send and tolerant decoding of their answers
//	match.go    pure scoring of candidates against a library book
//	service.go  cache, settings, jobs and events; what internal/api calls
package hardcover

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultEndpoint is Hardcover's public GraphQL API.
const DefaultEndpoint = "https://api.hardcover.app/v1/graphql"

var (
	// ErrNoToken means no API token is configured.
	ErrNoToken = errors.New("hardcover: no API token configured")
	// ErrUnauthorized means Hardcover rejected the token (wrong or expired;
	// tokens last a year).
	ErrUnauthorized = errors.New("hardcover: token rejected")
	// ErrRateLimited means Hardcover kept answering 429 after retries.
	ErrRateLimited = errors.New("hardcover: rate limited")
	// ErrDailyQuota means background work stopped to keep the rest of the
	// daily request allowance (5000 a day) for interactive use.
	ErrDailyQuota = errors.New("hardcover: daily request allowance nearly used up")
)

// dailyReserve is how many of the daily requests background jobs leave for
// interactive use (searches, the review screen).
const dailyReserve = 250

// Quota is Hardcover's request allowance as its last response reported it.
type Quota struct {
	DailyLimit     int
	DailyRemaining int
	DailyReset     time.Time
	Known          bool
}

// GraphQLError is an error Hardcover returned in the "errors" array.
type GraphQLError struct {
	Messages []string
	Code     string
}

func (e *GraphQLError) Error() string {
	return "hardcover: " + strings.Join(e.Messages, "; ")
}

// Priority decides who waits when the rate limit is tight: interactive
// requests (a user typing a search) go ahead of background jobs.
type Priority int

const (
	Background Priority = iota
	Interactive
)

// Client sends GraphQL requests to Hardcover. It is safe for concurrent use;
// requests are spaced out by the limiter so we stay under Hardcover's limit
// (60 requests a minute with bursts of 10, and 5000 a day, as its
// RateLimit-Policy header says).
type Client struct {
	Endpoint  string
	HTTP      *http.Client
	UserAgent string
	Limiter   *Limiter

	// OnQuota, if set, is called whenever a response reported the allowance.
	// It must not block.
	OnQuota func()

	mu    sync.RWMutex
	token string
	quota Quota
}

// Quota returns the allowance Hardcover last reported.
func (c *Client) Quota() Quota {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.quota
}

// quotaAndToken is the allowance with the fingerprint of the token it belongs
// to, taken together.
func (c *Client) quotaAndToken() (Quota, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.quota, tokenFingerprint(c.token)
}

// noteQuota takes the allowance from the response to a request sent with
// token. An answer that arrives after the token changed tells about another
// account and is left out.
func (c *Client) noteQuota(token string, h http.Header) {
	limit, err1 := strconv.Atoi(h.Get("X-Ratelimit-Daily-Limit"))
	rem, err2 := strconv.Atoi(h.Get("X-Ratelimit-Daily-Remaining"))
	if err1 != nil || err2 != nil {
		return
	}
	q := Quota{DailyLimit: limit, DailyRemaining: rem, Known: true}
	if reset, err := strconv.ParseInt(h.Get("X-Ratelimit-Daily-Reset"), 10, 64); err == nil {
		q.DailyReset = time.Unix(reset, 0).UTC()
	}
	c.mu.Lock()
	if token != c.token {
		c.mu.Unlock()
		return
	}
	c.quota = q
	c.mu.Unlock()
	if c.OnQuota != nil {
		c.OnQuota()
	}
}

// restoreQuota sets the allowance saved before a restart.
func (c *Client) restoreQuota(q Quota) {
	c.mu.Lock()
	c.quota = q
	c.mu.Unlock()
}

// quotaExhausted reports whether a request of this priority must not run.
func (c *Client) quotaExhausted(prio Priority) bool {
	c.mu.RLock()
	q := c.quota
	c.mu.RUnlock()
	if !q.Known || (!q.DailyReset.IsZero() && time.Now().After(q.DailyReset)) {
		return false
	}
	if prio == Interactive {
		return q.DailyRemaining <= 0
	}
	return q.DailyRemaining <= dailyReserve
}

func NewClient(endpoint string) *Client {
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	return &Client{
		Endpoint:  endpoint,
		HTTP:      &http.Client{Timeout: 40 * time.Second}, // Hardcover cancels queries after 30 s
		UserAgent: "BookServer (self-hosted library)",
		Limiter:   NewLimiter(55, time.Minute, 8),
	}
}

// SetToken sets the API token. Hardcover's settings page shows it with or
// without a "Bearer " prefix depending on where it is copied from; both work.
func (c *Client) SetToken(token string) {
	c.mu.Lock()
	if token = NormalizeToken(token); token != c.token {
		c.quota = Quota{} // another account's
	}
	c.token = token
	c.mu.Unlock()
}

// TokenFingerprint identifies the token in use without revealing it ("" when
// none is set).
func (c *Client) TokenFingerprint() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return tokenFingerprint(c.token)
}

func (c *Client) HasToken() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token != ""
}

// NormalizeToken trims whitespace and a leading "Bearer ".
func NormalizeToken(t string) string {
	t = strings.TrimSpace(t)
	if len(t) > 7 && strings.EqualFold(t[:7], "bearer ") {
		t = strings.TrimSpace(t[7:])
	}
	return t
}

type gqlRequest struct {
	Query         string         `json:"query"`
	OperationName string         `json:"operationName,omitempty"`
	Variables     map[string]any `json:"variables,omitempty"`
}

type gqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message    string `json:"message"`
		Extensions struct {
			Code string `json:"code"`
		} `json:"extensions"`
	} `json:"errors"`
}

const maxAttempts = 4

// Do sends one GraphQL operation and decodes its "data" into out.
func (c *Client) Do(ctx context.Context, prio Priority, op, query string, vars map[string]any, out any) error {
	return c.do(ctx, prio, op, query, vars, out, true)
}

// DoOnce is Do for mutations that add something: when the answer is lost
// (connection, server error) it is not sent again, since Hardcover may have
// done it already. Requests refused by the rate limit are still retried.
func (c *Client) DoOnce(ctx context.Context, prio Priority, op, query string, vars map[string]any, out any) error {
	return c.do(ctx, prio, op, query, vars, out, false)
}

// pinnedToken is the token a context was bound to by Pin.
type pinnedToken struct{}

// Pin binds ctx to the token in use now: every request made with the
// returned context uses that token, even after SetToken changed it. One
// operation (a refresh, a comparison run, one quote) thereby talks to one
// account from start to end; it checks Pinned against TokenFingerprint to
// notice that the account changed meanwhile. A context pinned already keeps
// its token. The fingerprint is "" when no token is set.
func (c *Client) Pin(ctx context.Context) (context.Context, string) {
	if t, ok := ctx.Value(pinnedToken{}).(string); ok {
		return ctx, tokenFingerprint(t)
	}
	c.mu.RLock()
	token := c.token
	c.mu.RUnlock()
	return context.WithValue(ctx, pinnedToken{}, token), tokenFingerprint(token)
}

// Pinned is the fingerprint of the token ctx was pinned to ("" if none).
func Pinned(ctx context.Context) string {
	t, _ := ctx.Value(pinnedToken{}).(string)
	return tokenFingerprint(t)
}

func (c *Client) do(ctx context.Context, prio Priority, op, query string, vars map[string]any, out any, repeat bool) error {
	token, pinned := ctx.Value(pinnedToken{}).(string)
	if !pinned {
		c.mu.RLock()
		token = c.token
		c.mu.RUnlock()
	}
	if token == "" {
		return ErrNoToken
	}
	body, err := json.Marshal(gqlRequest{Query: query, OperationName: op, Variables: vars})
	if err != nil {
		return err
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if c.quotaExhausted(prio) {
			return ErrDailyQuota
		}
		if err := c.Limiter.Wait(ctx, prio); err != nil {
			return err
		}
		retryAfter, err := c.send(ctx, token, body, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if retryAfter < 0 || (retryAfter == 0 && !repeat) { // not retryable
			return err
		}
		if retryAfter == 0 {
			retryAfter = time.Duration(1<<attempt) * 2 * time.Second
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryAfter):
		}
	}
	return lastErr
}

// send makes one HTTP request. retryAfter < 0 means do not retry, 0 means
// retry with backoff, > 0 means retry after that long.
func (c *Client) send(ctx context.Context, token string, body []byte, out any) (retryAfter time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return -1, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		return 0, fmt.Errorf("hardcover: %w", err)
	}
	defer resp.Body.Close()
	c.noteQuota(token, resp.Header)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return 0, fmt.Errorf("hardcover: reading response: %w", err)
	}

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return -1, ErrUnauthorized
	case resp.StatusCode == http.StatusForbidden:
		// This request was refused, not the token: a bad one is a 401
		// (Hardcover's API docs, 2026-12-28). A proxy in front of Hardcover
		// says 403 too. The sync must not stop for good because of it.
		return -1, fmt.Errorf("hardcover: request refused (403): %s", snippet(raw))
	case resp.StatusCode == http.StatusTooManyRequests:
		wait := max(parseRetryAfter(resp.Header.Get("Retry-After"), 10*time.Second), time.Millisecond)
		c.Limiter.Backoff(wait)
		return wait, ErrRateLimited
	case resp.StatusCode >= 500:
		return 0, fmt.Errorf("hardcover: server error %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return -1, fmt.Errorf("hardcover: unexpected status %d: %s", resp.StatusCode, snippet(raw))
	}

	var gr gqlResponse
	if err := json.Unmarshal(raw, &gr); err != nil {
		return -1, fmt.Errorf("hardcover: bad response: %w", err)
	}
	if len(gr.Errors) > 0 {
		ge := &GraphQLError{}
		for _, e := range gr.Errors {
			ge.Messages = append(ge.Messages, e.Message)
			if ge.Code == "" {
				ge.Code = e.Extensions.Code
			}
		}
		if isAuthError(ge) {
			return -1, ErrUnauthorized
		}
		if isThrottleError(ge) {
			c.Limiter.Backoff(10 * time.Second)
			return 10 * time.Second, ErrRateLimited
		}
		return -1, ge
	}
	if out == nil {
		return -1, nil
	}
	if err := json.Unmarshal(gr.Data, out); err != nil {
		return -1, fmt.Errorf("hardcover: decoding data: %w", err)
	}
	return -1, nil
}

func isAuthError(e *GraphQLError) bool {
	if e.Code == "invalid-jwt" || e.Code == "invalid-headers" || e.Code == "access-denied" {
		return true
	}
	for _, m := range e.Messages {
		m = strings.ToLower(m)
		if strings.Contains(m, "jwt") || strings.Contains(m, "unauthorized") || strings.Contains(m, "authorization") {
			return true
		}
	}
	return false
}

func isThrottleError(e *GraphQLError) bool {
	for _, m := range e.Messages {
		m = strings.ToLower(m)
		if strings.Contains(m, "throttl") || strings.Contains(m, "rate limit") || strings.Contains(m, "too many requests") {
			return true
		}
	}
	return false
}

func parseRetryAfter(v string, def time.Duration) time.Duration {
	if v == "" {
		return def
	}
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
		return min(time.Duration(n)*time.Second, 5*time.Minute)
	}
	if t, err := http.ParseTime(v); err == nil {
		return min(max(time.Until(t), time.Second), 5*time.Minute)
	}
	return def
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// Limiter is a token bucket shared by all requests. Background requests
// leave a small reserve, so an interactive search is never stuck behind a
// long refresh.
type Limiter struct {
	mu       sync.Mutex
	capacity float64
	tokens   float64
	perSec   float64
	last     time.Time
	pausedTo time.Time
	reserve  float64
	now      func() time.Time
}

// NewLimiter allows n requests per period, with bursts of up to burst.
func NewLimiter(n int, period time.Duration, burst int) *Limiter {
	burst = max(burst, 1)
	return &Limiter{
		capacity: float64(burst),
		tokens:   float64(burst),
		perSec:   float64(n) / period.Seconds(),
		reserve:  min(2, float64(burst-1)),
		now:      time.Now,
	}
}

// Wait blocks until a request may be sent.
func (l *Limiter) Wait(ctx context.Context, prio Priority) error {
	for {
		d := l.take(prio)
		if d <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
}

// take consumes a token and returns 0, or returns how long to wait.
func (l *Limiter) take(prio Priority) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Before(l.pausedTo) {
		return l.pausedTo.Sub(now)
	}
	if !l.last.IsZero() {
		l.tokens = min(l.capacity, l.tokens+now.Sub(l.last).Seconds()*l.perSec)
	}
	l.last = now
	need := 1.0
	if prio == Background {
		need += l.reserve
	}
	if l.tokens >= need {
		l.tokens--
		return 0
	}
	// Rounded up and at least 1 ns: a wait truncated to 0 would let the
	// caller through without a token.
	return max(time.Duration(math.Ceil((need-l.tokens)/l.perSec*float64(time.Second))), 1)
}

// Backoff pauses all requests for d (after a 429) and empties the bucket.
func (l *Limiter) Backoff(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.now().Add(d); t.After(l.pausedTo) {
		l.pausedTo = t
	}
	l.tokens = 0
}
