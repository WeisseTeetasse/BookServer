package kobosim

import (
	"testing"
	"time"
)

// Opening, answering, turning and closing say what is wrong and change
// nothing when they cannot be done.
func TestOpenBookErrors(t *testing.T) {
	s := newSim(t, testState())
	try := func(cmd, want string) {
		t.Helper()
		if _, err := s.Exec(cmd, "you"); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", cmd, err, want)
		}
	}
	for _, cmd := range []string{"yes", "no", "turn", "close"} {
		try(cmd, "no book is open; type open and its number")
	}
	try("open", "open needs a number")
	try("open 99", "there is no book 99")
	try("open 5", "that is a Kobo store book")
	try("turn 101", "percent must be 0 to 100")
	try("close -1", "the minutes must be a number, e.g. close 5")

	// Without BookServer the book just opens where it was.
	out, err := s.Exec("open 1", "you")
	if err != nil || len(out) != 1 || out[0] != `"Reading One" is open at 42%.` {
		t.Fatalf("open: %q %v", out, err)
	}
	if v := s.Status().View; v.Screen != "book" || v.Item != 1 {
		t.Errorf("screen %+v, want book 1", v)
	}
	try("yes", "the Kobo asked nothing")
	try("turn", "the book is not downloaded yet; run sync first")
	try("close 3", "not linked to BookServer yet; run sync first")
	if b := s.Status().State.ByN(1); b.Minutes != 68 || b.Progress != 42 {
		t.Errorf("closed after three minutes: %d min at %v %%, want 68 at 42", b.Minutes, b.Progress)
	}
	try("turn", "no book is open; type open and its number")
}

// The question waits for an answer; no leaves the book where it was, yes takes
// the newer place.
func TestAnswerTheNewerPlace(t *testing.T) {
	for answer, want := range map[string]string{"no": "a#kobo.1.1", "yes": "b#kobo.2.2"} {
		s := newSim(t, State{Open: "u1", Books: map[string]*Book{"u1": {N: 1, UUID: "u1", Title: "Kept", Status: "Reading", Progress: 10, Place: "a#kobo.1.1",
			Offer: &Offer{Place: "b#kobo.2.2", Progress: 60, Modified: time.Now()}}}})
		if _, err := s.Exec("turn", "you"); err == nil {
			t.Errorf("%s: a page was turned before the answer", answer)
		}
		if _, err := s.Exec(answer, "you"); err != nil {
			t.Fatal(err)
		}
		if b := s.Status().State.ByN(1); b.Place != want || b.Offer != nil {
			t.Errorf("%s: at %q, still asking %v; want %q", answer, b.Place, b.Offer != nil, want)
		}
	}
}
