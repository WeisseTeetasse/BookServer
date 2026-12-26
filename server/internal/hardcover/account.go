package hardcover

// Which Hardcover account the cached data belongs to (BS-20).
//
// Everything the two-way sync compares against is per account: the cached
// shelf (hc_user_books), the values both sides last agreed on
// (hc_sync_base), open conflicts, lists, goals and the reading journal.
// When the token starts pointing at another account, all of that describes
// the old account and must go, or the comparison would treat the new
// account's values as edits made on Hardcover (and pull them over newer
// library values) or push against an entry that is not there.
//
// Two rules keep it safe:
//   - switchUser drops every account-scoped table (accountTables) when the
//     account id changes. A test checks that every hc_* table is listed
//     either there or in globalHCTables, so a new table has to be classified.
//   - The sync only runs once the cache was filled by a full fetch made with
//     the current token (syncState.CacheToken). A new token, even before its
//     account is known, therefore pauses pushes and pulls until the next
//     full refresh has fetched that account's shelf.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
)

// ErrAccountPending: the token's account was not fetched in full yet, so
// nothing is compared until the next full Hardcover sync has run.
var ErrAccountPending = errors.New("hardcover: waiting for the first full sync with this account")

// accountTables hold data of one Hardcover account; they are emptied when
// the account changes. hc_list_books goes with hc_lists (ON DELETE CASCADE).
var accountTables = []string{
	"hc_removals",
	"hc_lists",
	"hc_list_books",
	"hc_user_books",
	"hc_sync_base",
	"hc_sync_conflicts",
	"hc_goals",
	"hc_up_next_queue",
}

// globalHCTables are about Hardcover's books, not about an account, and
// survive an account change: book details, search results, matches (links
// between library books and Hardcover books), the queue of books to compare
// and the log of what the sync did.
var globalHCTables = []string{
	"hc_books",
	"hc_search_cache",
	"hc_matches",
	"hc_sync_queue",
	"hc_sync_log",
}

// tokenFingerprint identifies a token without storing it twice.
func tokenFingerprint(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:8])
}

// currentTokenFingerprint is the fingerprint of the token requests use.
func (s *Service) currentTokenFingerprint(context.Context) string {
	return s.Client.TokenFingerprint()
}

// cacheReady reports whether the cache holds the current token's account,
// fetched in full.
func (s *Service) cacheReady(ctx context.Context) bool {
	return s.cacheReadyFor(ctx, s.currentTokenFingerprint(ctx))
}

// cacheReadyFor reports whether the cache holds the account of the token
// with fingerprint fp, fetched in full.
func (s *Service) cacheReadyFor(ctx context.Context, fp string) bool {
	return fp != "" && s.state(ctx).CacheToken == fp
}

// ErrAccountChanged: the token changed while an operation was under way, so
// what it did is not recorded against the new account.
var ErrAccountChanged = errors.New("hardcover: the account changed meanwhile")

// swapToken changes the token (fn) while no local record of a remote change
// is being written (commitFor). It waits only for local writes, never for a
// request, so saving or removing a token is never held up by Hardcover.
func (s *Service) swapToken(fn func() error) error {
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	return fn()
}

// commitFor runs fn, the local record of what a request pinned to an
// account did (Client.Pin), only while that account's token is still the
// one in use. A token change waits for fn; fn never runs after one. Since
// the old account's data is dropped only by a refresh made with the new
// token (switchUser), a record written here can never land after that
// reset.
func (s *Service) commitFor(ctx context.Context, fn func() error) error {
	s.accountMu.RLock()
	defer s.accountMu.RUnlock()
	if fp := Pinned(ctx); fp == "" || fp != s.Client.TokenFingerprint() {
		return ErrAccountChanged
	}
	return fn()
}

// resetAccountTx drops everything of the previous account inside the
// caller's transaction. It returns the conflict review items removed (for
// Review.Resolved after the commit).
func (s *Service) resetAccountTx(ctx context.Context, tx *sql.Tx) ([]int64, error) {
	var resolved []int64
	rows, err := tx.QueryContext(ctx, `DELETE FROM review_items WHERE kind = ? RETURNING id`, KindConflict)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		resolved = append(resolved, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, t := range accountTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			return nil, err
		}
	}
	// Highlights sent as quotes are in the old account's journal. A highlight
	// taken off by hand ("skip") stays off: that is the owner's choice about
	// the highlight, kept by the library whatever the account (owner's
	// decision, 19 Dec 2026). A send by hand was about the old account's
	// journal and goes.
	if _, err := tx.ExecContext(ctx, `UPDATE annotations SET hc_journal_id = NULL, hc_hash = NULL, hc_book_id = NULL, hc_sent_at = NULL,
		hc_choice = CASE WHEN hc_choice = 'skip' THEN 'skip' END`); err != nil {
		return nil, err
	}
	if err := s.dropJournal(ctx, tx); err != nil {
		return nil, err
	}
	// Every linked book is compared with the new account once its shelf is
	// fetched.
	t := now().Add(-syncDebounce)
	if _, err := tx.ExecContext(ctx, `INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
		SELECT id, ?, ? FROM books WHERE hardcover_id IS NOT NULL
		ON CONFLICT (book_id) DO UPDATE SET next_at = min(next_at, excluded.next_at), attempts = 0, last_error = NULL`, t, t); err != nil {
		return nil, err
	}
	return resolved, nil
}
