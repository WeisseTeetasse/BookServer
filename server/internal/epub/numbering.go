package epub

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Reading a heading: is it a part, a chapter, a foreword, and which number
// does it carry? English and German, as the library's books are.

type headingKind int

const (
	kindTitle   headingKind = iota // words of its own: "The Harbour"
	kindPart                       // "PART II", "Zweites Buch"
	kindChapter                    // "Chapter 3", "3. The Harbour"
	kindNumber                     // just "3", "III" or "Three": a chapter only in a row of them
	kindMatter                     // "Prologue", "Appendix": beside the chapters
	kindInside                     // "Interlude": between the chapters of a part
	kindSkip                       // "Contents", "Copyright": no chapter at all
)

// numberForm keeps the ways to write a number apart: a page number in
// digits says nothing about chapters counted in words.
type numberForm int

const (
	formNone numberForm = iota
	formDigits
	formRoman
	formWord
)

type heading struct {
	kind headingKind
	num  int
	form numberForm
}

const (
	maxNumber  = 199 // more is a year or a page
	maxChapter = 999 // where the heading says that it is a chapter
)

var (
	partWords    = words("part book volume section act teil buch band abschnitt akt")
	chapterWords = words("chapter kapitel chap")
	insideWords  = words("interlude interludes intermission intermezzo zwischenspiel zwischenspiele")
	matterWords  = []string{
		"prologue", "prolog", "prelude", "epilogue", "epilog", "coda", "introduction", "einleitung",
		"einführung", "foreword", "preface", "vorwort", "nachwort", "afterword", "postscript",
		"acknowledgments", "acknowledgements", "acknowledgment", "acknowledgement", "danksagung", "dank",
		"glossary", "glossar", "appendix", "appendices", "anhang", "notes", "anmerkungen", "bibliography",
		"dramatis personae", "about the author", "about the authors", "about the publisher", "über den autor",
		"über die autorin", "author's note", "a note on", "a note from", "note on the author", "note on the text", "historian's note", "maps", "personenverzeichnis",
		"timeline", "chronology", "zeittafel",
		"photo credits", "reading group guide", "a reading group guide", "reader's guide", "a reader's guide",
		"discussion questions", "questions for discussion", "a conversation with", "an interview with", "an excerpt from",
		"excerpt from", "a preview of", "about this book", "about the type", "further reading", "cast of characters",
	}
	// Only alone: "Credits", but not "Credits and Debts".
	matterTitles = words("credits permissions praise extras index characters sources endnotes footnotes colophon preview leseprobe fußnoten quellen register")
	// Of those beside the chapters, the ones people read.
	storyWords = words("prologue prolog prelude epilogue epilog coda")
	skipWords  = []string{
		"contents", "table of contents", "inhalt", "inhaltsverzeichnis", "copyright", "copyright page", "cover", "title page",
		"half-title page", "half title page", "epigraph",
		"dedication", "widmung", "impressum", "also by", "other books by", "books by", "praise for",
		"by the same author", "newsletter",
	}
)

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// isPreview reports whether a heading announces pages of another book.
func isPreview(label string) bool { return previewTitle.MatchString(strings.TrimSpace(label)) }

var previewTitle = regexp.MustCompile(`(?i)^((an )?(exclusive |special )?(excerpt|extract|preview|sneak peek)|leseprobe)( (from|of|at|aus|zu)\b.*|:.*)?$`)

func splitWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(`.,:;–—()[]{}*•~|\`, r)
	})
}

// readHeading says what a heading's text is.
func readHeading(text string) heading {
	s := strings.ToLower(strings.ReplaceAll(text, "’", "'"))
	f := splitWords(s)
	if len(f) == 0 {
		return heading{}
	}
	if n, form, used := leadingNumber(f, maxChapter); n > maxNumber {
		if numberedAbove.MatchString(s) {
			return heading{kindChapter, n, form}
		}
	} else if used > 0 {
		switch {
		case used == len(f):
			return heading{kindNumber, n, form}
		case partWords[f[used]] && form != formRoman && used+1 >= len(f)-8: // "Second Book", "2. Teil"
			return heading{kindPart, n, form}
		case chapterWords[f[used]]:
			return heading{kindChapter, n, form}
		case form == formDigits && startsNumbered(s): // "3. The Harbour", "3: The Harbour"
			return heading{kindChapter, n, form}
		}
	}
	rest := f[1:]
	if len(rest) > 0 && rest[0] == "the" { // "Part the First"
		rest = rest[1:]
	}
	if partWords[f[0]] || chapterWords[f[0]] {
		if n, form, used := leadingNumber(rest, maxChapter); used > 0 {
			switch {
			case chapterWords[f[0]]:
				return heading{kindChapter, n, form}
			case n > maxNumber:
			case used == len(rest) || rest[used] != "of" && rest[used] != "in" && rest[used] != "der" || titleAfter.MatchString(s): // "Book 3 of the Series"
				return heading{kindPart, n, form}
			}
		}
	}
	if insideWords[f[0]] {
		return heading{kind: kindInside}
	}
	plain := strings.Join(f, " ")
	if matterTitles[plain] {
		return heading{kind: kindMatter}
	}
	for _, w := range skipWords {
		if plain == w || strings.HasPrefix(plain, w+" ") && strings.Contains(w, " ") {
			return heading{kind: kindSkip}
		}
	}
	for _, w := range matterWords {
		if plain == w || strings.HasPrefix(plain, w+" ") && (w != "notes" && w != "dank" && w != "maps") {
			return heading{kind: kindMatter}
		}
	}
	return heading{}
}

var numberedTitle = regexp.MustCompile(`^\d{1,3}\s?[.:–—]\s*\p{L}`)

var numberedAbove = regexp.MustCompile(`^\d{3}\.\s*\p{L}`) // "300: The Battle" is a title

var titleAfter = regexp.MustCompile(`^\S+ \S+:`) // "Part 3: In the Harbour"

func startsNumbered(s string) bool { return numberedTitle.MatchString(s) }

// leadingNumber reads the number the words f begin with, and how many of
// them it takes: "twenty one" takes two. Digits go up to limit.
func leadingNumber(f []string, limit int) (n int, form numberForm, used int) {
	if len(f) == 0 {
		return 0, formNone, 0
	}
	w := strings.Trim(f[0], "-")
	if tens, ok := strings.CutSuffix(w, "o"); ok && tens != "" && isDigits(tens) { // "1O" in a scan
		w = tens + "0"
	}
	if w == "zero" || w == "null" {
		return 0, formWord, 1
	}
	if n, err := strconv.Atoi(w); err == nil {
		if n >= 0 && n <= limit {
			return n, formDigits, 1
		}
		return 0, formNone, 0
	}
	if n := roman(w); n > 0 {
		return n, formRoman, 1
	}
	if n, used := hundred(f); used > 0 {
		return n, formWord, used
	}
	if len(f) > 1 {
		if n := numberWord(w + "-" + f[1]); n > 20 {
			return n, formWord, 2
		}
	}
	if n := numberWord(w); n > 0 {
		return n, formWord, 1
	}
	return 0, formNone, 0
}

// hundred reads "one hundred and twenty-one".
func hundred(f []string) (n, used int) {
	if len(f) > 0 && (f[0] == "one" || f[0] == "a") {
		used = 1
	}
	if len(f) <= used || f[used] != "hundred" {
		return 0, 0
	}
	used++
	rest := f[used:]
	and := 0
	if len(rest) > 0 && rest[0] == "and" {
		and, rest = 1, rest[1:]
	}
	if n, form, more := leadingNumber(rest, maxNumber); form == formWord && n < 100 {
		return 100 + n, used + and + more
	}
	return 100, used
}

var romanShape = regexp.MustCompile(`^(c?)(xc|xl|l?x{0,3})(ix|iv|v?i{0,3})$`)

func roman(s string) int {
	if s == "" || !romanShape.MatchString(s) {
		return 0
	}
	value := map[byte]int{'i': 1, 'v': 5, 'x': 10, 'l': 50, 'c': 100}
	n := 0
	for i := 0; i < len(s); i++ {
		v := value[s[i]]
		if i+1 < len(s) && value[s[i+1]] > v {
			v = -v
		}
		n += v
	}
	return n
}

// romanName reports whether a roman number is written like a name: "Liv".
func romanName(s string) bool {
	r := []rune(s)
	return len(r) > 1 && unicode.IsUpper(r[0]) && strings.ToLower(s[1:]) == s[1:] && roman(strings.ToLower(s)) > 0
}

var numberWords = func() map[string]int {
	m := map[string]int{}
	put := func(n int, names string) {
		for _, w := range strings.Fields(names) {
			m[w] = n
			m[strings.ReplaceAll(w, "ß", "ss")] = n // capitals have no ß
		}
	}
	units := []string{"",
		"one first eins ein erster erste erstes", "two second zwei zweiter zweite zweites",
		"three third drei dritter dritte drittes", "four fourth vier vierter vierte viertes",
		"five fifth fünf fünfter fünfte fünftes", "six sixth sechs sechster sechste sechstes",
		"seven seventh sieben siebter siebte siebtes siebenter siebente siebentes",
		"eight eighth acht achter achte achtes", "nine ninth neun neunter neunte neuntes"}
	for n, names := range units {
		put(n, names)
	}
	for n, names := range map[int]string{
		10: "ten tenth zehn", 11: "eleven eleventh elf", 12: "twelve twelfth zwölf",
		13: "thirteen thirteenth dreizehn", 14: "fourteen fourteenth vierzehn", 15: "fifteen fifteenth fünfzehn",
		16: "sixteen sixteenth sechzehn", 17: "seventeen seventeenth siebzehn",
		18: "eighteen eighteenth achtzehn", 19: "nineteen nineteenth neunzehn",
	} {
		put(n, names)
		de := strings.Fields(names)[2]
		put(n, de+"ter "+de+"te "+de+"tes")
	}
	tens := map[int][3]string{ // English, English ordinal, German
		20: {"twenty", "twentieth", "zwanzig"}, 30: {"thirty", "thirtieth", "dreißig"},
		40: {"forty", "fortieth", "vierzig"}, 50: {"fifty", "fiftieth", "fünfzig"},
		60: {"sixty", "sixtieth", "sechzig"}, 70: {"seventy", "seventieth", "siebzig"},
		80: {"eighty", "eightieth", "achtzig"}, 90: {"ninety", "ninetieth", "neunzig"},
	}
	for t, w := range tens {
		put(t, w[0]+" "+w[1]+" "+w[2]+" "+w[2]+"ster "+w[2]+"ste "+w[2]+"stes")
		for u := 1; u <= 9; u++ {
			en := strings.Fields(units[u])
			put(t+u, w[0]+"-"+en[0]+" "+w[0]+en[0]+" "+w[0]+"-"+en[1])
			de := en[2]
			if u == 1 {
				de = "ein"
			}
			put(t+u, de+"und"+w[2]+" "+de+"und"+w[2]+"ster "+de+"und"+w[2]+"ste "+de+"und"+w[2]+"stes")
		}
	}
	put(100, "hundred hundert")
	return m
}()

func numberWord(s string) int { return numberWords[strings.ReplaceAll(s, "‑", "-")] }

// closeUp takes the gaps out of a letterspaced line: "C H A P T E R   1 0" is
// "CHAPTER 10". Gaps wider than the usual one, and digits, part the words.
func closeUp(line string) string {
	f := strings.Fields(line)
	single := 0
	for _, w := range f {
		if len([]rune(w)) == 1 {
			single++
		}
	}
	if len(f) < 4 || single*10 < len(f)*8 {
		return collapse(line)
	}
	var gaps []int // before f[1], f[2], ...
	run, seen := 0, false
	for _, r := range line {
		if unicode.IsSpace(r) {
			run++
			continue
		}
		if seen && run > 0 {
			gaps = append(gaps, run)
		}
		run, seen = 0, true
	}
	usual := slices.Clone(gaps)
	slices.Sort(usual)
	gap := usual[len(usual)/2]
	var b strings.Builder
	for i, w := range f {
		if i > 0 {
			before, here := isDigits(f[i-1]), isDigits(w)
			if gaps[i-1] > gap || before != here {
				b.WriteByte(' ')
			}
		}
		b.WriteString(w)
	}
	return b.String()
}

func isDigits(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}
