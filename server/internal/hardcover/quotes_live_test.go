//go:build live

package hardcover

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestLiveQuoteExists checks that a private quote is found while it is on
// Hardcover and not once it was deleted, which the answer to a change does
// not show. It writes to the account: use the test account.
//
//	HARDCOVER_TOKEN=hc_pat_... go test -tags live ./internal/hardcover -run '^TestLiveQuoteExists$' -v
func TestLiveQuoteExists(t *testing.T) {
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
	if err != nil || len(ubs) == 0 {
		t.Fatalf("%d books, %v", len(ubs), err)
	}
	q := Quotes{S: &Service{Client: c}}
	id, err := q.SaveQuote(ctx, 0, ubs[0].BookID, "Live check, please ignore.", 0, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = q.DeleteQuote(context.Background(), id) }()
	if there, err := q.QuoteExists(ctx, id); err != nil || !there {
		t.Errorf("a new private quote: there %v, %v", there, err)
	}
	if err := q.DeleteQuote(ctx, id); err != nil {
		t.Fatal(err)
	}
	if there, err := q.QuoteExists(ctx, id); err != nil || there {
		t.Errorf("a deleted quote: there %v, %v", there, err)
	}
	got, err := q.SaveQuote(ctx, id, ubs[0].BookID, "Live check, please ignore. (2)", 0, 3)
	t.Logf("a change to the deleted quote %d answers %d, %v", id, got, err)
	if got != id && got != 0 { // it was added again: take that one off too
		_ = q.DeleteQuote(context.Background(), got)
	}
}
