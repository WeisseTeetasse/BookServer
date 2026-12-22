package hardcover

import (
	"encoding/json"
	"os"
	"testing"
)

func TestNormalizeISBN(t *testing.T) {
	cases := map[string]string{
		"978-0-547-77374-2": "9780547773742",
		"0547773749":        "9780547773742",
		"0-8044-2957-X":     "9780804429573",
		"9780547773743":     "", // bad check digit
		"12345":             "",
		"":                  "",
	}
	for in, want := range cases {
		if got := NormalizeISBN(in); got != want {
			t.Errorf("NormalizeISBN(%q) = %q, want %q", in, got, want)
		}
	}
	forms := ISBNForms("9780547773742")
	if len(forms) != 2 || forms[1] != "0547773749" {
		t.Errorf("ISBNForms = %v", forms)
	}
	if f := ISBNForms("9798820934841"); len(f) != 1 {
		t.Errorf("979 ISBNs have no ISBN-10: %v", f)
	}
}

func loadSearch(t *testing.T, name string) []Book {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Data struct {
			Search struct {
				Results json.RawMessage `json:"results"`
			} `json:"search"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	books, err := parseSearchResults(resp.Data.Search.Results)
	if err != nil {
		t.Fatal(err)
	}
	return books
}

func TestParseSearchResults(t *testing.T) {
	books := loadSearch(t, "search_earthsea.json")
	if len(books) != 5 {
		t.Fatalf("got %d books", len(books))
	}
	b := books[0]
	if b.ID != 427401 || b.Title != "A Wizard of Earthsea" || len(b.Authors) != 1 || b.Authors[0] != "Ursula K. Le Guin" {
		t.Fatalf("first hit: %+v", b)
	}
	if b.SeriesName != "Earthsea Cycle" || b.SeriesPosition == nil || *b.SeriesPosition != 1 || b.ReleaseYear != 1968 || b.UsersCount < 1000 {
		t.Fatalf("series/year/users: %+v", b)
	}
	if !books[1].Compilation {
		t.Fatalf("trilogy should be a compilation")
	}
	// The graphic novel's illustrator is not a primary author.
	if g := books[2]; len(g.Authors) != 1 {
		t.Fatalf("graphic novel authors: %v", g.Authors)
	}
	// results delivered as a JSON string work too.
	raw, _ := json.Marshal(`{"hits":[{"document":{"id":"7","title":"X"}}]}`)
	got, err := parseSearchResults(raw)
	if err != nil || len(got) != 1 || got[0].ID != 7 {
		t.Fatalf("string results: %v %+v", err, got)
	}
}

func TestRankRealSearches(t *testing.T) {
	// Search puts compilations, adaptations and study guides near the top;
	// scoring must still pick the book itself, confidently.
	ranked := Rank(LocalBook{Title: "A Wizard of Earthsea", Authors: []string{"Le Guin, Ursula K."}, Year: 2012},
		loadSearch(t, "search_earthsea.json"), nil)
	if ranked[0].BookID != 427401 || Decide(ranked) != DecideAuto {
		t.Fatalf("earthsea: %v %+v", Decide(ranked), summary(ranked))
	}

	ranked = Rank(LocalBook{Title: "Piranesi", Authors: []string{"Susanna Clarke"}},
		loadSearch(t, "search_piranesi.json"), nil)
	if ranked[0].BookID != 175280 || Decide(ranked) != DecideAuto {
		t.Fatalf("piranesi: %v %+v", Decide(ranked), summary(ranked))
	}

	// "Dune" alone: the novel, not the sequels or the graphic novel, even
	// when the author search (which misses the novel) is in the pool too.
	pool := append(loadSearch(t, "search_dune_author.json"), loadSearch(t, "search_dune_title.json")...)
	ranked = Rank(LocalBook{Title: "Dune", Authors: []string{"Herbert, Frank"}}, pool, nil)
	if ranked[0].BookID != 312460 || Decide(ranked) != DecideAuto {
		t.Fatalf("dune: %v %+v", Decide(ranked), summary(ranked[:3]))
	}
	// With only the author search, nothing it found is good enough to link.
	ranked = Rank(LocalBook{Title: "Dune", Authors: []string{"Frank Herbert"}}, loadSearch(t, "search_dune_author.json"), nil)
	if Decide(ranked) == DecideAuto {
		t.Fatalf("dune (author search only) auto-linked: %+v", summary(ranked[:3]))
	}

	// Asking for the omnibus finds the omnibus.
	ranked = Rank(LocalBook{Title: "The Earthsea Trilogy", Authors: []string{"Ursula K. Le Guin"}},
		loadSearch(t, "search_earthsea.json"), nil)
	if ranked[0].BookID != 439824 {
		t.Fatalf("trilogy: %+v", summary(ranked))
	}
}

func TestDecide(t *testing.T) {
	wizard := Book{ID: 1, Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, UsersCount: 5000, ISBNs: []string{"9780547773742"}}
	dup := Book{ID: 2, Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, UsersCount: 3}
	local := LocalBook{Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}}

	// A popular canonical book wins over a thin duplicate.
	if d := Decide(Rank(local, []Book{wizard, dup}, nil)); d != DecideAuto {
		t.Errorf("canonical vs duplicate: %v", d)
	}
	// Two equally popular books with the same title: ask.
	dup.UsersCount = 4000
	if d := Decide(Rank(local, []Book{wizard, dup}, nil)); d != DecideReview {
		t.Errorf("two popular duplicates: %v", d)
	}
	// ISBN found in the search document settles it.
	local.ISBN = "0547773749"
	r := Rank(local, []Book{wizard, dup}, nil)
	if r[0].BookID != 1 || !r[0].ByISBN || Decide(r) != DecideAuto {
		t.Errorf("isbn: %+v", summary(r))
	}
	// An ISBN hit whose title and author do not fit goes to review, even
	// when the ISBN is printed in the book (an ad, a reused number).
	odd := Book{ID: 3, Title: "Cooking for Two", Authors: []string{"Someone Else"}}
	for _, lb := range []LocalBook{
		{Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, ISBN: "9780547773742"},
		{Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, Printed: []string{"9780547773742"}},
	} {
		r = Rank(lb, []Book{odd}, map[int64][]string{3: {"9780547773742"}})
		if Decide(r) != DecideReview {
			t.Errorf("odd isbn hit: %v %+v", Decide(r), summary(r))
		}
	}
	// Nothing similar.
	r = Rank(LocalBook{Title: "Piranesi", Authors: []string{"Susanna Clarke"}}, []Book{{ID: 9, Title: "God Emperor of Dune", Authors: []string{"Frank Herbert"}}}, nil)
	if Decide(r) != DecideNone {
		t.Errorf("unrelated: %v %+v", Decide(r), summary(r))
	}
	if Decide(nil) != DecideNone {
		t.Errorf("empty")
	}
}

func summary(r []Candidate) []string {
	var out []string
	for _, c := range r {
		b, _ := json.Marshal(c)
		out = append(out, c.Book.Title+" "+string(b))
	}
	return out
}

func TestPrintedISBNWins(t *testing.T) {
	// The file's metadata ISBN points at one book, the ISBN printed inside
	// at another: the printed one wins, and is linked automatically.
	printed := Book{ID: 1, Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, UsersCount: 100}
	meta := Book{ID: 2, Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, UsersCount: 5000}
	lb := LocalBook{Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, ISBN: "9780547773742", Printed: []string{"9781473226814"}}
	r := Rank(lb, []Book{meta, printed}, map[int64][]string{1: {"9781473226814"}, 2: {"9780547773742"}})
	if r[0].BookID != 1 || r[0].ISBNSource != "printed" || r[1].ISBNSource != "metadata" || Decide(r) != DecideAuto {
		t.Fatalf("printed vs metadata: %v %+v", Decide(r), summary(r))
	}

	// A printed-ISBN match beats a better-looking search result, as long as
	// its title or author is plausible.
	other := Book{ID: 3, Title: "A Wizard of Earthsea", Subtitle: "Anniversary Edition", Authors: []string{"Ursula K. Le Guin"}, UsersCount: 9000}
	viaISBN := Book{ID: 4, Title: "Wizard of Earthsea (Earthsea, #1)", Authors: []string{"U. K. Le Guin"}, UsersCount: 3}
	lb = LocalBook{Title: "A Wizard of Earthsea", Subtitle: "Anniversary Edition", Authors: []string{"Ursula K. Le Guin"}, Printed: []string{"9781473226814"}}
	r = Rank(lb, []Book{other, viaISBN}, map[int64][]string{4: {"9781473226814"}})
	if r[0].BookID != 4 || Decide(r) != DecideAuto {
		t.Fatalf("printed vs search: %v %+v", Decide(r), summary(r))
	}
}

// Ship of Destiny prints its own ebook ISBN and, as "Source ISBN", a number
// Hardcover files under Ship of Magic (book one of the trilogy). The ISBN
// must not make Ship of Magic a near-tie: the book whose title and author
// fit wins, and is linked automatically.
func TestForeignPrintedISBNDistrusted(t *testing.T) {
	destiny := Book{ID: 378786, Title: "Ship of Destiny", Authors: []string{"Robin Hobb"}, UsersCount: 4000}
	magic := Book{ID: 445824, Title: "Ship of Magic", Authors: []string{"Robin Hobb"}, UsersCount: 6000}
	mad := Book{ID: 3, Title: "The Mad Ship", Authors: []string{"Robin Hobb"}, UsersCount: 4500}
	lb := LocalBook{Title: "Ship of Destiny", Authors: []string{"Robin Hobb"}, Printed: []string{"9780007370474", "9780006498858"}}
	r := Rank(lb, []Book{magic, mad, destiny}, map[int64][]string{378786: {"9780007370474"}, 445824: {"9780006498858"}})
	if r[0].BookID != destiny.ID || Decide(r) != DecideAuto {
		t.Fatalf("got %v %+v", Decide(r), summary(r))
	}
	for _, c := range r[1:] {
		if c.ByISBN || c.Score > 0.8 {
			t.Fatalf("other book kept the ISBN boost: %+v", summary(r))
		}
	}

	// Without a candidate that fits, an ISBN match with an unlike title is
	// still worth asking about (as before).
	r = Rank(lb, []Book{magic, mad}, map[int64][]string{445824: {"9780006498858"}})
	if r[0].BookID != magic.ID || !r[0].ByISBN || Decide(r) == DecideNone {
		t.Fatalf("lone isbn match: %v %+v", Decide(r), summary(r))
	}
}

// A mistyped ISBN is refused, whether it has 10 or 13 digits: it could name
// another book.
func TestMistypedISBN(t *testing.T) {
	if got := NormalizeISBN("0-306-40615-2"); got != "9780306406157" {
		t.Errorf("valid ISBN-10: %q", got)
	}
	for _, s := range []string{
		"0-306-40615-3", // wrong check digit
		"0-306-40651-2", // two digits swapped
		"030640X152",    // X anywhere but at the end
		"978-0-306-40615-8",
	} {
		if got := NormalizeISBN(s); got != "" {
			t.Errorf("NormalizeISBN(%q) = %q, want it refused", s, got)
		}
		if got := ISBNForms(s); got != nil {
			t.Errorf("ISBNForms(%q) = %v, want none", s, got)
		}
	}
}
