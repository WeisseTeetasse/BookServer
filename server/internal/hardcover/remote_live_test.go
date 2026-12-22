//go:build live

package hardcover

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestLive checks every query against the real Hardcover API (read only).
// It is only built with the tag "live", and then still needs a token:
//
//	HARDCOVER_TOKEN=hc_pat_... go test -tags live ./internal/hardcover -run '^TestLive$' -v
//
// It costs about ten requests of the daily allowance.
func TestLive(t *testing.T) {
	token := os.Getenv("HARDCOVER_TOKEN")
	if token == "" {
		t.Skip("HARDCOVER_TOKEN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := NewClient(os.Getenv("HARDCOVER_URL"))
	c.SetToken(token)
	// Its own transport: the default one refuses other hosts in tests.
	c.HTTP.Transport = &http.Transport{Proxy: http.ProxyFromEnvironment}

	me, err := c.Me(ctx)
	if err != nil {
		t.Fatalf("me: %v", err)
	}
	t.Logf("user %d %s", me.ID, me.Username)

	lists, err := c.MyLists(ctx)
	if err != nil {
		t.Fatalf("lists: %v", err)
	}
	t.Logf("%d lists", len(lists))
	followed, err := c.FollowedLists(ctx, me.ID)
	if err != nil {
		t.Fatalf("followed lists: %v", err)
	}
	t.Logf("%d followed lists", len(followed))
	for _, l := range lists {
		if l.BooksCount == 0 {
			continue
		}
		entries, err := c.ListBooks(ctx, l.ID)
		if err != nil {
			t.Fatalf("list %d: %v", l.ID, err)
		}
		t.Logf("list %q: %d books (count says %d)", l.Name, len(entries), l.BooksCount)
		break
	}

	ubs, err := c.UserBooks(ctx, me.ID, nil, nil)
	if err != nil {
		t.Fatalf("user books: %v", err)
	}
	t.Logf("%d user books", len(ubs))
	recent := time.Now().Add(-time.Hour)
	if _, err := c.UserBooks(ctx, me.ID, &recent, nil); err != nil {
		t.Fatalf("user books since: %v", err)
	}
	for _, u := range ubs {
		if u.Status == "" || u.BookID == 0 {
			t.Errorf("bad user book %+v", u)
		}
	}

	books, err := c.Books(ctx, Background, []int64{427401})
	if err != nil || len(books) != 1 {
		t.Fatalf("books: %v %d", err, len(books))
	}
	b := books[0]
	if b.Title != "A Wizard of Earthsea" || len(b.Authors) == 0 || b.SeriesName == "" || b.ImageURL == "" || b.Slug == "" {
		t.Errorf("book details: %+v", b)
	}

	ids, err := c.BookIDsByISBN(ctx, Background, ISBNForms("9780547773742"))
	if err != nil || len(ids) == 0 || ids[0] != 427401 {
		t.Errorf("isbn: %v %v", err, ids)
	}

	hits, err := c.SearchBooks(ctx, Interactive, "Piranesi Susanna Clarke", 1, 10)
	if err != nil || len(hits) == 0 {
		t.Fatalf("search: %v %d", err, len(hits))
	}
	ranked := Rank(LocalBook{Title: "Piranesi", Authors: []string{"Susanna Clarke"}}, hits, nil)
	if ranked[0].Book.Title != "Piranesi" || Decide(ranked) != DecideAuto {
		t.Errorf("piranesi match: %v %+v", Decide(ranked), summary(ranked))
	}
	q := c.Quota()
	t.Logf("daily allowance left: %d of %d", q.DailyRemaining, q.DailyLimit)

	main, covers, err := c.Covers(ctx, Interactive, 377842)
	if err != nil {
		t.Fatalf("covers: %v", err)
	}
	if main.URL == "" || main.Width == 0 || len(covers) < 20 || covers[0].Cover.URL == "" || covers[0].EditionID == 0 {
		t.Fatalf("covers: main %+v, %d editions, first %+v", main, len(covers), covers[:min(1, len(covers))])
	}
	t.Logf("%d edition covers, first %+v", len(covers), covers[0])
}
