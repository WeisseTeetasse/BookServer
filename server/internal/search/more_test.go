package search

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// bookHits searches books only and returns title -> (score, matched field).
func bookHits(t *testing.T, svc *Service, q string) map[string]Hit {
	t.Helper()
	res, err := svc.Search(context.Background(), q, KindBook, 10)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Hit{}
	for _, g := range res.Groups {
		if g.Kind != KindBook {
			t.Fatalf("kind filter: got group %q", g.Kind)
		}
		for _, h := range g.Hits {
			out[h.Book.Title] = h
		}
	}
	return out
}

// Book scores: 1 for the exact title, 0.9 when the title starts with the
// words, 0.8 for title words in order; a book found by an exact ISBN (with
// or without dashes) scores 0.95; one found through another field (author,
// series, tag) scores 0.4 and says which field.
func TestBookScores(t *testing.T) {
	svc := &Service{Store: seed(t)}
	cases := []struct {
		q, title string
		score    float64
		matched  string
	}{
		{"jane eyre", "Jane Eyre", 1, "title"},
		{"JANE", "Jane Eyre", 0.9, "title"},
		{"wizard earth", "A Wizard of Earthsea", 0.8, "title"},
		{"978-0-547-77374-2", "A Wizard of Earthsea", 0.95, "isbn"},
		{"9780547773742", "A Wizard of Earthsea", 0.95, "isbn"},
		{"ursula", "The Tombs of Atuan", 0.4, "author"},
		{"brontë", "Jane Eyre", 0.4, "author"},
		{"earthsea", "The Tombs of Atuan", 0.4, "series"},
		{"goth", "Jane Eyre", 0.4, "tag"},
	}
	for _, c := range cases {
		hits := bookHits(t, svc, c.q)
		h, ok := hits[c.title]
		if !ok {
			t.Errorf("%q: %q not found (%v)", c.q, c.title, hits)
			continue
		}
		if h.Score != c.score || h.Matched != c.matched {
			t.Errorf("%q: %q scored %v (%s), want %v (%s)", c.q, c.title, h.Score, h.Matched, c.score, c.matched)
		}
	}
	// Best first within the group.
	res, _ := svc.Search(context.Background(), "earthsea", KindBook, 10)
	if g := res.Groups[0]; len(g.Hits) != 2 || g.Hits[0].Book.Title != "A Wizard of Earthsea" || g.Hits[0].Score < g.Hits[1].Score {
		t.Errorf("order: %v", titles(g))
	}
}

// Every typed word must match the start of a word, ignoring case and
// accents; a word inside another word is not enough.
func TestWordPrefixes(t *testing.T) {
	svc := &Service{Store: seed(t)}
	for q, want := range map[string][]string{
		"tomb atu":    {"The Tombs of Atuan"},
		"TOMBS":       {"The Tombs of Atuan"},
		"le gu":       {"A Wizard of Earthsea", "The Tombs of Atuan"},
		"ombs":        nil, // inside a word
		"tombs jane":  nil, // all words must match
		"eyre bronte": {"Jane Eyre"},
	} {
		var got []string
		for title := range bookHits(t, svc, q) {
			got = append(got, title)
		}
		slices.Sort(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v, want %v", q, got, want)
		}
	}
}

// A kind limits the search to that kind; an empty (or punctuation-only)
// query finds nothing; groups come best first.
func TestSearchKindsAndOrder(t *testing.T) {
	ctx := context.Background()
	svc := &Service{Store: seed(t)}
	res, err := svc.Search(ctx, "le guin", KindAuthor, 6)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Groups) != 1 || res.Groups[0].Kind != KindAuthor || res.Query != "le guin" {
		t.Fatalf("author only: %+v", res)
	}
	for _, q := range []string{"", "   ", ",;!?", `"`} {
		res, err := svc.Search(ctx, q, "", 6)
		if err != nil || res.Groups == nil || len(res.Groups) != 0 {
			t.Errorf("Search(%q) = %+v, %v", q, res.Groups, err)
		}
	}
	res, err = svc.Search(ctx, "read", "", 6)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(res.Groups); i++ {
		if res.Groups[i-1].Hits[0].Score < res.Groups[i].Hits[0].Score {
			t.Errorf("group %s (%v) before %s (%v)", res.Groups[i-1].Kind, res.Groups[i-1].Hits[0].Score, res.Groups[i].Kind, res.Groups[i].Hits[0].Score)
		}
	}
	if len(res.Groups) == 0 || res.Groups[0].Kind != KindStatus || res.Groups[0].Hits[0].Status.Status != "read" {
		t.Errorf("read: %+v", res.Groups)
	}
}

