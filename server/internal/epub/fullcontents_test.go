package epub

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
)

// The books here copy how real EPUBs lose their chapters; their text is made
// up.

// prose is a chapter's text: about 3500 characters in paragraphs.
func prose() string {
	return strings.Repeat(`<p class="t">The boat lay still while they talked about the weather, and nobody looked at the harbour.</p>`, 36)
}

// chapter is a page with a heading and text.
func chapter(heading string) string { return heading + prose() }

func h(level int, text string) string { return fmt.Sprintf("<h%d>%s</h%[1]d>", level, text) }

// textBook makes a book of pages p0.xhtml, p1.xhtml...; list is its NCX as
// indented lines "label|page#id" ("" = no list at all).
func textBook(t *testing.T, pages []string, list string) *Book {
	t.Helper()
	files := map[string]string{}
	var manifest, spine, ncx strings.Builder
	for i, p := range pages {
		files[fmt.Sprintf("OEBPS/p%d.xhtml", i)] = `<html xmlns="http://www.w3.org/1999/xhtml"><body>` + p + `</body></html>`
		fmt.Fprintf(&manifest, `<item id="p%d" href="p%[1]d.xhtml" media-type="application/xhtml+xml"/>`, i)
		fmt.Fprintf(&spine, `<itemref idref="p%d"/>`, i)
	}
	if list != "" {
		depth := -1
		for line := range strings.SplitSeq(strings.Trim(list, "\n"), "\n") {
			text := strings.TrimLeft(line, "\t")
			d := len(line) - len(text)
			label, target, _ := strings.Cut(text, "|")
			for ; depth >= d; depth-- {
				ncx.WriteString("</navPoint>")
			}
			depth = d
			page, id, _ := strings.Cut(target, "#")
			fmt.Fprintf(&ncx, `<navPoint><navLabel><text>%s</text></navLabel><content src="p%s.xhtml#%s"/>`, label, page, id)
		}
		for ; depth >= 0; depth-- {
			ncx.WriteString("</navPoint>")
		}
		files["OEBPS/toc.ncx"] = `<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap>` + ncx.String() + `</navMap></ncx>`
		manifest.WriteString(`<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>`)
	}
	name := filepath.Join(t.TempDir(), "book.epub")
	opf := `<package xmlns="http://www.idpf.org/2007/opf" version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>The Still Boat</dc:title></metadata><manifest>` +
		manifest.String() + `</manifest><spine toc="ncx">` + spine.String() + `</spine></package>`
	if err := os.WriteFile(name, epubtest.Package(opf, files), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// written is a list as textBook takes it.
func written(list []ContentsEntry) string {
	var b strings.Builder
	for _, e := range list {
		page := strings.TrimSuffix(strings.TrimPrefix(e.File, "OEBPS/p"), ".xhtml")
		if e.ID != "" {
			page += "#" + e.ID
		}
		fmt.Fprintf(&b, "%s%s|%s\n", strings.Repeat("\t", e.Depth), e.Label, page)
	}
	return b.String()
}

func seq(from, to int, f func(int) string) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, f(i))
	}
	return out
}

func pages(groups ...any) []string {
	var out []string
	for _, g := range groups {
		switch g := g.(type) {
		case string:
			out = append(out, g)
		case []string:
			out = append(out, g...)
		}
	}
	return out
}

