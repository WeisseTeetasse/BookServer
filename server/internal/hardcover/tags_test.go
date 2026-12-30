package hardcover

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"bookserver/internal/store/dbq"
)

// Genres and moods: the most used first, the same tag written differently counted together, and nothing odd breaks the book.
func TestTagsOfABook(t *testing.T) {
	for _, x := range []struct{ tags, genres, moods string }{
		{`{"Genre":[{"tag":"fantasy","count":3},{"tag":"Sci-Fi","count":4},{"tag":"science  fiction","count":"5"},{"tag":"Fantasy","count":2},{"tag":" ","count":9},{"tag":"history of war"}],
			"Mood":[{"tag":"dark","count":1}]}`, "[Science Fiction Fantasy History of War]", "[Dark]"},
		{`{"Genre":[{"tag":"a","count":9},{"tag":"b","count":8},{"tag":"c","count":7},{"tag":"d","count":6},{"tag":"e","count":5},{"tag":"f","count":4},{"tag":"g","count":3}]}`, "[A B C D E F]", "[]"},
		{`{}`, "[]", "[]"},
		{`null`, "[]", "[]"},
		{`[]`, "[]", "[]"},
		{`"text"`, "[]", "[]"},
	} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"data":{"books":[{"id":5,"title":"T","cached_tags":`+x.tags+`}]}}`)
		})
		books, err := c.Books(context.Background(), Background, []int64{5})
		if err != nil || len(books) != 1 || books[0].Title != "T" {
			t.Fatalf("%s: %v %+v", x.tags, err, books)
		}
		if g, m := fmt.Sprint(books[0].Genres), fmt.Sprint(books[0].Moods); g != x.genres || m != x.moods {
			t.Errorf("%s: genres %s moods %s, want %s %s", x.tags, g, m, x.genres, x.moods)
		}
	}
}

// Genres are asked for once: a book without any is not fetched over and over.
func TestGenresAskedForOnce(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	f.book(t, 1, 100) // from before the genres: just fetched, but without them
	missing := func() string {
		t.Helper()
		ids, err := f.st.RQ.HCBookIDsMissingDetails(ctx, dbq.HCBookIDsMissingDetailsParams{StaleBefore: time.Now().UTC().Add(-bookDetailsTTL), Lim: 10})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(ids)
	}
	if got := missing(); got != "[100]" {
		t.Fatalf("to fetch: %s, want the book without genres", got)
	}
	if err := f.svc.saveBooks(ctx, []Book{{ID: 100, Title: "x", Complete: true}}); err != nil {
		t.Fatal(err)
	}
	if got := missing(); got != "[]" {
		t.Errorf("to fetch after an answer without tags: %s", got)
	}
	if err := f.svc.saveBooks(ctx, []Book{{ID: 100, Title: "x", Complete: true, Genres: []string{"War"}, Moods: []string{"Dark"}}}); err != nil {
		t.Fatal(err)
	}
	var g, m string
	if err := f.st.R.QueryRow(`SELECT genres, moods FROM hc_books WHERE id = 100`).Scan(&g, &m); err != nil || g != `["War"]` || m != `["Dark"]` {
		t.Errorf("kept: %s %s %v", g, m, err)
	}
}

// Which reads are audiobooks: by the edition's format, or by its length when it has no pages.
func TestAudioEdition(t *testing.T) {
	for edition, want := range map[string]bool{
		`{"id":1,"reading_format_id":2,"pages":300}`:           true,
		`{"id":1,"reading_format_id":1,"audio_seconds":3600}`:  false,
		`{"id":1,"reading_format_id":4,"pages":300}`:           false,
		`{"id":1,"audio_seconds":3600}`:                        true,
		`{"id":1,"audio_seconds":3600,"pages":300}`:            false,
		`{"id":1,"reading_format_id":null,"audio_seconds":60}`: true,
		`null`: false,
	} {
		var r rawUserBook
		if err := json.Unmarshal([]byte(`{"id":7,"book_id":100,"status_id":3,"user_book_reads":[{"id":1,"edition":`+edition+`}]}`), &r); err != nil {
			t.Fatal(err)
		}
		ub, ok := r.userBook()
		if !ok || ub.Audio != want {
			t.Errorf("%s: audio %v, want %v", edition, ub.Audio, want)
		}
	}
}

// Asking for the details that are missing comes to an end, also with a merged
// record (its tags are not taken) and one Hardcover does not know.
func TestMissingDetailsComeToAnEnd(t *testing.T) {
	f := newSyncFixture(t)
	for i := range int64(3) {
		f.book(t, i+1, 100+i)
	}
	asked := 0
	f.svc.Client = testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if asked++; asked > 3 {
			t.Error("asked for the same books over and over")
			http.Error(w, "enough", 400)
			return
		}
		io.WriteString(w, `{"data":{"books":[{"id":100,"title":"T","cached_tags":{"Genre":[{"tag":"War","count":1}]}},{"id":101,"title":"M","canonical_id":100}]}}`)
	})
	n, err := f.svc.fetchMissingBooks(context.Background(), func(int) {})
	if err != nil || n != 3 || asked != 1 {
		t.Errorf("%d books in %d requests (%v), want 3 in 1", n, asked, err)
	}
	var got string
	if err := f.st.R.QueryRow(`SELECT group_concat(title || ' ' || genres, ', ') FROM (SELECT * FROM hc_books ORDER BY id)`).Scan(&got); err != nil || got != `T ["War"], M [], x []` {
		t.Errorf("kept: %s %v", got, err)
	}
}