// Reading statuses are found by their labels and by other names people
// use; the other names never score above 0.7.
func TestStatuses(t *testing.T) {
	ctx := context.Background()
	svc := &Service{Store: seed(t)}
	cases := []struct {
		q, status string
		max       float64
	}{
		{"want to read", "want", 1},
		{"tbr", "want", 0.7},
		{"currently reading", "reading", 1},
		{"paused", "reading", 0.7},
		{"finished", "read", 1},
		{"dnf", "dnf", 1},
		{"abandoned", "dnf", 0.7},
		{"set aside", "dnf", 1},
	}
	for _, c := range cases {
		res, err := svc.Search(ctx, c.q, KindStatus, 6)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Groups) != 1 || res.Groups[0].Hits[0].Status.Status != c.status || res.Groups[0].Hits[0].Score > c.max {
			t.Errorf("%q: %+v", c.q, res.Groups)
		}
	}
	if res, _ := svc.Search(ctx, "zebra", KindStatus, 6); len(res.Groups) != 0 {
		t.Errorf("zebra: %+v", res.Groups)
	}
}

// Settings are found by their label, section, description and keywords;
// a query of only common short words does not search descriptions;
// the limit applies.
func TestSettingsSearch(t *testing.T) {
	keys := func(g Group) []string {
		var out []string
		for _, h := range g.Hits {
			out = append(out, h.Setting.Key)
		}
		return out
	}
	cases := map[string]string{
		"kobo store":     "kobo.proxyStore",
		"kobo plus":      "kobo.proxyStore",
		"debug":          "logs.level",
		"logging":        "logs.level",
		"conflicts":      "hardcoverSync.conflicts",
		"newest wins":    "hardcoverSync.conflicts",
		"page count":     "hardcoverMetadata.pages",
		"hardcover year": "hardcoverMetadata.published",
	}
	for q, want := range cases {
		g := settingsGroup(q, Terms(q), 50)
		if !slices.Contains(keys(g), want) {
			t.Errorf("%q: %v, want %s among them", q, keys(g), want)
		}
	}
	if g := settingsGroup("kobo store", Terms("kobo store"), 50); g.Hits[0].Setting.Key != "kobo.proxyStore" || g.Hits[0].Score != 1 {
		t.Errorf("exact label first: %v", keys(g))
	}
	for _, q := range []string{"the", "a of", "to the"} {
		for _, h := range settingsGroup(q, Terms(q), 50).Hits {
			if h.Score < 0.6 {
				t.Errorf("%q matched %s through its description (%v)", q, h.Setting.Key, h.Score)
			}
		}
	}
	g := settingsGroup("sync", Terms("sync"), 2)
	if len(g.Hits) != 2 || g.Total <= 2 {
		t.Errorf("limit: %d hits of %d", len(g.Hits), g.Total)
	}
}

// The settings catalog: keys are "<section>.<field>", unique, in a known
// section, with a label.
func TestSettingsCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Settings {
		section, field, ok := strings.Cut(s.Key, ".")
		if !ok || section != s.Section || field == "" || s.SectionLabel == "" || s.Label == "" || s.Description == "" {
			t.Errorf("setting %+v", s)
		}
		if seen[s.Key] {
			t.Errorf("duplicate key %s", s.Key)
		}
		seen[s.Key] = true
	}
}

// Typed text that means something to FTS5 never makes the search fail.
func TestSearchHostileInput(t *testing.T) {
	ctx := context.Background()
	svc := &Service{Store: seed(t)}
	for _, q := range []string{`"`, `*`, `-x`, `^a`, `NEAR(a b)`, `a OR b`, `NOT x`, `AND`, `(x`, `title:x`, `{a}:b`, `a"b`, `'`, `\`, `x*y`, `978-`, `--`} {
		if _, err := svc.Search(ctx, q, "", 6); err != nil {
			t.Errorf("Search(%q): %v", q, err)
		}
	}
}

// Terms: an ISBN-10 or ISBN-13 typed with dashes or spaces is one word of
// its digits; anything else is split into normalised words.
func TestTermsMore(t *testing.T) {
	cases := map[string][]string{
		"0-306-40615-2":     {"0306406152"},
		"978 0 306 40615 7": {"9780306406157"},
		"080442957X":        {"080442957x"},
		"12345":             {"12345"},
		"978-0-306":         {"978", "0", "306"},
		"O'Brien, Flann":    {"o", "brien", "flann"},
		"Straße Ångström":   {"straße", "angstrom"},
		"":                  nil,
	}
	for in, want := range cases {
		if got := Terms(in); !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Errorf("Terms(%q) = %q, want %q", in, got, want)
		}
	}
}

// Score ignores case, accents and punctuation, and is 0 for empty text.
func TestScoreMore(t *testing.T) {
	cases := []struct {
		q, name string
		want    float64
	}{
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
