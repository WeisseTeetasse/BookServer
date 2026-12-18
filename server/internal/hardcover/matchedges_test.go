package hardcover

import (
	"math"
	"slices"
	"testing"
)

// Matching (docs/hardcover.md "How it works", "Where the ISBN comes from"):
// thresholds of Decide at their edges, the documented weights of Score,
// Rank's merging and order, and the title and author comparisons.

func cand(id int64, score float64, isbn string, users int) Candidate {
	return Candidate{BookID: id, Score: score, ISBNSource: isbn, ByISBN: isbn != "", Book: Book{ID: id, UsersCount: users}}
}

// Decide thresholds: auto from 0.85 with a clear lead or ISBN/popularity tie-break, review from 0.4, else none.
func TestDecideThresholdEdges(t *testing.T) {
	cases := []struct {
		name   string
		ranked []Candidate
		want   Decision
	}{
		{"nothing", nil, DecideNone},
		{"just below review", []Candidate{cand(1, 0.399, "", 0)}, DecideNone},
		{"at review", []Candidate{cand(1, 0.4, "", 0)}, DecideReview},
		{"just below auto", []Candidate{cand(1, 0.849, "", 0)}, DecideReview},
		{"at auto, alone", []Candidate{cand(1, 0.85, "", 0)}, DecideAuto},
		{"clear lead", []Candidate{cand(1, 0.9, "", 0), cand(2, 0.81, "", 0)}, DecideAuto},
		{"close runner-up", []Candidate{cand(1, 0.9, "", 0), cand(2, 0.83, "", 0)}, DecideReview},
		{"printed ISBN on the top pick only", []Candidate{cand(1, 0.9, "printed", 0), cand(2, 0.89, "", 0)}, DecideAuto},
		{"printed ISBN on both", []Candidate{cand(1, 0.95, "printed", 0), cand(2, 0.94, "printed", 0)}, DecideReview},
		{"printed beats metadata", []Candidate{cand(1, 0.95, "printed", 0), cand(2, 0.94, "metadata", 0)}, DecideAuto},
		{"metadata ISBN, runner-up by search", []Candidate{cand(1, 0.9, "metadata", 0), cand(2, 0.89, "", 0)}, DecideAuto},
		{"metadata ISBN on both", []Candidate{cand(1, 0.9, "metadata", 0), cand(2, 0.89, "metadata", 0)}, DecideReview},
		{"popular canonical book, five times the runner-up", []Candidate{cand(1, 0.9, "", 20), cand(2, 0.89, "", 4)}, DecideAuto},
		{"popular, but not five times", []Candidate{cand(1, 0.9, "", 20), cand(2, 0.89, "", 5)}, DecideReview},
		{"too few readers to tell", []Candidate{cand(1, 0.9, "", 19), cand(2, 0.89, "", 0)}, DecideReview},
		{"runner-up without readers", []Candidate{cand(1, 0.9, "", 20), cand(2, 0.89, "", 0)}, DecideAuto},
		{"below auto even with a printed ISBN", []Candidate{cand(1, 0.84, "printed", 0)}, DecideReview},
	}
	for _, c := range cases {
		if got := Decide(c.ranked); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// A lead of exactly the 0.08 margin is confident (scores have three decimals).
func TestDecideMarginExactlyAtEdge(t *testing.T) {
	for _, p := range [][2]float64{{0.85, 0.77}, {0.88, 0.80}, {0.9, 0.82}, {0.95, 0.87}, {0.851, 0.77}} {
		if got := Decide([]Candidate{cand(1, p[0], "", 0), cand(2, p[1], "", 0)}); got != DecideAuto {
			t.Errorf("%.3f vs %.3f: %s, want auto", p[0], p[1], got)
		}
	}
}

// Score weighs title 60 %, author 30 %, year and popularity 5 % each.
func TestScoreWeights(t *testing.T) {
	local := LocalBook{Title: "Piranesi", Authors: []string{"Susanna Clarke"}, Year: 2020}
	base := Book{ID: 1, Title: "Piranesi", Authors: []string{"Susanna Clarke"}, ReleaseYear: 2020}
	score := func(b Book) float64 { return Score(local, b, nil).Score }
	const tol = 0.0015 // scores are rounded to three decimals
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > tol {
			t.Errorf("%s: %.4f, want %.4f", name, got, want)
		}
	}

	popular := base
	popular.UsersCount = 1_000_000
	if d := score(popular) - score(base); d <= 0 || d > 0.05+tol {
		t.Errorf("popularity adds %.4f, want (0, 0.05]", d)
	}
	old := base
	old.ReleaseYear = 1950
	if d := score(base) - score(old); d <= 0 || d > 0.05+tol {
		t.Errorf("year costs %.4f, want (0, 0.05]", d)
	}
	other := base
	other.Authors = []string{"William J. Collopy"}
	near("author weight", score(base)-score(other), 0.3*(1-AuthorSimilarity(local.Authors, other.Authors)))
	retitled := base
	retitled.Title = "The Ladies of Grace Adieu"
	near("title weight", score(base)-score(retitled), 0.6*(1-TitleSimilarity(local.Title, "", retitled.Title, "")))
	popular.ReleaseYear = 2020
	if s := score(popular); s > 1 || s < 0.95 {
		t.Errorf("everything fits: %.3f", s)
	}
}

// Study guides, adaptations and omnibuses are penalised unless the library book is one too.
func TestScorePenalties(t *testing.T) {
	cases := []struct {
		local  string
		book   Book
		reason string
		want   bool
	}{
		{"Dune", Book{Title: "Summary of Dune"}, "study aid", true},
		{"Summary of Dune", Book{Title: "Summary of Dune"}, "study aid", false},
		{"Dune", Book{Title: "Dune", Subtitle: "The Graphic Novel"}, "adaptation or part", true},
		{"Dune: The Graphic Novel", Book{Title: "Dune", Subtitle: "The Graphic Novel"}, "adaptation or part", false},
		{"Dune", Book{Title: "Dune Chronicles", Compilation: true}, "compilation", true},
		{"The Dune Collection", Book{Title: "The Dune Collection", Compilation: true}, "compilation", false},
		{"Dune", Book{Title: "Dune"}, "compilation", false},
	}
	for _, c := range cases {
		c.book.ID = 1
		c.book.Authors = []string{"Frank Herbert"}
		got := slices.Contains(Score(LocalBook{Title: c.local, Authors: []string{"Frank Herbert"}}, c.book, nil).Reasons, c.reason)
		if got != c.want {
			t.Errorf("%q vs %q %q: %q %v, want %v", c.local, c.book.Title, c.book.Subtitle, c.reason, got, c.want)
		}
	}
	guide := Book{ID: 2, Title: "Piranesi", Subtitle: "Summary and Analysis", Authors: []string{"Susanna Clarke"}, UsersCount: 50}
	if d := Decide(Rank(LocalBook{Title: "Piranesi", Authors: []string{"Susanna Clarke"}}, []Book{guide}, nil)); d == DecideAuto {
		t.Errorf("study guide linked automatically")
	}
}

// An ISBN match links automatically unless neither title nor author fits.
func TestISBNMatchPlausibility(t *testing.T) {
	const isbn = "9780547773742"
	cases := []struct {
		name    string
		local   LocalBook
		book    Book
		want    Decision
		wantSrc string
	}{
		{"printed, only the author fits",
			LocalBook{Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, Printed: []string{isbn}},
			Book{ID: 1, Title: "The Lathe of Heaven", Authors: []string{"Ursula K. Le Guin"}}, DecideAuto, "printed"},
		{"printed, only the title fits",
			LocalBook{Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, Printed: []string{isbn}},
			Book{ID: 1, Title: "A Wizard of Earthsea", Authors: []string{"Someone Else"}}, DecideAuto, "printed"},
		{"printed, nothing fits",
			LocalBook{Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}, Printed: []string{isbn}},
			Book{ID: 1, Title: "Cooking for Two", Authors: []string{"Someone Else"}}, DecideReview, "printed"},
		{"metadata, the title fits",
			LocalBook{Title: "A Wizard of Earthsea", ISBN: "0547773749"},
			Book{ID: 1, Title: "A Wizard of Earthsea", Authors: []string{"Ursula K. Le Guin"}}, DecideAuto, "metadata"},
		{"printed also found in the search document's ISBNs",
			LocalBook{Title: "A Wizard of Earthsea", Printed: []string{isbn}},
			Book{ID: 1, Title: "A Wizard of Earthsea", ISBNs: []string{"0-547-77374-9"}}, DecideAuto, "printed"},
	}
	for _, c := range cases {
		var by map[int64][]string
		if len(c.book.ISBNs) == 0 {
			by = map[int64][]string{1: {isbn}}
		}
		r := Rank(c.local, []Book{c.book}, by)
		if d := Decide(r); d != c.want || r[0].ISBNSource != c.wantSrc {
			t.Errorf("%s: %s via %q (score %.3f), want %s via %q", c.name, d, r[0].ISBNSource, r[0].Score, c.want, c.wantSrc)
		}
	}
}

