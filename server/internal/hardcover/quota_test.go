package hardcover

import (
	"context"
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
