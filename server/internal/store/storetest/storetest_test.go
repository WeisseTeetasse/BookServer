package storetest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"bookserver/internal/store"
)

// latestVersion is the newest migration goose recorded in a database.
func latestVersion(t *testing.T, s *store.Store) int64 {
	t.Helper()
	var v int64
	if err := s.R.QueryRow(`SELECT MAX(version_id) FROM goose_db_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestNewDatabaseHasEveryMigration(t *testing.T) {
	ctx := context.Background()
	ref, err := store.Open(ctx, filepath.Join(t.TempDir(), "ref.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()

	// The parent folder does not exist yet: Open makes it.
	s, err := Open(ctx, filepath.Join(t.TempDir(), "sub", "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, want := latestVersion(t, s), latestVersion(t, ref); got != want {
		t.Fatalf("copied database at migration %d, store.Open gives %d", got, want)
	}
	if _, err := s.W.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('k', 'v', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatalf("copied database not writable: %v", err)
	}
}

func TestCopiesAreIndependent(t *testing.T) {
	ctx := context.Background()
	a, err := Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.W.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('only-a', '1', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	b, err := Open(ctx, filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var n int
	if err := b.R.QueryRow(`SELECT COUNT(*) FROM settings WHERE key = 'only-a'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("a write to one copy shows up in another")
	}
}

func TestExistingDatabaseIsReopenedNotReplaced(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('kept', 'yes', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v string
	if err := s.R.QueryRow(`SELECT value FROM settings WHERE key = 'kept'`).Scan(&v); err != nil {
		t.Fatalf("reopened database lost its row: %v", err)
	}
}

func TestUnreadablePathIsAnError(t *testing.T) {
	// A file where the parent folder should be: neither Stat nor MkdirAll
	// can succeed, and Open must say so instead of falling back.
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(context.Background(), filepath.Join(blocker, "t.db")); err == nil {
		s.Close()
		t.Fatal("Open under a regular file succeeded")
	}
}
