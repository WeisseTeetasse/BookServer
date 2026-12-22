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

// quickSettle makes the looks after a change instant for one test.
func quickSettle(t *testing.T) {
	old := settleWaits
	settleWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { settleWaits = old })
}

// freshAnswers ends the old answers: Hardcover shows its entries as they are.
func (f *syncFixture) freshAnswers() {
	f.shelf.mu.Lock()
	f.shelf.stale, f.shelf.behind = 0, nil
	f.shelf.mu.Unlock()
}

// retry runs the book's next try, as the queue does once its backoff is over.
func (f *syncFixture) retry(t *testing.T, id int64) {
	t.Helper()
	if err := f.svc.queueBooks(context.Background(), []int64{id}); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
}

func (f *syncFixture) queued(t *testing.T, id int64) (attempts int, lastErr string, ok bool) {
	t.Helper()
	err := f.st.R.QueryRow(`SELECT attempts, COALESCE(last_error, '') FROM hc_sync_queue WHERE book_id = ?`, id).Scan(&attempts, &lastErr)
	return attempts, lastErr, err == nil
}

func (f *syncFixture) reviewWrites() int {
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	return f.shelf.calls["BookServerUpdateUserBook"]
}

// sentReview is a read book whose review is on Hardcover, as sent from here.
func (f *syncFixture) sentReview(t *testing.T, id, hcID int64, text string, spoilers bool) {
	t.Helper()
	f.finished(t, id, hcID)
	f.save(t, id, ReviewInput{Rating: 4, Text: text, Spoilers: spoilers})
	f.drain(t)
	if o := f.own(t, id); o.State != ReviewSent || o.HardcoverText != text || o.HardcoverSpoilers != spoilers {
		t.Fatalf("setup: %+v", o)
	}
}

// BS-03: Hardcover answers with the old review through all the looks after
// a write. The new review is not taken as sent: it stays visible and
// waiting, and the next try confirms it once Hardcover shows it, without
// sending it again.
func TestReviewWaitsWhileHardcoverShowsTheOldOne(t *testing.T) {
	quickSettle(t)
	f := newSyncFixture(t)
	f.sentReview(t, 1, 100, "Review A.", false)

	f.shelf.mu.Lock()
	f.shelf.stale = 10 // longer than all the looks
	f.shelf.mu.Unlock()
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Review B.", HardcoverText: ptr("Review A.")})
	f.drain(t)
	if got := f.remote(100).Review; got != "Review B." {
		t.Fatalf("setup: Hardcover has %q, want the write applied", got)
	}
	// What the review page gets when it is opened again.
	if o := f.own(t, 1); o.State != ReviewPending || o.Text != "Review B." || o.HardcoverText != "Review A." {
		t.Fatalf("after old answers only: %+v, want review B waiting", o)
	}
	if n, msg, ok := f.queued(t, 1); !ok || n != 1 || !strings.Contains(msg, "does not show the new review") {
		t.Fatalf("queue: attempts %d, %q, queued %v; want one failed try, kept", n, msg, ok)
	}

	f.freshAnswers()
	writes := f.reviewWrites()
	f.retry(t, 1)
	if o := f.own(t, 1); o.State != ReviewSent || o.Text != "Review B." || o.HardcoverText != "Review B." {
		t.Fatalf("after the next try: %+v, want review B sent", o)
	}
	if got := f.reviewWrites(); got != writes {
		t.Fatalf("the next try wrote %d more time(s); Hardcover already had it", got-writes)
	}
	if _, _, ok := f.queued(t, 1); ok {
		t.Fatal("still queued after the review was confirmed")
	}
	if _, _, ok := f.prompt(t, 1); ok {
		t.Fatal("a prompt opened for the owner's own review")
	}
}

