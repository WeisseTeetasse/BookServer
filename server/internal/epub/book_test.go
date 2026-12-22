package epub_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"bookserver/internal/epub"
	"bookserver/internal/epub/epubtest"
)

// opfWith builds a package document from metadata, manifest, spine and guide parts.
func opfWith(version, metadata, manifest, spine, guide string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="` + version + `">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf"><dc:title>T</dc:title>` + metadata + `</metadata>
  <manifest>` + manifest + `</manifest>
  ` + spine + guide + `
</package>`
}

func page(body string) string {
	return `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml" xmlns:xlink="http://www.w3.org/1999/xlink"><head><title>Head title</title></head><body>` + body + `</body></html>`
}

// Cover detection in its documented variants, in order: EPUB 3
// cover-image, EPUB 2 <meta name="cover"> (id or href), the guide's cover
// reference (an image or a page showing one), an image named "cover", a
// page named "cover" showing an image. Declared covers missing from the
// zip and SVG images are not covers.
func TestCoverVariants(t *testing.T) {
	cases := []struct {
		name, meta, manifest, guide string
		files                       map[string]string
		want                        string // content of the cover file, "" = none
	}{
		{name: "meta names an href",
			meta:     `<meta name="cover" content="images/c.jpg"/>`,
			manifest: `<item id="img" href="images/c.jpg" media-type="image/jpeg"/>`,
			files:    map[string]string{"OEBPS/images/c.jpg": "IMG-C"}, want: "IMG-C"},
		{name: "guide page with img",
			manifest: `<item id="p1" href="text/titlepage.xhtml" media-type="application/xhtml+xml"/><item id="i1" href="images/front.png" media-type="image/png"/>`,
			guide:    `<guide><reference type="cover" href="text/titlepage.xhtml" title="Cover"/></guide>`,
			files:    map[string]string{"OEBPS/text/titlepage.xhtml": page(`<div><img src="../images/front.png" alt=""/></div>`), "OEBPS/images/front.png": "IMG-FRONT"},
			want:     "IMG-FRONT"},
		{name: "guide page with svg image",
			manifest: `<item id="p1" href="text/titlepage.xhtml" media-type="application/xhtml+xml"/>`,
			guide:    `<guide><reference type="Cover" href="text/titlepage.xhtml"/></guide>`,
			files: map[string]string{"OEBPS/text/titlepage.xhtml": page(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 600 800"><image width="600" height="800" xlink:href="../images/art.jpg"/></svg>`),
				"OEBPS/images/art.jpg": "IMG-ART"},
			want: "IMG-ART"},
		{name: "guide straight to an image",
			guide: `<guide><reference type="cover" href="images/art.jpg"/></guide>`,
			files: map[string]string{"OEBPS/images/art.jpg": "IMG-ART"}, want: "IMG-ART"},
		{name: "image named cover",
			manifest: `<item id="m" href="images/map.jpg" media-type="image/jpeg"/><item id="x1" href="images/Cover.jpeg" media-type="image/jpeg"/>`,
			files:    map[string]string{"OEBPS/images/map.jpg": "IMG-MAP", "OEBPS/images/Cover.jpeg": "IMG-COVER"}, want: "IMG-COVER"},
		{name: "page named cover",
			manifest: `<item id="p" href="text/cover.xhtml" media-type="application/xhtml+xml"/><item id="s" href="images/scan.jpg" media-type="image/jpeg"/>`,
			files:    map[string]string{"OEBPS/text/cover.xhtml": page(`<img src="../images/scan.jpg"/>`), "OEBPS/images/scan.jpg": "IMG-SCAN"},
			want:     "IMG-SCAN"},
		{name: "declared cover missing falls through",
			meta:     `<meta name="cover" content="img2"/>`,
			manifest: `<item id="img1" href="images/missing.jpg" media-type="image/jpeg" properties="cover-image"/><item id="img2" href="images/real.jpg" media-type="image/jpeg"/>`,
			files:    map[string]string{"OEBPS/images/real.jpg": "IMG-REAL"}, want: "IMG-REAL"},
		{name: "svg is not a cover",
			manifest: `<item id="cover" href="images/cover.svg" media-type="image/svg+xml" properties="cover-image"/>`,
			files:    map[string]string{"OEBPS/images/cover.svg": "<svg/>"}, want: ""},
		{name: "percent-encoded href",
			manifest: `<item id="c" href="images/front%20page.jpg" media-type="image/jpeg" properties="cover-image"/>`,
			files:    map[string]string{"OEBPS/images/front page.jpg": "IMG-SPACE"}, want: "IMG-SPACE"},
		{name: "wrong media type, image extension",
			manifest: `<item id="c" href="images/a.jpg" media-type="application/octet-stream" properties="cover-image"/>`,
			files:    map[string]string{"OEBPS/images/a.jpg": "IMG-A"}, want: "IMG-A"},
		{name: "page pointing at a missing image",
			guide: `<guide><reference type="cover" href="text/c.xhtml"/></guide>`,
			files: map[string]string{"OEBPS/text/c.xhtml": page(`<img src="../images/gone.jpg"/>`)}, want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := openOPF(t, opfWith("3.0", c.meta, c.manifest, "", c.guide), c.files)
			if b.HasCover() != (c.want != "") {
				t.Fatalf("HasCover = %v", b.HasCover())
			}
			data, _, err := b.Cover()
			if c.want == "" {
				if err == nil {
					t.Fatalf("Cover() without a cover: no error")
				}
				return
			}
			if err != nil || string(data) != c.want {
				t.Fatalf("cover %q, %v; want %q", data, err, c.want)
			}
		})
	}
}

