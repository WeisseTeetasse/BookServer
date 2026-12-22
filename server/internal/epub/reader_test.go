package epub_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bookserver/internal/epub"
	"bookserver/internal/epub/epubtest"
)

func openBytes(t *testing.T, data []byte) *epub.Book {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.epub")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := epub.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// readerOPF is a package document with the given manifest items and spine.
func readerOPF(version, manifest, spine string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="` + version + `" unique-identifier="uid">
 <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:identifier id="uid">urn:uuid:6f1d2c3b-4a59-4e8d-9c0b-1a2b3c4d5e6f</dc:identifier>
  <dc:title>T</dc:title>
 </metadata>
 <manifest>` + manifest + `</manifest>
 <spine>` + spine + `</spine>
</package>`
}

func xhtml(body string) string {
	return `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>x</title></head><body>` + body + `</body></html>`
}

func TestChaptersAndMediaTypes(t *testing.T) {
	// Sizes are chosen so the shares are exact: 100, 300 and 600 bytes.
	a, b, c := strings.Repeat("a", 100), strings.Repeat("b", 300), strings.Repeat("c", 600)
	book := openBytes(t, epubtest.Package(readerOPF("3.0",
		`<item id="a" href="a.xhtml" media-type="application/xhtml+xml"/>
		 <item id="b" href="text/b%20two.xml" media-type="application/xhtml+xml"/>
		 <item id="c" href="c.html" media-type="Application/XHTML+XML; charset=utf-8"/>
		 <item id="d" href="d.bin" media-type="not a type"/>`,
		// "a" twice in the spine: listed once.
		`<itemref idref="a"/><itemref idref="b"/><itemref idref="c"/><itemref idref="a"/>`),
		map[string]string{"OEBPS/a.xhtml": a, "OEBPS/text/b two.xml": b, "OEBPS/c.html": c, "OEBPS/d.bin": "x"}))

	want := []epub.Chapter{
		{File: "OEBPS/a.xhtml", MediaType: "application/xhtml+xml", Size: 100, Start: 0, Share: 0.1},
		// The manifest's type counts, not the ending.
		{File: "OEBPS/text/b two.xml", MediaType: "application/xhtml+xml", Size: 300, Start: 0.1, Share: 0.3},
		{File: "OEBPS/c.html", MediaType: "application/xhtml+xml", Size: 600, Start: 0.4, Share: 0.6},
	}
	if got := book.Chapters(); !reflect.DeepEqual(got, want) {
		t.Errorf("chapters:\n got %+v\nwant %+v", got, want)
	}
	for name, mt := range map[string]string{
		"OEBPS/d.bin":            "application/octet-stream", // nonsense declared
		"META-INF/container.xml": "application/xml",          // not in the manifest
	} {
		if got := book.MediaType(name); got != mt {
			t.Errorf("media type of %s = %q, want %q", name, got, mt)
		}
	}
}

func TestContentsFromNav(t *testing.T) {
	nav := xhtml(`
	<nav epub:type="landmarks"><ol><li><a href="one.xhtml">Start of content</a></li></ol></nav>
	<nav epub:type="toc"><h1>Contents</h1><ol>
	  <li><a href="one.xhtml"><span class="n">1</span> The <i>Road</i></a></li>
	  <li><span>Part Two</span>
	    <ol>
	      <li><a href="two.xhtml#s%C3%BC">Süden
	          and   North</a>
	        <ol><li><a href="two.xhtml#deep">Deeper</a></li></ol>
	      </li>
	      <li><a href="missing.xhtml">Gone page</a></li>
	    </ol>
	  </li>
	  <li><a>No target</a></li>
	  <li><a href="#own">In the nav itself</a></li>
	</ol></nav>`)
	book := openBytes(t, epubtest.Package(readerOPF("3.0",
		`<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
		 <item id="a" href="one.xhtml" media-type="application/xhtml+xml"/>
		 <item id="b" href="two.xhtml" media-type="application/xhtml+xml"/>`,
		`<itemref idref="a"/><itemref idref="b"/>`),
		map[string]string{"OEBPS/nav.xhtml": nav, "OEBPS/one.xhtml": xhtml("<p>a</p>"), "OEBPS/two.xhtml": xhtml("<p>b</p>")}))

	want := []epub.ContentsEntry{
		{Label: "1 The Road", File: "OEBPS/one.xhtml", Depth: 0},
		{Label: "Part Two", Depth: 0},
		{Label: "Süden and North", File: "OEBPS/two.xhtml", ID: "sü", Depth: 1}, // the fragment unescaped: the element's id
		{Label: "Deeper", File: "OEBPS/two.xhtml", ID: "deep", Depth: 2},
		{Label: "Gone page", Depth: 1},
		{Label: "No target", Depth: 0},
		{Label: "In the nav itself", File: "OEBPS/nav.xhtml", ID: "own", Depth: 0},
	}
	if got := book.Contents(); !reflect.DeepEqual(got, want) {
		t.Errorf("contents:\n got %+v\nwant %+v", got, want)
	}
}

func TestContentsFromNCX(t *testing.T) {
	ncx := `<?xml version="1.0"?><ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap>
	 <navPoint id="1"><navLabel><text>Book One</text></navLabel><content src="text/one.xhtml"/>
	   <navPoint id="2"><navLabel><text>Chapter 1</text></navLabel><content src="text/one.xhtml#c1"/></navPoint>
	   <navPoint id="3"><navLabel><text>Chapter 2</text></navLabel><content src="text/two.xhtml"/></navPoint>
	 </navPoint>
	 <navPoint id="4"><navLabel><text>Afterword</text></navLabel><content src="text/two.xhtml#end"/></navPoint>
	</navMap><pageList><pageTarget><navLabel><text>1</text></navLabel><content src="text/one.xhtml#p1"/></pageTarget></pageList></ncx>`
	book := openBytes(t, epubtest.Package(readerOPF("2.0",
		`<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
		 <item id="a" href="text/one.xhtml" media-type="application/xhtml+xml"/>
		 <item id="b" href="text/two.xhtml" media-type="application/xhtml+xml"/>`,
		`<itemref idref="a"/><itemref idref="b"/>`),
		map[string]string{"OEBPS/toc.ncx": ncx, "OEBPS/text/one.xhtml": xhtml("<p>a</p>"), "OEBPS/text/two.xhtml": xhtml("<p>b</p>")}))

	want := []epub.ContentsEntry{
		{Label: "Book One", File: "OEBPS/text/one.xhtml", Depth: 0},
		{Label: "Chapter 1", File: "OEBPS/text/one.xhtml", ID: "c1", Depth: 1},
		{Label: "Chapter 2", File: "OEBPS/text/two.xhtml", Depth: 1},
		{Label: "Afterword", File: "OEBPS/text/two.xhtml", ID: "end", Depth: 0},
	}
	if got := book.Contents(); !reflect.DeepEqual(got, want) {
		t.Errorf("contents:\n got %+v\nwant %+v", got, want)
	}
}

func TestContentsWithoutAny(t *testing.T) {
	book := openBytes(t, epubtest.Package(readerOPF("2.0",
		`<item id="c" href="cover.xhtml" media-type="application/xhtml+xml"/>
		 <item id="a" href="a.xhtml" media-type="application/xhtml+xml"/>
		 <item id="b" href="b.xhtml" media-type="application/xhtml+xml"/>`,
		`<itemref idref="c"/><itemref idref="a"/><itemref idref="b"/>`),
		map[string]string{"OEBPS/cover.xhtml": xhtml(`<p><img src="c.png" alt=""/></p>`),
			"OEBPS/a.xhtml": xhtml("<h2>The Door</h2><p>x</p>"), "OEBPS/b.xhtml": xhtml("<p>no heading</p>")}))
	want := []epub.ContentsEntry{
		{Label: "The Door", File: "OEBPS/a.xhtml"},
		{Label: "Chapter 2", File: "OEBPS/b.xhtml"},
	}
	if got := book.Contents(); !reflect.DeepEqual(got, want) {
		t.Errorf("contents:\n got %+v\nwant %+v", got, want)
	}
}

// The flat table of contents (search titles, highlight chapters) reads mixed
// labels in the order written.
func TestTOCLabelOrder(t *testing.T) {
	nav := xhtml(`<nav epub:type="toc"><ol><li><a href="a.xhtml"><span>12</span>. <b>Fire</b> and ash</a></li></ol></nav>`)
	book := openBytes(t, epubtest.Package(readerOPF("3.0",
		`<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
		 <item id="a" href="a.xhtml" media-type="application/xhtml+xml"/>`, `<itemref idref="a"/>`),
		map[string]string{"OEBPS/nav.xhtml": nav, "OEBPS/a.xhtml": xhtml("<p>a</p>")}))
	toc := book.TOC()
	if len(toc) != 1 || toc[0].Label != "12. Fire and ash" {
		t.Errorf("TOC = %+v", toc)
	}
}

// A zip with one stored and one compressed file.
func mixedZip(t *testing.T, stored, packed string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string, method uint16) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(content))
	}
	add("mimetype", "application/epub+zip", zip.Store)
	add("META-INF/container.xml", epubtest.Container("OEBPS/content.opf"), zip.Deflate)
	add("OEBPS/content.opf", readerOPF("3.0",
		`<item id="a" href="a.xhtml" media-type="application/xhtml+xml"/>
		 <item id="s" href="s.png" media-type="image/png"/>
		 <item id="j" href="j.dat" media-type="application/javascript"/>`,
		`<itemref idref="a"/>`), zip.Deflate)
	add("OEBPS/a.xhtml", packed, zip.Deflate)
	add("OEBPS/s.png", stored, zip.Store)
	add("OEBPS/j.dat", "alert(1)", zip.Deflate)
	add("OEBPS/run.JS", "alert(2)", zip.Deflate)
	add("OEBPS/dir/", "", zip.Store)
	zw.Close()
	return buf.Bytes()
}

func TestEntries(t *testing.T) {
	packed := xhtml("<p>" + strings.Repeat("The tide came in. ", 500) + "</p>")
	stored := "\x89PNG\r\n\x1a\n not really a picture"
	book := openBytes(t, mixedZip(t, stored, packed))

	read := func(r io.Reader) string {
		t.Helper()
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	a, ok := book.Entry("OEBPS/a.xhtml")
	if !ok || a.Size != int64(len(packed)) || a.MediaType != "application/xhtml+xml" || a.Script() {
		t.Fatalf("entry a = %+v, %v", a, ok)
	}
	r, size, ok := a.Gzip()
	if !ok {
		t.Fatal("a compressed entry should be handed over as gzip")
	}
	stream := read(r)
	if int64(len(stream)) != size || len(stream) >= len(packed)/4 {
		t.Errorf("gzip stream is %d bytes, announced %d, unpacked %d", len(stream), size, len(packed))
	}
	// The standard library checks the checksum and size in the trailer.
	gz, err := gzip.NewReader(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if got := read(gz); got != packed {
		t.Errorf("gunzipped %d bytes, differ from the chapter", len(got))
	}
	rc, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if read(rc) != packed {
		t.Error("Open gives other bytes")
	}

	s, ok := book.Entry("OEBPS/s.png")
	if !ok {
		t.Fatal("no stored entry")
	}
	if _, _, ok := s.Gzip(); ok {
		t.Error("a stored entry has no gzip form")
	}
	sc, err := s.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	if got := read(sc); got != stored {
		t.Errorf("stored entry = %q", got)
	}

	for _, name := range []string{"OEBPS/j.dat", "OEBPS/run.JS"} {
		if e, ok := book.Entry(name); !ok || !e.Script() {
			t.Errorf("%s should be a script", name)
		}
	}
	for _, name := range []string{
		"", "OEBPS", "OEBPS/dir/", "oebps/a.xhtml", "/OEBPS/a.xhtml", "OEBPS/../OEBPS/a.xhtml",
		"../b.epub", "OEBPS//a.xhtml", "OEBPS/a.xhtml/", "OEBPS\\a.xhtml",
	} {
		if _, ok := book.Entry(name); ok {
			t.Errorf("%q should name no file", name)
		}
	}
}