func TestFullContents(t *testing.T) {
	numbered := func(level int) func(int) string {
		return func(i int) string { return chapter(h(level, fmt.Sprint(i))) }
	}
	tests := []struct {
		name  string
		pages []string
		list  string
		want  string // "" = its own list is fine, or there is nothing better
	}{
		{
			// The parts are listed, the bare numbers of the chapters are not;
			// a part's first chapter is set a level lower, below its date.
			name: "only the parts are listed",
			pages: pages("<p>The Still Boat</p>", h(1, "PART I")+h(2, "The Harbour"), seq(1, 3, numbered(2)),
				h(1, "PART II")+h(2, "The Sea"), chapter(h(2, "Summer")+h(3, "4")), seq(5, 6, numbered(2)),
				chapter(h(1, "EPILOGUE"))),
			list: "PART I|1\nPART II|5\nEPILOGUE|9",
			want: `
PART I: The Harbour|1
	1|2
	2|3
	3|4
PART II: The Sea|5
	4: Summer|6
	5|7
	6|8
EPILOGUE|9
`,
		},
		{
			name:  "no list at all",
			pages: seq(1, 4, func(i int) string { return chapter(h(2, fmt.Sprintf("Chapter %d<br/>Day %[1]d", i))) }),
			want:  "Chapter 1: Day 1|0\nChapter 2: Day 2|1\nChapter 3: Day 3|2\nChapter 4: Day 4|3\n",
		},
		{
			name:  "calibre's Start",
			pages: seq(1, 3, func(i int) string { return chapter(h(2, fmt.Sprintf("C H A P T E R &#160; %d", i))) }),
			list:  "Start|0",
			want:  "CHAPTER 1|0\nCHAPTER 2|1\nCHAPTER 3|2\n",
		},
		{
			// Chapters are cut out of the middle of bigger files, and are
			// plain paragraphs.
			name: "several chapters in a file",
			pages: []string{
				`<p class="c" id="a">Chapter One</p>` + prose() + `<p class="c"><span id="b">Chapter Two</span></p>` + prose(),
				prose() + `<p class="c" id="c">Chapter Three</p>` + prose() + `<p class="c" id="d">Chapter Four</p>` + prose(),
			},
			list: "Chapter One|0",
			want: "Chapter One|0\nChapter Two|0#b\nChapter Three|1#c\nChapter Four|1#d\n",
		},
		{
			name: "a printed contents page with links",
			pages: pages(`<p>CONTENTS</p><p><a href="p1.xhtml">The Harbour</a></p><p><a href="p2.xhtml">The Sea</a></p>`+
				`<p><a href="p3.xhtml">The Island</a></p><p><a href="p4.xhtml">The Way Home</a></p>`,
				seq(1, 4, func(i int) string { return prose() })),
			list: "The Harbour|1",
			want: "The Harbour|1\nThe Sea|2\nThe Island|3\nThe Way Home|4\n",
		},
		{
			name: "interludes stand in their part",
			pages: pages(chapter(h(1, "Prologue")), h(1, "Part One"), seq(1, 2, numbered(2)), chapter(h(2, "Interlude")),
				h(1, "Part Two"), seq(3, 4, numbered(2))),
			list: "Prologue|0",
			want: "Prologue|0\nPart One|1\n\t1|2\n\t2|3\n\tInterlude|4\nPart Two|5\n\t3|6\n\t4|7\n",
		},
		{
			name: "books hold parts, parts hold chapters",
			pages: pages(h(1, "Book One"), h(2, "Part One"), numbered(3)(1), h(2, "Part Two"), numbered(3)(2),
				h(1, "Book Two"), h(2, "Part Three"), numbered(3)(3), h(2, "Part Four"), numbered(3)(4)),
			list: "Book One|0\nBook Two|5",
			want: "Book One|0\n\tPart One|1\n\t\t1|2\n\tPart Two|3\n\t\t2|4\nBook Two|5\n\tPart Three|6\n\t\t3|7\n\tPart Four|8\n\t\t4|9\n",
		},
		{
			name: "chapters that carry a picture of their number",
			pages: seq(1, 4, func(i int) string {
				return fmt.Sprintf(`<div><img src="n%d.png" alt="Chapter %[1]d"/></div>`, i) + prose()
			}),
			list: "Start|0",
			want: "Chapter 1|0\nChapter 2|1\nChapter 3|2\nChapter 4|3\n",
		},
		{
			name:  "a whole list, nested its own way",
			pages: pages(h(1, "PART I"), seq(1, 2, numbered(2)), h(1, "PART II"), seq(3, 4, numbered(2))),
			list:  "PART I|0\n\tOne: Morning|1\n\tTwo: Noon|2\nPART II|3\n\tThree: Evening|4\n\tFour: Night|5",
		},
		{
			name:  "a whole flat list",
			pages: pages(h(1, "PART I"), seq(1, 2, numbered(2)), h(1, "PART II"), seq(3, 4, numbered(2))),
			list:  "PART I|0\n1|1\n2|2\nPART II|3\n3|4\n4|5",
		},
		{
			name: "scenes are no chapters",
			pages: seq(1, 5, func(i int) string {
				return chapter(h(1, fmt.Sprintf("Day %d", i))) + chapter(h(3, "1")) + chapter(h(3, "2")) + chapter(h(3, "3"))
			}),
			list: "Day 1|0\nDay 2|1\nDay 3|2\nDay 4|3\nDay 5|4",
		},
		{
			name:  "no headings to go by",
			pages: seq(1, 5, func(i int) string { return prose() }),
			list:  "Start|0",
		},
		{
			name: "one small heading is not in the list",
			pages: pages(seq(1, 12, func(i int) string { return chapter(h(2, fmt.Sprintf("Chapter %d", i))) }),
				chapter(h(2, "About these boats"))),
			list: strings.Join(seq(1, 12, func(i int) string { return fmt.Sprintf("Chapter %d|%d", i, i-1) }), "\n"),
		},
		{
			// A converter gave the numbers of the chapters three classes; the
			// parts share one of them.
			name: "numbers in classes that look the same",
			pages: pages(`<p class="c13">PART 1</p>`, seq(1, 4, func(i int) string {
				return fmt.Sprintf(`<p class="%s">%d </p>`, []string{"c13", "c17", "c2", "c17"}[i-1], i) + prose()
			}), `<p class="c17">PART 2</p>`, seq(5, 8, func(i int) string {
				return fmt.Sprintf(`<p class="%s">%d </p>`, []string{"c17", "c17", "c13", "c2"}[i-5], i) + prose()
			})),
			list: "Start|0",
			want: "PART 1|0\n\t1|1\n\t2|2\n\t3|3\n\t4|4\nPART 2|5\n\t5|6\n\t6|7\n\t7|8\n\t8|9\n",
		},
		{
			// Many chapters in a file; each chapter's number leads back to
			// the printed contents page, which stands before chapter 1.
			name: "a whole list, a contents page and chapters in one file",
			pages: []string{
				`<p>Contents</p><p>What there is to read in this book, and where</p>` + strings.Join(seq(1, 30, func(i int) string {
					return fmt.Sprintf(`<p><a href="#c%d">Chapter %[1]d</a></p>`, i)
				}), "") + strings.Join(seq(1, 30, func(i int) string {
					return fmt.Sprintf(`<p id="c%d"><a href="#x">%[1]d</a></p>`, i) + prose()
				}), ""),
				chapter(`<p>Epilogue</p>`),
			},
			list: strings.Join(seq(1, 30, func(i int) string { return fmt.Sprintf("Chapter %d|0#c%[1]d", i) }), "\n") + "\nEpilogue|1",
		},
		{
			name: "the same without a list",
			pages: []string{
				`<p>Contents</p><p>Chapter 1</p><p>Chapter 2</p><p>Chapter 3</p><p>Chapter 4</p>` +
					`<p id="c1">Chapter 1</p>` + prose() + `<p id="c2">Chapter 2</p>` + prose() + `<p id="c3">Chapter 3</p>` + prose() + `<p id="c4">Chapter 4</p>` + prose(),
			},
			list: "Start|0",
			want: "Chapter 1|0#c1\nChapter 2|0#c2\nChapter 3|0#c3\nChapter 4|0#c4\n",
		},
		{
			// The parts are pictures, "The End of Book One" closes each, and an
			// advertisement has a heading for every series.
			name: "a whole list in a book with other headings",
			pages: pages(`<img src="1.png" alt="Book One: Dusk"/>`, chapter(h(2, "Chapter 1")),
				chapter(h(2, "Chapter 2"))+`<p>The End of</p><p>Book One</p>`,
				`<img src="2.png" alt="Book Two: Dawn"/>`, chapter(h(2, "Chapter 3"))+`<p>The End of</p><p>Book Two</p>`,
				`<img src="3.png" alt="Book Three: Noon"/>`, chapter(h(2, "Chapter 4"))+`<p>The End of</p><p>Book Three</p>`,
				h(2, "ALSO BY A WRITER")+strings.Repeat(h(5, "The Lakes")+"<p>Low Water</p>"+h(6, "The Rivers")+"<p>High Water</p>", 5)),
			list: "Part One|0\n\tChapter 1|1\n\tChapter 2|2\nPart Two|3\n\tChapter 3|4\nPart Three|5\n\tChapter 4|6\nAlso by|7",
		},
		{
			name: "an advertisement and end marks add nothing to a new list",
			pages: pages(seq(1, 3, func(i int) string { return chapter(h(2, fmt.Sprintf("Chapter %d", i))) }),
				chapter(h(2, "Chapter 4"))+`<p>The End of</p><p>Book One</p>`,
				h(2, "ALSO BY A WRITER")+"<p>x</p>"+h(5, "The Lakes")+"<p>Low Water</p>"+h(5, "The Rivers")+"<p>High Water</p>"),
			list: "Start|0",
			want: "Chapter 1|0\nChapter 2|1\nChapter 3|2\nChapter 4|3\n",
		},
		{
			// The list leads to the chapter right below the part's heading.
			name: "a part and its chapter close together",
			pages: pages(chapter(h(1, "Preface")), h(1, "Part One")+"<p>A word.</p>"+`<h2 id="a">Chapter 1</h2>`+prose(),
				seq(2, 3, func(i int) string { return chapter(h(2, fmt.Sprintf("Chapter %d", i))) }),
				h(1, "Part Two")+"<p>A word.</p>"+`<h2 id="b">Chapter 4</h2>`+prose(),
				seq(5, 6, func(i int) string { return chapter(h(2, fmt.Sprintf("Chapter %d", i))) })),
			list: "Preface|0\nChapter 1|1#a",
			want: "Preface|0\nPart One|1\n\tChapter 1|1#a\n\tChapter 2|2\n\tChapter 3|3\nPart Two|4\n\tChapter 4|4#b\n\tChapter 5|5\n\tChapter 6|6\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := textBook(t, tt.pages, tt.list)
			list, ok := b.FullContents()
			if ok != (tt.want != "") {
				t.Fatalf("changed = %v:\n%s", ok, written(list))
			}
			if got := written(list); got != strings.TrimPrefix(tt.want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// calibre stops at 50 lines: of such a list even one missing chapter tells.
// With 49 lines somebody may have left it out on purpose.
func TestFullContentsCalibreLimit(t *testing.T) {
	list := func(n int) string {
		return strings.Join(seq(1, n, func(i int) string { return fmt.Sprintf("Chapter %d|%d", i, i-1) }), "\n")
	}
	for listed, want := range map[int]int{49: 0, 50: 51} {
		b := textBook(t, seq(1, listed+1, func(i int) string { return chapter(h(2, fmt.Sprintf("Chapter %d", i))) }), list(listed))
		if got, _ := b.FullContents(); len(got) != want {
			t.Errorf("%d of %d listed: %d lines, want %d", listed, listed+1, len(got), want)
		}
	}
}

// The same with chapters that have names instead of numbers; what follows
// them in another style, like an advertisement, is none.
func TestFullContentsCalibreLimitNames(t *testing.T) {
	name := func(i int) string { return fmt.Sprintf("Boat %c%c", 'A'+i/26, 'a'+i%26) }
	list := strings.Join(seq(1, 50, func(i int) string { return fmt.Sprintf("%s|%d", name(i), i-1) }), "\n")
	named := func(n int) []string { return seq(1, n, func(i int) string { return chapter(h(2, name(i))) }) }
	for what, tt := range map[string]struct {
		pages []string
		want  int
	}{
		"one more":        {named(51), 51},
		"six more":        {named(56), 56},
		"none":            {named(50), 0},
		"something else":  {pages(named(50), chapter(`<p class="ad">Boats we like</p>`)), 0},
		"about the boats": {pages(named(50), chapter(h(2, "About the Author"))), 0},
		"a smaller title": {pages(named(50), chapter(h(4, "An exclusive preview of the next book"))), 0},
	} {
		if got, _ := textBook(t, tt.pages, list).FullContents(); len(got) != tt.want {
			t.Errorf("%s: %d lines, want %d", what, len(got), tt.want)
		}
	}
}

func TestOrderly(t *testing.T) {
	list := func(labels ...string) (out []line) {
		for _, l := range labels {
			out = append(out, newLine(l, place{}))
		}
		return out
	}
	if !orderly(list("Part One", "1", "2", "3", "Part Two", "1", "2", "Part Three", "1", "2")) {
		t.Error("chapters counted anew in each part")
	}
	if orderly(list("4", "5", "1", "2", "28", "3", "1", "2", "3", "1", "2")) {
		t.Error("numbers going up and down")
	}
}

// A list never starts below the top or skips a level: nested lists in a file
// can't say that.
func TestNestDepths(t *testing.T) {
	lines := func(labels ...string) (out []line) {
		for i, l := range labels {
			out = append(out, newLine(l, place{i, 0}))
		}
		return out
	}
	for _, list := range [][]line{
		lines("1", "Part Two", "2", "Book One", "3", "Book Two", "Part Three", "4"),
		lines("Part One", "Part Two", "1", "Book One", "Volume Two", "Volume Three", "2"),
	} {
		list[0].inside = true
		prev := -1
		for _, e := range nest(list) {
			if e.Depth > prev+1 {
				t.Errorf("%q is at depth %d after %d", e.Label, e.Depth, prev)
			}
			prev = e.Depth
		}
	}
}

// A converter can split a chapter between its number and its title. Both are
// one line, wherever the book's own list leads to.
func TestFullContentsHeadingOnTwoPages(t *testing.T) {
	names := []string{"", "The Harbour", "The Sea", "The Island", "The Storm", "The Way Home", "The Lamp"}
	two := func(i int) []string { return []string{h(2, fmt.Sprint(i)), chapter(h(1, names[i]))} }
	book := pages(h(2, "I"), h(1, "Part One"), two(1), two(2), two(3), h(2, "II"), h(1, "Part Two"), two(4), two(5), two(6))
	list := func(chapter func(i int) string) string {
		return "I. Part One|0\n" + chapter(1) + chapter(2) + chapter(3) + "II. Part Two|8\n" + chapter(4) + chapter(5) + chapter(6)
	}
	number := func(i int) int { return 2*i + (i-1)/3*2 }

	for name, own := range map[string]string{
		"to the numbers": list(func(i int) string { return fmt.Sprintf("\t%d. %s|%d\n", i, names[i], number(i)) }),
		"to the titles":  list(func(i int) string { return fmt.Sprintf("\t%s|%d\n", names[i], number(i)+1) }),
	} {
		if got, ok := textBook(t, book, own).FullContents(); ok {
			t.Errorf("%s: a whole list was replaced by\n%s", name, written(got))
		}
	}

	// Every heading finds its line, whichever page that leads to.
	for name, label := range map[string]func(i int) string{
		"numbers":            func(i int) string { return fmt.Sprintf("%d|%d", i, number(i)) },
		"numbers, on titles": func(i int) string { return fmt.Sprintf("Chapter %d|%d", i, number(i)+1) },
		"both, on titles":    func(i int) string { return fmt.Sprintf("%d. %s|%d", i, names[i], number(i)+1) },
	} {
		b := textBook(t, book, list(func(i int) string { return "\t" + label(i) + "\n" }))
		o := b.outline()
		if g := o.gaps(o.ownLines(b.ListedContents()), o.headings()); g.missing != 0 {
			t.Errorf("%s: %+v", name, g)
		}
		got, _ := textBook(t, book, "Part One|0\n\t"+label(1)+"\n\t"+label(2)).FullContents()
		if len(got) != 8 {
			t.Errorf("%s: filled in to\n%s", name, written(got))
		}
	}

	want := "Part One|0\n\t1: The Harbour|2\n\t2: The Sea|4\n\t3: The Island|6\n" +
		"Part Two|8\n\t4: The Storm|10\n\t5: The Way Home|12\n\t6: The Lamp|14\n"
	got, _ := textBook(t, book, "").FullContents()
	if written(got) != want {
		t.Errorf("without a list:\n%s", written(got))
	}

	// The number is a picture without a name: only the titles are found.
	for i := range book {
		if strings.HasPrefix(book[i], "<h2>") {
			book[i] = `<p><img src="n.png" alt=""/></p>`
		}
	}
	own := list(func(i int) string { return fmt.Sprintf("\t%d. %s|%d\n", i, names[i], number(i)) })
	if got, ok := textBook(t, book, own).FullContents(); ok {
		t.Errorf("pictures: a whole list was replaced by\n%s", written(got))
	}
}

// Numbers alone on their pages are parts when most chapters have only a title.
func TestFullContentsPartNumbersBeforeTitles(t *testing.T) {
	title := func(s string) string { return chapter(h(2, s)) }
	for name, n := range map[string][]string{"roman": {"I", "II", "III"}, "digits": {"1", "2", "3"}} {
		three := pages(h(1, n[0]), title("The Harbour"), title("The Sea"), title("The Island"),
			h(1, n[1]), title("The Storm"), title("The Way Home"), title("The Lamp"),
			h(1, n[2]), title("The Net"), title("The Rope"), title("The Mast"))
		want := n[0] + "|0\n\tThe Harbour|1\n\tThe Sea|2\n\tThe Island|3\n" +
			n[1] + "|4\n\tThe Storm|5\n\tThe Way Home|6\n\tThe Lamp|7\n"
		for parts, want := range map[int]string{2: want, 3: want + n[2] + "|8\n\tThe Net|9\n\tThe Rope|10\n\tThe Mast|11\n"} {
			got, _ := textBook(t, three[:parts*4], "").FullContents()
			if written(got) != want {
				t.Errorf("%s, %d parts:\n%s", name, parts, written(got))
			}
		}
	}
}

// A line whose link leads nowhere is about the chapter it names, wherever
// that is on the page, and not one more.
func TestFullContentsLostLink(t *testing.T) {
	page := strings.Join(seq(1, 6, func(i int) string {
		return chapter(fmt.Sprintf(`<h2 id="c%d">Chapter %d</h2>`, i, i))
	}), "")
	want := "Chapter 1|0\n" + strings.Join(seq(2, 6, func(i int) string { return fmt.Sprintf("Chapter %d|0#c%d\n", i, i) }), "")
	for _, list := range []string{"Chapter 1|0#c1\nChapter 2|0#missing", "Chapter 2|0#missing"} {
		if got, _ := textBook(t, []string{page}, list).FullContents(); written(got) != want {
			t.Errorf("%s:\n%s", list, written(got))
		}
	}
}

// motto is more text above a heading than a heading has.
const motto = `<p class="m">The sea keeps what it is given and gives what it keeps, and no one who lives by it has ever learnt which. ` +
	`Ask the old men on the wall and they will tell you the same thing, each in another year. ` +
	`Ask the boats, and they will say nothing at all, as they have always done, winter and summer, in the still water of the harbour.</p>`

var boats = []string{"The Harbour", "The Sea", "The Island", "The Storm", "The Way Home", "The Lamp"}

// These lists have every chapter. What else the book has headings for is none.
func TestFullContentsWholeListStays(t *testing.T) {
	numbered := func(i int) string { return chapter(h(1, fmt.Sprintf("Chapter %d", i))) }
	list := func(n int, label func(i int) string, page func(i int) int) string {
		return strings.Join(seq(1, n, func(i int) string { return fmt.Sprintf("%s|%d", label(i), page(i)) }), "\n")
	}
	number := func(i int) string { return fmt.Sprintf("Chapter %d", i) }
	name := func(i int) string { return boats[i-1] }
	every := func(n int) func(i int) int { return func(i int) int { return (i - 1) * n } }
	scenes := h(2, "1") + prose() + h(2, "2") + prose() + h(2, "3") + prose()
	three := func(from, each int, f func(i int) string) []string { // chapters in three parts
		return pages(h(1, "Part One"), seq(from, from+each-1, f), h(1, "Part Two"), seq(from+each, from+2*each-1, f),
			h(1, "Part Three"), seq(from+2*each, from+3*each-1, f))
	}
	inThree := func(each int) func(i int) int { return func(i int) int { return i + (i-1)/each } }

	for name, tt := range map[string]struct {
		pages []string
		list  string
	}{
		"an excerpt from the next book": {
			pages(seq(1, 12, numbered), h(1, "An excerpt from The Next Boat"), seq(1, 3, numbered), h(1, "About the Author")+"<p>Lives by the sea.</p>"),
			list(12, number, every(1)) + "\nAn excerpt from The Next Boat|12\nAbout the Author|16",
		},
		"an excerpt from a book with numbers": {
			pages(seq(1, 6, func(i int) string { return chapter(h(2, name(i))) }), h(2, "Chapter Two: More Boats")+scenes),
			list(6, name, every(1)),
		},
		"sections on pages of their own": {
			seq(0, 9, func(i int) string {
				if i%2 == 1 {
					return chapter(h(2, "Why "+boats[i/2]+" matters"))
				}
				return chapter(h(1, boats[i/2]))
			}),
			list(5, name, every(2)),
		},
		"who speaks, on pages of their own": {
			pages(numbered(1), chapter(h(2, "Anna")), numbered(2), chapter(h(2, "Ben")), numbered(3), chapter(h(2, "Clara")), numbered(4), chapter(h(2, "Dora"))),
			list(4, number, every(2)),
		},
		"nothing missing that is part of the story": {
			pages(seq(1, 5, numbered), chapter(h(1, "Credits")), chapter(h(1, "Reading Group Guide")), chapter(h(1, "Discussion Questions")),
				chapter(h(1, "Praise")), chapter(h(1, "Acknowledgments")), chapter(h(1, "Copyright")), chapter(h(1, "An excerpt from The Next Boat")),
				chapter(h(1, "Prologue"))),
			list(5, number, every(1)),
		},
		"the same with names": {
			pages(seq(1, 5, func(i int) string { return chapter(h(1, name(i))) }), chapter(h(1, "Credits")), chapter(h(1, "Reading Group Guide")),
				chapter(h(1, "Discussion Questions")), chapter(h(1, "Praise")), chapter(h(1, "Photo Credits"))),
			list(5, name, every(1)),
		},
		"interludes with their name twice": {
			pages(numbered(1), h(1, "Interlude"), chapter(h(1, "INTERLUDE")), numbered(2), h(1, "Interlude"), chapter(h(1, "INTERLUDE")),
				numbered(3), "<p>Interlude</p>", chapter(h(1, "INTERLUDE")),
				numbered(4), `<p><img src="i.png" alt=""/></p>`, chapter(h(1, "INTERLUDE")), numbered(5), `<p><img src="i.png" alt=""/></p>`, chapter(h(1, "INTERLUDE")),
				numbered(6), `<p><img src="i.png" alt=""/></p>`, chapter(h(1, "INTERLUDE"))),
			"Chapter 1|0\nInterlude|1\nChapter 2|3\nInterlude|4\nChapter 3|6\nInterlude|7\nChapter 4|9\nInterlude|10\nChapter 5|12\nInterlude|13\nChapter 6|15\nInterlude|16",
		},
		"names and an excerpt with numbers": {
			pages(seq(1, 6, func(i int) string { return chapter(h(1, name(i))) }), h(1, "An excerpt from The Next Boat"), seq(1, 5, numbered)),
			list(6, name, every(1)) + "\nAn excerpt from The Next Boat|6",
		},
		"names and a German one": {
			pages(seq(1, 6, func(i int) string { return chapter(h(1, name(i))) }), h(1, "Leseprobe"), h(1, "Teil 1"), seq(1, 5, numbered)),
			list(6, name, every(1)),
		},
		"scenes with numbers": {
			seq(1, 5, func(i int) string { return chapter(h(1, name(i))) + scenes }),
			list(5, name, every(1)),
		},
		"names without the parts":   {three(1, 2, func(i int) string { return chapter(h(2, name(i))) }), list(6, name, inThree(2))},
		"numbers without the parts": {three(1, 4, numbered), list(12, number, inThree(4))},
		"names, and in the text numbers below a motto": {
			seq(1, 6, func(i int) string { return motto + chapter(h(2, fmt.Sprint(i))) }),
			list(6, name, every(1)),
		},
		"a motto above the first heading of each part": {
			three(1, 4, func(i int) string {
				if i%4 == 1 {
					return motto + numbered(i)
				}
				return numbered(i)
			}),
			"Part One|0\n" + list(12, number, inThree(4)) + "\nPart Two|5\nPart Three|10",
		},
		"sentences that begin like a heading": {
			pages(chapter(h(1, "How to read this book"))+`<p class="t">Chapter 1 is about boats.</p>`+prose()+
				`<p class="t">Chapter 2 explains the sea.</p>`+prose()+`<p class="t">Chapter 3 ends the journey.</p>`+prose(),
				seq(1, 3, func(i int) string { return chapter(h(1, name(i))) })),
			"How to read this book|0\n" + list(3, name, func(i int) int { return i }),
		},
	} {
		if got, ok := textBook(t, tt.pages, tt.list).FullContents(); ok {
			t.Errorf("%s: replaced by\n%s", name, written(got))
		}
	}
}

// What the book's own list has stays when chapters are added: its words, its
// nesting, its headings without a link.
func TestFullContentsKeepsOwnLines(t *testing.T) {
	numbered := func(i int) string { return chapter(h(2, fmt.Sprintf("Chapter %d", i))) }
	watch := func(label string) func(i int) string {
		return func(i int) string {
			return chapter(h(2, fmt.Sprintf(label, i))) + `<p id="a" class="x">The first watch</p>` + prose()
		}
	}
	var contents strings.Builder
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&contents, `<p><a id="c%d" href="p%d.xhtml">%[1]d</a></p>`, i, i-1)
	}
	lines := func(from, to int, format string) string {
		return strings.Join(seq(from, to, func(i int) string { return fmt.Sprintf(format, i, i-1) + "\n" }), "")
	}
	for name, tt := range map[string]struct {
		pages      []string
		list, want string
	}{
		"parts without a link": {
			seq(1, 8, numbered),
			"Part One: The Sea|99\n\tChapter 1|0\n\tChapter 2|1\nPart Two: The Land|99\n\tChapter 3|2\nPart Three: The Sky|99",
			"Part One: The Sea|0\n\tChapter 1|0\n\tChapter 2|1\nPart Two: The Land|2\n" + lines(3, 8, "\tChapter %d|%d"),
		},
		"sections of a chapter": {
			seq(1, 6, watch("Chapter %d")), "Chapter 1|0\n\tThe first watch|0#a\nChapter 2|1\n\tThe first watch|1#a",
			"Chapter 1|0\n\tThe first watch|0#a\nChapter 2|1\n\tThe first watch|1#a\n" + lines(3, 6, "Chapter %d|%d"),
		},
		"sections of a number": {
			seq(1, 6, watch("%d")), "1|0\n\tThe first watch|0#a\n2|1\n\tThe first watch|1#a",
			"1|0\n\tThe first watch|0#a\n2|1\n\tThe first watch|1#a\n" + lines(3, 6, "%d|%d"),
		},
		"small letters": {
			seq(1, 5, func(i int) string { return chapter(h(2, strings.ToUpper(boats[i-1]))) }),
			"The Harbour|0\nThe Sea|1", "The Harbour|0\nThe Sea|1\nTHE ISLAND|2\nTHE STORM|3\nTHE WAY HOME|4\n",
		},
		"a line to a page with a motto": {
			seq(1, 5, func(i int) string { return motto + `<h2 id="h">` + fmt.Sprintf("Chapter %d</h2>", i) + prose() }),
			"Chapter 1: The Harbour|0", "Chapter 1: The Harbour|0\n" + lines(2, 5, "Chapter %d|%d#h"),
		},
		"a dedication, all there is": {
			pages("<p>For all who wait</p>", seq(1, 3, numbered)), "Dedication|0",
			"Dedication|0\nChapter 1|1\nChapter 2|2\nChapter 3|3\n",
		},
		"a prologue, an interlude and an epilogue are missed": {
			pages(chapter(h(2, "Prologue")), numbered(1), numbered(2), chapter(h(2, "Interlude")), numbered(3), numbered(4), chapter(h(2, "Epilogue"))),
			"Chapter 1|1\nChapter 2|2\nChapter 3|4\nChapter 4|5",
			"Prologue|0\nChapter 1|1\nChapter 2|2\nInterlude|3\nChapter 3|4\nChapter 4|5\nEpilogue|6\n",
		},
		"the second of two headings on a page": {
			pages(h(1, "Preface")+"<p>For all who helped.</p>"+`<h1 id="e">Introduction</h1>`+prose(), seq(1, 4, numbered)), "Introduction|0#e",
			"Preface|0\nIntroduction|0#e\nChapter 1|1\nChapter 2|2\nChapter 3|3\nChapter 4|4\n",
		},
		"numbers after an excerpt at the front": {
			pages(chapter(h(2, "The Harbour")), chapter(h(2, "An excerpt from The Next Boat")), seq(1, 4, numbered)), "An excerpt from The Next Boat|1",
			"The Harbour|0\nAn excerpt from The Next Boat|1\n" + "Chapter 1|2\nChapter 2|3\nChapter 3|4\nChapter 4|5\n",
		},
		// These lines are wrong, and go.
		"lines back to the printed contents": {
			pages(seq(1, 8, numbered), "<h1>Contents</h1>"+contents.String()), lines(1, 8, "%d|8#c%[1]d"), lines(1, 8, "%d|%d"),
		},
	} {
		if got, _ := textBook(t, tt.pages, tt.list).FullContents(); written(got) != tt.want {
			t.Errorf("%s:\n%s", name, written(got))
		}
	}
}

// One part of three has none of its chapters in the list.
func TestFullContentsMissingPart(t *testing.T) {
	for name, anew := range map[string]bool{"numbers go on": false, "numbers begin anew": true} {
		for _, each := range []int{3, 4, 8} {
			for missing := 0; missing <= 3; missing++ { // 0 = none
				var book []string
				var list, whole strings.Builder
				for part := 1; part <= 3; part++ {
					for _, w := range []*strings.Builder{&list, &whole} {
						fmt.Fprintf(w, "Part %d|%d\n", part, len(book))
					}
					book = append(book, h(1, fmt.Sprintf("Part %d", part)))
					for i := 1; i <= each; i++ {
						n := i
						if !anew {
							n += (part - 1) * each
						}
						line := fmt.Sprintf("\tChapter %d|%d\n", n, len(book))
						whole.WriteString(line)
						if part != missing {
							list.WriteString(line)
						}
						book = append(book, chapter(h(2, fmt.Sprintf("Chapter %d", n))))
					}
				}
				want := whole.String()
				if missing == 0 {
					want = ""
				}
				if got, _ := textBook(t, book, list.String()).FullContents(); written(got) != want {
					t.Errorf("%s, %d chapters, part %d missing:\n%s", name, each, missing, written(got))
				}
			}
		}
	}
}

// Novels in one book, each with its own contents page. The longest page
// comes first when they contradict each other, and all count when they don't.
func TestFullContentsSeveralContentsPages(t *testing.T) {
	for _, sizes := range [][]int{{4, 4, 5}, {4, 5, 4}, {5, 4, 4}, {4, 5, 6}, {6, 5, 4}} {
		var book []string
		var want strings.Builder
		for _, n := range sizes {
			var links strings.Builder
			for i := 1; i <= n; i++ {
				fmt.Fprintf(&links, `<p><a href="p%d.xhtml">%s %d</a></p>`, len(book)+i, boats[i-1], len(book)+i)
				fmt.Fprintf(&want, "%s %d|%d\n", boats[i-1], len(book)+i, len(book)+i)
			}
			book = append(book, links.String())
			for range n {
				book = append(book, prose())
			}
		}
		// dropPageNumbers takes the numbers off the lines.
		if got, _ := textBook(t, book, "").FullContents(); written(got) != regexp.MustCompile(` \d+\|`).ReplaceAllString(want.String(), "|") {
			t.Errorf("%v:\n%s", sizes, written(got))
		}
	}
}

// Books without a list whose headings are easily taken for something else.
func TestFullContentsUnusualChapters(t *testing.T) {
	titles := func(names ...string) []string {
		return seq(0, len(names)-1, func(i int) string { return chapter(h(2, names[i])) })
	}
	novel := func(n int) []string { // with a contents page of its own
		var contents strings.Builder
		for i, name := range boats {
			fmt.Fprintf(&contents, `<p><a href="p%d.xhtml">%s</a></p>`, (n-1)*8+2+i, name)
		}
		return pages(h(1, fmt.Sprintf("Novel %d", n)), "<p>Contents</p>"+contents.String(),
			seq(1, 6, func(i int) string { return fmt.Sprintf(`<p class="q%d">%s</p>`, i, boats[i-1]) + prose() }))
	}
	many := func(format string) []string {
		return seq(1, 205, func(i int) string { return chapter(h(2, fmt.Sprintf(format, i))) })
	}
	for name, tt := range map[string]struct {
		pages []string
		list  string
		lines int
		last  string // of the list
	}{
		"named after who speaks": {titles("Anna", "Ben", "Anna", "Ben", "Anna", "Ben", "Anna", "Ben", "Clara", "Clara"), "", 10, "Clara|9\n"},
		"names like numbers":     {titles("Mia", "Liv", "Ben", "Xi", "Vi"), "", 5, "Vi|4\n"},
		"two hundred and more":   {many("Chapter %d"), "", 205, "Chapter 205|204\n"},
		"with names":             {many("%d. The Boat"), "", 205, "205. The Boat|204\n"},
		"three novels in one":    {pages(novel(1), novel(2), novel(3)), "Novel 1|0\nNovel 2|8\nNovel 3|16", 21, "The Lamp|23\n"},
		"a sentence like a part": {
			pages(h(1, "Part One"), titles("Chapter 1", "Chapter 2"), h(1, "Part Two"),
				titles("Chapter 3")[0]+`<p class="t">Section Nine was dark.</p>`+prose(), titles("Chapter 4")),
			"", 6, "\tChapter 4|5\n",
		},
		"plain paragraphs with a period": {seq(1, 4, func(i int) string { return fmt.Sprintf(`<p class="t">Chapter %d.</p>`, i) + prose() }), "", 4, "Chapter 4.|3\n"},
	} {
		got, _ := textBook(t, tt.pages, tt.list).FullContents()
		if len(got) != tt.lines || !strings.HasSuffix(written(got), tt.last) {
			t.Errorf("%s: %d lines, want %d:\n%s", name, len(got), tt.lines, written(got))
		}
	}
}

// Where an id is on its page counts in characters as the text shows them.
func TestCounter(t *testing.T) {
	var c counter
	text := ""
	for _, s := range []string{"  ", "Schö", "n\u00a0", " \t", "春", lineBreak, "", "day ", " ", "x"} {
		text += s
		if got, want := c.to(text), len([]rune(collapse(text))); got != want {
			t.Errorf("%q: %d, want %d", text, got, want)
		}
	}

	// A whole book as one paragraph, each sentence with an id.
	var b strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&b, `<span id="s%d">A short sentence. </span>`, i)
	}
	start := time.Now()
	o := textBook(t, []string{"<p>" + b.String() + "</p><p id=\"end\">.</p>"}, "").outline()
	if ids := o.pages[0].ids; ids["s1"] != 17 || ids["s19999"] != 19999*18-1 || ids["end"] != 20000*18-1 {
		t.Errorf("s1 %d, s19999 %d, end %d", ids["s1"], ids["s19999"], ids["end"])
	}
	if d := time.Since(start); d > 20*time.Second { // it was minutes
		t.Errorf("took %v", d)
	}
}

