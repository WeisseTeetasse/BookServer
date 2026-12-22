package highlights

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type savedQuote struct {
	journal, hcBook int64
	text            string
	page, privacy   int
}

// fakeQuotes stands in for Hardcover's reading journal.
type fakeQuotes struct {
	mu      sync.Mutex
	ready   bool
	fail    bool
	next    int64
	saved   []savedQuote
	deleted []int64
	// there: quotes already on Hardcover, by text; failFind, failDelete: errors.
	there      map[string][]int64
	failFind   bool
	failDelete bool
	// gone: quotes deleted on Hardcover; failExists: asking about one fails.
	gone       map[int64]bool
	failExists bool
	slow       time.Duration
	// pending: the account is not loaded yet (Begin refuses). switched: the
	// account changed after Begin (Commit refuses). begun, records count calls.
	pending, switched bool
	begun, records    int
}

func (f *fakeQuotes) Begin(ctx context.Context) (context.Context, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending {
		return ctx, errors.New("waiting for the first full sync with this account")
	}
	f.begun++
	return ctx, nil
}

func (f *fakeQuotes) Commit(_ context.Context, record func() error) error {
	f.mu.Lock()
	switched := f.switched
	if !switched {
		f.records++
	}
	f.mu.Unlock()
	if switched {
		return errors.New("the account changed meanwhile")
	}
	return record()
}

func (f *fakeQuotes) FindQuotes(_ context.Context, _ int64, text string) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failFind {
		return nil, errors.New("hardcover is down")
	}
	return f.there[text], nil
}

func (f *fakeQuotes) QuoteExists(_ context.Context, journalID int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failExists {
		return false, errors.New("hardcover is down")
	}
	return !f.gone[journalID], nil
}

func (f *fakeQuotes) Ready() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.ready }

func (f *fakeQuotes) SaveQuote(_ context.Context, journalID, hcBookID int64, text string, page int, privacy int) (int64, error) {
	time.Sleep(f.slow)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, savedQuote{journalID, hcBookID, text, page, privacy})
	if f.fail {
		return 0, errors.New("hardcover is down")
	}
	if journalID != 0 {
		return journalID, nil
	}
	f.next++
	return 1000 + f.next, nil
}

func (f *fakeQuotes) DeleteQuote(_ context.Context, journalID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDelete {
		return errors.New("hardcover is down")
	}
	f.deleted = append(f.deleted, journalID)
	return nil
}

// take returns and clears what was sent so far.
func (f *fakeQuotes) take() ([]savedQuote, []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, d := f.saved, f.deleted
	f.saved, f.deleted = nil, nil
	return s, d
}

