package store

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// migrated is a database file with every migration applied, made once per
// test run: opening a copy skips the migrations, which keeps the package's
// tests fast under -race.
var migrated struct {
	once sync.Once
	data []byte
	err  error
}

// openTest opens a store on a fresh copy of the migrated database.
func openTest(t *testing.T) *Store {
	t.Helper()
	migrated.once.Do(func() {
		dir, err := os.MkdirTemp("", "store-template-")
		if err != nil {
			migrated.err = err
			return
		}
		defer os.RemoveAll(dir)
		path := filepath.Join(dir, "t.db")
		s, err := Open(context.Background(), path)
		if err != nil {
			migrated.err = err
			return
		}
		if _, err := s.W.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			migrated.err = err
		}
		s.Close()
		if migrated.err == nil {
			migrated.data, migrated.err = os.ReadFile(path)
		}
	})
	if migrated.err != nil {
		t.Fatal(migrated.err)
	}
	path := filepath.Join(t.TempDir(), "t.db")
	if err := os.WriteFile(path, migrated.data, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
