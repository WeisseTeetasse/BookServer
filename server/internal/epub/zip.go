package epub

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"sync"
)

// ReadError is a failure to read a file: the disk is gone, or it may not be
// opened. It says nothing about the book in it, and the next try can succeed.
type ReadError struct{ error }

func (e ReadError) Unwrap() error { return e.error }

// Zip is a zip file that remembers whether reading it failed. The errors of
// what reads from it do not tell that from a broken book.
type Zip struct {
	*zip.Reader
	src  *watchedReader
	file io.Closer
}

// OpenZip opens a zip file. An error is a ReadError, or the file is no zip.
func OpenZip(name string) (*Zip, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, ReadError{err}
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, ReadError{err}
	}
	z, err := newZip(f, st.Size())
	if err != nil {
		f.Close()
		return nil, err
	}
	z.file = f
	return z, nil
}

func newZip(r io.ReaderAt, size int64) (*Zip, error) {
	src := &watchedReader{r: r}
	zr, err := zip.NewReader(src, size)
	if failed := src.failure(); failed != nil {
		return nil, failed
	}
	if err != nil {
		return nil, err
	}
	return &Zip{Reader: zr, src: src}, nil
}

func (z *Zip) Close() error { return z.file.Close() }

// ReadErr is the ReadError met so far, or nil.
func (z *Zip) ReadErr() error { return z.src.failure() }

type watchedReader struct {
	r   io.ReaderAt
	mu  sync.Mutex // kepubify reads several files at once
	err error
}

func (w *watchedReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := w.r.ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) {
		err = ReadError{err}
		w.mu.Lock()
		if w.err == nil {
			w.err = err
		}
		w.mu.Unlock()
	}
	return n, err
}

func (w *watchedReader) failure() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}
