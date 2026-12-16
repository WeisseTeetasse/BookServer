package search

import (
	"sync"
	"testing"
)

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Brontë, Charlotte": "bronte charlotte",
		"  Le Guin!! ":      "le guin",
		"Æsir — Ōtsuka":     "æsir otsuka",
		"don't":             "don t",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				Normalize("Brontë é ü")
			}
		}()
	}
	wg.Wait()
}

func TestScore(t *testing.T) {
	cases := []struct {
		q, name string
		want    float64
	}{
		{"mistborn", "Mistborn", 1},
		{"mist", "Mistborn: The Final Empire", 0.9},
		{"way kings", "The Way of Kings", 0.8},
		{"kings way", "The Way of Kings", 0.7},
		{"born", "Mistborn", 0.6},
		{"xyz", "Mistborn", 0},
		{"bronte", "Charlotte Brontë", 0.8},
	}
	for _, c := range cases {
		if got := Score(c.q, c.name); got != c.want {
			t.Errorf("Score(%q, %q) = %v, want %v", c.q, c.name, got, c.want)
		}
	}
}

func TestTerms(t *testing.T) {
	if got := Terms("978-0-7653-2635-5"); len(got) != 1 || got[0] != "9780765326355" {
		t.Errorf("isbn: %v", got)
	}
	if got := Terms("Le Guin"); len(got) != 2 {
		t.Errorf("words: %v", got)
	}
	if got := matchExpr([]string{"le", `a"b`}); got != `"le"* "a""b"*` {
		t.Errorf("expr: %s", got)
	}
}
