package importer

import (
	"strings"
	"unicode"
)

// leading articles per language, moved to the end for sorting
// ("The Hobbit" -> "Hobbit, The").
var articles = map[string][]string{
	"en": {"the", "a", "an"},
	"de": {"der", "die", "das", "ein", "eine"},
	"fr": {"le", "la", "les", "un", "une"},
	"es": {"el", "la", "los", "las", "un", "una"},
	"it": {"il", "lo", "la", "i", "gli", "le", "un", "una"},
	"nl": {"de", "het", "een"},
}

// SortTitle returns the title as it should sort. lang is the book's
// language ("en", "de-AT", ...); English articles apply when unknown.
func SortTitle(title, lang string) string {
	title = strings.TrimSpace(title)
	base := strings.ToLower(lang)
	if i := strings.IndexAny(base, "-_"); i >= 0 {
		base = base[:i]
	}
	if len(base) == 3 { // ISO 639-2 codes some EPUBs use
		base = map[string]string{"eng": "en", "ger": "de", "deu": "de", "fre": "fr", "fra": "fr", "spa": "es", "ita": "it", "dut": "nl", "nld": "nl"}[base]
	}
	list, ok := articles[base]
	if !ok {
		list = articles["en"]
	}
	// French/Italian elision: "L'Étranger" sorts as "Étranger".
	if (base == "fr" || base == "it") && len(title) > 2 && (title[:2] == "L'" || title[:2] == "l'") {
		return title[2:] + ", " + title[:2]
	}
	first, rest, found := strings.Cut(title, " ")
	if !found || strings.TrimSpace(rest) == "" {
		return title
	}
	for _, a := range list {
		if strings.EqualFold(first, a) {
			return strings.TrimSpace(rest) + ", " + first
		}
	}
	return title
}

var nameSuffixes = map[string]bool{"jr": true, "jr.": true, "sr": true, "sr.": true, "ii": true, "iii": true, "iv": true, "phd": true, "ph.d.": true}
var namePrefixes = map[string]bool{"van": true, "von": true, "de": true, "der": true, "den": true, "du": true, "da": true, "di": true, "le": true, "la": true, "del": true, "della": true, "ten": true, "ter": true}

// AuthorSort turns "Ursula K. Le Guin" into "Le Guin, Ursula K." and leaves
// names that are already "Last, First" alone.
func AuthorSort(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || strings.Contains(name, ",") {
		return name
	}
	parts := strings.Fields(name)
	if len(parts) < 2 {
		return name
	}
	suffix := ""
	if nameSuffixes[strings.ToLower(parts[len(parts)-1])] && len(parts) > 2 {
		suffix = " " + parts[len(parts)-1]
		parts = parts[:len(parts)-1]
	}
	// The last name starts at the last word, pulled left over particles
	// ("van", "de", "Le") that precede it; at least one given name stays.
	start := len(parts) - 1
	for start > 1 && (namePrefixes[strings.ToLower(parts[start-1])]) {
		start--
	}
	return strings.Join(parts[start:], " ") + suffix + ", " + strings.Join(parts[:start], " ")
}

// fileName makes a safe, readable file name from a title.
func fileName(title string) string {
	var b strings.Builder
	for _, r := range title {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteRune('-')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	s := strings.Trim(strings.Join(strings.Fields(b.String()), " "), ". ")
	if r := []rune(s); len(r) > 80 {
		s = strings.TrimSpace(string(r[:80]))
	}
	if s == "" {
		s = "book"
	}
	return s
}
