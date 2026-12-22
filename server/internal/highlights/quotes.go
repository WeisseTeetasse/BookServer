package highlights

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
)

// QuoteSink writes quotes to the Hardcover reading journal.
//
// Every quote change is one operation on one account: Begin binds a context
// to the current account (or refuses while it is still loading), the
// requests use that context, and the local record of what they did goes
// through Commit, which refuses once the account changed. Journal ids and
// choices are per account (cleared when it changes), so they are only read
// and written inside such an operation.
type QuoteSink interface {
	// Ready: a Hardcover token is set.
	Ready() bool
	// Begin binds ctx to the current account; an error means quotes cannot
	// be sent now (no token, or the account is not loaded yet).
	Begin(ctx context.Context) (context.Context, error)
	// Commit runs record only while Begin's account is still the current one.
	Commit(ctx context.Context, record func() error) error
	// SaveQuote adds (journalID 0) or changes a quote; page 0 = unknown.
	SaveQuote(ctx context.Context, journalID, hcBookID int64, text string, page int, privacy int) (int64, error)
	// QuoteExists: the quote was not deleted on Hardcover. A change to a
	// deleted one is answered as if it had worked, so this is asked first.
	QuoteExists(ctx context.Context, journalID int64) (bool, error)
	// FindQuotes lists the account's quotes of that book with exactly that text.
	FindQuotes(ctx context.Context, hcBookID int64, text string) ([]int64, error)
	DeleteQuote(ctx context.Context, journalID int64) error
}

// Settings of the highlights feature.
type Settings struct {
	// HardcoverQuotes: off (default) | starred | all. Highlights (and notes)
	// of books linked to Hardcover go to its reading journal as quotes.
	HardcoverQuotes string `json:"hardcoverQuotes"`
	// HardcoverPrivacy of those quotes: private (default) | followers | public.
	HardcoverPrivacy string `json:"hardcoverPrivacy"`
}

const (
	settingQuotes  = "highlights.hc_quotes"
	settingPrivacy = "highlights.hc_privacy"
)