// BS-03: Hardcover shows the new review after a few old answers, within
// the looks: it is sent at once, with no failure in the history.
func TestReviewConfirmedWhenHardcoverCatchesUp(t *testing.T) {
	quickSettle(t)
	f := newSyncFixture(t)
	f.sentReview(t, 1, 100, "Review A.", false)
	f.shelf.mu.Lock()
	f.shelf.stale = 2
	f.shelf.mu.Unlock()
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Review B.", HardcoverText: ptr("Review A.")})
	f.drain(t)
	if o := f.own(t, 1); o.State != ReviewSent || o.Text != "Review B." || o.HardcoverText != "Review B." {
		t.Fatalf("after catching up: %+v", o)
	}
	var failed int
	_ = f.st.R.QueryRow(`SELECT count(*) FROM hc_sync_log WHERE outcome = 'failed'`).Scan(&failed)
	if failed != 0 {
		t.Fatalf("%d failures in the history", failed)
	}
}

// BS-03: right after ours went out, Hardcover shows a third review (changed
// there meanwhile). Ours is not taken as sent; the owner is asked which
// one stays, with both shown.
func TestReviewChangedOnHardcoverRightAfterSending(t *testing.T) {
	quickSettle(t)
	f := newSyncFixture(t)
	f.sentReview(t, 1, 100, "Review A.", false)
	f.gate.Rewrite(func(op string, vars map[string]any) {
		if obj, _ := vars["object"].(map[string]any); op == "BookServerUpdateUserBook" && obj["review_markdown"] != nil {
			obj["review_markdown"] = "Review C, written on the website."
		}
	})
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Review B.", HardcoverText: ptr("Review A.")})
	f.drain(t)
	f.gate.Rewrite(nil)
	o := f.own(t, 1)
	if o.State != ReviewConflict || o.Text != "Review B." || o.HardcoverText != "Review C, written on the website." {
		t.Fatalf("after a third review showed: %+v, want a conflict showing both", o)
	}
	if reason, _, ok := f.prompt(t, 1); !ok || reason != review.ReasonHardcoverChanged {
		t.Fatalf("prompt: %q %v, want hardcoverChanged", reason, ok)
	}
}

// BS-03: only the spoiler mark changes. Old answers still show the old mark
// with the same words: that is no confirmation either.
func TestReviewSpoilerMarkMustBeConfirmed(t *testing.T) {
	quickSettle(t)
	f := newSyncFixture(t)
	f.sentReview(t, 1, 100, "Same words.", false)
	f.shelf.mu.Lock()
	f.shelf.stale = 10
	f.shelf.mu.Unlock()
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Same words.", Spoilers: true, HardcoverText: ptr("Same words.")})
	f.drain(t)
	if ub := f.remote(100); !ub.Spoilers {
		t.Fatalf("setup: the mark was not written: %+v", ub)
	}
	if o := f.own(t, 1); o.State != ReviewPending || !o.Spoilers || o.HardcoverSpoilers {
		t.Fatalf("after old answers only: %+v, want the marked review waiting", o)
	}
	f.freshAnswers()
	writes := f.reviewWrites()
	f.retry(t, 1)
	if o := f.own(t, 1); o.State != ReviewSent || !o.Spoilers || !o.HardcoverSpoilers {
		t.Fatalf("after the next try: %+v", o)
	}
	if got := f.reviewWrites(); got != writes {
		t.Fatalf("the next try wrote %d more time(s)", got-writes)
	}
}

// EX-1: Hardcover gives a review back as plain text. A formatted review
// whose answer was lost is found there on the next try as Hardcover's plain
// copy: that is ours, not a review changed on Hardcover.
func TestFormattedReviewAfterALostAnswer(t *testing.T) {
	quickSettle(t)
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.drain(t)
	f.gate.LoseAnswer("BookServerUpdateUserBook", func(vars map[string]any) bool {
		obj, _ := vars["object"].(map[string]any)
		return obj["review_markdown"] != nil
	})
	f.save(t, 1, ReviewInput{Rating: 4, Text: "I *loved* it.\n\n## Why\n\n- the [harbour](https://example.com) scenes"})
	f.drain(t) // applied on Hardcover, answer lost
	if got := f.remote(100).Review; strings.Contains(got, "*") || !strings.Contains(got, "loved") {
		t.Fatalf("setup: Hardcover has %q, want its plain copy of ours", got)
	}
	if o := f.own(t, 1); o.State != ReviewPending {
		t.Fatalf("after the lost answer: %+v", o)
	}
	f.retry(t, 1)
	if reason, _, ok := f.prompt(t, 1); ok {
		t.Fatalf("the owner's own review was taken for a change on Hardcover (prompt %q)", reason)
	}
	if o := f.own(t, 1); o.State != ReviewSent {
		t.Fatalf("after the next try: %+v, want sent", o)
	}
}

