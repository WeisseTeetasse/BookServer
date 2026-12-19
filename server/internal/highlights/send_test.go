package highlights

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// sendSetup: q1 and q2 in the linked book, q3 in the unlinked one, q4 a bookmark.
func sendSetup(t *testing.T) (*hlEnv, *fakeQuotes, func(string) int64) {
	t.Helper()
	e := hlSetup(t)
	ctx := context.Background()
	fq := &fakeQuotes{ready: true}
	e.s.Quotes = fq
	e.s.FromKobo(ctx, 1, 1, raws(
		kann{id: "q1", typ: "highlight", text: "First line", mod: mod1},
		kann{id: "q2", typ: "note", text: "Second line", note: strp("my note"), mod: mod1},
		kann{id: "q4", typ: "dogear", mod: mod1}))
	e.s.FromKobo(ctx, 1, 2, raws(kann{id: "q3", typ: "highlight", text: "Unlinked", mod: mod1}))
	return e, fq, func(k string) int64 { t.Helper(); return e.mustRow(t, k).ID }
}

// With the setting off, one highlight goes when asked, once, and the background loop leaves it there.
func TestSendToHardcover(t *testing.T) {
	e, fq, id := sendSetup(t)
	ctx := context.Background()
	if h, _ := e.s.Get(ctx, id("q2")); h.OnHardcover || !h.HardcoverLinked || h.HardcoverSentAt != nil {
		t.Fatalf("before: %+v", h)
	}
	h, err := e.s.SendToHardcover(ctx, id("q2"))
	if err != nil || !h.OnHardcover || h.HardcoverSentAt == nil || time.Since(*h.HardcoverSentAt) > time.Minute {
		t.Fatalf("send: %+v %v", h, err)
	}
	s, _ := fq.take()
	if len(s) != 1 || s[0].journal != 0 || s[0].hcBook != 501 || s[0].text != "Second line\n\nmy note" || s[0].privacy != 3 {
		t.Fatalf("sent %+v", s)
	}
	again, err := e.s.SendToHardcover(ctx, id("q2"))
	if err != nil || !again.OnHardcover || !again.HardcoverSentAt.Equal(*h.HardcoverSentAt) {
		t.Fatalf("again: %+v %v", again, err)
	}
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 {
		t.Fatalf("second send or the loop changed Hardcover: sent %+v removed %v", s, d)
	}
	if e.mustRow(t, "q1").Journal.Valid {
		t.Error("another highlight was sent too")
	}

	// An edit on the Kobo follows; a highlight deleted here leaves Hardcover.
	mod2 := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "q2", typ: "note", text: "Second line", note: strp("better note"), mod: mod2}))
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 1 || s[0].journal != 1001 || s[0].text != "Second line\n\nbetter note" {
		t.Fatalf("edit: %+v", s)
	}
	if err := e.s.Delete(ctx, id("q2")); err != nil {
		t.Fatal(err)
	}
	e.s.pushQuotes(ctx)
	if _, d := fq.take(); len(d) != 1 || d[0] != 1001 {
		t.Fatalf("deleted here: removed %v", d)
	}
}

func TestSendToHardcoverRefused(t *testing.T) {
	e, fq, id := sendSetup(t)
	ctx := context.Background()
	check := func(what string, hid int64, want error) {
		t.Helper()
		if _, err := e.s.SendToHardcover(ctx, hid); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
	}
	check("unknown", 9999, ErrNotFound)
	check("unlinked book", id("q3"), ErrNotLinked)
	check("bookmark", id("q4"), ErrNotAQuote)
	if h, _ := e.s.Get(ctx, id("q3")); h.HardcoverLinked {
		t.Error("unlinked book shown as linked")
	}
	e.s.Delete(ctx, id("q1"))
	check("in the trash", id("q1"), ErrNotAQuote)
	fq.ready = false
	check("no token", id("q2"), ErrNoHardcover)
	if s, _ := fq.take(); len(s) != 0 {
		t.Errorf("sent %+v", s)
	}
}

// A failed send records nothing. One whose answer was lost is found again, not added twice.
func TestSendToHardcoverFailure(t *testing.T) {
	e, fq, id := sendSetup(t)
	ctx := context.Background()
	fq.failFind = true
	if _, err := e.s.SendToHardcover(ctx, id("q1")); err == nil {
		t.Fatal("no error when Hardcover cannot be asked")
	}
	if s, _ := fq.take(); len(s) != 0 {
		t.Fatalf("added blindly: %+v", s)
	}
	fq.failFind, fq.fail = false, true
	if _, err := e.s.SendToHardcover(ctx, id("q1")); err == nil {
		t.Fatal("no error")
	}
	if h, _ := e.s.Get(ctx, id("q1")); h.OnHardcover || h.HardcoverSentAt != nil {
		t.Fatalf("marked as sent after a failure: %+v", h)
	}
	fq.take()
	fq.fail = false
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 0 {
		t.Fatalf("the loop sent a failed one by itself: %+v", s)
	}
	fq.there = map[string][]int64{"First line": {555}}
	if _, err := e.s.SendToHardcover(ctx, id("q1")); err != nil {
		t.Fatal(err)
	}
	if s, _ := fq.take(); len(s) != 1 || s[0].journal != 555 || e.mustRow(t, "q1").Journal.Int64 != 555 {
		t.Fatalf("retry: %+v", s)
	}
	// The same words highlighted twice are two quotes.
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "q5", typ: "highlight", text: "First line", mod: mod1}))
	if _, err := e.s.SendToHardcover(ctx, id("q5")); err != nil {
		t.Fatal(err)
	}
	if s, _ := fq.take(); len(s) != 1 || s[0].journal != 0 {
		t.Fatalf("same words: %+v, want a quote of its own", s)
	}
}

