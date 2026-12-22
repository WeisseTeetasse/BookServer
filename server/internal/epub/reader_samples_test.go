package epub_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub"
	"bookserver/internal/kepub"
)

// kepubs returns the KEPUBs of a folder of real books: its .kepub.epub
// files as they are, its .epub files converted.
func kepubs(t *testing.T, dir string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*.epub"))
	tmp := t.TempDir()
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, ".kepub.epub") {
			out = append(out, f)
			continue
		}
		dst := filepath.Join(tmp, strings.TrimSuffix(filepath.Base(f), ".epub")+".kepub.epub")
		if _, err := kepub.Convert(context.Background(), f, dst, tmp, kepub.Metadata{Title: "T"}); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
			continue
		}
		out = append(out, dst)
	}
	if len(out) == 0 {
		t.Fatalf("no books in %s", dir)
	}
	return out
}

// fontStarts are the first bytes of the font formats a browser reads.
var fontStarts = []string{"OTTO", "true", "wOFF", "wOF2", "ttcf", "\x00\x01\x00\x00"}

// TestReaderOnSampleBooks opens every book of BOOKSERVER_SAMPLE_EPUBS the way
// the reader does: chapters, contents, every file (compressed ones must
// unpack to the same bytes), and every font the book says it scrambled must
// come out readable. Some books ship fonts nobody can read (scrambled with a
// key that is no longer in the book, or without saying so); those are only
// counted, after checking that nothing in the book opens them.
func TestReaderOnSampleBooks(t *testing.T) {
	dir := os.Getenv("BOOKSERVER_SAMPLE_EPUBS")
	if dir == "" {
		t.Skip("BOOKSERVER_SAMPLE_EPUBS not set")
	}
	books := kepubs(t, dir)
	var chapters, entries, files, fonts, unscrambled, broken, keyLost int
	for _, f := range books {
		name := filepath.Base(f)
		b, err := epub.Open(f)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		list := b.Chapters()
		known := map[string]bool{}
		sum := 0.0
		for _, c := range list {
			known[c.File] = true
			sum += c.Share
			if c.MediaType != "application/xhtml+xml" && c.MediaType != "text/html" {
				t.Errorf("%s: chapter %s is %s", name, c.File, c.MediaType)
			}
		}
		if len(list) == 0 || sum < 0.999 || sum > 1.001 {
			t.Errorf("%s: %d chapters, shares %v", name, len(list), sum)
		}
		chapters += len(list)
		contents := b.Contents()
		targets := 0
		for _, e := range contents {
			if known[e.File] {
				targets++
			}
			if e.Label == "" || e.Depth < 0 || e.Depth > 8 {
				t.Errorf("%s: contents line %+v", name, e)
			}
		}
		if targets == 0 {
			t.Errorf("%s: no contents line leads to a chapter (%d lines)", name, len(contents))
		}
		entries += len(contents)

		names, scrambled := zipNames(t, f)
		for _, path := range names {
			e, ok := b.Entry(path)
			if !ok {
				continue // folders
			}
			rc, err := e.Open()
			if err != nil {
				t.Errorf("%s %s: %v", name, path, err)
				continue
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil || int64(len(data)) != e.Size {
				t.Errorf("%s %s: %d of %d bytes, %v", name, path, len(data), e.Size, err)
				continue
			}
			files++
			if r, size, ok := e.Gzip(); ok {
				packed, err := io.ReadAll(r)
				if err != nil || int64(len(packed)) != size {
					t.Errorf("%s %s: gzip %d of %d bytes, %v", name, path, len(packed), size, err)
					continue
				}
				gz, err := gzip.NewReader(bytes.NewReader(packed))
				if err != nil {
					t.Errorf("%s %s: %v", name, path, err)
					continue
				}
				if got, err := io.ReadAll(gz); err != nil || !bytes.Equal(got, data) {
					t.Errorf("%s %s: unpacks to %d bytes, %v", name, path, len(got), err)
				}
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".otf", ".ttf", ".woff", ".woff2":
				if len(data) < 12 {
					continue
				}
				fonts++
				ok := false
				for _, s := range fontStarts {
					ok = ok || string(data[:4]) == s
				}
				// A table count no font has means the rest is still scrambled.
				if ok && (s4(data) == "OTTO" || s4(data) == "\x00\x01\x00\x00") {
					n := binary.BigEndian.Uint16(data[4:6])
					ok = n > 0 && n < 80
				}
				switch {
				case scrambled[path] && !ok && opensWithSomething(t, f, path):
					t.Errorf("%s: %s was not unscrambled (starts %x)", name, path, data[:8])
				case scrambled[path] && !ok:
					keyLost++
				case scrambled[path]:
					unscrambled++
				case !ok:
					broken++
				}
			}
		}
		b.Close()
	}
	t.Logf("%d books, %d chapters, %d contents lines, %d files, %d fonts: %d unscrambled, %d with a lost key, %d unreadable as shipped",
		len(books), chapters, entries, files, fonts, unscrambled, keyLost, broken)
}

func s4(b []byte) string { return string(b[:4]) }

// TestCacheMemoryOnSampleBooks: reading through 20 books leaves less than
// 15 MB more in use (the plan's limit for the Pi).
func TestCacheMemoryOnSampleBooks(t *testing.T) {
	dir := os.Getenv("BOOKSERVER_SAMPLE_EPUBS")
	if dir == "" {
		t.Skip("BOOKSERVER_SAMPLE_EPUBS not set")
	}
	books := kepubs(t, dir)
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapInuse)
	}
	before := heap()
	c := epub.NewCache(4, time.Hour)
	defer c.Close()
	n := min(20, len(books))
	for _, f := range books[:n] {
		b, release, err := c.Get(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Contents()
		for _, ch := range b.Chapters() {
			e, _ := b.Entry(ch.File)
			if r, _, ok := e.Gzip(); ok {
				io.Copy(io.Discard, r)
			}
		}
		release()
	}
	grown := heap() - before
	if c.Len() > 4 {
		t.Errorf("%d books held", c.Len())
	}
	t.Logf("%d books read, %d held, %.1f MB more in use", n, c.Len(), float64(grown)/(1<<20))
	if grown > 15<<20 {
		t.Errorf("memory grew by %d bytes", grown)
	}
}