// EX-1 and BS-03 together: a formatted review that Hardcover shows only
// after the looks are over is confirmed on the next try, not asked about.
func TestFormattedReviewConfirmedLate(t *testing.T) {
	quickSettle(t)
	f := newSyncFixture(t)
	f.sentReview(t, 1, 100, "Plain words.", false)
	f.shelf.mu.Lock()
	f.shelf.stale = 10
	f.shelf.mu.Unlock()
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Some **bold** words.", HardcoverText: ptr("Plain words.")})
	f.drain(t)
	if o := f.own(t, 1); o.State != ReviewPending {
		t.Fatalf("after old answers only: %+v", o)
	}
	f.freshAnswers()
	f.retry(t, 1)
	if _, _, ok := f.prompt(t, 1); ok {
		t.Fatal("asked about the owner's own review")
	}
	if o := f.own(t, 1); o.State != ReviewSent || o.HardcoverText != "Some bold words." {
		t.Fatalf("after the next try: %+v", o)
	}
}

// What a review comes back as from Hardcover still counts as the same
// review; another review never does.
func TestSameReviewIgnoresMarkdownOnly(t *testing.T) {
	for _, c := range []struct {
		ours, back string
		same       bool
	}{
		{"I *loved* it.", "I loved it.", true},
		{"**Bold** and __strong__ and ~~gone~~ and `code`", "Bold and strong and gone and code", true},
		{"# Title\n\n> quoted\n\n- one\n- two\n1. first", "Title\nquoted\none\ntwo\nfirst", true},
		{"See [the site](https://example.com/x_y).", "See the site.", true},
		{"Line one\n\nLine two", "Line one\nLine two", true},
		{"Above\n\n---\n\nBelow", "Above\nBelow", true},
		{"Its great.", "It's great.", false},
		{"Review A.", "Review B.", false},
	} {
		if got := sameReview(c.ours, c.back); got != c.same {
			t.Errorf("sameReview(%q, %q) = %v, want %v", c.ours, c.back, got, c.same)
		}
	}
	if !sameWords("Tables | a | b |", "Tables a b") || sameWords("Review A.", "Review C.") {
		t.Error("sameWords: words decide")
	}
}

// BS-21: a review goes out with the review fields only. A status changed on
// Hardcover since the last refresh stays, whatever the status rule says.
func TestReviewKeepsNewerHardcoverStatus(t *testing.T) {
	for _, dir := range []string{DirOff, DirBoth} {
		t.Run(dir, func(t *testing.T) {
			f := newSyncFixture(t)
			f.finished(t, 1, 100)
			f.shelve(t, 100, hcEntry{status: 3, at: t0})
			f.rules(t, func(s *SyncSettings) { s.Status = dir })
			f.save(t, 1, ReviewInput{Rating: 4, Text: "Good."})
			f.onHardcover(100, func(ub *fakeUB) { ub.Status = 2 }) // re-reading, set on Hardcover
			f.drain(t)
			ub := f.remote(100)
			if ub.Review != "Good." {
				t.Fatalf("review not sent: %+v", ub)
			}
			if ub.Status != 2 {
				t.Errorf("Hardcover status went from 2 (set there) to %d with the review", ub.Status)
			}
		})
	}
}

// BS-21: a rating takes the status along, but never an old one: a status
// changed on Hardcover since the last refresh stays and follows the rule.
func TestRatingKeepsNewerHardcoverStatus(t *testing.T) {
	for dir, wantLocal := range map[string]string{DirOff: "read", DirBoth: "reading"} {
		t.Run(dir, func(t *testing.T) {
			f := newSyncFixture(t)
			f.finished(t, 1, 100)
			f.shelve(t, 100, hcEntry{status: 3, at: t0})
			f.rules(t, func(s *SyncSettings) { s.Status = dir })
			f.save(t, 1, ReviewInput{Rating: 4})
			f.onHardcover(100, func(ub *fakeUB) { ub.Status = 2 })
			f.drain(t)
			ub := f.remote(100)
			if ub.Rating == nil || *ub.Rating != 4 {
				t.Fatalf("rating not sent: %+v", ub)
			}
			if ub.Status != 2 {
				t.Errorf("Hardcover status went from 2 (set there) to %d with the rating", ub.Status)
			}
			if got := f.lib(t, 1).status; got != wantLocal {
				t.Errorf("library status %q, want %q", got, wantLocal)
			}
		})
	}
}