// Clicks and the background loop at the same moment add one quote.
func TestSendToHardcoverAtOnce(t *testing.T) {
	e, fq, id := sendSetup(t)
	ctx := context.Background()
	if _, err := e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"}); err != nil {
		t.Fatal(err)
	}
	fq.slow = 20 * time.Millisecond
	hid := id("q1")
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = e.s.SendToHardcover(ctx, hid) }()
		go func() { defer wg.Done(); e.s.pushQuotes(ctx) }()
	}
	wg.Wait()
	s, _ := fq.take()
	n := 0
	for _, q := range s {
		if q.text == "First line" {
			n++
		}
	}
	if n != 1 || len(s) != 2 { // q1 once, q2 once (the setting)
		t.Fatalf("sent %+v", s)
	}
}

func TestRemoveFromHardcover(t *testing.T) {
	e, fq, id := sendSetup(t)
	ctx := context.Background()
	hid := id("q1")
	if h, err := e.s.RemoveFromHardcover(ctx, hid); err != nil || h.OnHardcover {
		t.Fatalf("never sent: %+v %v", h, err)
	}
	e.s.SendToHardcover(ctx, hid)
	fq.take()
	fq.failDelete = true
	if _, err := e.s.RemoveFromHardcover(ctx, hid); err == nil {
		t.Fatal("no error")
	}
	if h, _ := e.s.Get(ctx, hid); !h.OnHardcover {
		t.Fatal("marked as removed after a failure")
	}
	fq.failDelete = false
	if h, err := e.s.RemoveFromHardcover(ctx, hid); err != nil || h.OnHardcover || h.HardcoverSentAt != nil {
		t.Fatalf("remove: %+v %v", h, err)
	}
	if _, d := fq.take(); len(d) != 1 || d[0] != 1001 {
		t.Fatalf("removed %v", d)
	}

	// Setting "all" sends it again (nothing was decided against it), but one
	// taken off while the setting wants it stays off, until sent by hand.
	e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"})
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 2 {
		t.Fatalf("all: %+v", s)
	}
	e.s.RemoveFromHardcover(ctx, hid)
	fq.take()
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 0 {
		t.Fatalf("sent again by the setting: %+v", s)
	}
	if h, err := e.s.SendToHardcover(ctx, hid); err != nil || !h.OnHardcover {
		t.Fatalf("by hand again: %+v %v", h, err)
	}
	fq.take()

	// One the setting sent, then asked for by hand, stays when the setting goes off.
	e.s.SendToHardcover(ctx, id("q2"))
	e.s.SetSettings(ctx, Settings{HardcoverQuotes: "off", HardcoverPrivacy: "private"})
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 {
		t.Fatalf("off: sent %+v removed %v", s, d)
	}
}

// Pass-3 review, point 1: while a new Hardcover account is loading, no
// quote is sent or removed, by hand or by the setting; the library may
// still hold the old account's journal ids.
func TestQuotesWaitWhileTheAccountLoads(t *testing.T) {
	e, fq, id := sendSetup(t)
	ctx := context.Background()
	if _, err := e.s.SendToHardcover(ctx, id("q1")); err != nil {
		t.Fatal(err)
	}
	fq.take()
	fq.mu.Lock()
	fq.pending = true
	fq.mu.Unlock()
	if _, err := e.s.SendToHardcover(ctx, id("q2")); !errors.Is(err, ErrHardcoverPending) {
		t.Errorf("send while loading: %v, want ErrHardcoverPending", err)
	}
	if _, err := e.s.RemoveFromHardcover(ctx, id("q1")); !errors.Is(err, ErrHardcoverPending) {
		t.Errorf("remove while loading: %v, want ErrHardcoverPending", err)
	}
	e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"})
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 {
		t.Errorf("Hardcover changed while the account loads: sent %+v removed %v", s, d)
	}
	if r := e.mustRow(t, "q1"); r.Journal.Int64 != 1001 {
		t.Errorf("q1's quote record changed: %+v", r.Journal)
	}
	if e.mustRow(t, "q2").Journal.Valid {
		t.Error("q2 was recorded as sent")
	}
	// Loaded: the setting's quotes go.
	fq.mu.Lock()
	fq.pending = false
	fq.mu.Unlock()
	e.s.pushQuotes(ctx)
	if !e.mustRow(t, "q2").Journal.Valid {
		t.Error("q2 was not sent once the account was loaded")
	}
}

// An answer that arrives after the account changed is not recorded, so no
// journal id of one account is ever kept for another; a background round
// stops there instead of sending more.
func TestQuoteAnswerAfterAnAccountChangeIsNotRecorded(t *testing.T) {
	e, fq, id := sendSetup(t)
	ctx := context.Background()
	fq.mu.Lock()
	fq.switched = true
	fq.mu.Unlock()
	if _, err := e.s.SendToHardcover(ctx, id("q2")); !errors.Is(err, ErrHardcoverPending) {
		t.Errorf("send across a change: %v, want ErrHardcoverPending", err)
	}
	if r := e.mustRow(t, "q2"); r.Journal.Valid {
		t.Errorf("a journal id was recorded across the change: %+v", r.Journal)
	}
	fq.take()
	e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"})
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 1 {
		t.Errorf("the round went on after the change: %d quotes sent, want the one under way", len(s))
	}
	if e.mustRow(t, "q1").Journal.Valid || e.mustRow(t, "q2").Journal.Valid {
		t.Error("a journal id was recorded across the change")
	}
}
