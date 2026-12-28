// Package kepub turns the library's EPUBs into Kobo KEPUBs.
//
// The conversion itself is kepubify (github.com/pgaskin/kepubify), used as a
// pinned Go module so upstream fixes come in with a version bump. This
// package adds what kepubify does not do: it writes the library's metadata
// into the book (PatchOPF), files the result next to the EPUB and keeps it
// current (Service: a background job after every import and whenever the
// book's metadata or EPUB changes).
package kepub

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/pgaskin/kepubify/v4/kepub"

	"bookserver/internal/epub"
)

// ConverterVersion identifies how KEPUBs are made. Every KEPUB records the
// version it was made with; a book whose KEPUB was made with another
// version is converted again. Bump the suffix when this package changes
// what it writes.
//
// bs2 fills in contents lists that lack chapters (contents.go) and is
// otherwise like bs1; bs3 to bs10 do it better. So an older KEPUB is brought up
// to date without converting it again (Service.upgrade).
var ConverterVersion = sameFamily + "10"

// sameFamily is what the versions begin with that differ only in the
// contents list.
var sameFamily = kepubifyVersion() + "+bs"

func kepubifyVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, m := range bi.Deps {
			if m.Path == "github.com/pgaskin/kepubify/v4" {
				return "kepubify " + m.Version
			}
		}
	}
	return "kepubify"
}

// Result describes a written KEPUB.
type Result struct {
	Size   int64
	SHA256 string

	Contents    *ContentsChange // nil = the book's own list was kept
	ContentsErr error           // why the list could not be looked at or written
}

// Convert reads the EPUB src, converts it with md as its metadata and
// writes the KEPUB to dst (atomically: a temporary file in tmpDir, then a
// rename). An error is a StorageError or epub.ReadError, or it is about the
// book.
func Convert(ctx context.Context, src, dst, tmpDir string, md Metadata) (Result, error) {
	zr, err := epub.OpenZip(src)
	if err != nil {
		return Result{}, fmt.Errorf("not a readable EPUB: %w", err)
	}
	defer zr.Close()

	root := fs.FS(zr.Reader)
	if opfPath, err := findOPF(zr.Reader); err == nil {
		if orig, err := fs.ReadFile(zr.Reader, opfPath); err == nil {
			data := withNCXType(orig)
			// A package document we can't edit still converts; the
			// Kobo gets its metadata from the sync API anyway.
			if patched, err := PatchOPF(data, md); err == nil {
				data = patched
			}
			root = overlayFS{base: zr.Reader, name: opfPath, data: data}
		}
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return Result{}, StorageError{err}
	}
	tmp, err := os.CreateTemp(tmpDir, "kepub-*.epub")
	if err != nil {
		return Result{}, StorageError{err}
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	conv := kepub.NewConverter() // kepubify defaults, like the kepubify command
	w := &storageWriter{w: tmp}
	if err := conv.Convert(ctx, w, root); w.err != nil {
		return Result{}, StorageError{w.err}
	} else if failed := zr.ReadErr(); failed != nil {
		return Result{}, failed
	} else if err != nil {
		return Result{}, fmt.Errorf("kepubify: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return Result{}, StorageError{err}
	}
	if err := tmp.Close(); err != nil {
		return Result{}, StorageError{err}
	}
	// A book whose list can't be filled in is still a book: it keeps its own.
	change, contentsErr := FillContents(tmp.Name(), dst, tmpDir)
	if passing(contentsErr) {
		return Result{}, contentsErr
	}
	if change == nil {
		if err := os.Rename(tmp.Name(), dst); err != nil {
			return Result{}, StorageError{err}
		}
	}
	res, err := describe(dst)
	if err != nil {
		os.Remove(dst)
		return Result{}, StorageError{err}
	}
	res.Contents, res.ContentsErr = change, contentsErr
	return res, nil
}

// passing reports whether an error is about the disk and not the book, so
// that the next try can succeed.
func passing(err error) bool {
	return errors.As(err, &StorageError{}) || errors.As(err, &epub.ReadError{})
}

// storageWriter remembers that a write failed: kepubify's error does not
// tell that from a bad book.
type storageWriter struct {
	w   io.Writer
	err error
}

func (s *storageWriter) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	if err != nil && s.err == nil {
		s.err = err
	}
	return n, err
}

// describe measures a written KEPUB.
func describe(name string) (Result, error) {
	f, err := os.Open(name)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return Result{}, err
	}
	return Result{Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

// Check reports whether the EPUB src can be made into a KEPUB, by running
// the conversion without keeping its output. The import uses it to refuse
// a book that could never reach a Kobo.
func Check(ctx context.Context, src string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("not a readable EPUB: %w", err)
	}
	defer zr.Close()
	if err := kepub.NewConverter().Convert(ctx, io.Discard, &zr.Reader); err != nil {
		return err
	}
	return nil
}

// findOPF reads META-INF/container.xml for the package document's path.
func findOPF(fsys fs.FS) (string, error) {
	data, err := fs.ReadFile(fsys, "META-INF/container.xml")
	if err != nil {
		return "", err
	}
	var c struct {
		Rootfiles []struct {
			FullPath  string `xml:"full-path,attr"`
			MediaType string `xml:"media-type,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(data, &c); err != nil {
		return "", err
	}
	for _, rf := range c.Rootfiles {
		if rf.MediaType == "" || rf.MediaType == "application/oebps-package+xml" {
			return path.Clean(rf.FullPath), nil
		}
	}
	return "", fs.ErrNotExist
}

// overlayFS is base with one file's content replaced.
type overlayFS struct {
	base fs.FS
	name string
	data []byte
}

func (o overlayFS) Open(name string) (fs.File, error) {
	f, err := o.base.Open(name)
	if err != nil || name != o.name {
		return f, err
	}
	st, err := f.Stat()
	f.Close()
	if err != nil {
		return nil, err
	}
	return &memFile{Reader: bytes.NewReader(o.data), info: sizedInfo{st, int64(len(o.data))}}, nil
}

type memFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (m *memFile) Stat() (fs.FileInfo, error) { return m.info, nil }
func (m *memFile) Close() error               { return nil }

type sizedInfo struct {
	fs.FileInfo
	size int64
}

func (s sizedInfo) Size() int64        { return s.size }
func (s sizedInfo) ModTime() time.Time { return s.FileInfo.ModTime() }