func (s *Service) Settings(ctx context.Context) (Settings, error) {
	st := Settings{HardcoverQuotes: "off", HardcoverPrivacy: "private"}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT key, value FROM settings WHERE key IN (?, ?)`, settingQuotes, settingPrivacy)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return st, err
		}
		switch k {
		case settingQuotes:
			st.HardcoverQuotes = v
		case settingPrivacy:
			st.HardcoverPrivacy = v
		}
	}
	return st, rows.Err()
}

var ErrBadSetting = errors.New("bad setting")

func (s *Service) SetSettings(ctx context.Context, st Settings) (Settings, error) {
	switch st.HardcoverQuotes {
	case "off", "starred", "all":
	default:
		return st, fmt.Errorf("%w: hardcoverQuotes must be off, starred or all", ErrBadSetting)
	}
	if _, ok := privacyIDs[st.HardcoverPrivacy]; !ok {
		return st, fmt.Errorf("%w: hardcoverPrivacy must be private, followers or public", ErrBadSetting)
	}
	now := time.Now().UTC()
	// One statement: both values change together or not at all, so a
	// reader never sees the new scope with the old privacy (BS-49).
	if _, err := s.Store.W.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?), (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		settingQuotes, st.HardcoverQuotes, now, settingPrivacy, st.HardcoverPrivacy, now); err != nil {
		return st, err
	}
	s.Wake()
	return st, nil
}

// Hardcover privacy_setting_id values (checked live 2026-12-16).
var privacyIDs = map[string]int{"public": 1, "followers": 2, "private": 3}

// Start runs the Hardcover quote loop and the trash cleanup until ctx ends.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	wake := s.wake
	s.mu.Unlock()
	clean := time.NewTicker(6 * time.Hour)
	defer clean.Stop()
	retry := time.NewTicker(30 * time.Minute)
	defer retry.Stop()
	_ = s.cleanTrash(ctx)
	s.relocate(ctx)
	s.pushQuotes(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-clean.C:
			if err := s.cleanTrash(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("Could not empty old highlights from the trash", "code", "HIL-203", "err", err)
			}
		case <-retry.C:
			s.relocate(ctx)
			s.pushQuotes(ctx)
		case <-wake:
			// Edits come in bursts (a Kobo sync); send them together.
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			s.pushQuotes(ctx)
		}
	}
}

// relocate works out pages again where a book's file or page count changed.
func (s *Service) relocate(ctx context.Context) {
	n, err := s.relocateStale(ctx)
	if err != nil && ctx.Err() == nil {
		slog.Warn("Could not work out highlight page numbers again", "code", "HIL-204", "err", err)
	}
	if n > 0 {
		slog.Debug(fmt.Sprintf("Highlight pages worked out again for %d book(s).", n), "code", "HIL-130")
	}
}

// What was decided by hand for one highlight (annotations.hc_choice).
const (
	choiceSend = "send" // sent by hand: stays on Hardcover whatever the setting
	choiceSkip = "skip" // taken off by hand: the setting does not send it again
)

// Why a highlight cannot be sent.
var (
	ErrNoHardcover = errors.New("no Hardcover token is set")
	ErrNotLinked   = errors.New("this book is not linked to a Hardcover book")
	ErrNotAQuote   = errors.New("only highlights and notes with text, not in the trash, can be sent to Hardcover")
	// ErrHardcoverPending: a token is set but its account is not loaded yet
	// (or changed during the send); quotes wait for its first full sync.
	ErrHardcoverPending = errors.New("the Hardcover account is still being loaded; quotes can be sent after its first full sync")
)

// Reason is what to tell someone about a refused send: the plain reason,
// without the details wrapped around it for the log.
func Reason(err error) error {
	for _, e := range []error{ErrHardcoverPending, ErrNoHardcover, ErrNotLinked, ErrNotAQuote} {
		if errors.Is(err, e) {
			return e
		}
	}
	return err
}

// sendTimeout bounds a send or removal someone is waiting for.
const sendTimeout = 45 * time.Second

type quoteRow struct {
	hcBook, journal int64
	sentBook        int64 // the Hardcover book the quote was added to; 0 = unknown
	entry           string
	page            int
	hash, choice    string // hash: see sentHash and goneHash
	isQuote         bool   // a highlight or note with text, not deleted
	purged          bool   // gone for good from the trash; only its quote may still need removing
	byRule          bool   // the setting wants it on Hardcover
}

func (r quoteRow) want() bool {
	return r.isQuote && r.hcBook != 0 && !r.gone() && (r.choice == choiceSend || (r.choice == "" && r.byRule))
}

// moved: the quote is on another Hardcover book than the one the library
// book is linked to now (BS-24). An update cannot move a quote, so it is
// taken off the old book and added to the new one. A quote of unknown book
// (sent before that was kept) counts as moved when it is out of date.
func (r quoteRow) moved(privacy int) bool {
	if r.journal == 0 {
		return false
	}
	if r.sentBook != 0 {
		return r.sentBook != r.hcBook
	}
	return !r.upToDate(privacy)
}

// annotations.hc_hash is one of:
//
//	<all>:<text>  what was last sent: all of it, and its words alone
//	<all>         the same, from before the words were kept
//	gone:<text>   the quote was deleted on Hardcover; these were its words
//
// The words are kept apart because a quote deleted on Hardcover comes back
// only when the highlight itself is changed here, like a book; a new page
// number or privacy setting alone does not bring it back.
const goneMark = "gone"

func shortHash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:12])
}

func (r quoteRow) allHash(privacy int) string {
	return shortHash(fmt.Sprintf("%d|%s|%d|%d", r.hcBook, r.entry, r.page, privacy))
}

func (r quoteRow) sentHash(privacy int) string {
	return r.allHash(privacy) + ":" + shortHash(r.entry)
}

func (r quoteRow) goneHash() string { return goneMark + ":" + shortHash(r.entry) }

// upToDate: Hardcover was last sent exactly this.
func (r quoteRow) upToDate(privacy int) bool {
	all, _, _ := strings.Cut(r.hash, ":")
	return all == r.allHash(privacy)
}

// sameWords: the words are those last sent; false when that is not known.
func (r quoteRow) sameWords() bool {
	_, text, _ := strings.Cut(r.hash, ":")
	return text == shortHash(r.entry)
}

// gone: deleted on Hardcover, and not changed here since.
func (r quoteRow) gone() bool { return r.journal == 0 && r.hash == r.goneHash() }

func (s *Service) quoteRow(ctx context.Context, id int64, st Settings) (quoteRow, error) {
	var r quoteRow
	var note, page string
	err := s.Store.R.QueryRowContext(ctx, `SELECT COALESCE(b.hardcover_id, 0), COALESCE(a.hc_journal_id, 0), COALESCE(a.hc_book_id, 0), a.text, COALESCE(a.note, ''),
		COALESCE(a.page_label, ''), COALESCE(a.hc_hash, ''), COALESCE(a.hc_choice, ''),
		(a.kind != 'bookmark' AND a.deleted_at IS NULL AND a.text != '' AND a.purged = 0), a.purged = 1,
		(? = 'all' OR (? = 'starred' AND a.starred = 1))
		FROM annotations a JOIN books b ON b.id = a.book_id WHERE a.id = ?`,
		st.HardcoverQuotes, st.HardcoverQuotes, id).
		Scan(&r.hcBook, &r.journal, &r.sentBook, &r.entry, &note, &page, &r.hash, &r.choice, &r.isQuote, &r.purged, &r.byRule)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if note != "" {
		r.entry += "\n\n" + note
	}
	r.page, _ = strconv.Atoi(page) // printed roman numerals: no page
	return r, err
}

// lockQuote makes sure only one sender works on a highlight at a time, so
// a double click or the background loop cannot add it twice.
func (s *Service) lockQuote(id int64) (unlock func()) {
	m, _ := s.quoteLocks.LoadOrStore(id, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// errQuoteGone: the quote was deleted on Hardcover and stays off it.
var errQuoteGone = errors.New("the quote was deleted on Hardcover")

// saveQuote adds or changes one quote on Hardcover and records it. One that
// was deleted there is added again if its words changed here, else it is
// noted as no longer there (errQuoteGone). The highlight must be locked.
func (s *Service) saveQuote(ctx context.Context, id int64, r quoteRow, privacy int, choice string) error {
	if r.journal != 0 {
		there, err := s.Quotes.QuoteExists(ctx, r.journal)
		if err != nil {
			return err
		}
		forget := func(hash any) error {
			return s.commit(ctx, `UPDATE annotations SET hc_journal_id = NULL, hc_hash = ?, hc_book_id = NULL,
				hc_sent_at = NULL WHERE id = ?`, hash, id)
		}
		switch {
		case !there && r.sameWords():
			if err := forget(r.goneHash()); err != nil {
				return err
			}
			return errQuoteGone
		case !there:
			slog.Info("A quote was deleted on Hardcover, but its highlight was changed here since; it is added again", "code", "HIL-112", "highlight", id)
		case r.moved(privacy):
			if err := s.Quotes.DeleteQuote(ctx, r.journal); err != nil {
				return err
			}
		}
		if !there || r.moved(privacy) {
			if err := forget(nil); err != nil {
				return err
			}
			r.journal, r.sentBook = 0, 0
		}
	}
	journal := r.journal
	if journal == 0 {
		// An earlier try may have reached Hardcover although its answer was
		// lost: take that entry over instead of adding a second one.
		found, err := s.Quotes.FindQuotes(ctx, r.hcBook, r.entry)
		if err != nil {
			return err
		}
		for _, j := range found {
			var used bool
			if err := s.Store.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM annotations WHERE hc_journal_id = ?)`, j).Scan(&used); err != nil {
				return err
			}
			if !used {
				journal = j
				break
			}
		}
	}
	journal, err := s.Quotes.SaveQuote(ctx, journal, r.hcBook, r.entry, r.page, privacy)
	if err != nil {
		return err
	}
	return s.commit(ctx, `UPDATE annotations SET hc_journal_id = ?, hc_hash = ?, hc_book_id = ?, hc_choice = NULLIF(?, ''),
		hc_sent_at = CASE WHEN hc_journal_id IS NULL THEN ? ELSE hc_sent_at END WHERE id = ?`,
		journal, r.sentHash(privacy), r.hcBook, choice, time.Now().UTC(), id)
}

