package hardcover

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A restart keeps "requests left today", for the same account and day only.
func TestQuotaSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.svc
	s.Client.SetToken("good")
	reset := time.Now().Add(time.Hour).UTC().Truncate(time.Second)

	restart := func(token string) Quota {
		t.Helper()
		c := NewClient(s.Client.Endpoint)
		c.SetToken(token)
		s2 := &Service{Store: f.st, Client: c}
		s2.loadQuota(ctx)
		return c.Quota()
	}
	save := func(q Quota) {
		t.Helper()
		s.Client.restoreQuota(q)
		s.saveQuota(ctx)
	}

	want := Quota{DailyLimit: 5000, DailyRemaining: 4321, DailyReset: reset, Known: true}
	save(want)
	if got := restart("good"); got != want {
		t.Errorf("after a restart: %+v", got)
	}
	if got := restart("another"); got.Known {
		t.Errorf("another account took it over: %+v", got)
	}
	want.DailyReset = time.Now().Add(-time.Minute).UTC()
	save(want)
	if got := restart("good"); got.Known {
		t.Errorf("yesterday's number: %+v", got)
	}
}

// Every response that reports the allowance asks for it to be saved, and a
// new token forgets the old account's.
func TestQuotaIsReportedAndForgotten(t *testing.T) {
	f := newFixture(t)
	s := f.svc
	s.Client.SetToken("good")
	j, err := s.EnqueueRefresh(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, j)
	select {
	case <-s.quotaSeen:
	default:
		t.Fatal("nobody was told about the allowance")
	}
	s.saveQuota(context.Background())
	if v, _ := s.setting(context.Background(), keyQuota); v == "" {
		t.Error("not saved")
	}
	s.Client.SetToken("other")
	if q := s.Client.Quota(); q.Known {
		t.Errorf("kept for another token: %+v", q)
	}
}

// An answer to a request sent with the old token, arriving after the change,
// says nothing about the new account.
func TestLateAnswerOfTheOldAccount(t *testing.T) {
	var c *Client
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer old" {
			c.SetToken("new")
		}
		w.Header().Set("X-Ratelimit-Daily-Limit", "5000")
		w.Header().Set("X-Ratelimit-Daily-Remaining", "0")
		w.Header().Set("X-Ratelimit-Daily-Reset", "4102444800") // 2100
		io.WriteString(w, `{"data":{}}`)
	}))
	defer srv.Close()
	c = NewClient(srv.URL)
	c.SetToken("old")
	told := 0
	c.OnQuota = func() { told++ }
	var out struct{}
	if err := c.Do(context.Background(), Interactive, "Q", "query Q { me { id } }", nil, &out); err != nil {
		t.Fatal(err)
	}
	if q := c.Quota(); q.Known || told != 0 {
		t.Errorf("the new account got the old one's allowance: %+v, told %d", q, told)
	}
	// The new token's own answers count.
	if err := c.Do(context.Background(), Interactive, "Q", "query Q { me { id } }", nil, &out); err != nil {
		t.Fatal(err)
	}
	if q := c.Quota(); !q.Known || told != 1 {
		t.Errorf("%+v, told %d", q, told)
	}
}
