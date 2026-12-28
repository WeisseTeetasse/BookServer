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