var (
	anyUUID    = regexp.MustCompile(`[0-9a-fA-F]{8}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{12}`)
	identifier = regexp.MustCompile(`<(?:\w+:)?identifier[^>]*>([^<]*)<`)
)

// opensWithSomething tries both ways of scrambling with every identifier and
// UUID the book's package and NCX hold.
func opensWithSomething(t *testing.T, book, font string) bool {
	t.Helper()
	zr, err := zip.OpenReader(book)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var head []byte
	var keys [][]byte
	for _, f := range zr.File {
		ext := filepath.Ext(f.Name)
		if f.Name != font && ext != ".opf" && ext != ".ncx" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		if f.Name == font {
			head = data[:4]
			continue
		}
		for _, id := range anyUUID.FindAll(data, -1) {
			if k, err := hex.DecodeString(strings.ReplaceAll(string(id), "-", "")); err == nil {
				keys = append(keys, k)
			}
		}
		for _, m := range identifier.FindAllSubmatch(data, -1) {
			sum := sha1.Sum([]byte(strings.Join(strings.Fields(string(m[1])), "")))
			keys = append(keys, sum[:])
		}
	}
	for _, k := range keys {
		plain := xorStart(head, hex.EncodeToString(k), len(head))
		if slices.Contains(fontStarts, string(plain)) {
			return true
		}
	}
	return false
}

// zipNames lists a book's files, and those its encryption.xml names.
func zipNames(t *testing.T, path string) (names []string, scrambled map[string]bool) {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	scrambled = map[string]bool{}
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Name != "META-INF/encryption.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		for _, m := range cipherURI.FindAllStringSubmatch(string(data), -1) {
			uri, err := url.PathUnescape(m[1])
			if err != nil {
				t.Fatal(err)
			}
			scrambled[uri] = true
		}
	}
	return names, scrambled
}

var cipherURI = regexp.MustCompile(`CipherReference[^>]*URI="([^"]*)"`)
