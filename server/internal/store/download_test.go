package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenReplacedKepub(t *testing.T) {
	s, _ := metaStore(t)
	root := t.TempDir()
	const old = "books/u1/Full.kepub.epub"
	const current = "Full (2).kepub.epub"
	if err := os.WriteFile(filepath.Join(root, current), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.Exec("UPDATE book_files SET path=? WHERE book_id=1 AND format='kepub'", current); err != nil {
		t.Fatal(err)
	}
	f, err := s.OpenDownload(t.Context(), root, 1, "kepub", old)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Name() != filepath.Join(root, current) {
		t.Fatalf("opened %s", f.Name())
	}
	if _, err := s.OpenDownload(t.Context(), root, 1, "epub", old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("EPUB fallback: %v", err)
	}
}
