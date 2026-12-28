package epub

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
