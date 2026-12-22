package epub

import "regexp"

// Place is a spot in a KEPUB the way a Kobo names it.
type Place struct {
	File   string  // page file, zip path
	Span   string  // id of the text span there, "kobo.12.3"
	InFile float64 // 0..1 through that file
}

// The ids kepubify (and Kobo) give every sentence.
var koboSpan = regexp.MustCompile(`\bid\s*=\s*["'](kobo\.\d+\.\d+)["']`)

// KoboPlace finds the spot a fraction (0..1) through a KEPUB, counted like a
// Kobo does (checked against a Libra 2's database, 2026-12-19): a file's
// share of the book is its uncompressed size, the place in a file is the
// span's number among its spans. Files without spans (blank pages) have no
// places: then it is the start of the next file that has some, or the end of
// the last one before. ok is false when the book has no spans.
func (b *Book) KoboPlace(fraction float64) (p Place, ok bool) {
	file, in, ok := b.fileAt(fraction)
	if !ok {
		return Place{}, false
	}
	if p, ok := b.placeIn(file, in); ok {
		return p, true
	}
	for i := file + 1; i < len(b.spine); i++ {
		if p, ok := b.placeIn(i, 0); ok {
			return p, true
		}
	}
	for i := file - 1; i >= 0; i-- {
		if p, ok := b.placeIn(i, 1); ok {
			return p, true
		}
	}
	return Place{}, false
}

// fileAt is the file of the reading order a fraction of the book lies in, and
// how far into it.
func (b *Book) fileAt(fraction float64) (file int, in float64, ok bool) {
	size := func(i int) float64 { return float64(b.files[b.spine[i]].UncompressedSize64) }
	var total float64
	for i := range b.spine {
		total += size(i)
	}
	if total == 0 {
		return 0, 0, false
	}
	at := min(max(fraction, 0), 1) * total
	for file < len(b.spine)-1 && at >= size(file) {
		at -= size(file)
		file++
	}
	if size(file) > 0 {
		in = min(at/size(file), 1)
	}
	return file, in, true
}

// placeIn is the place a fraction through one file of the reading order.
func (b *Book) placeIn(i int, in float64) (Place, bool) {
	data, err := b.read(b.spine[i], maxPageSize)
	if err != nil {
		return Place{}, false
	}
	spans := koboSpan.FindAllSubmatch(data, -1)
	if len(spans) == 0 {
		return Place{}, false
	}
	n := min(int(in*float64(len(spans))), len(spans)-1)
	return Place{File: b.spine[i], Span: string(spans[n][1]), InFile: in}, true
}
