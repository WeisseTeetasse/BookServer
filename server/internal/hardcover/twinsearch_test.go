package hardcover

// The fast twin search (twinIn) must pick exactly what comparing every
// pair with TitleSimilarity picks: twinOfReference is the search as it was
// before PERF-01, kept here as the yardstick.

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

func twinOfReference(target Book, shelf []Book) (Book, bool) {
	var best Book
	bestScore := 0.0
	for _, b := range shelf {
		if b.ID == target.ID || b.ID == 0 {
			continue
		}
		t := TitleSimilarity(target.Title, target.Subtitle, b.Title, b.Subtitle)
		if t < twinTitle {
			continue
		}
		a := AuthorSimilarity(target.Authors, b.Authors)
		if a < twinAuthor {
			continue
		}
		if s := t + a; s > bestScore {
			best, bestScore = b, s
		}
	}
	return best, bestScore > 0
}

var twinWords = strings.Fields("the a an forest journey river night star war peace house of dragons sea wind time last first city glass iron book song fire ice blood bone king queen child dark light shadow dune mars red blue green ocean storm garden winter summer brontë émile straße")

var twinAuthors = []string{"Ursula K. Le Guin", "Le Guin, Ursula K.", "Iain M. Banks", "Iain Banks", "U. K. Le Guin", "Frank Herbert", "Brian Herbert", "J. R. R. Tolkien", "JRR Tolkien"}

func randomTwinTitle(r *rand.Rand) (string, string) {
	var w []string
	for range 1 + r.IntN(5) {
		w = append(w, twinWords[r.IntN(len(twinWords))])
	}
	title := strings.Join(w, " ")
	switch r.IntN(9) {
	case 0:
		title = strings.ToUpper(title[:1]) + title[1:] + ": " + twinWords[r.IntN(len(twinWords))]
	case 1:
		title += fmt.Sprintf(" (Book %d)", r.IntN(9))
	case 2:
		title += "s" // a typo
	case 3:
		title += " - " + twinWords[r.IntN(len(twinWords))]
	case 4:
		title += " " + w[0] // a repeated word
	case 5:
		title = strings.Repeat(title+" ", 1+r.IntN(40)) // long, past levRatio's 300 runes
	}
	sub := ""
	if r.IntN(4) == 0 {
		sub = twinWords[r.IntN(len(twinWords))] + " " + twinWords[r.IntN(len(twinWords))]
	}
	return title, sub
}

// variant makes a near copy of a book: the kind of second record that is
// a twin, or nearly one.
func variant(r *rand.Rand, b Book) Book {
	v := Book{Title: b.Title, Subtitle: b.Subtitle, Authors: []string{twinAuthors[r.IntN(len(twinAuthors))]}}
	switch r.IntN(7) {
	case 0:
		v.Title = strings.ToLower(v.Title) + "!"
	case 1:
		f := strings.Fields(v.Title) // words reordered
		r.Shuffle(len(f), func(i, j int) { f[i], f[j] = f[j], f[i] })
		v.Title = strings.Join(f, " ")
	case 2:
		v.Title = "The " + v.Title
	case 3:
		v.Title += "x" // one letter more
	case 4:
		v.Subtitle = ""
	case 5:
		v.Title = strings.ToUpper(v.Title)
	}
	return v
}

func twinSearchCases(seed uint64, n int) (shelf, targets []Book) {
	r := rand.New(rand.NewPCG(seed, 76))
	for i := range n {
		ti, sub := randomTwinTitle(r)
		id := int64(i + 1)
		if i%97 == 0 {
			id = 0 // a book without a Hardcover id is never a twin
		}
		shelf = append(shelf, Book{ID: id, Title: ti, Subtitle: sub, Authors: []string{twinAuthors[r.IntN(len(twinAuthors))]}})
	}
	for i := range n {
		var b Book
		switch i % 3 {
		case 0, 1:
			b = variant(r, shelf[r.IntN(len(shelf))])
		default:
			ti, sub := randomTwinTitle(r)
			b = Book{Title: ti, Subtitle: sub, Authors: []string{twinAuthors[r.IntN(len(twinAuthors))]}}
		}
		b.ID = int64(100000 + i)
		if i%50 == 0 {
			b.ID = shelf[r.IntN(len(shelf))].ID // the book itself is on the shelves
		}
		targets = append(targets, b)
	}
	return shelf, targets
}

