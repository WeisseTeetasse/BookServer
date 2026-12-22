// Package content is searching inside books: the text of every book's EPUB,
// page by page (the files of its reading order), in an FTS5 index.
//
// The index lives in its own SQLite file (content.db in the data folder),
// apart from the library database: it can be thrown away and rebuilt at
// any time, and it stays out of the library's backups. It is contentless:
// only the index is kept, not the text. Snippets are cut from the EPUB
// when a search shows them.
package content

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"bookserver/internal/epub"
)

// Version of the text extraction; a change re-indexes every book.
const Version = 3 // 3: contents labels with markup read in the order written

// Index is the content database.
type Index struct {
	db     *sql.DB // one writer connection
	r      *sql.DB // readers
	Path   string
	Stored bool // keep the text in the index too (only for measuring)

	// gen counts the changes written; what was read before a change is
	// out of date after it.
	gen   atomic.Uint64
	cache bookCache

	countMu  sync.Mutex
	countGen uint64
	count    int // pages, as of countGen (when countOK)
	countOK  bool
}

// changed marks the index as written.
func (ix *Index) changed() { ix.gen.Add(1) }

// pageCount is the number of pages indexed (rows of text_fts).
func (ix *Index) pageCount(ctx context.Context) (int, error) {
	gen := ix.gen.Load()
	ix.countMu.Lock()
	if ix.countOK && ix.countGen == gen {
		n := ix.count
		ix.countMu.Unlock()
		return n, nil
	}
	ix.countMu.Unlock()
	var n int
	if err := ix.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM pages`).Scan(&n); err != nil {
		return 0, err
	}
	ix.countMu.Lock()
	ix.count, ix.countGen, ix.countOK = n, gen, true
	ix.countMu.Unlock()
	return n, nil
}

const schema = `
CREATE TABLE IF NOT EXISTS books (
  book_id    INTEGER PRIMARY KEY,   -- library books.id
  sha256     TEXT NOT NULL,         -- of the EPUB indexed
  version    INTEGER NOT NULL,
  pages      INTEGER NOT NULL,
  chars      INTEGER NOT NULL,
  error      TEXT,
  indexed_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS pages (
  id      INTEGER PRIMARY KEY,      -- rowid in text_fts
  book_id INTEGER NOT NULL,
  idx     INTEGER NOT NULL,         -- position in the reading order
  title   TEXT NOT NULL DEFAULT '',
  chars   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS pages_book ON pages(book_id, idx);
`

const ftsContentless = `CREATE VIRTUAL TABLE IF NOT EXISTS text_fts USING fts5(
  text, content = '', contentless_delete = 1,
  tokenize = 'unicode61 remove_diacritics 2')`

const ftsStored = `CREATE VIRTUAL TABLE IF NOT EXISTS text_fts USING fts5(
  text, tokenize = 'unicode61 remove_diacritics 2')`

// Open opens (or makes) the content database at path.
func Open(ctx context.Context, path string, stored bool) (*Index, error) {
	dsn := func(ro bool) string {
		q := url.Values{}
		for _, p := range []string{"busy_timeout(10000)", "journal_mode(WAL)", "synchronous(NORMAL)", "temp_store(MEMORY)"} {
			q.Add("_pragma", p)
		}
		if ro {
			q.Add("_pragma", "query_only(1)")
		} else {
			q.Set("_txlock", "immediate")
		}
		return "file:" + path + "?" + q.Encode()
	}
	w, err := sql.Open("sqlite", dsn(false))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	fts := ftsContentless
	if stored {
		fts = ftsStored
	}
	if _, err := w.ExecContext(ctx, schema+";"+fts); err != nil {
		w.Close()
		return nil, fmt.Errorf("content index: %w", err)
	}
	r, err := sql.Open("sqlite", dsn(true))
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	return &Index{db: w, r: r, Path: path, Stored: stored}, nil
}

func (ix *Index) Close() error {
	ix.r.Close()
	return ix.db.Close()
}

// BookState is what the index knows about a book.
type BookState struct {
	SHA256  string
	Version int
	Error   string
}

// States returns what the index knows about the given books (those it has),
// or about every indexed book when no ids are given.
func (ix *Index) States(ctx context.Context, ids ...int64) (map[int64]BookState, error) {
	out := map[int64]BookState{}
	const q = `SELECT book_id, sha256, version, COALESCE(error, '') FROM books`
	if len(ids) == 0 {
		return out, ix.readStates(ctx, out, q)
	}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		if err := ix.readStates(ctx, out, q+" WHERE book_id IN ("+ph+")", args...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (ix *Index) readStates(ctx context.Context, out map[int64]BookState, q string, args ...any) error {
	rows, err := ix.r.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var st BookState
		if err := rows.Scan(&id, &st.SHA256, &st.Version, &st.Error); err != nil {
			return err
		}
		out[id] = st
	}
	return rows.Err()
}

// Stats is the size of the index.
type Stats struct {
	Books     int
	Failed    int
	Pages     int
	Chars     int64
	SizeBytes int64 // database file plus its WAL
}

func (ix *Index) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := ix.r.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(error IS NOT NULL), 0),
		COALESCE(SUM(pages), 0), COALESCE(SUM(chars), 0) FROM books`).Scan(&st.Books, &st.Failed, &st.Pages, &st.Chars)
	for _, p := range []string{ix.Path, ix.Path + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			st.SizeBytes += fi.Size()
		}
	}
	return st, err
}

