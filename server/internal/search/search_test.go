package search

import (
	"reflect"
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

// Score on the scale of its doc comment (1 same, 0.9 prefix, 0.8 words in
// order, 0.7 any order, 0.6 inside a word); it ignores case, accents and
// punctuation, and is 0 for empty text.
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
		{"bronte", "Brontë", 1},
		{"LE GUIN", "Le Guin", 1},
		{"le guin!", "Le Guin", 1},
		{"", "Anything", 0},
		{"x", "", 0},
		{"the way", "The Way of Kings", 0.9},
		{"of kings the", "The Way of Kings", 0.7},
	}
	for _, c := range cases {
		if got := Score(c.q, c.name); got != c.want {
			t.Errorf("Score(%q, %q) = %v, want %v", c.q, c.name, got, c.want)
		}
	}
}

// Terms: an ISBN-10 or ISBN-13 typed with dashes or spaces is one word of
// its digits; anything else is split into normalised words. matchExpr
// quotes each word as an FTS prefix, doubling quotes inside.
func TestTerms(t *testing.T) {
	cases := map[string][]string{
		"978-0-7653-2635-5": {"9780765326355"},
		"0-306-40615-2":     {"0306406152"},
		"978 0 306 40615 7": {"9780306406157"},
		"080442957X":        {"080442957x"},
		"12345":             {"12345"},
		"978-0-306":         {"978", "0", "306"},
		"Le Guin":           {"le", "guin"},
		"O'Brien, Flann":    {"o", "brien", "flann"},
		"Straße Ångström":   {"straße", "angstrom"},
		"":                  nil,
	}
	for in, want := range cases {
		if got := Terms(in); !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Errorf("Terms(%q) = %q, want %q", in, got, want)
		}
	}
	if got := matchExpr([]string{"le", `a"b`}); got != `"le"* "a""b"*` {
		t.Errorf("expr: %s", got)
	}
}