// commit records what a request of the current quote operation did, unless
// the Hardcover account changed meanwhile (QuoteSink.Commit).
func (s *Service) commit(ctx context.Context, query string, args ...any) error {
	ran := false
	err := s.Quotes.Commit(ctx, func() error {
		ran = true
		_, err := s.Store.W.ExecContext(ctx, query, args...)
		return err
	})
	if err != nil && !ran {
		return fmt.Errorf("%w (%v)", ErrHardcoverPending, err)
	}
	return err
}

// begin starts one quote operation (QuoteSink.Begin): the context to use,
// or why Hardcover cannot be reached now.
func (s *Service) begin(ctx context.Context) (context.Context, error) {
	if s.Quotes == nil || !s.Quotes.Ready() {
		return ctx, ErrNoHardcover
	}
	pinned, err := s.Quotes.Begin(ctx)
	if err != nil {
		return ctx, fmt.Errorf("%w (%v)", ErrHardcoverPending, err)
	}
	return pinned, nil
}

// removeQuote takes one quote off Hardcover and records it. The highlight
// must be locked.
func (s *Service) removeQuote(ctx context.Context, id int64, r quoteRow, choice string) error {
	if err := s.Quotes.DeleteQuote(ctx, r.journal); err != nil {
		return err
	}
	return s.commit(ctx, `UPDATE annotations SET hc_journal_id = NULL, hc_hash = NULL, hc_book_id = NULL, hc_sent_at = NULL,
		hc_choice = NULLIF(?, '') WHERE id = ?`, choice, id)
}

