package content

import (
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// snippetsInRef is snippetsIn before PERF-02 (every window compared with
// every match), kept to prove the faster one gives the same answers.
func (q Query) snippetsInRef(text string, max int, inOrder bool) (out [][]Part, count int) {
	ws := words(text)
	ms := q.matches(ws)
	count = len(ms)
	if len(ms) == 0 {
		return nil, 0
	}
	type window struct{ from, to, score int }
	wins := make([]window, len(ms))
	for i, m := range ms {
		from, to := m.a-before, m.b+after
		if from < 0 {
			from = 0
		}
		if to > len(ws) {
			to = len(ws)
		}
		seen := map[int]bool{}
		for _, o := range ms {
			if o.a >= from && o.b <= to {
				seen[o.phrase] = true
			}
		}
		wins[i] = window{from, to, len(seen)}
	}
	all := len(q.Phrases)
	var pick []window
	if inOrder {
		for _, w := range wins {
			if w.score == all {
				pick = append(pick, w)
			}
		}
	}
	if len(pick) == 0 {
		pick = slices.Clone(wins)
		slices.SortStableFunc(pick, func(x, y window) int { return y.score - x.score })
		if inOrder {
			pick = pick[:1]
		}
	}
	var taken []window
	for _, w := range pick {
		if !inOrder && len(taken) >= max {
			break
		}
		if slices.ContainsFunc(taken, func(t window) bool { return w.from < t.to && t.from < w.to }) {
			continue
		}
		taken = append(taken, w)
	}
	if inOrder {
		// Count passages, not single words: "she said" is one match.
		slices.SortFunc(taken, func(x, y window) int { return x.from - y.from })
		count = len(taken)
		taken = taken[:min(max, len(taken))]
	}
	for _, w := range taken {
		out = append(out, cut(text, ws, ms, w.from, w.to))
	}
	return out, count
}

func randomText(r *rand.Rand, n int) string {
	vocab := []string{"she", "said", "the", "sea", "ship", "left", "o'clock", "dragon", "Dräche", "and", "a", "wind", "said."}
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(vocab[r.Intn(len(vocab))])
		if r.Intn(9) == 0 {
			b.WriteString(".\n")
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// PERF-02: the faster snippet scoring cuts the same snippets and counts the
// same matches as before, for single words, phrases, prefixes and mixes,
// in both orders.
func TestSnippetsSameAsBefore(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	queries := []string{"sea", "she said", `"she said" left`, "sea ship ", "dra", "wind sea ship dragon", "o", "nothing here"}
	for round := 0; round < 200; round++ {
		text := randomText(r, 20+r.Intn(400))
		for _, qs := range queries {
			q := ParseQuery(qs)
			for _, inOrder := range []bool{false, true} {
				max := 1 + r.Intn(6)
				got, gn := q.snippetsIn(text, max, inOrder)
				want, wn := q.snippetsInRef(text, max, inOrder)
				if gn != wn || !reflect.DeepEqual(got, want) {
					t.Fatalf("round %d %q inOrder=%v max=%d:\n got %d %v\nwant %d %v", round, qs, inOrder, max, gn, got, wn, want)
				}
			}
		}
	}
}

// The reviewer's case: 5,000 hits of one word in one chapter.
func BenchmarkSnippetsManyHits(b *testing.B) {
	text := strings.Repeat("the sea was calm and grey, ", 5000)
	for _, c := range []struct {
		q       string
		inOrder bool
	}{{"sea", false}, {"sea", true}, {"sea calm", false}, {"sea calm", true}} {
		b.Run(fmt.Sprintf("%s/inOrder=%v", strings.ReplaceAll(c.q, " ", "+"), c.inOrder), func(b *testing.B) {
			q := ParseQuery(c.q)
			for i := 0; i < b.N; i++ {
				q.snippetsIn(text, 5, c.inOrder)
			}
		})
	}
}
