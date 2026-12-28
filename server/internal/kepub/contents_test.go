package kepub

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	kepubify "github.com/pgaskin/kepubify/v4/kepub"

	"bookserver/internal/epub"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/jobs"
	"bookserver/internal/store"
)

// Earlier versions: one that left every list as it was, and two that filled
// some in.
var (
	beforeContents = sameFamily + "1"
	firstContents  = sameFamily + "2"
	secondContents = sameFamily + "3"
)

// boatBook is a book of two parts with two chapters each. nav and ncx are its
// contents lists ("" = none), spine what comes before the chapters there.
func boatBook(nav, ncx, spine string) []byte {
	text := strings.Repeat("<p>The boat lay still. Nobody looked at the harbour.</p>", 80)
	files := map[string]string{}
	manifest, items := "", ""
	for i, head := range []string{"<h1>Part One</h1>", "<h2>Chapter 1</h2>" + text, "<h2>Chapter 2 &amp; a &lt;half&gt;</h2>" + text,
		"<h1>Part Two</h1>", "<h2>Chapter 3</h2>" + text, "<p>* * *</p><h2 id=\"x\">Chapter 4</h2>" + text} {
		name := fmt.Sprintf("text/page %d.xhtml", i)
		files["OEBPS/"+name] = `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>x</title></head><body>` + head + `</body></html>`
		manifest += fmt.Sprintf(`<item id="p%d" href="text/page %[1]d.xhtml" media-type="application/xhtml+xml"/>`, i)
		items += fmt.Sprintf(`<itemref idref="p%d"/>`, i)
	}
	if nav != "" {
		files["OEBPS/nav/nav.xhtml"] = nav
		manifest += `<item id="nav" href="nav/nav.xhtml" properties="nav" media-type="application/xhtml+xml"/>`
	}
	if ncx != "" {
		files["OEBPS/toc.ncx"] = ncx
		manifest += `<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>`
	}
	return epubtest.Package(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Boats</dc:title></metadata><manifest>`+
		manifest+`</manifest><spine toc="none">`+spine+items+`</spine></package>`, files)
}

const (
	shortNav = `<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>N</title></head><body>
<nav epub:type="page-list"><ol><li><a href="../text/page%201.xhtml">7</a></li></ol></nav>
<nav epub:type="toc"><h1>What is in it</h1><ol><li><a href="../text/page%200.xhtml">Part One</a><ol><li><a href="../text/page%201.xhtml">Chapter 1</a></li></ol></li></ol></nav>
<nav epub:type="landmarks"><ol><li><a href="../text/page%200.xhtml">Begin</a></li></ol></nav></body></html>`
	shortNCX = `<?xml version="1.0" encoding="UTF-8"?><n:ncx xmlns:n="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><n:head><n:meta name="dtb:depth" content="1"/><n:meta name="dtb:uid" content="u"/></n:head>
<n:navMap><n:navPoint id="a" playOrder="1"><n:navLabel><n:text>Part One</n:text></n:navLabel><n:content src="text/page%200.xhtml"/></n:navPoint></n:navMap>
<n:pageList><n:pageTarget id="p7" type="normal" value="7"><n:navLabel><n:text>7</n:text></n:navLabel><n:content src="text/page%201.xhtml"/></n:pageTarget></n:pageList></n:ncx>`
)

var boatContents = []string{"0 Part One|0", "1 Chapter 1|1", "1 Chapter 2 & a <half>|2", "0 Part Two|3", "1 Chapter 3|4", "1 Chapter 4|5"}

func contentsOf(t *testing.T, name string) []string {
	t.Helper()
	b, err := epub.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var out []string
	for _, e := range b.ListedContents() {
		page := strings.TrimSuffix(strings.TrimPrefix(e.File, "OEBPS/text/page "), ".xhtml")
		if e.ID != "" && !bytes.Contains(entries(t, name)[e.File], []byte(`id="`+e.ID+`"`)) {
			page += " (no " + e.ID + ")"
		}
		out = append(out, fmt.Sprintf("%d %s|%s", e.Depth, e.Label, page))
	}
	return out
}

func entries(t *testing.T, name string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(name)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if out[f.Name], err = io.ReadAll(rc); err != nil {
			t.Fatal(err)
		}
		rc.Close()
	}
	return out
}

// plain makes the KEPUB of an earlier version, with the book's own list.
func plain(t *testing.T, epubData []byte, name string) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(epubData), int64(len(epubData)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := kepubify.NewConverter().Convert(context.Background(), &out, zr); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Whatever kind of list a book has, it gets the whole one, nested, and its
// other files stay byte for byte: reading places and highlights name a spot
// in them.
func TestFillContents(t *testing.T) {
	for _, tt := range []struct {
		name, nav, ncx, spine string
		before                int
		changed               []string
		keeps                 map[string][]string // file: what stays in it
	}{
		{name: "nav", nav: shortNav, before: 2, changed: []string{"OEBPS/nav/nav.xhtml"},
			keeps: map[string][]string{"OEBPS/nav/nav.xhtml": {"What is in it", "page-list", ">7<", "landmarks", "Begin"}}},
		{name: "nav as a page of the book", nav: shortNav, spine: `<itemref idref="nav"/>`, before: 2, changed: []string{"OEBPS/nav/contents-nav.xhtml", "OEBPS/content.opf"},
			keeps: map[string][]string{"OEBPS/nav/contents-nav.xhtml": {"What is in it", "page-list", ">7<", "landmarks"},
				"OEBPS/content.opf": {`href="nav/nav.xhtml" media-type`, `href="nav/contents-nav.xhtml" properties="nav"`, `<itemref idref="nav"/>`}}},
		{name: "nav with another prefix", nav: strings.ReplaceAll(shortNav, "epub:", "ops:"), before: 2, changed: []string{"OEBPS/nav/nav.xhtml"},
			keeps: map[string][]string{"OEBPS/nav/nav.xhtml": {">7<", "Begin"}}},
		{name: "nav with lists of another kind", nav: strings.NewReplacer("<ol>", "<ul>", "</ol>", "</ul>", "<body>", "<body><p>Keep this.</p>").Replace(shortNav), changed: []string{"OEBPS/nav/nav.xhtml"},
			keeps: map[string][]string{"OEBPS/nav/nav.xhtml": {"Keep this.", "What is in it", ">7<", "Begin"}}},
		{name: "ncx", ncx: shortNCX, before: 1, changed: []string{"OEBPS/toc.ncx"},
			keeps: map[string][]string{"OEBPS/toc.ncx": {`<n:meta name="dtb:depth" content="2"/>`, "dtb:uid", "pageTarget"}}},
		{name: "ncx in single quotes", ncx: strings.ReplaceAll(shortNCX, `name="dtb:depth" content="1"`, `content='1' name='dtb:depth'`), before: 1, changed: []string{"OEBPS/toc.ncx"},
			keeps: map[string][]string{"OEBPS/toc.ncx": {`content='2' name='dtb:depth'`}}},
		{name: "both", nav: shortNav, ncx: shortNCX, before: 2, changed: []string{"OEBPS/nav/nav.xhtml", "OEBPS/toc.ncx"}},
		{name: "neither", changed: []string{"OEBPS/contents.ncx", "OEBPS/content.opf"},
			keeps: map[string][]string{"OEBPS/content.opf": {`<spine toc="full-contents">`, `<dc:title>Boats</dc:title>`}}},
		{name: "a nav without a list", nav: `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>nothing</p></body></html>`, changed: []string{"OEBPS/nav/nav.xhtml"}},
		{name: "an empty ncx", ncx: `<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap/></ncx>`, changed: []string{"OEBPS/toc.ncx"}},
		{name: "an ncx in another encoding", before: 1, changed: []string{"OEBPS/toc.ncx"},
			ncx:   strings.NewReplacer("UTF-8", "iso-8859-1", "Part One", "Part One \xfc").Replace(shortNCX),
			keeps: map[string][]string{"OEBPS/toc.ncx": {`encoding="UTF-8"`, "Part One ü", "dtb:uid", "pageTarget"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "in.kepub.epub"), filepath.Join(dir, "out", "out.kepub.epub")
			plain(t, boatBook(tt.nav, tt.ncx, tt.spine), src)
			change, err := FillContents(src, dst, dir)
			if err != nil || change == nil || *change != (ContentsChange{tt.before, 6}) {
				t.Fatalf("change %+v, %v", change, err)
			}
			want := slices.Clone(boatContents)
			if strings.Contains(tt.name, "encoding") { // the book's own words stay, read right
				want[0] = "0 Part One ü|0"
			}
			if got := contentsOf(t, dst); !reflect.DeepEqual(got, want) {
				t.Errorf("contents\n%s", strings.Join(got, "\n"))
			}
			was, now := entries(t, src), entries(t, dst)
			if before, after := spineOf(t, src), spineOf(t, dst); !reflect.DeepEqual(before, after) {
				t.Errorf("pages %v, before %v", after, before)
			} else {
				for _, n := range before {
					if !bytes.Equal(was[n], now[n]) {
						t.Errorf("the page %s changed", n)
					}
				}
			}
			may := map[string]bool{}
			for _, n := range tt.changed {
				may[n] = true
				if bytes.Equal(was[n], now[n]) {
					t.Errorf("%s did not change", n)
				}
				if err := xml.Unmarshal(now[n], new(struct{})); err != nil {
					t.Errorf("%s: %v\n%s", n, err, now[n])
				}
			}
			for n := range now {
				if !may[n] && !bytes.Equal(was[n], now[n]) {
					t.Errorf("%s changed", n)
				}
			}
			for n := range was {
				if now[n] == nil {
					t.Errorf("%s is gone", n)
				}
			}
			for n, texts := range tt.keeps {
				for _, s := range texts {
					if !bytes.Contains(now[n], []byte(s)) {
						t.Errorf("%s lost %q:\n%s", n, s, now[n])
					}
				}
			}
			if nav := now["OEBPS/nav/nav.xhtml"]; nav != nil {
				seen := map[string]bool{}
				for _, m := range koboSpan.FindAllString(string(nav), -1) {
					if seen[m] {
						t.Errorf("%s twice in the nav", m)
					}
					seen[m] = true
				}
			}
			zr, err := zip.OpenReader(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer zr.Close()
			if f := zr.File[0]; f.Name != "mimetype" || f.Method != zip.Store {
				t.Errorf("the file begins with %s, method %d", f.Name, f.Method)
			}

			// Now it is whole: a second time there is nothing to do.
			if again, err := FillContents(dst, filepath.Join(dir, "again"), dir); again != nil || err != nil {
				t.Errorf("again: %+v, %v", again, err)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "kepub-*")); len(left) != 0 {
				t.Errorf("temporary files left: %v", left)
			}
		})
	}
}

func spineOf(t *testing.T, name string) (out []string) {
	t.Helper()
	b, err := epub.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, c := range b.Chapters() {
		out = append(out, c.File)
	}
	return out
}

// Of two lists of which one is whole, that one stays, with its own words,
// and mends the other. If it lacks chapters too, or a link of it leads
// nowhere, it is mended itself.
func TestFillContentsFromTheOtherList(t *testing.T) {
	labels := []string{"Part One", "Chapter 1", "Chapter 2", "Part Two", "The Publisher's Chapter 3", "Chapter 4"}
	for name, tt := range map[string]struct {
		lines  int
		anchor string // in the link to chapter 3
		want   []string
	}{
		"whole":                {6, "", []string{"0 Part One|0", "0 Chapter 1|1", "0 Chapter 2|2", "0 Part Two|3", "0 The Publisher's Chapter 3|4", "0 Chapter 4|5"}},
		"without the last two": {4, "", boatContents},
		"a dead link":          {6, "#not-there", []string{"0 Part One|0", "1 Chapter 1|1", "1 Chapter 2 & a <half>|2", "0 Part Two|3", "1 The Publisher's Chapter 3|4", "1 Chapter 4|5"}},
	} {
		t.Run(name, func(t *testing.T) {
			var points strings.Builder
			for i, l := range labels[:tt.lines] {
				anchor := ""
				if i == 4 {
					anchor = tt.anchor
				}
				fmt.Fprintf(&points, `<navPoint><navLabel><text>%s</text></navLabel><content src="text/page%%20%d.xhtml%s"/></navPoint>`, l, i, anchor)
			}
			ncx := `<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap>` + points.String() + `</navMap></ncx>`
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "in.kepub.epub"), filepath.Join(dir, "out.kepub.epub")
			plain(t, boatBook(shortNav, ncx, ""), src)
			if change, err := FillContents(src, dst, dir); err != nil || change == nil || *change != (ContentsChange{2, 6}) {
				t.Fatalf("%+v, %v", change, err)
			}
			if was, now := entries(t, src), entries(t, dst); bytes.Equal(was["OEBPS/toc.ncx"], now["OEBPS/toc.ncx"]) != (name == "whole") {
				t.Errorf("the other list is now\n%s", now["OEBPS/toc.ncx"])
			}
			if got := contentsOf(t, dst); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("contents\n%s", strings.Join(got, "\n"))
			}
		})
	}
}

// The same with chapters that have only names: a second list that stops one or
// two short is not whole, but one with every chapter is.
func TestFillContentsFromTheOtherListNames(t *testing.T) {
	names := []string{"The Harbour", "The Sea", "The Island", "The Storm", "The Way Home", "The Lamp"}
	text := strings.Repeat("<p>The boat lay still. Nobody looked at the harbour.</p>", 80)
	files, manifest, items, points := map[string]string{}, "", "", make([]string, len(names))
	for i, n := range names {
		files[fmt.Sprintf("OEBPS/text/page %d.xhtml", i)] = `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>x</title></head><body><h2>` + n + `</h2>` + text + `</body></html>`
		manifest += fmt.Sprintf(`<item id="p%d" href="text/page %[1]d.xhtml" media-type="application/xhtml+xml"/>`, i)
		items += fmt.Sprintf(`<itemref idref="p%d"/>`, i)
		points[i] = fmt.Sprintf(`<navPoint><navLabel><text>%s</text></navLabel><content src="text/page%%20%d.xhtml"/></navPoint>`, n, i)
	}
	files["OEBPS/nav/nav.xhtml"] = strings.NewReplacer("Part One", names[0], "Chapter 1", names[1]).Replace(shortNav)
	opf := `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Boats</dc:title></metadata><manifest>` +
		manifest + `<item id="nav" href="nav/nav.xhtml" properties="nav" media-type="application/xhtml+xml"/><item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/></manifest><spine toc="ncx">` + items + `</spine></package>`
	for _, listed := range []int{4, 5, 6} {
		files["OEBPS/toc.ncx"] = `<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap>` + strings.Join(points[:listed], "") + `</navMap></ncx>`
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "in.kepub.epub"), filepath.Join(dir, "out.kepub.epub")
		plain(t, epubtest.Package(opf, files), src)
		if change, err := FillContents(src, dst, dir); err != nil || change == nil || change.After != 6 {
			t.Errorf("%d listed: %+v, %v", listed, change, err)
			continue
		}
		for i, line := range contentsOf(t, dst) {
			if want := fmt.Sprintf("0 %s|%d", names[i], i); line != want {
				t.Errorf("%d listed: %s, want %s", listed, line, want)
			}
		}
	}
}

// A table of contents without the list it should have gets one in its place,
// and there is still only one.
func TestFillContentsBrokenNav(t *testing.T) {
	toc := shortNav[strings.Index(shortNav, `<h1>`):strings.Index(shortNav, `<nav epub:type="landmarks">`)]
	for name, instead := range map[string]string{
		"ul":      strings.ReplaceAll(toc, "ol>", "ul>"),
		"no list": "<h1>What is in it</h1></nav>\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "in.kepub.epub"), filepath.Join(dir, "out.kepub.epub")
			plain(t, boatBook(strings.Replace(shortNav, toc, instead, 1), "", ""), src)
			if change, err := FillContents(src, dst, dir); err != nil || change == nil {
				t.Fatalf("%+v, %v", change, err)
			}
			if got := contentsOf(t, dst); !reflect.DeepEqual(got, boatContents) {
				t.Errorf("contents\n%s", strings.Join(got, "\n"))
			}
			nav := string(entries(t, dst)["OEBPS/nav/nav.xhtml"])
			for what, n := range map[string]int{`type="toc"`: 1, `type="page-list"`: 1, `type="landmarks"`: 1, "What is in it": 1, "<ul>": 0, "Chapter 1": 1} {
				if got := strings.Count(nav, what); got != n {
					t.Errorf("%d times %s in\n%s", got, what, nav)
				}
			}
		})
	}
}

// Names the book uses already are left to it.
func TestFillContentsFreeNames(t *testing.T) {
	zr := &zip.Reader{File: []*zip.File{{FileHeader: zip.FileHeader{Name: "O/Contents.ncx"}}, {FileHeader: zip.FileHeader{Name: "O/contents2.ncx"}}}}
	if got := freeName(zr, "O/contents.ncx"); got != "O/contents3.ncx" {
		t.Errorf("file %s", got)
	}
	if got := freeID([]byte(`<item id="full-contents"/>`)); got != "full-contents-2" {
		t.Errorf("id %s", got)
	}
}

// Convert fills in the list on its way, and describes the file it wrote.
func TestConvertFillsContents(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "in.epub"), filepath.Join(dir, "out.kepub.epub")
	if err := os.WriteFile(src, boatBook(shortNav, "", ""), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Convert(t.Context(), src, dst, dir, Metadata{Title: "Boats"})
	if err != nil || res.ContentsErr != nil || res.Contents == nil || res.Contents.After != 6 {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := contentsOf(t, dst); !reflect.DeepEqual(got, boatContents) {
		t.Errorf("contents\n%s", strings.Join(got, "\n"))
	}
	if again, err := describe(dst); err != nil || again.Size != res.Size || again.SHA256 != res.SHA256 {
		t.Errorf("%+v does not describe the file: %+v, %v", res, again, err)
	}
}

func TestHref(t *testing.T) {
	for _, tt := range []struct{ doc, file, id, want string }{
		{"toc.ncx", "a.xhtml", "", "a.xhtml"},
		{"O/toc.ncx", "O/text/a b.xhtml", "kobo.1.1", "text/a%20b.xhtml#kobo.1.1"},
		{"O/nav/nav.xhtml", "O/text/a.xhtml", "", "../text/a.xhtml"},
		{"O/nav.xhtml", "a.xhtml", "", "../a.xhtml"},
		{"O/nav.xhtml", "O/1:2.xhtml", "", "./1:2.xhtml"},
		{"O/nav.xhtml", "O/a#b.xhtml", "", "a%23b.xhtml"},
	} {
		if got := href(tt.doc, epub.ContentsEntry{File: tt.file, ID: tt.id}); got != tt.want {
			t.Errorf("%s to %s: %q, want %q", tt.doc, tt.file, got, tt.want)
		}
	}
}

// With this version the library's KEPUBs only need their lists checked. A
// book whose list is whole keeps the very same file, so the Kobo does not
// download it again; only the others change.
func TestServiceUpgradesKepubs(t *testing.T) {
	h := newHarness(t)
	whole := epubtest.Make(epubtest.Book{Title: "Whole", Chapters: []epubtest.Chapter{{Title: "Chapter 1"}, {Title: "Chapter 2"}}})
	boatsBook := boatBook("", shortNCX, "")
	before := []*store.BookMeta{h.addOld(t, 1, "Whole", whole, whole, beforeContents),
		h.addOld(t, 2, "Boats", boatsBook, boatsBook, beforeContents), h.addOld(t, 3, "Lost", whole, whole, beforeContents)}
	if err := os.Remove(filepath.Join(h.paths.Root, before[2].Files["kepub"].Path)); err != nil {
		t.Fatal(err)
	}

	if err := h.svc.ConvertAll(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if js := h.jobs(t); len(js) != 1 || js[0].Title != "Checking the contents lists of 3 books" {
		t.Fatalf("jobs %+v", js)
	}
	job := h.runJobs(t, 1)[0]
	var res struct{ Converted, Contents int }
	if err := json.Unmarshal([]byte(job.Result.String), &res); err != nil || job.Status != "done" || res.Converted != 1 || res.Contents != 1 {
		t.Fatalf("job %+v: %v", job, err)
	}

	for i, b := range before {
		if Stale(h.book(t, b.ID)) {
			t.Errorf("book %d is still out of date", i+1)
		}
	}
	if got := h.book(t, 1).Files["kepub"]; got != before[0].Files["kepub"] {
		t.Errorf("a book with a whole list got another file: %+v", got)
	}
	if l := h.kepubs(t); len(l) != 1 {
		t.Errorf("files %v", l)
	}
	boats := h.book(t, 2).Files["kepub"]
	name := filepath.Join(h.paths.Root, boats.Path)
	if d, err := describe(name); err != nil || d.SHA256 != boats.SHA256 || d.Size != boats.Size || boats.SHA256 == before[1].Files["kepub"].SHA256 {
		t.Errorf("the library says %+v, the file is %+v, %v", boats, d, err)
	}
	if got := contentsOf(t, name); !reflect.DeepEqual(got, boatContents) {
		t.Errorf("contents\n%s", strings.Join(got, "\n"))
	}
	if _, err := os.Stat(filepath.Join(h.paths.Root, before[1].Files["kepub"].Path)); !os.IsNotExist(err) {
		t.Errorf("the old KEPUB is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.paths.Root, h.book(t, 3).Files["kepub"].Path)); err != nil {
		t.Errorf("the lost KEPUB was not made again: %v", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var told []int64
	for _, ids := range h.library {
		told = append(told, ids...)
	}
	if !reflect.DeepEqual(told, []int64{2, 3}) {
		t.Errorf("library told about %v, want [2 3]", told)
	}
}

// A database write that fails leaves the book with the KEPUB it had.
func TestUpgradeSurvivesFailedWrite(t *testing.T) {
	h := newHarness(t)
	data := boatBook("", shortNCX, "")
	h.addBook(t, 1, "Boats", data)
	if ok, _, err := h.svc.convert(t.Context(), h.book(t, 1)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	file := h.book(t, 1).Files["kepub"]
	plain(t, data, filepath.Join(h.paths.Root, file.Path))
	h.exec(t, "UPDATE kepub_status SET converter = '"+beforeContents+"'")
	h.exec(t, "CREATE TRIGGER fail_write BEFORE UPDATE ON kepub_status BEGIN SELECT RAISE(ABORT,'forced failure'); END")
	if done, rewritten, err := h.svc.upgrade(t.Context(), h.book(t, 1)); err == nil || done || rewritten {
		t.Fatalf("%v %v %v", done, rewritten, err)
	}
	if got := h.book(t, 1).Files["kepub"]; got != file {
		t.Errorf("the row changed: %+v", got)
	}
	if l := h.kepubs(t); len(l) != 1 || l[0] != filepath.Join(h.paths.Root, file.Path) {
		t.Errorf("files %v", l)
	}
}

// addOld stores a book with the KEPUB of an earlier version.
func (h *harness) addOld(t *testing.T, id int64, title string, data, kepubOf []byte, converter string) *store.BookMeta {
	t.Helper()
	h.addBook(t, id, title, data)
	b := h.book(t, id)
	src := b.Files["epub"]
	rel := newKepubPath(src.Path, "")
	name := filepath.Join(h.paths.Root, rel)
	plain(t, kepubOf, name)
	d, err := describe(name)
	if err != nil {
		t.Fatal(err)
	}
	st := store.KepubStatus{SourceSHA256: src.SHA256, MetaHash: MetaHash(MetadataOf(b)), Converter: converter}
	if _, err := h.st.SetKepub(t.Context(), id, store.MetaFile{Path: rel, Size: d.Size, SHA256: d.SHA256}, st, b.AddedAt); err != nil {
		t.Fatal(err)
	}
	return h.book(t, id)
}

// bs2 and bs3 made some wrong lists. A KEPUB it left alone is the same file still;
// one it wrote a list into is made from the EPUB again.
func TestServiceUpgradesFirstContents(t *testing.T) {
	h := newHarness(t)
	whole := func(titles ...string) []byte {
		b := epubtest.Book{Title: "Whole"}
		for _, c := range titles {
			b.Chapters = append(b.Chapters, epubtest.Chapter{Title: c})
		}
		return epubtest.Make(b)
	}
	fine := whole("Chapter 1", "Chapter 2")
	alone := h.addOld(t, 1, "Whole", fine, fine, firstContents)
	wrong := h.addOld(t, 2, "Wrong", fine, whole("Chapter 1", "Chapter 1", "Chapter 2"), secondContents)
	for _, b := range []*store.BookMeta{alone, wrong} {
		if !Stale(b) || !upgradable(b) {
			t.Fatalf("%s is not looked at", b.Title)
		}
	}
	if err := h.svc.ConvertAll(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	h.runJobs(t, 1)
	if got := h.book(t, 1); got.Files["kepub"] != alone.Files["kepub"] || Stale(got) {
		t.Errorf("%+v", got.Files["kepub"])
	}
	got := h.book(t, 2)
	if Stale(got) || got.Files["kepub"].SHA256 == wrong.Files["kepub"].SHA256 {
		t.Errorf("%+v", got.Files["kepub"])
	}
	b, err := epub.Open(filepath.Join(h.paths.Root, got.Files["kepub"].Path))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if n := len(b.ListedContents()); n != 2 {
		t.Errorf("%d lines", n)
	}
}

// When a file can't be written, that is not the book's fault: the KEPUB in
// use stays, nothing is recorded, and the next try does it.
func TestStorageFailureKeepsKepub(t *testing.T) {
	data := boatBook("", shortNCX, "")
	for name, change := range map[string]string{
		"upgrade":    "UPDATE books SET updated_at = updated_at",
		"conversion": "UPDATE books SET title = 'Boats, renamed'",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			before := h.addOld(t, 1, "Boats", data, data, beforeContents)
			h.exec(t, change)
			tmp := h.svc.Paths.Tmp
			h.svc.Paths.Tmp = filepath.Join(h.paths.Root, before.Files["epub"].Path) // a file, not a folder
			if err := h.svc.ConvertAll(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			if j := h.runJobs(t, 1)[0]; j.Status != "failed" {
				t.Errorf("the job is %s", j.Status)
			}
			b := h.book(t, 1)
			if b.Files["kepub"] != before.Files["kepub"] || *b.Kepub != *before.Kepub || !Stale(b) {
				t.Errorf("%+v %+v", b.Files["kepub"], b.Kepub)
			}
			file := filepath.Join(h.paths.Root, b.Files["kepub"].Path)
			if d, err := describe(file); err != nil || d.SHA256 != before.Files["kepub"].SHA256 {
				t.Errorf("the KEPUB in use: %+v, %v", d, err)
			}

			h.svc.Paths.Tmp = tmp
			if err := h.svc.ConvertAll(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			h.runJobs(t, 1)
			b = h.book(t, 1)
			if l := h.kepubs(t); Stale(b) || len(l) != 1 || !reflect.DeepEqual(contentsOf(t, l[0]), boatContents) {
				t.Errorf("not made up for: %v", l)
			}
		})
	}
}

// A file that can't be read just now is no broken book: its KEPUB stays,
// nothing is recorded, the other books are done, and the next try does it.
func TestReadFailureKeepsKepub(t *testing.T) {
	data := boatBook("", shortNCX, "")
	const same, renamed = "UPDATE books SET updated_at = updated_at", "UPDATE books SET title = 'Boats, renamed' WHERE id = 1"
	for name, tt := range map[string]struct {
		file, change, converter string
	}{
		"the EPUB, upgrade":     {"epub", same, beforeContents},
		"the EPUB, second list": {"epub", same, secondContents},
		"the EPUB, conversion":  {"epub", renamed, beforeContents},
		"the KEPUB":             {"kepub", same, beforeContents},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			before := h.addOld(t, 1, "Boats", data, data, tt.converter)
			h.addOld(t, 2, "Other", data, data, tt.converter)
			h.exec(t, tt.change)
			name := filepath.Join(h.paths.Root, before.Files[tt.file].Path)
			if err := os.Rename(name, name+".away"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(name, 0o755); err != nil { // opens, but gives an error when read
				t.Fatal(err)
			}
			if err := h.svc.ConvertAll(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			if j := h.runJobs(t, 1)[0]; j.Status != "failed" {
				t.Errorf("the job is %s", j.Status)
			}
			b := h.book(t, 1)
			if b.Files["kepub"] != before.Files["kepub"] || *b.Kepub != *before.Kepub || !Stale(b) {
				t.Errorf("%+v %+v", b.Files["kepub"], b.Kepub)
			}
			if Stale(h.book(t, 2)) {
				t.Error("the other book was not done")
			}

			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(name+".away", name); err != nil {
				t.Fatal(err)
			}
			if err := h.svc.ConvertAll(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			h.runJobs(t, 1)
			b = h.book(t, 1)
			if got := contentsOf(t, filepath.Join(h.paths.Root, b.Files["kepub"].Path)); Stale(b) || !reflect.DeepEqual(got, boatContents) {
				t.Errorf("not made up for: %v", got)
			}
		})
	}
}

// A conversion that gives the same files again leaves the KEPUB in use, or
// the Kobo would download the book for nothing.
func TestSameKepubStays(t *testing.T) {
	h := newHarness(t)
	h.addBook(t, 1, "Boats", boatBook(shortNav, shortNCX, ""))
	if ok, rewritten, err := h.svc.convert(t.Context(), h.book(t, 1)); !ok || !rewritten || err != nil {
		t.Fatal(ok, rewritten, err)
	}
	before := h.book(t, 1).Files["kepub"]
	time.Sleep(2 * time.Second) // the times in a zip count in steps of two
	h.exec(t, "UPDATE kepub_status SET converter = '"+secondContents+"'")
	if ok, rewritten, err := h.svc.convert(t.Context(), h.book(t, 1)); !ok || rewritten || err != nil {
		t.Fatal(ok, rewritten, err)
	}
	b := h.book(t, 1)
	if b.Files["kepub"] != before || Stale(b) {
		t.Errorf("%+v was %+v", b.Files["kepub"], before)
	}
	file := filepath.Join(h.paths.Root, before.Path)
	if l := h.kepubs(t); len(l) != 1 || l[0] != file {
		t.Errorf("files %v", l)
	}

	// A damaged one goes.
	if err := os.Truncate(file, before.Size-1); err != nil {
		t.Fatal(err)
	}
	if ok, rewritten, err := h.svc.convert(t.Context(), h.book(t, 1)); !ok || !rewritten || err != nil {
		t.Error(ok, rewritten, err)
	}
}

// The web page hears of a changed book while the job still runs.
func TestUpgradeTellsAtOnce(t *testing.T) {
	h := newHarness(t)
	data := boatBook("", shortNCX, "")
	for id, title := range []string{"One", "Two", "Three"} {
		h.addOld(t, int64(id+1), title, data, data, beforeContents)
	}
	var told [][]int64
	h.svc.converting = func(_ context.Context, _ *jobs.Run, b *store.BookMeta) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if b.ID == 3 {
			told = append(told, h.library...)
		}
		time.Sleep(1100 * time.Millisecond)
	}
	if err := h.svc.ConvertAll(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	h.runJobs(t, 1)
	if want := [][]int64{{1}, {2}}; !reflect.DeepEqual(told, want) {
		t.Errorf("before the third book: told about %v, want %v", told, want)
	}
}

// Some books name one of their pages where the NCX belongs. That page stays
// as it is; the list goes into a file of its own.
func TestNCXNamesPage(t *testing.T) {
	for name, item := range map[string]string{
		"its id":                 "",
		"another id":             `<item id="toc" href="./start.xhtml" media-type="application/xhtml+xml"/>`,
		"another id, called NCX": `<item id="toc" href="start.xhtml" media-type="application/x-dtbncx+xml"/>`,
	} {
		t.Run(name, func(t *testing.T) { testNCXNamesPage(t, item) })
	}
}

func testNCXNamesPage(t *testing.T, item string) {
	toc := "start"
	if item != "" {
		toc = "toc"
	}
	files := map[string]string{"OEBPS/start.xhtml": `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Keep this introduction.</p></body></html>`}
	manifest, spine := `<item id="start" href="start.xhtml" media-type="application/xhtml+xml"/>`+item, `<itemref idref="start"/>`
	for i := 1; i <= 4; i++ {
		files[fmt.Sprintf("OEBPS/c%d.xhtml", i)] = fmt.Sprintf(`<html xmlns="http://www.w3.org/1999/xhtml"><body><h2>Chapter %d</h2>%s</body></html>`,
			i, strings.Repeat("<p>The boat lay still.</p>", 120))
		manifest += fmt.Sprintf(`<item id="c%d" href="c%[1]d.xhtml" media-type="application/xhtml+xml"/>`, i)
		spine += fmt.Sprintf(`<itemref idref="c%d"/>`, i)
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	plain(t, epubtest.Package(`<package xmlns="http://www.idpf.org/2007/opf" version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/">`+
		`<dc:title>Boats</dc:title></metadata><manifest>`+manifest+`</manifest><spine toc="`+toc+`">`+spine+`</spine></package>`, files), in)
	if change, err := FillContents(in, out, dir); err != nil || change == nil {
		t.Fatal(change, err)
	}
	before, after := entries(t, in), entries(t, out)
	for name := range files {
		if !bytes.Equal(before[name], after[name]) {
			t.Errorf("%s changed:\n%s", name, after[name])
		}
	}
	if got := contentsOf(t, out); len(got) != 4 {
		t.Errorf("contents %v", got)
	}
}

