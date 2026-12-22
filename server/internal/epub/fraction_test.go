package epub

import (
	"math"
	"testing"
)

// A sentence's place in the book is its number among those of its file, and
// the file's size among the book's: what KoboPlace does, the other way round.
func TestMeasure(t *testing.T) {
	b := spanBook(t, []int{4000, 1000, 5000}, []int{10, 0, 20}) // 40 %, a page without sentences, 50 %
	near := func(label string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s: %v, want %v", label, got, want)
		}
	}
	first, ok := b.Measure(b.spine[0])
	if !ok || !first.HasSpans() {
		t.Fatalf("first file: %+v %v", first, ok)
	}
	near("start of the first file", first.Start, 0)
	near("its share", first.Share, 0.4)
	for i, f := range b.spine {
		m, ok := b.Measure(f)
		if !ok || m.HasSpans() != (i != 1) {
			t.Fatalf("file %d: spans %v, ok %v", i, m.HasSpans(), ok)
		}
	}
	last, _ := b.Measure(b.spine[2])
	near("start of the last file", last.Start, 0.5)
	near("half way through it", last.InBook(0.5), 0.75)
	near("and back", last.InFile(0.75), 0.5)
	near("before it", last.InFile(0.2), 0)
	near("past its end", last.InBook(3), 1)

	// There and back, for every sentence.
	n := 0
	for _, i := range []int{0, 2} {
		m, _ := b.Measure(b.spine[i])
		for id := range m.spans {
			in, book, ok := m.At(id)
			if !ok {
				t.Fatalf("%s is not in its file", id)
			}
			p, ok := b.KoboPlace(book + 1e-9)
			if !ok || p.File != b.spine[i] || p.Span != id || math.Abs(p.InFile-in) > 1e-6 {
				t.Errorf("%s of file %d is at %v, where %+v is", id, i, book, p)
			}
			n++
		}
	}
	if n != 30 {
		t.Errorf("%d sentences, want 30", n)
	}

	if _, _, ok := first.At("kobo.99.9"); ok {
		t.Error("a sentence that is not there has a place")
	}
	if _, ok := b.Measure("OEBPS/none.xhtml"); ok {
		t.Error("a file that is not there was measured")
	}
	if f, in, ok := b.FileAt(0.45); !ok || f != b.spine[1] || math.Abs(in-0.5) > 1e-9 {
		t.Errorf("45 %% is %s at %v, want half way through the second file", f, in)
	}
}
