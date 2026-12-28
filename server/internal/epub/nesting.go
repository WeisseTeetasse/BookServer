package epub

import "slices"

// partRank orders the words for parts where a book has several: books hold
// parts, parts hold sections.
var partRank = map[string]int{
	"volume": 0, "band": 0, "book": 1, "buch": 1, "part": 2, "teil": 2, "": 2,
	"section": 3, "abschnitt": 3, "act": 3, "akt": 3,
}

// nest gives each line its depth: chapters under their parts, headings inside
// a chapter under it. Prologues and appendices stand beside the parts, an
// interlude in the part it is in.
func nest(list []line) []ContentsEntry {
	count := map[int]int{}
	for _, l := range list {
		if l.kind == kindPart {
			count[partRank[l.word]]++
			if l.holds {
				count[partRank[l.word]]++
			}
		}
	}
	var ranks []int // outermost first; a single "Book One" holds nothing
	for r, n := range count {
		if n > 1 {
			ranks = append(ranks, r)
		}
	}
	slices.Sort(ranks)

	first := slices.IndexFunc(list, line.numbered)
	last := -1
	for i, l := range list {
		if l.numbered() {
			last = i
		}
	}

	out := make([]ContentsEntry, 0, len(list))
	below := 0         // depth of a chapter here
	above := 0         // depth of the last line that is no section
	interlude := false // in the pages after "Interludes"
	for i, l := range list {
		e := l.ContentsEntry
		if l.kind != kindTitle {
			interlude = false
		}
		switch {
		case l.below > 0:
			e.Depth = above + l.below
		case l.kind == kindPart:
			if r := slices.Index(ranks, partRank[l.word]); r >= 0 {
				e.Depth, below = r, r+1
			} else {
				e.Depth, below = 0, 0
			}
		case (l.kind == kindMatter || l.kind == kindSkip) && !chapterFollows(list[i+1:]),
			l.kind == kindTitle && first >= 0 && i > last && !interlude:
			e.Depth = 0
			if i > last {
				below = 0
			}
		case l.kind == kindInside:
			e.Depth = below
			interlude = l.alone
		case l.inside, interlude:
			e.Depth = below + 1
		default:
			e.Depth = below
		}
		if i == 0 {
			e.Depth = 0
		} else {
			e.Depth = min(e.Depth, out[i-1].Depth+1)
		}
		if l.below == 0 {
			above = e.Depth
		}
		out = append(out, e)
	}
	return out
}

// chapterFollows reports whether a chapter comes before the next part: a
// prologue after "Part One" belongs to that part.
func chapterFollows(list []line) bool {
	for _, l := range list {
		if l.kind == kindPart {
			return false
		}
		if l.numbered() {
			return true
		}
	}
	return false
}