// Some books call their NCX a page. Kepubify made one of it, and the whole
// list was lost; such a KEPUB is made again and has the book's own list.
func TestNCXDeclaredAsPage(t *testing.T) {
	var points strings.Builder
	for i, l := range []string{"Part One", "First", "Second", "Part Two", "Third", "Fourth"} {
		fmt.Fprintf(&points, `<navPoint><navLabel><text>%s</text></navLabel><content src="text/page%%20%d.xhtml"/></navPoint>`, l, i)
	}
	ncx := `<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap>` + points.String() + `</navMap></ncx>`
	right := boatBook("", ncx, "")
	files := map[string]string{}
	zr, err := zip.NewReader(bytes.NewReader(right), int64(len(right)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		data, err := readEntry(zr, f.Name)
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(data)
	}
	files["OEBPS/content.opf"] = strings.NewReplacer("application/x-dtbncx+xml", "application/xhtml+xml", `toc="none"`, `toc="ncx"`).Replace(files["OEBPS/content.opf"])
	data := epubtest.Zip(files)

	h := newHarness(t)
	old := h.addOld(t, 1, "Boats", data, data, beforeContents)
	if got := contentsOf(t, filepath.Join(h.paths.Root, old.Files["kepub"].Path)); len(got) != 0 {
		t.Fatalf("kepubify keeps such a list now: %v", got)
	}
	if err := h.svc.ConvertAll(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	h.runJobs(t, 1)
	want := []string{"0 Part One|0", "0 First|1", "0 Second|2", "0 Part Two|3", "0 Third|4", "0 Fourth|5"}
	if got := contentsOf(t, filepath.Join(h.paths.Root, h.book(t, 1).Files["kepub"].Path)); !reflect.DeepEqual(got, want) {
		t.Errorf("contents %v", got)
	}
}