// Cover returns the media type as declared in the manifest.
func TestCoverMediaType(t *testing.T) {
	b := openOPF(t, opfWith("3.0", "", `<item id="c" href="c.png" media-type="image/png" properties="cover-image"/>`, "", ""),
		map[string]string{"OEBPS/c.png": "PNG"})
	if _, mt, err := b.Cover(); err != nil || mt != "image/png" {
		t.Fatalf("media type %q, %v", mt, err)
	}
}

// The reading order follows the spine (missing files skipped), page titles
// come from the EPUB 3 table of contents (the toc nav, not landmarks; first
// label per file; fragments ignored), else the page's first heading; pages
// without text are left out of Pages; head, title and scripts are not text.
func TestSpineNavAndPages(t *testing.T) {
	manifest := `<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
		<item id="c0" href="text/cover.xhtml" media-type="application/xhtml+xml"/>
		<item id="c1" href="text/ch1.xhtml" media-type="application/xhtml+xml"/>
		<item id="c2" href="text/ch2.xhtml" media-type="application/xhtml+xml"/>
		<item id="c3" href="text/ch3.xhtml" media-type="application/xhtml+xml"/>
		<item id="gone" href="text/gone.xhtml" media-type="application/xhtml+xml"/>`
	spine := `<spine><itemref idref="c0"/><itemref idref="c2"/><itemref idref="c1"/><itemref idref="gone"/><itemref idref="c3"/></spine>`
	nav := page(`<nav epub:type="landmarks" xmlns:epub="http://www.idpf.org/2007/ops"><ol><li><a href="text/ch2.xhtml">Landmark label</a></li></ol></nav>
		<nav epub:type="toc" xmlns:epub="http://www.idpf.org/2007/ops"><ol>
		<li><a href="text/ch2.xhtml#start">Chapter
		  Two</a></li>
		<li><a href="text/ch1.xhtml">Chapter One</a></li>
		<li><a href="text/ch1.xhtml#s2">A later section</a></li></ol></nav>`)
	b := openOPF(t, opfWith("3.0", "", manifest, spine, ""), map[string]string{
		"OEBPS/nav.xhtml":        nav,
		"OEBPS/text/cover.xhtml": page(`<img src="../c.jpg"/>`),
		"OEBPS/text/ch1.xhtml":   page(`<style>p{color:red}</style><h2>Heading one</h2><p>First &amp; best.</p><p>Second line.</p>`),
		"OEBPS/text/ch2.xhtml":   page(`<p>Words of two.</p>`),
		"OEBPS/text/ch3.xhtml":   page(`<h1>Third   heading</h1><p>Text three.</p><script>var hidden = 1;</script>`),
	})
	wantSpine := []string{"OEBPS/text/cover.xhtml", "OEBPS/text/ch2.xhtml", "OEBPS/text/ch1.xhtml", "OEBPS/text/ch3.xhtml"}
	if !reflect.DeepEqual(b.Spine(), wantSpine) {
		t.Fatalf("spine %q", b.Spine())
	}
	want := []epub.Page{
		{Index: 1, Href: "OEBPS/text/ch2.xhtml", Title: "Chapter Two", Text: "Words of two."},
		{Index: 2, Href: "OEBPS/text/ch1.xhtml", Title: "Chapter One", Text: "Heading one\nFirst & best.\nSecond line."},
		{Index: 3, Href: "OEBPS/text/ch3.xhtml", Title: "Third heading", Text: "Third heading\nText three."},
	}
	if got := b.Pages(); !reflect.DeepEqual(got, want) {
		t.Fatalf("pages:\n got %+v\nwant %+v", got, want)
	}
	if pg, err := b.Page(0); err != nil || pg.Text != "" || pg.Index != 0 {
		t.Fatalf("cover page: %+v %v", pg, err)
	}
	// The whole table of contents keeps its order and where in a file an entry starts.
	toc := []epub.TOCEntry{
		{File: "OEBPS/text/ch2.xhtml", ID: "start", Label: "Chapter Two"},
		{File: "OEBPS/text/ch1.xhtml", Label: "Chapter One"},
		{File: "OEBPS/text/ch1.xhtml", ID: "s2", Label: "A later section"},
	}
	if got := b.TOC(); !reflect.DeepEqual(got, toc) {
		t.Fatalf("table of contents:\n got %+v\nwant %+v", got, toc)
	}
}

