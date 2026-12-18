package hardcover

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// LocalBook is what we know about a library book when matching it.
type LocalBook struct {
	ID       int64
	Title    string
	Subtitle string
	Authors  []string
	ISBN     string   // from the book's metadata
	Printed  []string // ISBNs printed inside the book (copyright page), best first
	Year     int
}

// ISBNs are all of the book's ISBNs as ISBN-13, metadata first.
func (l LocalBook) ISBNs() []string {
	var out []string
	for _, s := range append([]string{l.ISBN}, l.Printed...) {
		if n := NormalizeISBN(s); n != "" && !contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// Candidate is a scored Hardcover book for one library book.
type Candidate struct {
	Book    Book     `json:"-"`
	BookID  int64    `json:"hcBookId"`
	Score   float64  `json:"score"`
	Reasons []string `json:"reasons"`
	ByISBN  bool     `json:"byIsbn,omitempty"`
	// ISBNSource says which of our ISBNs matched: "printed" (inside the
	// book, which wins over everything else) or "metadata".
	ISBNSource string `json:"isbnSource,omitempty"`
}

// Decision is what to do with a scored candidate list.
type Decision string

const (
	DecideAuto   Decision = "auto"   // confident: link it
	DecideReview Decision = "review" // plausible: ask the user
	DecideNone   Decision = "none"   // nothing plausible
)

// Thresholds. Tuned on real search results (see match_test.go).
const (
	autoScore   = 0.85
	autoMargin  = 0.08
	reviewScore = 0.4
)

var (
	reParens    = regexp.MustCompile(`[\(\[][^\)\]]*[\)\]]`)
	reNonWord   = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	reStudyAids = regexp.MustCompile(`\b(study guide|summary of|summary and analysis|sparknotes|cliffsnotes|book analysis|workbook for|quicklet|reading guide)\b`)
	reAdapted   = regexp.MustCompile(`\b(graphic novel|comic|manga|screenplay|dramati[sz]ation|full cast|radio|audio drama|coloring book|(book|volume|vol|part) \d+)\b`)
	reOmnibus   = regexp.MustCompile(`\b(omnibus|box set|boxed set|collection|complete|trilogy|books \d+\s*\d+|volumes?)\b`)
	articles    = map[string]bool{"the": true, "a": true, "an": true, "der": true, "die": true, "das": true, "le": true, "la": true, "les": true, "el": true, "il": true}
)

// fold lowercases and strips accents: "Brontë" -> "bronte".
func fold(s string) string {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	out, _, err := transform.String(t, s)
	if err != nil {
		out = s
	}
	out = strings.ReplaceAll(strings.ToLower(out), "&", " and ")
	return strings.TrimSpace(reNonWord.ReplaceAllString(out, " "))
}

// titleForm is one comparable form of a title. cut marks a form made by
// dropping part of the title text itself ("Dune: The Graphic Novel" ->
// "dune"); such matches count a little less.
type titleForm struct {
	text string
	cut  bool
}

// titleForms returns the comparable forms of a title: with the subtitle,
// without it, and the main title before ":" or " - ", each without
// bracketed series notes or a leading article.
func titleForms(title, subtitle string) []titleForm {
	t := reParens.ReplaceAllString(title, " ")
	main := t
	if i := strings.IndexAny(main, ":;"); i > 0 {
		main = main[:i]
	}
	if i := strings.Index(main, " - "); i > 0 {
		main = main[:i]
	}
	cands := []titleForm{{t, false}, {main, true}}
	if subtitle != "" && !strings.Contains(strings.ToLower(t), strings.ToLower(subtitle)) {
		cands = append([]titleForm{{t + ": " + subtitle, false}}, cands...)
	}
	var forms []titleForm
	seen := map[string]bool{}
	for _, f := range cands {
		f.text = dropArticle(fold(f.text))
		if f.text != "" && !seen[f.text] {
			seen[f.text] = true
			forms = append(forms, f)
		}
	}
	return forms
}

func dropArticle(s string) string {
	if i := strings.IndexByte(s, ' '); i > 0 && articles[s[:i]] {
		return s[i+1:]
	}
	return s
}

// TitleSimilarity is 0..1, comparing every form of both titles. A match
// that needs part of the title text cut off counts a little less, so "Dune"
// prefers "Dune" over "Dune: The Graphic Novel" (a separate subtitle, as in
// "Project Hail Mary" + "A Novel", costs nothing).
func TitleSimilarity(aTitle, aSub, bTitle, bSub string) float64 {
	best := 0.0
	for _, a := range titleForms(aTitle, aSub) {
		for _, b := range titleForms(bTitle, bSub) {
			s := stringSim(a.text, b.text)
			if a.cut || b.cut {
				s *= 0.93
			}
			best = max(best, s)
		}
	}
	return best
}

// stringSim combines edit distance with token overlap, so both typos and
// reordered words score well.
func stringSim(a, b string) float64 {
	if a == b {
		return 1
	}
	if a == "" || b == "" {
		return 0
	}
	lev := levRatio(a, b)
	ta, tb := strings.Fields(a), strings.Fields(b)
	sort.Strings(ta)
	sort.Strings(tb)
	sorted := levRatio(strings.Join(ta, " "), strings.Join(tb, " "))
	return max(lev, sorted, 0.95*jaccard(ta, tb))
}

func jaccard(a, b []string) float64 {
	set := map[string]int{}
	for _, x := range a {
		set[x] |= 1
	}
	for _, x := range b {
		set[x] |= 2
	}
	inter := 0
	for _, v := range set {
		if v == 3 {
			inter++
		}
	}
	if len(set) == 0 {
		return 0
	}
	return float64(inter) / float64(len(set))
}

func levRatio(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) > 300 {
		ra = ra[:300]
	}
	if len(rb) > 300 {
		rb = rb[:300]
	}
	n := max(len(ra), len(rb))
	if n == 0 {
		return 1
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return 1 - float64(prev[len(rb)])/float64(n)
}

// authorKey turns "Le Guin, Ursula K." and "Ursula K. Le Guin" into the
// same token list: ["ursula", "k", "le", "guin"]. A trailing suffix stays
// last: "Vonnegut, Kurt, Jr." is "Kurt Vonnegut Jr.".
func authorKey(name string) []string {
	parts := strings.Split(name, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	suffix := ""
	if n := len(parts); n > 1 && isSuffix(parts[n-1]) {
		suffix, parts = parts[n-1], parts[:n-1]
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		name = parts[1] + " " + parts[0]
		if suffix != "" {
			name += " " + suffix
		}
	}
	return strings.Fields(fold(name))
}

func isSuffix(s string) bool {
	switch strings.ToLower(strings.Trim(s, ". ")) {
	case "jr", "sr", "ii", "iii", "iv", "phd":
		return true
	}
	return false
}

// nameSim compares two person names, tolerant of initials and middle names.
func nameSim(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	ja, jb := strings.Join(a, " "), strings.Join(b, " ")
	if ja == jb {
		return 1
	}
	// Squash initials: "j r r tolkien" vs "jrr tolkien".
	if strings.ReplaceAll(ja, " ", "") == strings.ReplaceAll(jb, " ", "") {
		return 0.98
	}
	best := levRatio(ja, jb)
	// Same surname and compatible first name / initial.
	if a[len(a)-1] == b[len(b)-1] {
		fa, fb := a[0], b[0]
		switch {
		case fa == fb:
			best = max(best, 0.95)
		case fa[0] == fb[0] && (len(fa) == 1 || len(fb) == 1):
			best = max(best, 0.9)
		default:
			best = max(best, 0.6)
		}
	}
	return best
}

// AuthorSimilarity is 0..1: how well the candidate's authors cover ours.
func AuthorSimilarity(ours, theirs []string) float64 {
	if len(ours) == 0 || len(theirs) == 0 {
		return 0.4 // unknown: neither help nor sink the candidate
	}
	keys := make([][]string, len(theirs))
	for i, t := range theirs {
		keys[i] = authorKey(t)
	}
	total := 0.0
	for _, o := range ours {
		ok := authorKey(o)
		best := 0.0
		for _, k := range keys {
			best = max(best, nameSim(ok, k))
		}
		total += best
	}
	return total / float64(len(ours))
}

// NormalizeISBN returns the ISBN-13 for an ISBN-10 or ISBN-13 (with or
// without hyphens), or "" if it is not a valid ISBN.
func NormalizeISBN(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= '0' && r <= '9') || r == 'X' {
			b.WriteRune(r)
		}
	}
	d := b.String()
	switch len(d) {
	case 13:
		if strings.ContainsRune(d, 'X') || !isbn13Valid(d) {
			return ""
		}
		return d
	case 10:
		if !isbn10Valid(d) {
			return ""
		}
		core := "978" + d[:9]
		return core + string(rune('0'+isbn13Check(core)))
	}
	return ""
}

// ISBNForms returns the ISBN-13 and (when it exists) the ISBN-10 form.
func ISBNForms(s string) []string {
	i13 := NormalizeISBN(s)
	if i13 == "" {
		return nil
	}
	out := []string{i13}
	if strings.HasPrefix(i13, "978") {
		core := i13[3:12]
		sum := 0
		for i, r := range core {
			sum += (10 - i) * int(r-'0')
		}
		c := (11 - sum%11) % 11
		check := "X"
		if c < 10 {
			check = string(rune('0' + c))
		}
		out = append(out, core+check)
	}
	return out
}

func isbn13Check(first12 string) int {
	sum := 0
	for i, r := range first12 {
		w := 1
		if i%2 == 1 {
			w = 3
		}
		sum += w * int(r-'0')
	}
	return (10 - sum%10) % 10
}

func isbn13Valid(d string) bool { return isbn13Check(d[:12]) == int(d[12]-'0') }

func isbn10Valid(d string) bool {
	sum := 0
	for i, r := range d {
		v := int(r - '0')
		if r == 'X' {
			if i != 9 {
				return false
			}
			v = 10
		}
		sum += (10 - i) * v
	}
	return sum%11 == 0
}

// Score rates one Hardcover book as a match for a library book.
// editionISBNs are ISBNs (ISBN-13) of ours that the candidate's editions
// carry, as an edition lookup found them; the ISBNs in search results are
// checked here too.
func Score(local LocalBook, b Book, editionISBNs []string) Candidate {
	c := Candidate{Book: b, BookID: b.ID}
	title := TitleSimilarity(local.Title, local.Subtitle, b.Title, b.Subtitle)
	author := AuthorSimilarity(local.Authors, b.Authors)

	hits := append([]string(nil), editionISBNs...)
	if ours := local.ISBNs(); len(ours) > 0 {
		for _, x := range b.ISBNs {
			if n := NormalizeISBN(x); contains(ours, n) && !contains(hits, n) {
				hits = append(hits, n)
			}
		}
	}
	for _, h := range hits {
		if contains(local.Printed, h) {
			c.ISBNSource = "printed"
			break
		}
		if h == NormalizeISBN(local.ISBN) {
			c.ISBNSource = "metadata"
		}
	}
	c.ByISBN = c.ISBNSource != ""

	year := 0.5
	if local.Year > 0 && b.ReleaseYear > 0 {
		// Our date is usually the edition's, Hardcover's the first
		// publication, so only a big gap means much.
		switch d := abs(local.Year - b.ReleaseYear); {
		case d <= 1:
			year = 1
		case d <= 10:
			year = 0.7
		default:
			year = 0.4
		}
	}
	pop := min(math.Log10(float64(b.UsersCount)+1)/4, 1)

	s := 0.6*title + 0.3*author + 0.05*year + 0.05*pop
	c.Reasons = append(c.Reasons, pct("title", title), pct("author", author))

	lt := fold(local.Title + " " + local.Subtitle)
	bt := fold(b.Title + " " + b.Subtitle)
	if reStudyAids.MatchString(bt) && !reStudyAids.MatchString(lt) {
		s -= 0.3
		c.Reasons = append(c.Reasons, "study aid")
	}
	if reAdapted.MatchString(bt) && !reAdapted.MatchString(lt) {
		s -= 0.15
		c.Reasons = append(c.Reasons, "adaptation or part")
	}
	if b.Compilation && !reOmnibus.MatchString(lt) {
		s -= 0.15
		c.Reasons = append(c.Reasons, "compilation")
	}

	// An ISBN match outweighs everything else, and the ISBN printed inside
	// the book outweighs the one in the file's metadata (which conversion
	// tools often get wrong). The one check kept: when neither title nor
	// author fits at all, the ISBN probably belongs to another book (an ad
	// in the back matter, a reused or mistyped number), so the user decides.
	plausible := title >= 0.5 || author >= 0.8
	switch c.ISBNSource {
	case "printed":
		c.Reasons = append(c.Reasons, "printed isbn")
		if plausible {
			s = max(s, 0.93+0.07*title)
		} else {
			s = max(s, 0.75)
		}
	case "metadata":
		c.Reasons = append(c.Reasons, "isbn")
		if plausible {
			s = max(s, 0.88+0.06*title)
		} else {
			s = max(s, 0.7)
		}
	}
	c.Score = round3(min(max(s, 0), 1))
	return c
}

// Rank scores candidates, merges duplicates (keeping the better score) and
// sorts them best first.
func Rank(local LocalBook, books []Book, byISBN map[int64][]string) []Candidate {
	byID := map[int64]Candidate{}
	for _, b := range books {
		if b.ID == 0 {
			continue
		}
		c := Score(local, b, byISBN[b.ID])
		if old, ok := byID[b.ID]; !ok || c.Score > old.Score {
			if ok && old.Book.UsersCount > c.Book.UsersCount {
				c.Book.UsersCount = old.Book.UsersCount
			}
			byID[b.ID] = c
		}
	}
	distrustForeignISBNs(local, books, byID)
	out := make([]Candidate, 0, len(byID))
	for _, c := range byID {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Book.UsersCount != out[j].Book.UsersCount {
			return out[i].Book.UsersCount > out[j].Book.UsersCount
		}
		return out[i].BookID < out[j].BookID
	})
	return out
}

