package epub

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// failingReader gives an error from some place on.
type failingReader struct {
	data []byte
	from *int64
}

func (f failingReader) ReadAt(p []byte, off int64) (int, error) {
	if off+int64(len(p)) > *f.from {
		return 0, os.ErrPermission
	}
	return bytes.NewReader(f.data).ReadAt(p, off)
}

func TestZipReadErrors(t *testing.T) {
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	w, err := zw.Create("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "boat"); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	from := int64(data.Len()) + 1<<20
	z, err := newZip(failingReader{data.Bytes(), &from}, int64(data.Len()))
	if err != nil || z.ReadErr() != nil {
		t.Fatal(err)
	}
	from = 0
	if _, err := z.Open("a.txt"); err == nil {
		t.Error("read from a broken disk")
	}
	if !errors.As(z.ReadErr(), &ReadError{}) || !errors.Is(z.ReadErr(), os.ErrPermission) {
		t.Errorf("remembered %v", z.ReadErr())
	}
	if _, err := newZip(failingReader{data.Bytes(), &from}, int64(data.Len())); !errors.As(err, &ReadError{}) {
		t.Errorf("opened with %v", err)
	}

	dir := t.TempDir()
	text := filepath.Join(dir, "text")
	if err := os.WriteFile(text, []byte("no zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{text: false, dir: true, filepath.Join(dir, "missing"): true} {
		_, err := Open(name)
		if !errors.Is(err, ErrNotEPUB) || errors.As(err, &ReadError{}) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
}
