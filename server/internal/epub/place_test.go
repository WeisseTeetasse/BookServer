package epub

import (
	"archive/zip"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// spanBook writes a KEPUB whose files have the given sizes and span counts.
func spanBook(t *testing.T, sizes, spans []int) *Book {
	t.Helper()
	name := filepath.Join(t.TempDir(), "b.kepub.epub")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(n, s string) {
		w, _ := zw.Create(n)
		w.Write([]byte(s))
	}
	add("META-INF/container.xml", `<container><rootfiles><rootfile full-path="OEBPS/c.opf"/></rootfiles></container>`)
	var man, spine string
	for i, size := range sizes {
		var s strings.Builder
		for n := range spans[i] {
			fmt.Fprintf(&s, `<span class="koboSpan" id="kobo.%d.1">x</span>`, n+1)
		}
		if s.Len() > size {
			t.Fatalf("page %d needs %d bytes", i, s.Len())
		}
		add(fmt.Sprintf("OEBPS/p%d.xhtml", i), s.String()+strings.Repeat(" ", size-s.Len()))
		man += fmt.Sprintf(`<item id="p%d" href="p%d.xhtml"/>`, i, i)
		spine += fmt.Sprintf(`<itemref idref="p%d"/>`, i)
	}
	add("OEBPS/c.opf", `<package><manifest>`+man+`</manifest><spine>`+spine+`</spine></package>`)
	zw.Close()
	f.Close()
	b, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestKoboPlace(t *testing.T) {
	b := spanBook(t, []int{1000, 3000, 1000}, []int{10, 4, 0})
	for _, c := range []struct {
		at   float64
		file string
		span string
		in   float64
	}{
		{-1, "p0", "kobo.1.1", 0},
		{0, "p0", "kobo.1.1", 0},
		{0.1, "p0", "kobo.6.1", 0.5},
		{0.2, "p1", "kobo.1.1", 0},
		{0.5, "p1", "kobo.3.1", 0.5},
		{0.79, "p1", "kobo.4.1", 2950.0 / 3000},
	} {
		p, ok := b.KoboPlace(c.at)
		if !ok || p.File != "OEBPS/"+c.file+".xhtml" || p.Span != c.span || math.Abs(p.InFile-c.in) > 1e-9 {
			t.Errorf("%v: %+v %v, want %s %s %v", c.at, p, ok, c.file, c.span, c.in)
		}
	}
	// In a blank page: the next text, else the end of the text before.
	if p, ok := b.KoboPlace(0.9); !ok || p.File != "OEBPS/p1.xhtml" || p.Span != "kobo.4.1" {
		t.Errorf("a blank last page: %+v %v", p, ok)
	}
	if p, ok := spanBook(t, []int{500, 500, 500}, []int{0, 0, 3}).KoboPlace(0.2); !ok || p != (Place{File: "OEBPS/p2.xhtml", Span: "kobo.1.1"}) {
		t.Errorf("blank pages first: %+v %v", p, ok)
	}
	if p, ok := spanBook(t, []int{500, 500}, []int{0, 0}).KoboPlace(0.2); ok {
		t.Errorf("a book without spans: %+v", p)
	}
	if p, ok := spanBook(t, []int{1000}, []int{10}).KoboPlace(5); !ok || p.Span != "kobo.10.1" || p.InFile != 1 {
		t.Errorf("past the end: %+v %v", p, ok)
	}
	if _, ok := spanBook(t, []int{0}, []int{0}).KoboPlace(0.5); ok {
		t.Error("an empty book has a place")
	}
}