// Rank merges the same book found twice and orders by score, readers, then id.
func TestRankMergesAndOrders(t *testing.T) {
	local := LocalBook{Title: "Piranesi", Authors: []string{"Susanna Clarke"}, ISBN: "9780547773742"}
	fromSearch := Book{ID: 5, Title: "Piranesi", Authors: []string{"Susanna Clarke"}, UsersCount: 900}
	fromISBN := Book{ID: 5, Title: "Piranesi", Authors: []string{"Susanna Clarke"}}
	twinA := Book{ID: 8, Title: "Piranesi", Authors: []string{"Susanna Clarke"}, UsersCount: 10}
	twinB := Book{ID: 7, Title: "Piranesi", Authors: []string{"Susanna Clarke"}, UsersCount: 10}
	r := Rank(local, []Book{fromSearch, twinA, {Title: "no id"}, fromISBN, twinB}, map[int64][]string{5: {"9780547773742"}})
	var ids []int64
	for _, c := range r {
		ids = append(ids, c.BookID)
	}
	if !slices.Equal(ids, []int64{5, 7, 8}) {
		t.Fatalf("order %v, want [5 7 8]", ids)
	}
	if !r[0].ByISBN || r[0].Book.UsersCount != 900 {
		t.Errorf("merged candidate: %+v (want the ISBN hit with the search's reader count)", r[0])
	}
}

