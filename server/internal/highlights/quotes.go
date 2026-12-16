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
	"time"
)

// QuoteSink writes quotes to the Hardcover reading journal.
type QuoteSink interface {
	// Ready: a Hardcover token is set.
	Ready() bool
	// SaveQuote adds (journalID 0) or changes a quote; page 0 = unknown.
	SaveQuote(ctx context.Context, journalID, hcBookID int64, text string, page int, privacy int) (int64, error)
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
	for k, v := range map[string]string{settingQuotes: st.HardcoverQuotes, settingPrivacy: st.HardcoverPrivacy} {
		if _, err := s.Store.W.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, k, v, now); err != nil {
			return st, err
		}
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

type quoteRow struct {
	id, hcBook, journal int64
	text, note          string
	page                string
	hash                string
	want                bool
}

// pushQuotes brings Hardcover in line with the setting: adds, changes and
// removes quotes.
func (s *Service) pushQuotes(ctx context.Context) {
	if s.Quotes == nil {
		return
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return
	}
	privacy := privacyIDs[st.HardcoverPrivacy]
	rows, err := s.Store.R.QueryContext(ctx, `SELECT a.id, COALESCE(b.hardcover_id, 0), COALESCE(a.hc_journal_id, 0), a.text, COALESCE(a.note, ''),
		COALESCE(a.page_label, ''), COALESCE(a.hc_hash, ''),
		(a.kind != 'bookmark' AND a.deleted_at IS NULL AND b.hardcover_id IS NOT NULL AND a.text != ''
		 AND (? = 'all' OR (? = 'starred' AND a.starred = 1)))
		FROM annotations a JOIN books b ON b.id = a.book_id
		WHERE a.hc_journal_id IS NOT NULL OR (? != 'off' AND a.kind != 'bookmark' AND a.deleted_at IS NULL AND b.hardcover_id IS NOT NULL)`,
		st.HardcoverQuotes, st.HardcoverQuotes, st.HardcoverQuotes)
	if err != nil {
		return
	}
	var todo []quoteRow
	for rows.Next() {
		var r quoteRow
		if err := rows.Scan(&r.id, &r.hcBook, &r.journal, &r.text, &r.note, &r.page, &r.hash, &r.want); err != nil {
			rows.Close()
			return
		}
		todo = append(todo, r)
	}
	rows.Close()
	if len(todo) == 0 || !s.Quotes.Ready() {
		return
	}
	sent, removed, failed := 0, 0, 0
	for _, r := range todo {
		if ctx.Err() != nil {
			return
		}
		entry := r.text
		if r.note != "" {
			entry += "\n\n" + r.note
		}
		page, _ := strconv.Atoi(r.page) // printed roman numerals: no page
		h := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%d|%d", r.hcBook, entry, page, privacy)))
		hash := hex.EncodeToString(h[:12])
		switch {
		case r.want && (r.journal == 0 || r.hash != hash):
			id, err := s.Quotes.SaveQuote(ctx, r.journal, r.hcBook, entry, page, privacy)
			if err != nil {
				failed++
				slog.Warn("Could not send a highlight to Hardcover as a quote; it is tried again later", "code", "HIL-210", "highlight", r.id, "err", err)
				continue
			}
			_, _ = s.Store.W.ExecContext(ctx, `UPDATE annotations SET hc_journal_id = ?, hc_hash = ? WHERE id = ?`, id, hash, r.id)
			sent++
		case !r.want && r.journal != 0:
			if err := s.Quotes.DeleteQuote(ctx, r.journal); err != nil {
				failed++
				slog.Warn("Could not remove a quote from Hardcover; it is tried again later", "code", "HIL-211", "highlight", r.id, "err", err)
				continue
			}
			_, _ = s.Store.W.ExecContext(ctx, `UPDATE annotations SET hc_journal_id = NULL, hc_hash = NULL WHERE id = ?`, r.id)
			removed++
		}
	}
	if sent+removed > 0 {
		slog.Info(fmt.Sprintf("Hardcover quotes updated: %d sent, %d removed.", sent, removed), "code", "HIL-110")
		if s.Changed != nil {
			s.Changed(nil)
		}
	}
	_ = failed
}

var _ = sql.ErrNoRows