// A page list is no table of contents; a nav that does not say what it is is.
func TestNavWithoutTOCType(t *testing.T) {
	manifest := `<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
		<item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>`
	pageList := `<nav epub:type="page-list" xmlns:epub="http://www.idpf.org/2007/ops"><ol><li><a href="ch1.xhtml">17</a></li></ol></nav>`
	for name, c := range map[string]struct {
		nav  string
		want int
	}{
		"page list only": {pageList, 0},
		"untyped":        {pageList + `<nav><ol><li><a href="ch1.xhtml">One</a></li></ol></nav>`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := openOPF(t, opfWith("3.0", "", manifest, `<spine><itemref idref="c1"/></spine>`, ""), map[string]string{
				"OEBPS/nav.xhtml": page(c.nav), "OEBPS/ch1.xhtml": page(`<p>Text.</p>`)})
			if got := b.TOC(); len(got) != c.want || c.want == 1 && got[0].Label != "One" {
				t.Fatalf("table of contents: %+v", got)
			}
		})
	}
}

// EPUB 2: page titles from the NCX, found by its media type or by the
// spine's toc attribute.
func TestNCXTitles(t *testing.T) {
	ncx := `<?xml version="1.0"?><ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><navMap>
		<navPoint id="n1" playOrder="1"><navLabel><text>Prologue</text></navLabel><content src="text/p.xhtml"/></navPoint>
		<navPoint id="n2" playOrder="2"><navLabel><text>The  End</text></navLabel><content src="text/e.xhtml#x"/></navPoint>
		</navMap></ncx>`
	files := map[string]string{
		"OEBPS/toc.ncx":      ncx,
		"OEBPS/text/p.xhtml": page(`<h1>Heading P</h1><p>Start.</p>`),
		"OEBPS/text/e.xhtml": page(`<p>Finish.</p>`),
	}
	for name, ncxItem := range map[string]string{
		"media type": `<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>`,
		"spine toc":  `<item id="toc" href="toc.ncx" media-type="text/xml"/>`,
	} {
		t.Run(name, func(t *testing.T) {
			manifest := ncxItem + `<item id="p" href="text/p.xhtml" media-type="application/xhtml+xml"/><item id="e" href="text/e.xhtml" media-type="application/xhtml+xml"/>`
			b := openOPF(t, opfWith("2.0", "", manifest, `<spine toc="toc"><itemref idref="p"/><itemref idref="e"/></spine>`, ""), files)
			pages := b.Pages()
			if len(pages) != 2 || pages[0].Title != "Prologue" || pages[1].Title != "The End" {
				t.Fatalf("pages %+v", pages)
			}
		})
	}
}