// distrustForeignISBNs drops the ISBN boost from a candidate whose title
// does not fit when another candidate fits title and author: the ISBN most
// likely belongs to another book (a series ad, a wrong "Source ISBN" on the
// copyright page, a Hardcover edition filed under the wrong book).
func distrustForeignISBNs(local LocalBook, books []Book, byID map[int64]Candidate) {
	var fits bool
	for _, b := range books {
		if TitleSimilarity(local.Title, local.Subtitle, b.Title, b.Subtitle) >= 0.95 && AuthorSimilarity(local.Authors, b.Authors) >= 0.8 {
			fits = true
			break
		}
	}
	if !fits {
		return
	}
	plain := local
	plain.ISBN, plain.Printed = "", nil
	for id, c := range byID {
		if !c.ByISBN || TitleSimilarity(local.Title, local.Subtitle, c.Book.Title, c.Book.Subtitle) >= 0.8 {
			continue
		}
		d := Score(plain, c.Book, nil)
		d.Reasons = append(d.Reasons, "isbn of another book")
		byID[id] = d
	}
}

// Decide picks what to do with a ranked candidate list.
func Decide(ranked []Candidate) Decision {
	if len(ranked) == 0 || ranked[0].Score < reviewScore {
		return DecideNone
	}
	top := ranked[0]
	if top.Score < autoScore {
		return DecideReview
	}
	// The epsilon keeps a lead of exactly autoMargin (0.85 over 0.77) from
	// coming out as 0.0799… in floating point.
	if len(ranked) == 1 || top.Score-ranked[1].Score >= autoMargin-1e-9 {
		return DecideAuto
	}
	// The ISBN printed in the book points at the top pick and not at the
	// runner-up (or our metadata ISBN does, and nothing else matched by ISBN).
	second := ranked[1]
	if top.ISBNSource == "printed" && second.ISBNSource != "printed" {
		return DecideAuto
	}
	if top.ISBNSource == "metadata" && !second.ByISBN {
		return DecideAuto
	}
	// Close runner-up: Hardcover often has a popular canonical book and
	// thin duplicates of it. A clearly more popular top pick wins.
	if top.Book.UsersCount >= 20 && top.Book.UsersCount >= 5*max(second.Book.UsersCount, 1) {
		return DecideAuto
	}
	return DecideReview
}

func pct(label string, v float64) string {
	return label + " " + strconv.Itoa(int(math.Round(v*100))) + "%"
}

func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func contains(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}