// Titles ignore leading articles, bracketed series notes, case, accents and
// "&"; subtitles cost a little; a different or longer title scores low.
func TestTitleSimilarityForms(t *testing.T) {
	equal := [][2]string{
		{"The Hobbit", "Hobbit"}, {"A Wizard of Earthsea", "Wizard of Earthsea"}, {"An Unkindness of Ghosts", "Unkindness of Ghosts"},
		{"Der Prozess", "Prozess"}, {"Die Verwandlung", "Verwandlung"}, {"Das Parfum", "Parfum"},
		{"Le Petit Prince", "Petit Prince"}, {"La Peste", "Peste"}, {"Les Misérables", "Miserables"},
		{"El Aleph", "Aleph"}, {"Il nome della rosa", "Nome della rosa"},
		{"The Left Hand of Darkness (Hainish Cycle #4)", "The Left Hand of Darkness"},
		{"BRONTË", "bronte"}, {"Pride & Prejudice", "Pride and Prejudice"},
	}
	for _, p := range equal {
		if s := TitleSimilarity(p[0], "", p[1], ""); s != 1 {
			t.Errorf("%q vs %q = %.3f, want 1", p[0], p[1], s)
		}
	}
	for _, p := range [][2]string{{"Dune: Deluxe Edition", "Dune"}, {"Dune - Deluxe Edition", "Dune"}, {"Dune; or, Arrakis", "Dune"}} {
		if s := TitleSimilarity(p[0], "", p[1], ""); s < 0.9 || s >= 1 {
			t.Errorf("%q vs %q = %.3f, want in [0.9, 1)", p[0], p[1], s)
		}
	}
	if s := TitleSimilarity("Of Mice and Men", "", "Mice and Men", ""); s >= 1 {
		t.Errorf("only articles are dropped: %.3f", s)
	}
	if s := TitleSimilarity("Harry Potter and the Philosopher's Stone", "", "Harry Potter & the Philosophers Stone", ""); s < 0.9 {
		t.Errorf("apostrophe and &: %.3f, want >= 0.9", s)
	}
	if s := TitleSimilarity("Project Hail Mary", "", "Project Hail Mary", "A Novel"); s != 1 {
		t.Errorf("subtitle kept apart = %.3f, want 1", s)
	}
	if s := TitleSimilarity("Dune", "", "Dune: The Graphic Novel", ""); s >= 0.95 {
		t.Errorf("a longer title is not the same book: %.3f, want < 0.95", s)
	}
	for _, p := range [][2]string{{"Dune", "God Emperor of Dune"}, {"Piranesi", "The Ladies of Grace Adieu"}} {
		if s := TitleSimilarity(p[0], "", p[1], ""); s > 0.6 {
			t.Errorf("%q vs %q = %.3f, want <= 0.6", p[0], p[1], s)
		}
	}
}