// Quotes go to Hardcover only when the setting asks (off by default), only for highlights and notes of linked books, and leave again when no longer wanted.
func TestPushQuotes(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	fq := &fakeQuotes{ready: true}
	e.s.Quotes = fq
	e.s.FromKobo(ctx, 1, 1, raws(
		kann{id: "q1", typ: "highlight", text: "Starred line", mod: mod1},
		kann{id: "q2", typ: "note", text: "Plain line", note: strp("why it matters"), mod: mod1},
		kann{id: "q4", typ: "dogear", mod: mod1},
		kann{id: "q5", typ: "highlight", text: "Deleted line", mod: mod1}))
	e.s.FromKobo(ctx, 1, 2, raws(kann{id: "q3", typ: "highlight", text: "Unlinked book", mod: mod1}))
	for _, k := range []string{"q1", "q3", "q4", "q5"} {
		if _, err := e.s.SetStarred(ctx, e.mustRow(t, k).ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.s.Delete(ctx, e.mustRow(t, "q5").ID); err != nil {
		t.Fatal(err)
	}
	journal := func(k string) int64 { t.Helper(); return e.mustRow(t, k).Journal.Int64 }
	set := func(q, p string) {
		t.Helper()
		if _, err := e.s.SetSettings(ctx, Settings{HardcoverQuotes: q, HardcoverPrivacy: p}); err != nil {
			t.Fatal(err)
		}
	}

	// Default: off.
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 {
		t.Fatalf("setting off sent %v, removed %v", s, d)
	}

	// Starred: only the starred highlight of the linked book.
	set("starred", "private")
	e.s.pushQuotes(ctx)
	s, d := fq.take()
	if len(s) != 1 || len(d) != 0 || s[0].journal != 0 || s[0].hcBook != 501 || s[0].text != "Starred line" || s[0].page != 0 || s[0].privacy != 3 {
		t.Fatalf("starred: sent %+v removed %v", s, d)
	}
	if journal("q1") != 1001 {
		t.Errorf("journal id not kept: %d", journal("q1"))
	}
	if h, _ := e.s.Get(ctx, e.mustRow(t, "q1").ID); !h.OnHardcover {
		t.Errorf("q1 not marked as on Hardcover")
	}
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 {
		t.Fatalf("nothing changed, yet sent %v, removed %v", s, d)
	}

	// All, public: the note goes too (with its text), the starred one is changed to public.
	set("all", "public")
	e.s.pushQuotes(ctx)
	s, d = fq.take()
	if len(s) != 2 || len(d) != 0 {
		t.Fatalf("all: sent %+v removed %v", s, d)
	}
	for _, q := range s {
		switch {
		case q.journal == 1001:
			if q.privacy != 1 || q.text != "Starred line" {
				t.Errorf("changed quote %+v", q)
			}
		case q.journal == 0:
			if q.privacy != 1 || q.hcBook != 501 || !strings.Contains(q.text, "Plain line") || !strings.Contains(q.text, "why it matters") {
				t.Errorf("new quote %+v", q)
			}
		default:
			t.Errorf("unexpected quote %+v", q)
		}
	}
	if journal("q3") != 0 || journal("q4") != 0 || journal("q5") != 0 {
		t.Errorf("unlinked book, bookmark or deleted highlight sent")
	}

	// Back to starred: the note leaves; unstarring the other removes it too.
	set("starred", "public")
	e.s.pushQuotes(ctx)
	s, d = fq.take()
	if len(s) != 0 || len(d) != 1 || d[0] != 1002 || journal("q2") != 0 {
		t.Fatalf("starred again: sent %+v removed %v", s, d)
	}
	e.s.SetStarred(ctx, e.mustRow(t, "q1").ID, false)
	e.s.pushQuotes(ctx)
	if s, d = fq.take(); len(s) != 0 || len(d) != 1 || d[0] != 1001 || journal("q1") != 0 {
		t.Fatalf("unstarred: sent %+v removed %v", s, d)
	}

	// No token: nothing is sent.
	set("all", "private")
	fq.ready = false
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 {
		t.Fatalf("not ready, yet sent %v, removed %v", s, d)
	}

	// A failed send is tried again later.
	fq.ready, fq.fail = true, true
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 2 || journal("q1") != 0 {
		t.Fatalf("failing: tried %+v, q1 journal %d", s, journal("q1"))
	}
	fq.fail = false
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 2 || journal("q1") == 0 || journal("q2") == 0 {
		t.Fatalf("retry: sent %+v", s)
	}
}

// A highlight deleted here after it was sent is taken off Hardcover.
func TestPushQuotesRemovesDeleted(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	fq := &fakeQuotes{ready: true}
	e.s.Quotes = fq
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "q1", typ: "highlight", text: "Line", mod: mod1}))
	if _, err := e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"}); err != nil {
		t.Fatal(err)
	}
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 1 {
		t.Fatalf("sent %+v", s)
	}
	e.s.Delete(ctx, e.mustRow(t, "q1").ID)
	e.s.pushQuotes(ctx)
	if _, d := fq.take(); len(d) != 1 || d[0] != 1001 {
		t.Fatalf("removed %v, want the quote of the deleted highlight", d)
	}
}
