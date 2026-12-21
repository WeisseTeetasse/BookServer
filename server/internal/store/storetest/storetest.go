// Package storetest opens test databases quickly.
//
// Running every migration on a fresh SQLite file costs about 40 ms, but
// over a second under the race detector, and most tests open their own
// database. Open migrates one template per test binary and gives each new
// database a copy of it, so the migrations run once instead of per test.
//
// Tests of the migrations themselves keep using store.Open.
package storetest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"bookserver/internal/store"
)

var template struct {
	once sync.Once
	data []byte
	err  error
}

// Open is store.Open for tests. A database file that does not exist yet
// starts as a copy of a fully migrated template; an existing file (a test
// reopening its database, or one prepared with an older schema) is opened
// unchanged, so store.Open still migrates it.
func Open(ctx context.Context, path string) (*store.Store, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		data, err := migrated()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return store.Open(ctx, path)
}

// migrated returns the bytes of a database with every migration applied,
// made on first use.
func migrated() ([]byte, error) {
	template.once.Do(func() {
		dir, err := os.MkdirTemp("", "storetest-")
		if err != nil {
			template.err = err
			return
		}
		defer os.RemoveAll(dir)
		path := filepath.Join(dir, "template.db")
		s, err := store.Open(context.Background(), path)
		if err != nil {
			template.err = err
			return
		}
		// Fold the WAL into the main file so copying that one file is enough.
		if _, err := s.W.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			template.err = err
		}
		s.Close()
		if template.err == nil {
			template.data, template.err = os.ReadFile(path)
		}
	})
	return template.data, template.err
}