// Without a usable spine every (X)HTML file is read, in name order.
func TestNoSpine(t *testing.T) {
	b := openOPF(t, opfWith("2.0", "", "", "", ""), map[string]string{
		"OEBPS/b.xhtml":   page("<p>B</p>"),
		"OEBPS/a.html":    page("<p>A</p>"),
		"OEBPS/c.htm":     page("<p>C</p>"),
		"OEBPS/style.css": "p{}",
	})
	want := []string{"OEBPS/a.html", "OEBPS/b.xhtml", "OEBPS/c.htm"}
	if !reflect.DeepEqual(b.Spine(), want) {
		t.Fatalf("spine %q", b.Spine())
	}
	if pages := b.Pages(); len(pages) != 3 || pages[0].Text != "A" {
		t.Fatalf("pages %+v", pages)
	}
}

// HTMLText: plain text one line per block, entities decoded, head, title,
// script and style dropped, the first h1-h3 as title, broken markup kept.
func TestHTMLText(t *testing.T) {
	cases := []struct {
		in, title, text string
	}{
		{`<p>Hello <em>world</em>!</p>`, "", "Hello world!"},
		{`<html><head><title>T</title><script>x()</script></head><body><h3>Chapter  3</h3><p>One</p><br/><p>Two</p></body></html>`, "Chapter 3", "Chapter 3\nOne\nTwo"},
		{`<div>a<br>b</div>`, "", "a\nb"},
		{`<p>&lt;tag&gt; &amp; &#8220;quote&#8221;</p>`, "", "<tag> & “quote”"},
		{`<p>Unclosed <b>bold`, "", "Unclosed bold"},
		{`<h4>Small</h4><h2>Big <i>one</i></h2><h1>Later</h1>`, "Big one", "Small\nBig one\nLater"},
		{`<ul><li>One</li><li>Two</li></ul>`, "", "One\nTwo"},
		{`<style>p { color: red }</style><p>Shown</p>`, "", "Shown"},
		{"<p>Line\n   one</p>", "", "Line one"},
		{`<table><tr><td>a</td><td>b</td></tr></table>`, "", "a\nb"},
		{``, "", ""},
	}
	for _, c := range cases {
		title, text := epub.HTMLText([]byte(c.in))
		if title != c.title || text != c.text {
			t.Errorf("HTMLText(%q) = %q, %q; want %q, %q", c.in, title, text, c.title, c.text)
		}
	}
}