// SendToHardcover sends one highlight to the Hardcover reading journal as a
// quote, whatever the setting. One that is already there is not sent again.
func (s *Service) SendToHardcover(ctx context.Context, id int64) (Highlight, error) {
	return s.byHand(ctx, id, func(ctx context.Context, r quoteRow, st Settings) (bool, error) {
		switch {
		case !r.isQuote:
			return false, ErrNotAQuote
		case r.hcBook == 0:
			return false, ErrNotLinked
		case r.journal != 0:
			// Already there: only remember that it was asked for by hand.
			return r.choice != choiceSend, s.commit(ctx, `UPDATE annotations SET hc_choice = ? WHERE id = ?`, choiceSend, id)
		}
		return true, s.saveQuote(ctx, id, r, privacyIDs[st.HardcoverPrivacy], choiceSend)
	})
}

// RemoveFromHardcover takes one highlight off Hardcover again. When the
// setting would send it, it is left out from then on.
func (s *Service) RemoveFromHardcover(ctx context.Context, id int64) (Highlight, error) {
	return s.byHand(ctx, id, func(ctx context.Context, r quoteRow, _ Settings) (bool, error) {
		if r.journal == 0 {
			return false, nil
		}
		choice := ""
		if r.byRule {
			choice = choiceSkip
		}
		return true, s.removeQuote(ctx, id, r, choice)
	})
}

