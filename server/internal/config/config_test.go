package config

import (
	"os"
	"path/filepath"
	"testing"
)

// NewPaths follows the "Data folder" table of docs/architecture.md exactly.
func TestNewPathsLayout(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	p := NewPaths(root)
	for _, c := range []struct{ name, got, want string }{
		{"Root", p.Root, root},
		{"DB", p.DB, filepath.Join(root, "bookserver.db")},
		{"ContentDB", p.ContentDB, filepath.Join(root, "content.db")},
		{"Books", p.Books, filepath.Join(root, "books")},
		{"Covers", p.Covers, filepath.Join(root, "covers")},
		{"Tmp", p.Tmp, filepath.Join(root, "tmp")},
		{"Incoming", p.Incoming, filepath.Join(root, "incoming")},
		{"full cover", p.CoverPath("abc-123", "full"), filepath.Join(root, "covers", "abc-123", "full.jpg")},
		{"thumbnail", p.CoverPath("abc-123", "thumb"), filepath.Join(root, "covers", "abc-123", "thumb.jpg")},
	} {
		if c.got != c.want {
			t.Errorf("%s = %s, want %s", c.name, c.got, c.want)
		}
	}
}

// Ensure creates the folders, can run again, empties tmp/ and keeps
// incoming/, books/ and covers/ (incoming survives restarts).
func TestEnsure(t *testing.T) {
	p := NewPaths(filepath.Join(t.TempDir(), "nested", "data"))
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.Root, p.Books, p.Covers, p.Tmp, p.Incoming} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Fatalf("%s: %v", d, err)
		}
	}
	keep := map[string]string{
		filepath.Join(p.Incoming, "batch1", "00001.epub"): "upload",
		filepath.Join(p.Books, "u1", "Dune.epub"):         "book",
		p.CoverPath("u1", "full"):                         "cover",
		p.DB:                                              "db",
	}
	gone := []string{filepath.Join(p.Tmp, "scratch.bin"), filepath.Join(p.Tmp, "conv", "x.kepub.epub")}
	for f, body := range keep {
		write(t, f, body)
	}
	for _, f := range gone {
		write(t, f, "tmp")
	}

	if err := p.Ensure(); err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	for f, body := range keep {
		if data, err := os.ReadFile(f); err != nil || string(data) != body {
			t.Errorf("%s lost: %v", f, err)
		}
	}
	entries, err := os.ReadDir(p.Tmp)
	if err != nil || len(entries) != 0 {
		t.Fatalf("tmp/ not emptied: %v %v", entries, err)
	}
}

func write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Ensure reports an error when the data folder cannot be a folder.
func TestEnsureFailsOnFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "data")
	write(t, file, "not a folder")
	if err := NewPaths(file).Ensure(); err == nil {
		t.Fatal("Ensure succeeded with a file as the data folder")
	}
}