// What looks like a heading but is no chapter stays out, and chapters that
// hardly look like one come in. Each is made like a real book.
func TestFullContentsOnlyChapters(t *testing.T) {
	names := []string{"The Harbour", "Low water", "A letter", "The storm", "Two lamps", "The island", "No wind", "The way home"}
	number := func(i int) string { return fmt.Sprintf("Chapter %d", i) }
	numbered := func(i int) string { return chapter(h(2, number(i))) }
	scenes := func(heading string) string {
		return heading + h(3, "1") + prose() + h(3, "2") + prose() + h(3, "3") + prose()
	}
	link := func(page int, label string) string {
		return fmt.Sprintf(`<li><a href="p%d.xhtml">%s</a></li>`, page, label)
	}
	lines := func(from, to int, format string) string {
		return strings.Join(seq(from, to, func(i int) string { return fmt.Sprintf(format, i, i-1) + "\n" }), "")
	}
	unnamed := func(n int) string { return strings.Repeat("Unnamed|0\n", n) }
	teller := func(id, name string) string { return fmt.Sprintf(`<h1 class="c" id="%s">%s</h1>`, id, name) + prose() }
	day := func(n int) string { return fmt.Sprintf(`<h1 class="d">Day %d</h1>`, n) + prose() }
	entry := func(id, title string) string {
		return fmt.Sprintf(`<p class="entry" id="%s">%s</p><p class="date">that night</p>`, id, title) + prose()
	}
	drawn := func(i int) string { // the chapter's name is only in its picture
		return fmt.Sprintf(`<section aria-label="Chapter %d"><img src="c.jpg" alt="A boat, drawn with a pen"/>`, i) + prose() + "</section>"
	}
	pictured := func(alt, name string) string {
		return fmt.Sprintf(`<section aria-label="%s"><img src="p.jpg" alt="%s"/></section>`, name, alt)
	}

	for name, tt := range map[string]struct {
		pages      []string
		list, want string
	}{
		"scenes with numbers": {
			pages(h(1, "Part I"), scenes(h(2, "Chapter One")), scenes(h(2, "Interlude")), scenes(h(2, "Chapter Two")), scenes(h(2, "Interlude")),
				h(1, "Part II"), scenes(h(2, "Chapter Three")), scenes(h(2, "Interlude")), scenes(h(2, "Chapter Four"))),
			"Part I|0\nChapter One|1\nChapter Two|3\nPart II|5\nChapter Three|6\nChapter Four|8",
			"Part I|0\n\tChapter One|1\n\tInterlude|2\n\tChapter Two|3\n\tInterlude|4\nPart II|5\n\tChapter Three|6\n\tInterlude|7\n\tChapter Four|8\n",
		},
		"a list of pictures after the chapters": {
			pages(seq(1, 12, func(int) string { return h(1, "Nine years ago") + prose() }),
				h(1, "Contents")+"<ol>"+strings.Join(seq(1, 12, func(i int) string { return link(i-1, fmt.Sprintf("%d. The Boat", i)) }), "")+"</ol>"+
					h(2, "Pictures")+"<ol>"+strings.Join(seq(1, 6, func(i int) string { return link(2*i-1, "The Chart") }), "")+"</ol>"),
			strings.Repeat("Unnamed|12\n", 12), lines(1, 12, "%d. The Boat|%d"),
		},
		"a list of maps among the chapters": {
			pages(seq(1, 14, func(int) string { return prose() }), h(1, "Contents")+strings.Join(seq(1, 11, func(i int) string { return link(i-1, fmt.Sprintf("Chapter %d", i)) }), "")+
				link(1, "Map 1")+link(3, "Map 2")+link(5, "Map 3")+link(7, "Map 4")+link(11, "Epilogue 1")+link(12, "Epilogue 2")+link(13, "Epilogue 3")),
			"Chapter 1|0", lines(1, 11, "Chapter %d|%d") + "Epilogue 1|11\nEpilogue 2|12\nEpilogue 3|13\n",
		},
		"the names of picture pages at the end": {
			pages(seq(1, 6, numbered), chapter(h(2, "Epilogue")), h(1, "Chart of the Bay"), h(1, "Anna's Notebook")), lines(1, 3, "Chapter %d|%d"),
			lines(1, 6, "Chapter %d|%d") + "Epilogue|6\n",
		},
		"a word at the end of a paragraph": {
			pages(seq(1, 5, func(i int) string { return numbered(i) + `<p class="t">Maps.</p>` + prose() })), "Chapter 1|0", lines(1, 5, "Chapter %d|%d"),
		},
		"interludes with a number": {
			pages(numbered(1), numbered(2), `<p class="t">INTERLUDES</p><p class="t" id="i">I-1. Anna</p>`+prose(), `<p class="t">I-2. Ben</p>`+prose(), numbered(3), numbered(4), numbered(5)),
			"Chapter 1|0\nChapter 2|1",
			"Chapter 1|0\nChapter 2|1\nINTERLUDES|2\nI-1. Anna|2#i\nI-2. Ben|3\nChapter 3|4\nChapter 4|5\nChapter 5|6\n",
		},
		"page heads of a scan": {
			pages(h(2, "Part I")+prose(), seq(1, 4, func(int) string { return chapter(h(2, "The Still Boat")) }), chapter(h(2, "The Stil")), chapter(h(2, "A Writer")),
				h(2, "Part II")+prose(), chapter(h(2, "Boat")), h(2, "Part III")+prose(), chapter(h(2, "A")), chapter(h(2, "Epilogue"))),
			"Part I|0\nPart II|7\nPart III|9\nEpilogue|11", "",
		},
		"who tells it, several to a page": {
			pages(h(1, "Book One"), teller("a", "Anna")+teller("b", "Ben")+day(3)+day(3)+day(3)+day(3)+teller("c", "Anna"), h(1, "Book Two"), teller("d", "Ben")+day(5)+teller("e", "Anna")+teller("f", "Ben"),
				h(1, "Book Three"), teller("g", "Anna")+teller("h", "Ben")+day(6)),
			"Book One|0\nBook Two|2\nBook Three|4",
			"Book One|0\n\tAnna|1\n\tBen|1#b\n\tAnna|1#c\nBook Two|2\n\tBen|3\n\tAnna|3#e\n\tBen|3#f\nBook Three|4\n\tAnna|5\n\tBen|5#h\n",
		},
		"paragraphs as headings, several to a page": {
			pages(h(1, "Part 1"), entry("a", names[0])+entry("b", names[1])+entry("c", names[2]), h(1, "Part 2"), entry("d", names[3])+entry("e", names[4]),
				h(1, "Part 3"), entry("f", names[5])+entry("g", names[6])+entry("h", names[7]), "<p>Nobody knows the author.</p>", "<p>All rights reserved.</p>"),
			"Part 1|0\nPart 2|2\nPart 3|4\nNote on the Author|6\nCopyright Page|7",
			"Part 1|0\n\t" + names[0] + "|1\n\t" + names[1] + "|1#b\n\t" + names[2] + "|1#c\nPart 2|2\n\t" + names[3] + "|3\n\t" + names[4] + "|3#e\nPart 3|4\n\t" +
				names[5] + "|5\n\t" + names[6] + "|5#g\n\t" + names[7] + "|5#h\nNote on the Author|6\nCopyright Page|7\n",
		},
		"a table in the style of the headings": {
			pages(seq(1, 5, func(i int) string { return fmt.Sprintf(`<p class="n">%s</p>`, names[i-1]) + prose() }),
				`<p class="n">Timeline</p>`+strings.Join(seq(1, 20, func(i int) string {
					return fmt.Sprintf(`<p class="n">%d years ago</p><p class="t">%s</p>`, 50-i, strings.Repeat("Somebody built a boat. ", 6))
				}), "")),
			"The Harbour|0\nLow water|1\nA letter|2\nThe storm|3\nTwo lamps|4", "",
		},
		"two parts with one link": {
			pages(seq(1, 8, func(int) string { return prose() }), h(1, "Contents")+link(0, "Part One")+strings.Join(seq(1, 4, func(i int) string { return link(i-1, fmt.Sprintf("Chapter %d", i)) }), "")+
				link(4, "Part One Drawings")+link(4, "Part Two")+strings.Join(seq(5, 8, func(i int) string { return link(i-1, fmt.Sprintf("Chapter %d", i)) }), "")),
			"Chapter 1|0",
			"Part One|0\n" + lines(1, 4, "\tChapter %d|%d") + "Part One Drawings|4\nPart Two|4\n" + lines(5, 8, "\tChapter %d|%d"),
		},
		"the number below the word": {
			pages(h(1, "PART")+h(2, "ONE")+h(3, "CHAPTER")+`<p id="a">One</p>`+prose(), chapter(h(1, "CHAPTER")+h(3, "Two")), h(1, "PART")+h(2, "TWO"), chapter(h(1, "CHAPTER")+h(3, "Three")), chapter(h(1, "CHAPTER")+h(3, "Four"))),
			"", "PART ONE|0\n\tCHAPTER One|0\n\tCHAPTER Two|1\nPART TWO|2\n\tCHAPTER Three|3\n\tCHAPTER Four|4\n",
		},
		"a scan with an O for the zero": {
			pages(seq(8, 9, numbered), chapter("CHAPTER 1O<p>.</p>"), chapter("CHAPTER<p> </p>11<p> </p>"), numbered(12)), "Chapter 8|0",
			"Chapter 8|0\nChapter 9|1\nCHAPTER 1O|2\nCHAPTER 11|3\nChapter 12|4\n",
		},
		"a line for the beginning": {
			pages(h(1, "ONE")+h(1, "The Harbour"), numbered(1), numbered(2), h(1, "TWO")+h(1, "The Sea"), numbered(3), numbered(4), numbered(5),
				h(1, "Contents")+link(0, "One: The Harbour")+"<div>"+link(1, "Chapter 1")+link(2, "Chapter 2")+"</div>"+link(3, "Two: The Sea")+"<div>"+link(4, "Chapter 3")+link(5, "Chapter 4")+link(6, "Chapter 5")+"</div>"),
			"Begin Reading|0\nChapter 1|1",
			"One: The Harbour|0\n\tChapter 1|1\n\tChapter 2|2\nTwo: The Sea|3\n\tChapter 3|4\n\tChapter 4|5\n\tChapter 5|6\n",
		},
		"nameless lines, one of them to a page without a heading": {
			pages(prose(), seq(1, 4, numbered), "<p>All rights reserved.</p>", ""), "Untitled|0\nUntitled|1\nUntitled|2\nUntitled|3\nUntitled|4\nUntitled|5\nUntitled|6",
			"The boat lay still while they talked…|0\n" + "Chapter 1|1\nChapter 2|2\nChapter 3|3\nChapter 4|4\nAll rights reserved.|5\n",
		},
		"a year is no page number": {
			pages(chapter(h(2, "Winter")), seq(1, 5, numbered)), "Winter 1990|0", "Winter 1990|0\nChapter 1|1\nChapter 2|2\nChapter 3|3\nChapter 4|4\nChapter 5|5\n",
		},
		"its own number stays": {
			pages(numbered(10), seq(11, 16, numbered)), "Chapter 1|0",
			"Chapter 1|0\nChapter 11|1\nChapter 12|2\nChapter 13|3\nChapter 14|4\nChapter 15|5\nChapter 16|6\n",
		},
		"a printed page number goes": {
			pages(seq(1, 5, numbered)), "Chapter 1 . 3|0", lines(1, 5, "Chapter %d|%d"),
		},
		"footnotes": {
			pages(numbered(1), numbered(2)+`<p>[1]</p>`, numbered(3), numbered(4), h(2, "Footnotes")+"<div>[1]</div><p>A kind of boat.</p>"),
			"Chapter 1|0", lines(1, 4, "Chapter %d|%d") + "Footnotes|4\n",
		},
		"chapters named in the markup only": {
			pages(pictured("Part One: The Harbour", "Part One"), seq(1, 3, drawn), pictured("Part One Drawings. A long row of boats, and next to it "+strings.Repeat("a mast, ", 12), "Part One Drawings"),
				`<section role="doc-part" aria-label="At Sea"></section>`, seq(4, 7, drawn), `<section role="doc-part" aria-label="Part Three: In the Lamp"></section>`, `<section aria-label="Epilogue"><p>So it was.</p>`+prose()+"</section>"),
			"Part One: The Harbour|0\nChapter 1|1\nChapter 2|2\nChapter 3|3\nPart One Drawings|4\nAt Sea|5\nChapter 4|6",
			"Part One: The Harbour|0\n\tChapter 1|1\n\tChapter 2|2\n\tChapter 3|3\nPart One Drawings|4\nAt Sea|5\n\tChapter 4|6\n\tChapter 5|7\n\tChapter 6|8\n\tChapter 7|9\nPart Three: In the Lamp|10\nEpilogue|11\n",
		},
		"lines without a name": {
			pages(numbered(1), numbered(2)+`<h2 id="c">Chapter 3</h2>`+prose(), prose()+`<h2 id="d">Chapter 4</h2>`+prose()), "(unlabled)|0\n(unlabled)|1\n(unlabled)|2",
			"Chapter 1|0\nChapter 2|1\nChapter 3|1#c\nChapter 4|2#d\n",
		},
		"lines without a name, and nothing better": {pages(prose(), prose()), unnamed(2), ""},
	} {
		if got, _ := textBook(t, tt.pages, tt.list).FullContents(); written(got) != tt.want {
			t.Errorf("%s:\n%s", name, written(got))
		}
	}
}
