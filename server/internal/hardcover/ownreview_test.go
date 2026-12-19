package hardcover

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store"
)

// finished is a linked book that a Kobo finished: read, with its prompt.
func (f *syncFixture) finished(t *testing.T, id, hcID int64) {
	t.Helper()
	ctx := context.Background()
	if f.svc.Review == nil {
		f.svc.Review = &review.Queue{Store: f.st}
		f.svc.Review.Register(review.KindRate, f.svc.Review.RateKind())
	}
	f.book(t, id, hcID)
	if err := f.st.UpdateReadingState(ctx, id, store.ReadingUpdate{Status: ptr("read")}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Review.Add(ctx, review.Item{Kind: review.KindRate, BookID: id}); err != nil {
		t.Fatal(err)
	}
}

// prompt is the reason of the book's rating prompt; ok false: none waits.
func (f *syncFixture) prompt(t *testing.T, id int64) (reason string, itemID int64, ok bool) {
	t.Helper()
	items, err := f.st.RQ.ListReviewItems(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Kind == review.KindRate && it.BookID == id {
			return it.Reason, it.ID, true
		}
	}
	return "", 0, false
}

func (f *syncFixture) save(t *testing.T, id int64, in ReviewInput) {
	t.Helper()
	if err := f.svc.SaveOwnReview(context.Background(), id, in); err != nil {
		t.Fatal(err)
	}
}

func (f *syncFixture) own(t *testing.T, id int64) OwnReview {
	t.Helper()
	o, err := f.svc.OwnReview(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// onHardcover changes the shelf entry behind the server's back.
func (f *syncFixture) onHardcover(hcID int64, change func(*fakeUB)) {
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	for _, ub := range f.shelf.ubs {
		if ub.BookID == hcID {
			change(ub)
			ub.At = time.Now().UTC().Add(time.Second)
		}
	}
}

func TestOwnReviewGoesToHardcover(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.save(t, 1, ReviewInput{Rating: 4.5, Text: "  Wise and strange.\r\n\r\nRead it twice. ", Spoilers: true})
	if _, _, ok := f.prompt(t, 1); ok {
		t.Fatal("the prompt is still there after the answer")
	}
	if o := f.own(t, 1); o.State != ReviewPending || o.Text != "Wise and strange.\n\nRead it twice." || !o.Spoilers {
		t.Fatalf("before sending: %+v", o)
	}
	f.drain(t)
	ub := f.remote(100)
	if ub.Status != 3 || ub.Rating == nil || *ub.Rating != 4.5 || ub.Review != "Wise and strange.\n\nRead it twice." || !ub.Spoilers {
		t.Fatalf("on Hardcover: %+v", ub)
	}
	if want := time.Now().Format(time.DateOnly); ub.ReviewedAt != want {
		t.Fatalf("reviewed at %q, want %q", ub.ReviewedAt, want)
	}
	if o := f.own(t, 1); o.State != ReviewSent || o.HardcoverText != o.Text || o.Rating == nil || *o.Rating != 4.5 {
		t.Fatalf("after sending: %+v", o)
	}
	// Sent once, no echo.
	calls := f.shelf.calls["BookServerUpdateUserBook"]
	f.drain(t)
	f.refresh(t)
	f.drain(t)
	if n := f.shelf.calls["BookServerUpdateUserBook"]; n != calls {
		t.Fatalf("%d more updates after it was sent", n-calls)
	}
	// The history says that a review went out, not what it says.
	var to, outcome string
	if err := f.st.R.QueryRow(`SELECT new_value, outcome FROM hc_sync_log WHERE field = 'review'`).Scan(&to, &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != "done" || strings.Contains(to, "Wise") {
		t.Fatalf("history: %q %q", to, outcome)
	}
}

func TestOwnReviewStarsOnly(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.save(t, 1, ReviewInput{Rating: 0.5})
	f.drain(t)
	if ub := f.remote(100); ub.Rating == nil || *ub.Rating != 0.5 || ub.Review != "" || ub.ReviewedAt != "" {
		t.Fatalf("on Hardcover: %+v", ub)
	}
}

func TestOwnReviewRefusals(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.book(t, 2, 101)
	ctx := context.Background()
	for _, r := range []float64{0, 0.3, 4.75, 5.5, -1} {
		if err := f.svc.SaveOwnReview(ctx, 1, ReviewInput{Rating: r}); !errors.Is(err, ErrBadRating) {
			t.Errorf("rating %v: %v", r, err)
		}
	}
	if err := f.svc.SaveOwnReview(ctx, 1, ReviewInput{Rating: 4, Text: strings.Repeat("x", maxReview+1)}); !errors.Is(err, ErrTooLong) {
		t.Errorf("too long: %v", err)
	}
	if err := f.svc.SaveOwnReview(ctx, 2, ReviewInput{Rating: 4, Text: "x"}); !errors.Is(err, ErrNotRead) {
		t.Errorf("not read: %v", err)
	}
	if _, _, ok := f.prompt(t, 1); !ok {
		t.Error("a refused answer took the prompt away")
	}
}

// Hardcover cannot be reached: the review stays queued and goes out later.
func TestOwnReviewRetries(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.drain(t)
	f.shelf.failReview = true
	f.save(t, 1, ReviewInput{Rating: 3, Text: "Fine."})
	f.drain(t)
	if o := f.own(t, 1); o.State != ReviewPending {
		t.Fatalf("state while Hardcover is down: %s", o.State)
	}
	var queued int
	_ = f.st.R.QueryRow(`SELECT count(*) FROM hc_sync_queue WHERE book_id = 1 AND attempts > 0`).Scan(&queued)
	if queued != 1 {
		t.Fatal("the failed review is not queued for another try")
	}
	f.shelf.mu.Lock()
	f.shelf.failReview = false
	f.shelf.mu.Unlock()
	if err := f.svc.queueBooks(context.Background(), []int64{1}); err != nil { // its retry is due
		t.Fatal(err)
	}
	f.drain(t)
	if ub := f.remote(100); ub.Review != "Fine." {
		t.Fatalf("after the retry: %+v", ub)
	}
}

// A book without a Hardcover record keeps its review until it is linked.
func TestOwnReviewWaitsForLink(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	if _, err := f.st.W.Exec(`UPDATE books SET hardcover_id = NULL`); err != nil {
		t.Fatal(err)
	}
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Early."})
	f.drain(t)
	if o := f.own(t, 1); o.State != ReviewPending || o.Linked || o.Text != "Early." {
		t.Fatalf("unlinked: %+v", o)
	}
	if _, err := f.st.W.Exec(`UPDATE books SET hardcover_id = 100`); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
	if ub := f.remote(100); ub == nil || ub.Review != "Early." || *ub.Rating != 4 {
		t.Fatalf("after linking: %+v", ub)
	}
}

// The review changed on Hardcover since the form was opened: nothing is
// overwritten, the prompt comes back with both texts.
func TestOwnReviewChangedOnHardcover(t *testing.T) {
	setup := func(t *testing.T) (*syncFixture, int64) {
		f := newSyncFixture(t)
		f.finished(t, 1, 100)
		f.drain(t)
		f.onHardcover(100, func(ub *fakeUB) { ub.Review = "Written on the website." })
		f.save(t, 1, ReviewInput{Rating: 4, Text: "Written here.", HardcoverText: ptr("")})
		f.drain(t)
		if ub := f.remote(100); ub.Review != "Written on the website." {
			t.Fatalf("overwritten: %q", ub.Review)
		}
		reason, id, ok := f.prompt(t, 1)
		if !ok || reason != review.ReasonHardcoverChanged {
			t.Fatalf("prompt: %v %q", ok, reason)
		}
		if o := f.own(t, 1); o.State != ReviewConflict || o.Text != "Written here." || o.HardcoverText != "Written on the website." {
			t.Fatalf("form: %+v", o)
		}
		return f, id
	}
	t.Run("ours", func(t *testing.T) {
		f, _ := setup(t)
		f.save(t, 1, ReviewInput{Rating: 4, Text: "Written here.", HardcoverText: ptr("Written on the website.")})
		f.drain(t)
		if ub := f.remote(100); ub.Review != "Written here." {
			t.Fatalf("on Hardcover: %q", ub.Review)
		}
	})
	t.Run("skip keeps Hardcover's", func(t *testing.T) {
		f, id := setup(t)
		if _, err := f.svc.Review.Resolve(context.Background(), id, "skip", nil); err != nil {
			t.Fatal(err)
		}
		f.drain(t)
		if o := f.own(t, 1); o.State != ReviewSent || o.Text != "Written on the website." {
			t.Fatalf("after skip: %+v", o)
		}
	})
	t.Run("rating elsewhere does not drop our text", func(t *testing.T) {
		f, _ := setup(t)
		r := 2.0
		if err := f.st.UpdateReadingState(context.Background(), 1, store.ReadingUpdate{Rating: &r}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		f.svc.Review.CloseRated(context.Background(), 1)
		if _, _, ok := f.prompt(t, 1); !ok {
			t.Fatal("the prompt with the unsent review is gone")
		}
	})
}

// Emptying the form takes the review off Hardcover; leaving Hardcover's text
// as it was sends only the stars.
func TestOwnReviewClearAndUnchanged(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.drain(t)
	f.onHardcover(100, func(ub *fakeUB) { ub.Review = "Old words."; ub.ReviewedAt = "2020-01-02" })
	f.refresh(t)

	f.save(t, 1, ReviewInput{Rating: 2.5, Text: "Old words."})
	f.drain(t)
	if ub := f.remote(100); ub.ReviewedAt != "2020-01-02" || *ub.Rating != 2.5 {
		t.Fatalf("unchanged text was sent again: %+v", ub)
	}
	f.save(t, 1, ReviewInput{Rating: 2.5, Text: ""})
	f.drain(t)
	if ub := f.remote(100); ub.Review != "" || *ub.Rating != 2.5 {
		t.Fatalf("not cleared: %+v", ub)
	}
}

// Rated on Hardcover while the prompt waits: the pull settles it.
func TestRatedOnHardcoverClosesPrompt(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.drain(t)
	if _, _, ok := f.prompt(t, 1); !ok {
		t.Fatal("sending the status took the prompt away")
	}
	f.onHardcover(100, func(ub *fakeUB) { r := 4.0; ub.Rating = &r })
	f.refresh(t)
	if _, _, ok := f.prompt(t, 1); ok {
		t.Fatal("the prompt is still there after a rating on Hardcover")
	}
}

// The rating's direction rule holds for reviews too.
func TestOwnReviewFollowsRatingRule(t *testing.T) {
	f := newSyncFixture(t)
	set := DefaultSyncSettings()
	set.Enabled, set.Rating = true, DirFrom
	if _, err := f.svc.SetSyncSettings(context.Background(), set); err != nil {
		t.Fatal(err)
	}
	f.finished(t, 1, 100)
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Stays here."})
	f.drain(t)
	if ub := f.remote(100); ub.Review != "" || ub.Rating != nil {
		t.Fatalf("sent against the rule: %+v", ub)
	}
}

// Hardcover answers with the old entry for a moment after a change. The
// review still counts as sent (once), and finishing a book that was not
// started leaves one read on Hardcover, not two.
func TestHardcoverAnswersLate(t *testing.T) {
	old := settleWaits
	settleWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { settleWaits = old })
	f := newSyncFixture(t)
	f.book(t, 1, 100)
	f.drain(t) // on Hardcover as want to read
	f.shelf.stale = 2

	if err := f.st.UpdateReadingState(context.Background(), 1, store.ReadingUpdate{Status: ptr("read")}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
	if ub := f.remote(100); ub.Status != 3 || len(ub.Reads) != 1 {
		t.Fatalf("status %d with %d reads, want read with one", ub.Status, len(ub.Reads))
	}

	f.save(t, 1, ReviewInput{Rating: 4, Text: "First."})
	f.drain(t)
	if o := f.own(t, 1); o.State != ReviewSent || o.HardcoverText != "First." {
		t.Fatalf("after sending: %+v", o)
	}
	// Replacing a review: the old text is not taken for the answer.
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Second."})
	f.drain(t)
	if o := f.own(t, 1); o.State != ReviewSent || o.HardcoverText != "Second." {
		t.Fatalf("after replacing: %+v", o)
	}
	var failed int
	_ = f.st.R.QueryRow(`SELECT count(*) FROM hc_sync_log WHERE outcome = 'failed'`).Scan(&failed)
	if failed != 0 {
		t.Fatalf("%d failures in the history", failed)
	}
}

// Hardcover keeps answering with the old entry for longer than the sync
// waits: what was sent must not come back as a change made on Hardcover.
func TestOldAnswerDoesNotUndoLibrary(t *testing.T) {
	old := settleWaits
	settleWaits = nil
	t.Cleanup(func() { settleWaits = old })
	f := newSyncFixture(t)
	ctx := context.Background()
	f.finished(t, 1, 100)
	if err := f.st.UpdateReadingState(ctx, 1, store.ReadingUpdate{Status: ptr("reading")}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
	f.shelf.stale = 10
	if err := f.st.UpdateReadingState(ctx, 1, store.ReadingUpdate{Status: ptr("read")}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	f.save(t, 1, ReviewInput{Rating: 4.5, Text: "Kept."})
	for range 3 {
		if err := f.svc.queueBooks(ctx, []int64{1}); err != nil {
			t.Fatal(err)
		}
		f.drain(t)
	}
	if status, _, rating, fin := f.local(t, 1); status != "read" || rating.Float64 != 4.5 || !fin.Valid {
		t.Fatalf("library after old answers: %s %v %v", status, rating, fin)
	}
	if ub := f.remote(100); ub.Status != 3 || ub.Rating == nil || *ub.Rating != 4.5 || ub.Review != "Kept." {
		t.Fatalf("Hardcover after old answers: %+v", ub)
	}
}
