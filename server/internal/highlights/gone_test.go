package highlights

import (
	"context"
	"strings"
	"testing"
)

// goneSetup: q1 ("First line") was sent as quote 1001 and then deleted on Hardcover.
func goneSetup(t *testing.T, setting string) (*hlEnv, *fakeQuotes, int64) {
	t.Helper()
	e, fq, id := sendSetup(t)
	ctx := context.Background()
	q1 := id("q1")
	if setting == "off" {
		if _, err := e.s.SendToHardcover(ctx, q1); err != nil {
			t.Fatal(err)
		}
	} else {
		if _, err := e.s.SetStarred(ctx, q1, true); err != nil {
			t.Fatal(err)
		}
		goneSettings(t, e, setting, "private")
		e.s.pushQuotes(ctx)
	}
	if s, _ := fq.take(); len(s) != 1 || e.mustRow(t, "q1").Journal.Int64 != 1001 {
		t.Fatalf("setup sent %+v", s)
	}
	fq.gone = map[int64]bool{1001: true}
	return e, fq, q1
}

func goneSettings(t *testing.T, e *hlEnv, quotes, privacy string) {
	t.Helper()
	if _, err := e.s.SetSettings(context.Background(), Settings{HardcoverQuotes: quotes, HardcoverPrivacy: privacy}); err != nil {
		t.Fatal(err)
	}
}

func (e *hlEnv) set(t *testing.T, id int64, column string, v any) {
	t.Helper()
	if _, err := e.s.Store.W.Exec(`UPDATE annotations SET `+column+` = ? WHERE id = ?`, v, id); err != nil {
		t.Fatal(err)
	}
}

// A highlight changed here after its quote was deleted on Hardcover is added there again, once.
func TestGoneQuoteReturnsWhenChanged(t *testing.T) {
	for _, setting := range []string{"starred", "off"} { // off: sent by hand
		e, fq, q1 := goneSetup(t, setting)
		ctx := context.Background()
		e.set(t, q1, "note", "new note")
		e.s.pushQuotes(ctx)
		s, d := fq.take()
		if len(s) != 1 || len(d) != 0 || s[0].journal != 0 || !strings.Contains(s[0].text, "new note") {
			t.Fatalf("%s: sent %+v removed %v, want the quote added again", setting, s, d)
		}
		if j := e.mustRow(t, "q1").Journal.Int64; j != 1002 {
			t.Errorf("%s: journal %d, want the new quote's", setting, j)
		}
		e.s.pushQuotes(ctx)
		if s, d := fq.take(); len(s)+len(d) != 0 {
			t.Errorf("%s: next round sent %+v removed %v", setting, s, d)
		}
	}
}

// A new page number or privacy setting does not bring a deleted quote back: it shows as not on Hardcover, until its words change or it is sent by hand.
func TestGoneQuoteStaysOffWhenOnlyPageOrPrivacyChange(t *testing.T) {
	for name, change := range map[string]func(*hlEnv, int64){
		"page":    func(e *hlEnv, id int64) { e.set(t, id, "page_label", "77") },
		"privacy": func(e *hlEnv, _ int64) { goneSettings(t, e, "starred", "public") },
	} {
		for _, back := range []string{"changed", "by hand"} {
			e, fq, q1 := goneSetup(t, "starred")
			ctx := context.Background()
			change(e, q1)
			e.s.pushQuotes(ctx)
			e.s.pushQuotes(ctx)
			if s, d := fq.take(); len(s)+len(d) != 0 {
				t.Fatalf("%s: sent %+v removed %v, want nothing", name, s, d)
			}
			if h, _ := e.s.Get(ctx, q1); h.OnHardcover || h.HardcoverSentAt != nil {
				t.Errorf("%s: still shown as on Hardcover", name)
			}
			if back == "changed" {
				e.set(t, q1, "note", "new note")
				e.s.pushQuotes(ctx)
			} else if _, err := e.s.SendToHardcover(ctx, q1); err != nil {
				t.Fatal(err)
			}
			if s, _ := fq.take(); len(s) != 1 || s[0].journal != 0 {
				t.Errorf("%s, then %s: sent %+v, want it added", name, back, s)
			}
			if h, _ := e.s.Get(ctx, q1); !h.OnHardcover {
				t.Errorf("%s, then %s: not shown as on Hardcover", name, back)
			}
		}
	}
}

// When Hardcover does not say whether the quote is there, nothing is decided and the change is tried again.
func TestGoneQuoteUnknownIsTriedAgain(t *testing.T) {
	e, fq, q1 := goneSetup(t, "starred")
	ctx := context.Background()
	fq.gone, fq.failExists = nil, true
	e.set(t, q1, "note", "new note")
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 || e.mustRow(t, "q1").Journal.Int64 != 1001 {
		t.Fatalf("sent %+v removed %v, journal %d", s, d, e.mustRow(t, "q1").Journal.Int64)
	}
	fq.failExists = false
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 1 || s[0].journal != 1001 {
		t.Errorf("sent %+v, want quote 1001 changed", s)
	}
}

// A quote sent before its words were noted gets them noted without being sent again; from then on a new page does not bring it back.
func TestGoneQuoteSentBeforeWordsWereKept(t *testing.T) {
	e, fq, q1 := goneSetup(t, "starred")
	ctx := context.Background()
	hash := func() (h string) {
		t.Helper()
		if err := e.s.Store.R.QueryRow(`SELECT hc_hash FROM annotations WHERE id = ?`, q1).Scan(&h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	full := hash()
	old, _, _ := strings.Cut(full, ":")
	if old == full {
		t.Fatalf("hash %q has no words", full)
	}
	e.set(t, q1, "hc_hash", old)
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 || hash() != full {
		t.Fatalf("sent %+v removed %v, hash %q want %q", s, d, hash(), full)
	}
	e.set(t, q1, "page_label", "77")
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 || e.mustRow(t, "q1").Journal.Valid {
		t.Errorf("sent %+v removed %v, want it noted as gone", s, d)
	}
}
