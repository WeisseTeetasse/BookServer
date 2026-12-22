package epub

// Measure tells how far into a KEPUB the sentences of one page file are,
// counted as KoboPlace does, the other way round.
type Measure struct {
	File         string
	Start, Share float64 // where the file begins in the book and how much of it it is, 0..1
	spans        map[string]int
	n            int
}

// Measure reads a page file's sentences; ok is false when the file is not in
// the reading order or cannot be read.
func (b *Book) Measure(file string) (m Measure, ok bool) {
	var before, total float64
	for _, f := range b.spine {
		size := float64(b.files[f].UncompressedSize64)
		if f == file && !ok {
			before, m.Share, ok = total, size, true
		}
		total += size
	}
	if !ok || total == 0 {
		return Measure{}, false
	}
	data, err := b.read(file, maxPageSize)
	if err != nil {
		return Measure{}, false
	}
	m.File, m.Start, m.Share, m.spans = file, before/total, m.Share/total, map[string]int{}
	for _, s := range koboSpan.FindAllSubmatch(data, -1) {
		if id := string(s[1]); m.spans[id] == 0 { // of twin ids the first one counts
			m.spans[id] = m.n + 1
		}
		m.n++
	}
	return m, true
}

// HasSpans reports whether the file has sentences to name a place by.
func (m Measure) HasSpans() bool { return m.n > 0 }

// At is how far into its file and into the book a sentence is, both 0..1.
func (m Measure) At(span string) (inFile, inBook float64, ok bool) {
	i := m.spans[span]
	if i == 0 {
		return 0, 0, false
	}
	inFile = float64(i-1) / float64(m.n)
	return inFile, m.InBook(inFile), true
}

// InBook is how far into the book a share of the file (0..1) is.
func (m Measure) InBook(inFile float64) float64 {
	return m.Start + min(max(inFile, 0), 1)*m.Share
}

// InFile is how far into the file a fraction of the book (0..1) is.
func (m Measure) InFile(inBook float64) float64 {
	if m.Share == 0 {
		return 0
	}
	return min(max((inBook-m.Start)/m.Share, 0), 1)
}

// FileAt is the page file a fraction (0..1) of the book lies in and how far
// into it, also in a book without sentences to name a place by.
func (b *Book) FileAt(fraction float64) (file string, inFile float64, ok bool) {
	i, in, ok := b.fileAt(fraction)
	if !ok {
		return "", 0, false
	}
	return b.spine[i], in, true
}
