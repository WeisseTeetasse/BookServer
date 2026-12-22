package epub

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"path"
	"strings"
)

// Handing out the files inside a book, as a web reader loads them: straight
// out of the zip, still compressed when the other side can unpack it, so
// that the server neither unpacks nor holds them.

// Entry is one file of the book.
type Entry struct {
	Name      string
	MediaType string
	Size      int64 // unpacked

	f *zip.File
	s scramble
}

// Entry finds a file by its exact path in the zip's own list; nothing else
// (no "..", no other spelling) names a file.
func (b *Book) Entry(name string) (Entry, bool) {
	f := b.files[name]
	if f == nil || strings.HasSuffix(name, "/") {
		return Entry{}, false
	}
	return Entry{Name: name, MediaType: b.MediaType(name), Size: int64(f.UncompressedSize64), f: f, s: b.scrambled[name]}, true
}

// Script reports whether the file is a program; a reader never loads one.
func (e Entry) Script() bool {
	mt := strings.ToLower(e.MediaType)
	if strings.Contains(mt, "javascript") || strings.Contains(mt, "ecmascript") {
		return true
	}
	switch strings.ToLower(path.Ext(e.Name)) {
	case ".js", ".mjs", ".cjs":
		return true
	}
	return false
}

// Open reads the file unpacked, and unscrambled if it is a scrambled font.
func (e Entry) Open() (io.ReadCloser, error) {
	rc, err := e.f.Open()
	if err != nil || e.s.key == nil {
		return rc, err
	}
	return struct {
		io.Reader
		io.Closer
	}{&unscrambler{r: rc, s: e.s}, rc}, nil
}

// gzipHeader: deflate, no name, no time, unknown system.
var gzipHeader = []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 0xff}

// Gzip is the file as a gzip stream made from the bytes as the zip holds
// them, and that stream's length: a header, the deflate data, and the
// checksum and size the zip already has. ok is false when the file has to
// be unpacked instead (stored as it is, packed another way, or scrambled).
func (e Entry) Gzip() (r io.Reader, size int64, ok bool) {
	if e.f.Method != zip.Deflate || e.s.key != nil || e.f.Flags&1 != 0 {
		return nil, 0, false
	}
	raw, err := e.f.OpenRaw()
	if err != nil {
		return nil, 0, false
	}
	var tail [8]byte
	binary.LittleEndian.PutUint32(tail[:4], e.f.CRC32)
	binary.LittleEndian.PutUint32(tail[4:], uint32(e.f.UncompressedSize64))
	size = int64(len(gzipHeader)) + int64(e.f.CompressedSize64) + int64(len(tail))
	return io.MultiReader(bytes.NewReader(gzipHeader), raw, bytes.NewReader(tail[:])), size, true
}