// A late answer, still showing the status from before our own push, is no
// change made on Hardcover: the rating goes out and the status stays.
func TestRatingAfterStatusPushIgnoresLateAnswer(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, at: t0})
	f.agreed(t, 1, 100, kv{"status": "reading", "progress": "", "rating": "", "started": "", "finished": ""})
	f.shelf.mu.Lock()
	var id int64
	var old string
	for _, ub := range f.shelf.ubs {
		id, old = ub.ID, f.shelf.json(ub)
	}
	f.shelf.mu.Unlock()

	f.setLocal(t, 1, libState{status: "read"}, t0.Add(2*time.Hour))
	f.syncNow(t, 1)
	if ub := f.remote(100); ub.Status != 3 {
		t.Fatalf("status not sent: %+v", ub)
	}
	late := &staleUB{json: old, left: 1}
	f.shelf.mu.Lock()
	f.shelf.behind = map[int64]*staleUB{id: late}
	f.shelf.mu.Unlock()
	four := 4.0
	f.setLocal(t, 1, libState{status: "read", rating: &four}, t0.Add(3*time.Hour))
	f.syncNow(t, 1)

	if late.left != 0 {
		t.Fatal("the entry was not looked at")
	}
	ub := f.remote(100)
	if ub.Status != 3 || ub.Rating == nil || *ub.Rating != 4 {
		t.Errorf("on Hardcover: %+v", ub)
	}
	if got := f.lib(t, 1).status; got != "read" {
		t.Errorf("library status %q, want read", got)
	}
}

