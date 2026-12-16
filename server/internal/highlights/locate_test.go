package highlights

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func writeZip(t *testing.T, files map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.kepub.epub")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	f.Close()
	return p
}

func TestLocate(t *testing.T) {
	ch := func(n string) string {
		return `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>x</title><style>p{}</style></head><body>` +
			`<p><span class="koboSpan" id="kobo.1.1">` + n + ` first sentence here.</span> ` +
			`<span id="p` + n + `"/>` +
			`<span class="koboSpan" id="kobo.1.2">Second &amp; last.</span></p></body></html>`
	}
	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf": `<package><manifest><item id="a" href="a.xhtml"/><item id="b" href="text/b.xhtml"/>` +
			`<item id="nav" href="nav.xhtml" properties="nav"/></manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"OEBPS/a.xhtml":      ch("A"),
		"OEBPS/text/b.xhtml": ch("B"),
		"OEBPS/nav.xhtml": `<html><body><nav epub:type="page-list"><ol><li><a href="a.xhtml">1</a></li>` +
			`<li><a href="a.xhtml#pA">2</a></li><li><a href="text/b.xhtml#pB">iii</a></li></ol></nav></body></html>`,
	}
	ix, err := indexBook(writeZip(t, files))
	if err != nil {
		t.Fatal(err)
	}
	if len(ix.files) != 2 || len(ix.pages) != 3 {
		t.Fatalf("index: %+v", ix)
	}
	loc := ix.locate("OEBPS/a.xhtml", "kobo.1.2", 0, nil, 0)
	if loc.PageLabel != "2" || loc.PageSource != "print" || loc.Position == nil || *loc.Position <= 0 || *loc.Position >= 0.5 {
		t.Fatalf("a 1.2: %+v", loc)
	}
	loc = ix.locate("b.xhtml", spanID(`span#kobo\.1\.1`), 3, nil, 0)
	if loc.PageLabel != "2" || *loc.Position < 0.5 {
		t.Fatalf("b 1.1: %+v %v", loc, *loc.Position)
	}
	loc = ix.locate("OEBPS/text/b.xhtml", "kobo.1.2", 0, nil, 0)
	if loc.PageLabel != "iii" {
		t.Fatalf("b 1.2: %+v", loc)
	}
	// No page list: an estimate from the page count.
	delete(files, "OEBPS/nav.xhtml")
	ix, _ = indexBook(writeZip(t, files))
	p := 0.0
	loc = ix.locate("OEBPS/text/b.xhtml", "kobo.1.2", 0, &p, 200)
	if loc.PageSource != "estimate" || loc.PageLabel < "150" {
		t.Fatalf("estimate: %+v", loc)
	}
	// Nothing known: no page.
	loc = ix.locate("OEBPS/a.xhtml", "kobo.1.1", 0, nil, 0)
	if loc.PageLabel != "" || loc.Position == nil {
		t.Fatalf("none: %+v", loc)
	}
	var nilIx *bookIndex
	if l := nilIx.locate("x", "y", 0, &p, 100); l.PageLabel != "" {
		t.Fatalf("nil index: %+v", l)
	}
}