// Broken files give errors that are ErrNotEPUB, never a panic: not a zip,
// no container.xml, a broken or empty container, no package document,
// a package document that is not XML or has no <package>, oversized entries.
func TestBrokenFiles(t *testing.T) {
	good := opfWith("2.0", "", "", "", "")
	container := epubtest.Container("OEBPS/content.opf")
	cases := []struct {
		name string
		data []byte
	}{
		{"not a zip", []byte("hello, not a zip")},
		{"empty zip", epubtest.Zip(map[string]string{})},
		{"no container", epubtest.Zip(map[string]string{"mimetype": "application/epub+zip", "OEBPS/content.opf": good})},
		{"broken container", epubtest.Zip(map[string]string{"META-INF/container.xml": "<<<", "OEBPS/content.opf": good})},
		{"container without rootfile", epubtest.Zip(map[string]string{"META-INF/container.xml": `<container><rootfiles/></container>`, "OEBPS/content.opf": good})},
		{"container names only a PDF", epubtest.Zip(map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="book.pdf" media-type="application/pdf"/></rootfiles></container>`, "book.pdf": "%PDF"})},
		{"package document missing", epubtest.Zip(map[string]string{"META-INF/container.xml": container})},
		{"package document not XML", epubtest.Package("this is not xml at all", nil)},
		{"package document empty", epubtest.Package("", nil)},
		{"root is not package", epubtest.Package(`<html><body><p>x</p></body></html>`, nil)},
		{"oversized package document", epubtest.Package(`<package version="2.0"><metadata/>`+strings.Repeat(" ", 9<<20)+`</package>`, nil)},
		{"oversized container", epubtest.Zip(map[string]string{"META-INF/container.xml": container + strings.Repeat(" ", 9<<20), "OEBPS/content.opf": good})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := epub.Open(write(t, c.data))
			if err == nil {
				b.Close()
				t.Fatal("expected an error")
			}
			if !errors.Is(err, epub.ErrNotEPUB) {
				t.Fatalf("error %v is not ErrNotEPUB", err)
			}
		})
	}
}

// Lenient reading: namespace prefixes, upper-case names, HTML entities, a
// legacy encoding, a package document cut off after its metadata, and a
// container.xml whose name differs in case.
func TestLenientPackage(t *testing.T) {
	cases := []struct {
		name  string
		data  []byte
		title string
	}{
		{"prefixed package", epubtest.Package(`<opf:package xmlns:opf="http://www.idpf.org/2007/opf" version="2.0"><opf:metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Prefixed</dc:title></opf:metadata></opf:package>`, nil), "Prefixed"},
		{"upper case", epubtest.Package(`<package version="2.0"><metadata><DC:TITLE>Shouting</DC:TITLE></metadata></package>`, nil), "Shouting"},
		{"html entities", epubtest.Package(pkg("2.0", `<dc:title>Caf&eacute; &amp; Soci&eacute;t&eacute;</dc:title>`), nil), "Café & Société"},
		{"latin-1", epubtest.Package("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><package version=\"2.0\"><metadata><dc:title>Bront\xeb</dc:title></metadata></package>", nil), "Brontë"},
		{"cut off", epubtest.Package(`<package version="2.0"><metadata><dc:title>Cut</dc:title></metadata><manifest><item id="a" hr`, nil), "Cut"},
		{"container name case", epubtest.Zip(map[string]string{"meta-inf/Container.XML": epubtest.Container("content.opf"), "content.opf": pkg("2.0", `<dc:title>Case</dc:title>`)}), "Case"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := epub.Open(write(t, c.data))
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			if b.Metadata.Title != c.title {
				t.Fatalf("title %q, want %q", b.Metadata.Title, c.title)
			}
		})
	}
}

// Truncating a real package document anywhere never makes Open panic.
func TestTruncatedPackageNeverPanics(t *testing.T) {
	full := opfWith("3.0", `<dc:creator id="c">A</dc:creator><meta refines="#c" property="role">aut</meta>
		<meta property="belongs-to-collection" id="s">S</meta><dc:identifier>9780306406157</dc:identifier>`,
		`<item id="c" href="c.jpg" media-type="image/jpeg" properties="cover-image"/><item id="t" href="t.xhtml" media-type="application/xhtml+xml"/>`,
		`<spine><itemref idref="t"/></spine>`, `<guide><reference type="cover" href="t.xhtml"/></guide>`)
	files := map[string]string{"OEBPS/c.jpg": "JPG", "OEBPS/t.xhtml": page(`<p>x</p>`)}
	for n := 0; n <= len(full); n += 7 {
		b, err := epub.Open(write(t, epubtest.Package(full[:n], files)))
		if err == nil {
			b.Pages()
			b.Close()
		}
	}
}

// IsZip recognises the start of a ZIP archive.
func TestIsZip(t *testing.T) {
	if !epub.IsZip(epubtest.Make(epubtest.Book{Title: "x"})[:8]) {
		t.Error("an EPUB is a zip")
	}
	for _, head := range []string{"", "PK", "%PDF-1.7", "PK\x05\x06"} {
		if epub.IsZip([]byte(head)) {
			t.Errorf("IsZip(%q) = true", head)
		}
	}
}
