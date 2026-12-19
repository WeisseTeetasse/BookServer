//go:build live

package hardcover

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestLiveReviewKeepsStatus checks that an update_user_book with only the
// review fields leaves the entry's status alone (a rating alone does not:
// it marks the book read). It writes to the account: use the test account.
//
//	HARDCOVER_TOKEN=hc_pat_... go test -tags live ./internal/hardcover -run '^TestLiveReviewKeepsStatus$' -v
func TestLiveReviewKeepsStatus(t *testing.T) {
	token := os.Getenv("HARDCOVER_TOKEN")
	if token == "" {
		t.Skip("HARDCOVER_TOKEN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := NewClient(os.Getenv("HARDCOVER_URL"))
	c.SetToken(token)
	c.HTTP.Transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
	me, err := c.Me(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ubs, err := c.UserBooks(ctx, me.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ub UserBook
	for _, u := range ubs {
		if u.Status == "want" && u.Rating == nil && u.Review == "" {
			ub = u
			break
		}
	}
	if ub.ID == 0 {
		t.Skip("no unrated want-to-read entry without a review on the account")
	}
	t.Logf("entry %d (book %d), status %s", ub.ID, ub.BookID, ub.Status)
	defer func() {
		_ = c.UpdateUserBook(context.Background(), ub.ID, map[string]any{"review_slate": emptySlate, "review_has_spoilers": false})
	}()
	if err := c.UpdateUserBook(ctx, ub.ID, map[string]any{"review_markdown": "Live check, please ignore.", "review_has_spoilers": false}); err != nil {
		t.Fatal(err)
	}
	var got UserBook
	for i := 0; i < 8; i++ {
		time.Sleep(time.Second)
		if got, _, err = c.UserBook(ctx, ub.ID); err != nil {
			t.Fatal(err)
		}
		if got.Review != "" {
			break
		}
	}
	t.Logf("after the review: status %s, review %q, rating %v", got.Status, got.Review, got.Rating)
	if got.Review == "" {
		t.Fatal("the review never showed")
	}
	if got.Status != "want" {
		t.Errorf("a review alone changed the status to %s", got.Status)
	}
}