// Authors match across "Last, First", initials, suffixes, accents, and all of the book's authors.
func TestAuthorSimilarityForms(t *testing.T) {
	cases := []struct {
		ours, theirs []string
		min, max     float64
	}{
		{[]string{"Le Guin, Ursula K."}, []string{"Ursula K. Le Guin"}, 1, 1},
		{[]string{"Tolkien, J. R. R."}, []string{"J.R.R. Tolkien"}, 0.95, 1},
		{[]string{"J. R. R. Tolkien"}, []string{"JRR Tolkien"}, 0.95, 1},
		{[]string{"Martin Luther King, Jr."}, []string{"Martin Luther King Jr."}, 1, 1},
		{[]string{"Brontë, Charlotte"}, []string{"Charlotte Bronte"}, 1, 1},
		{[]string{"U. K. Le Guin"}, []string{"Ursula K. Le Guin"}, 0.85, 1},
		{[]string{"Anne Brontë"}, []string{"Charlotte Brontë"}, 0, 0.84},
		{[]string{"Susanna Clarke"}, []string{"William J. Collopy"}, 0, 0.5},
		{[]string{"Terry Pratchett", "Neil Gaiman"}, []string{"Terry Pratchett"}, 0, 0.8},
		{[]string{"Terry Pratchett", "Neil Gaiman"}, []string{"Neil Gaiman", "Terry Pratchett"}, 1, 1},
	}
	for _, c := range cases {
		if s := AuthorSimilarity(c.ours, c.theirs); s < c.min || s > c.max {
			t.Errorf("%v vs %v = %.3f, want [%.2f, %.2f]", c.ours, c.theirs, s, c.min, c.max)
		}
	}
	if s := AuthorSimilarity(nil, []string{"Anyone"}); s <= 0 || s >= 0.8 {
		t.Errorf("unknown authors = %.3f: should neither help nor sink", s)
	}
	for in, want := range map[string]string{"Le Guin, Ursula K.": "Ursula K. Le Guin", "Martin Luther King, Jr.": "Martin Luther King, Jr.", "Plato": "Plato"} {
		if got := authorKeyString(in); got != want {
			t.Errorf("search form of %q = %q, want %q", in, got, want)
		}
	}
}

// A sort-form name with a suffix ("Last, First, Jr.") matches "First Last Jr.".
func TestAuthorSimilaritySortNameWithSuffix(t *testing.T) {
	if s := AuthorSimilarity([]string{"Vonnegut, Kurt, Jr."}, []string{"Kurt Vonnegut Jr."}); s < 0.95 {
		t.Errorf("= %.3f, want >= 0.95", s)
	}
}