func TestTwinSearchSameAnswersAsReference(t *testing.T) {
	// Pure computation, no database or shared state: let it overlap the
	// package's other tests, since it is the slowest one under -race.
	t.Parallel()
	seeds, n := []uint64{45, 46}, 400
	if raceEnabled { // the reference is very slow under the race detector
		seeds, n = []uint64{45}, 200
	}
	for _, seed := range seeds {
		shelf, targets := twinSearchCases(seed, n)
		prepared := make([]twinCand, len(shelf))
		for i, b := range shelf {
			prepared[i] = prepareTwin(b)
		}
		found := 0
		for _, tg := range targets {
			want, okW := twinOfReference(tg, shelf)
			got, okG := twinIn(prepareTwin(tg), prepared)
			if okW != okG || want.ID != got.ID {
				t.Fatalf("seed %d, %q / %q by %v: reference %v %d, fast %v %d", seed, tg.Title, tg.Subtitle, tg.Authors, okW, want.ID, okG, got.ID)
			}
			if okW {
				found++
			}
		}
		if found < 20 {
			t.Fatalf("seed %d: only %d twins among %d targets; the cases do not test much", seed, found, len(targets))
		}
		t.Logf("seed %d: %d targets, same answers, %d twins", seed, len(targets), found)
	}
}

// Pairs right at the edges of what the search skips.
func TestTwinSearchEdges(t *testing.T) {
	ada := []string{"Ada Example"}
	long := strings.Repeat("lighthouse keeper ", 30) // 540 runes, cut to 300 by levRatio
	cases := []struct {
		name   string
		target Book
		shelf  Book
	}{
		{"same words, other order", Book{Title: "War and Peace"}, Book{Title: "Peace and War"}},
		{"one letter in twenty more (exactly 0.95)", Book{Title: "abcdefghijklmnopqrs"}, Book{Title: "abcdefghijklmnopqrst"}},
		{"one letter in nineteen more (below 0.95)", Book{Title: "abcdefghijklmnopqr"}, Book{Title: "abcdefghijklmnopqrs"}},
		{"repeated word: same set of words", Book{Title: "Dune Dune"}, Book{Title: "Dune"}},
		{"accents and case", Book{Title: "JANE EYRE by Brontë"}, Book{Title: "Jane Eyre by Bronte"}},
		{"article and series note", Book{Title: "The Keeper (Coast #1)"}, Book{Title: "Keeper"}},
		{"subtitle on one side only", Book{Title: "Hail Mary", Subtitle: "A Novel"}, Book{Title: "Hail Mary"}},
		{"cut form only", Book{Title: "Dune: The Graphic Novel"}, Book{Title: "Dune"}},
		{"long titles past 300 runes", Book{Title: long}, Book{Title: long + "and more words here"}},
		{"long against short", Book{Title: long}, Book{Title: "lighthouse keeper"}},
		{"one-letter title", Book{Title: "I"}, Book{Title: "It"}},
	}
	for _, c := range cases {
		c.target.ID, c.target.Authors = 1, ada
		c.shelf.ID, c.shelf.Authors = 2, ada
		want, okW := twinOfReference(c.target, []Book{c.shelf})
		got, okG := twinIn(prepareTwin(c.target), []twinCand{prepareTwin(c.shelf)})
		if okW != okG || want.ID != got.ID {
			t.Errorf("%s: reference %v %d, fast %v %d", c.name, okW, want.ID, okG, got.ID)
		}
	}
}

// BenchmarkTwinSearch: one twin search per target over a 420-book shelf,
// the reference against the fast search (shelf made ready once, as the
// cached shelves are).
func BenchmarkTwinSearch(b *testing.B) {
	shelf, targets := twinSearchCases(45, 420)
	prepared := make([]twinCand, len(shelf))
	for i, s := range shelf {
		prepared[i] = prepareTwin(s)
	}
	b.Run("reference", func(b *testing.B) {
		for i := range b.N {
			twinOfReference(targets[i%len(targets)], shelf)
		}
	})
	b.Run("fast", func(b *testing.B) {
		for i := range b.N {
			twinIn(prepareTwin(targets[i%len(targets)]), prepared)
		}
	})
}

// A quick guard that the fast search stays fast: a whole library's worth of
// searches (210 targets over 420 books) well under the reference's time.
func TestTwinSearchIsFaster(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("timing")
	}
	shelf, targets := twinSearchCases(45, 420)
	targets = targets[:210]
	start := time.Now()
	for _, tg := range targets {
		twinOfReference(tg, shelf)
	}
	ref := time.Since(start)
	start = time.Now()
	prepared := make([]twinCand, len(shelf))
	for i, s := range shelf {
		prepared[i] = prepareTwin(s)
	}
	for _, tg := range targets {
		twinIn(prepareTwin(tg), prepared)
	}
	fast := time.Since(start)
	t.Logf("210 searches over 420 books: reference %v, fast %v (%.0fx)", ref, fast, float64(ref)/float64(fast))
	if fast*5 > ref {
		t.Fatalf("fast search %v is not even 5x quicker than the reference %v", fast, ref)
	}
}