// Extract reads a book's text. It is the slow part (unzip and parse) and
// runs without touching the database.
func Extract(epubPath string) ([]epub.Page, error) {
	b, err := epub.Open(epubPath)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	return b.Pages(), nil
}

// Put replaces a book's pages in the index. A non-nil extractErr records
// the book as failed (so it is not retried until its file changes).
func (ix *Index) Put(ctx context.Context, bookID int64, sha string, pages []epub.Page, extractErr error) error {
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteBook(ctx, tx, bookID); err != nil {
		return err
	}
	chars := 0
	if extractErr == nil {
		ins, err := tx.PrepareContext(ctx, `INSERT INTO pages(book_id, idx, title, chars) VALUES (?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer ins.Close()
		fts, err := tx.PrepareContext(ctx, `INSERT INTO text_fts(rowid, text) VALUES (?, ?)`)
		if err != nil {
			return err
		}
		defer fts.Close()
		for _, p := range pages {
			res, err := ins.ExecContext(ctx, bookID, p.Index, p.Title, len(p.Text))
			if err != nil {
				return err
			}
			id, _ := res.LastInsertId()
			if _, err := fts.ExecContext(ctx, id, p.Text); err != nil {
				return err
			}
			chars += len(p.Text)
		}
	}
	var errText any
	if extractErr != nil {
		errText = extractErr.Error()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO books(book_id, sha256, version, pages, chars, error, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, bookID, sha, Version, len(pages), chars, errText, time.Now().UTC()); err != nil {
		return err
	}
	defer ix.changed() // after the commit (and after a failed one: harmless)
	return tx.Commit()
}

// Remove drops books from the index.
func (ix *Index) Remove(ctx context.Context, ids ...int64) error {
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if err := deleteBook(ctx, tx, id); err != nil {
			return err
		}
	}
	defer ix.changed()
	return tx.Commit()
}

func deleteBook(ctx context.Context, tx *sql.Tx, bookID int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM text_fts WHERE rowid IN (SELECT id FROM pages WHERE book_id = ?)`, bookID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE book_id = ?`, bookID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM books WHERE book_id = ?`, bookID)
	return err
}

// Optimize merges the index's segments (smaller and faster to search).
func (ix *Index) Optimize(ctx context.Context) error {
	if _, err := ix.db.ExecContext(ctx, `INSERT INTO text_fts(text_fts) VALUES ('optimize')`); err != nil {
		return err
	}
	// Give back the room of replaced books when it is a good part of the file.
	var free, pages int64
	_ = ix.db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free)
	_ = ix.db.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages)
	if pages > 0 && free*4 > pages {
		if _, err := ix.db.ExecContext(ctx, `VACUUM`); err != nil {
			return err
		}
	}
	_, err := ix.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

var ErrNoIndex = errors.New("no content index")