// byHand runs fn on one locked highlight and returns it as it is afterwards.
func (s *Service) byHand(ctx context.Context, id int64, fn func(context.Context, quoteRow, Settings) (changed bool, err error)) (Highlight, error) {
	// A closed page must not stop this between Hardcover and our own note
	// of it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancel()
	changed, err := func() (bool, error) {
		// The highlight's journal id and choice belong to the account the
		// operation is bound to; nothing is read before that is settled.
		ctx, err := s.begin(ctx)
		if err != nil {
			return false, err
		}
		defer s.lockQuote(id)()
		st, err := s.Settings(ctx)
		if err != nil {
			return false, err
		}
		r, err := s.quoteRow(ctx, id, st)
		if err != nil {
			return false, err
		}
		if r.purged {
			return false, ErrNotFound
		}
		return fn(ctx, r, st)
	}()
	if err != nil {
		return Highlight{}, err
	}
	h, err := s.Get(ctx, id)
	if err == nil && changed && s.Changed != nil {
		s.Changed([]int64{h.BookID})
	}
	return h, err
}

// pushQuotes brings Hardcover in line with the setting and with what was
// sent or taken off by hand: adds, changes and removes quotes.
func (s *Service) pushQuotes(ctx context.Context) {
	if s.Quotes == nil {
		return
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT a.id FROM annotations a JOIN books b ON b.id = a.book_id
		WHERE NOT EXISTS (SELECT 1 FROM secondary_editions se WHERE se.book_id=b.id)
 AND (a.hc_journal_id IS NOT NULL
			OR (a.purged = 0 AND (? != 'off' OR a.hc_choice = 'send') AND a.kind != 'bookmark' AND a.deleted_at IS NULL AND b.hardcover_id IS NOT NULL))`,
		st.HardcoverQuotes)
	if err != nil {
		return
	}
	var todo []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return
		}
		todo = append(todo, id)
	}
	rows.Close()
	if len(todo) == 0 || !s.Quotes.Ready() {
		return
	}
	sent, removed := 0, 0
	for _, id := range todo {
		if ctx.Err() != nil {
			break
		}
		added, gone, ok := s.pushQuote(ctx, id)
		sent += added
		removed += gone
		if !ok {
			break // no account to send to now; the next round tries again
		}
	}
	if sent+removed > 0 {
		slog.Info(fmt.Sprintf("Hardcover quotes updated: %d sent, %d removed.", sent, removed), "code", "HIL-110")
		if s.Changed != nil {
			s.Changed(nil)
		}
	}
}

// pushQuote does what one highlight needs. It reads the highlight and the
// settings again: either may have changed while others were sent. ok is
// false when Hardcover has no account ready (the round stops).
func (s *Service) pushQuote(ctx context.Context, id int64) (sent, removed int, ok bool) {
	ctx, err := s.begin(ctx)
	if err != nil {
		return 0, 0, false
	}
	defer s.lockQuote(id)()
	st, err := s.Settings(ctx)
	if err != nil {
		return 0, 0, true
	}
	r, err := s.quoteRow(ctx, id, st)
	if err != nil {
		return 0, 0, true
	}
	privacy := privacyIDs[st.HardcoverPrivacy]
	switch {
	case r.want() && (r.journal == 0 || !r.upToDate(privacy)):
		err := s.saveQuote(ctx, id, r, privacy, r.choice)
		if errors.Is(err, errQuoteGone) {
			slog.Info("A quote was deleted on Hardcover; it stays off until its highlight is changed or sent again", "code", "HIL-111", "highlight", id)
			return 0, 1, true
		}
		if err != nil {
			slog.Warn("Could not send a highlight to Hardcover as a quote; it is tried again later", "code", "HIL-210", "highlight", id, "err", err)
			return 0, 0, !errors.Is(err, ErrHardcoverPending)
		}
		return 1, 0, true
	case r.want() && r.hash != r.sentHash(privacy):
		// Sent before its words were kept: note them while they are known.
		_ = s.commit(ctx, `UPDATE annotations SET hc_hash = ? WHERE id = ?`, r.sentHash(privacy), id)
	case !r.want() && r.journal != 0:
		if err := s.removeQuote(ctx, id, r, r.choice); err != nil {
			slog.Warn("Could not remove a quote from Hardcover; it is tried again later", "code", "HIL-211", "highlight", id, "err", err)
			return 0, 0, !errors.Is(err, ErrHardcoverPending)
		}
		return 0, 1, true
	}
	return 0, 0, true
}