// Only the spoiler mark changed on Hardcover since the form was opened: it
// is not overwritten unseen either.
func TestOwnReviewSpoilerMarkChangedOnHardcover(t *testing.T) {
	// setup: "Same words." is on Hardcover with the mark was; the form showed
	// that, then the mark was turned over on the website.
	setup := func(t *testing.T, was bool, in ReviewInput) *syncFixture {
		f := newSyncFixture(t)
		f.finished(t, 1, 100)
		f.drain(t)
		f.onHardcover(100, func(ub *fakeUB) { ub.Review, ub.Spoilers = "Same words.", was })
		f.refresh(t)
		f.onHardcover(100, func(ub *fakeUB) { ub.Spoilers = !was })
		f.save(t, 1, in)
		f.drain(t)
		return f
	}
	asked := func(t *testing.T, f *syncFixture, theirs bool) {
		t.Helper()
		if ub := f.remote(100); ub.Review != "Same words." || ub.Spoilers != theirs {
			t.Fatalf("overwritten: %q spoilers %v", ub.Review, ub.Spoilers)
		}
		if reason, _, ok := f.prompt(t, 1); !ok || reason != review.ReasonHardcoverChanged {
			t.Fatalf("prompt: %v %q", ok, reason)
		}
		if o := f.own(t, 1); o.State != ReviewConflict || o.HardcoverSpoilers != theirs || o.Spoilers == theirs {
			t.Fatalf("form: %+v", o)
		}
	}
	for _, was := range []bool{false, true} {
		t.Run("new text, mark was "+map[bool]string{false: "off", true: "on"}[was], func(t *testing.T) {
			f := setup(t, was, ReviewInput{Rating: 4, Text: "New words.", Spoilers: was, HardcoverText: ptr("Same words."), HardcoverSpoilers: ptr(was)})
			asked(t, f, !was)
			// Seen now: ours goes out.
			f.save(t, 1, ReviewInput{Rating: 4, Text: "New words.", Spoilers: was, HardcoverText: ptr("Same words."), HardcoverSpoilers: ptr(!was)})
			f.drain(t)
			if ub := f.remote(100); ub.Review != "New words." || ub.Spoilers != was {
				t.Fatalf("after the answer: %q spoilers %v", ub.Review, ub.Spoilers)
			}
		})
	}
	t.Run("the server's last seen mark counts when the form sends none", func(t *testing.T) {
		asked(t, setup(t, false, ReviewInput{Rating: 4, Text: "New words."}), true)
	})
	t.Run("the cache already has the new mark, the form does not", func(t *testing.T) {
		f := newSyncFixture(t)
		f.finished(t, 1, 100)
		f.drain(t)
		f.onHardcover(100, func(ub *fakeUB) { ub.Review, ub.Spoilers = "Same words.", true })
		f.refresh(t)
		f.save(t, 1, ReviewInput{Rating: 4, Text: "Same words.", HardcoverText: ptr("Same words."), HardcoverSpoilers: ptr(false)})
		f.drain(t)
		asked(t, f, true)
	})
	t.Run("ours says the same: sent", func(t *testing.T) {
		f := setup(t, false, ReviewInput{Rating: 4, Text: "New words.", Spoilers: true, HardcoverText: ptr("Same words."), HardcoverSpoilers: ptr(false)})
		if ub := f.remote(100); ub.Review != "New words." || !ub.Spoilers {
			t.Fatalf("not sent: %q spoilers %v", ub.Review, ub.Spoilers)
		}
	})
	t.Run("stars alone leave the mark", func(t *testing.T) {
		f := setup(t, false, ReviewInput{Rating: 2, Text: "Same words.", HardcoverText: ptr("Same words."), HardcoverSpoilers: ptr(false)})
		if ub := f.remote(100); ub.Review != "Same words." || !ub.Spoilers || *ub.Rating != 2 {
			t.Fatalf("on Hardcover: %+v", ub)
		}
	})
	t.Run("a review taken away has no mark to keep", func(t *testing.T) {
		f := setup(t, false, ReviewInput{Rating: 4, HardcoverText: ptr("Same words."), HardcoverSpoilers: ptr(false)})
		if ub := f.remote(100); ub.Review != "" {
			t.Fatalf("not cleared: %q", ub.Review)
		}
	})
	t.Run("saved before the mark was kept: only the text counts", func(t *testing.T) {
		f := newSyncFixture(t)
		f.finished(t, 1, 100)
		f.drain(t)
		f.onHardcover(100, func(ub *fakeUB) { ub.Review = "Same words." })
		f.refresh(t)
		f.save(t, 1, ReviewInput{Rating: 4, Text: "New words."})
		if _, err := f.st.W.Exec(`UPDATE own_reviews SET hc_spoilers = NULL`); err != nil {
			t.Fatal(err)
		}
		f.onHardcover(100, func(ub *fakeUB) { ub.Spoilers = true })
		f.drain(t)
		if ub := f.remote(100); ub.Review != "New words." {
			t.Fatalf("not sent: %q", ub.Review)
		}
	})
}

// Saving a review queues the book for Hardcover itself, also when only the
// words changed: nothing else has to happen for the app's own round to send
// it.
func TestSavedReviewIsQueuedAndSent(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.save(t, 1, ReviewInput{Rating: 4})
	f.drain(t)
	if _, _, _, ok := f.queueRow(t, 1); ok {
		t.Fatal("the stars are still waiting")
	}
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Only words."})
	if _, _, _, ok := f.queueRow(t, 1); !ok {
		t.Fatal("the saved review is not queued for Hardcover")
	}
	// The sync loop's round: not at once, so that quick edits go out together,
	// but as soon as the edit has settled.
	f.svc.syncRound(context.Background(), now(), time.Time{})
	if ub := f.remote(100); ub == nil || ub.Review != "" {
		t.Fatalf("sent before the edit settled: %+v", ub)
	}
	f.svc.syncRound(context.Background(), now().Add(time.Minute), time.Time{})
	if ub := f.remote(100); ub == nil || ub.Review != "Only words." {
		t.Fatalf("on Hardcover: %+v", ub)
	}
}
