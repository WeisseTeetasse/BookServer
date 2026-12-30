package store

import (
	"context"
	"database/sql"
	"sync"
)

// Version stands for one state of the database: two equal ones mean that
// nothing at all was written in between, by whatever part of the server.
type Version struct{ conn, data int64 }

// watcher keeps one connection for Version: SQLite's data_version counts the
// commits of the others as one connection sees them, so the numbers of two
// connections cannot be compared.
type watcher struct {
	mu    sync.Mutex
	conn  *sql.Conn
	conns int64
}

// Version tells the state the database is in. What is read after this call is
// at least as new.
func (s *Store) Version(ctx context.Context) (Version, error) {
	// A request that is given up must not cost the connection.
	ctx = context.WithoutCancel(ctx)
	w := &s.watch
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		c, err := s.R.Conn(ctx)
		if err != nil {
			return Version{}, err
		}
		w.conn = c
		w.conns++
	}
	v := Version{conn: w.conns}
	if err := w.conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v.data); err != nil {
		w.conn.Close()
		w.conn = nil
		return Version{}, err
	}
	return v, nil
}

func (w *watcher) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn != nil {
		w.conn.Close()
		w.conn = nil
	}
}
