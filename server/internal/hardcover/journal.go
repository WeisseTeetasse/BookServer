package hardcover

// Reading history and goals for the home widgets (feat/widget-home).
//
// Hardcover keeps a reading journal per user. Its progress_updated events
// carry the pages read in each step and the day, reaching back before
// BookServer existed; they are copied into reading_log (source hardcover)
// on every refresh, only the events newer than the last one copied.
// Goals are copied whole into hc_goals; they are read only in BookServer.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"bookserver/internal/store/dbq"
)

const qJournal = `query BookServerJournal($uid: Int!, $after: bigint!, $limit: Int!) {
  reading_journals(where: {user_id: {_eq: $uid}, id: {_gt: $after},
                           event: {_in: ["progress_updated", "user_book_read_finished"]}},
                   order_by: {id: asc}, limit: $limit) {
    id event book_id action_at journal_date metadata
  }
}`

const qGoals = `query BookServerGoals { me { goals { id metric goal progress start_date end_date state archived description completed_at } } }`

// JournalEntry is one reading_journals event, reduced to what the stats need.
type JournalEntry struct {
	ID       int64
	Event    string // progress_updated | user_book_read_finished
	BookID   int64
	At       time.Time
	Day      string // YYYY-MM-DD
	ReadID   int64
	Pages    int    // pages read in this step (progress_updated)
	Source   string // "completion" when the step marked the book finished
	Finished string // YYYY-MM-DD (user_book_read_finished)
}

type rawJournal struct {
	ID          flexInt   `json:"id"`
	Event       string    `json:"event"`
	BookID      flexInt   `json:"book_id"`
	ActionAt    *flexTime `json:"action_at"`
	JournalDate string    `json:"journal_date"`
	Metadata    struct {
		Source           string   `json:"source"`
		ProgressPages    *flexInt `json:"progress_pages"`
		ProgressPagesWas *flexInt `json:"progress_pages_was"`
		ReadID           flexInt  `json:"user_book_read_id"`
		FinishedAt       string   `json:"finished_at"`
	} `json:"metadata"`
}

// Journal returns the user's journal events with an id above after, oldest first.
func (c *Client) Journal(ctx context.Context, userID, after int64) ([]JournalEntry, error) {
	const limit = 500
	var all []JournalEntry
	for range 400 { // at most 200k events in one go
		var out struct {
			Journals []rawJournal `json:"reading_journals"`
		}
		vars := map[string]any{"uid": userID, "after": after, "limit": limit}
		if err := c.Do(ctx, Background, "BookServerJournal", qJournal, vars, &out); err != nil {
			return nil, err
		}
		for _, r := range out.Journals {
			e := JournalEntry{ID: int64(r.ID), Event: r.Event, BookID: int64(r.BookID), Day: r.JournalDate,
				ReadID: int64(r.Metadata.ReadID), Source: r.Metadata.Source, Finished: r.Metadata.FinishedAt}
			if r.ActionAt != nil {
				e.At = r.ActionAt.Time
			}
			if len(e.Day) > 10 {
				e.Day = e.Day[:10]
			}
			if e.Day == "" && !e.At.IsZero() {
				e.Day = e.At.Format(time.DateOnly)
			}
			// pages_delta is sometimes doubled on completion; the page
			// positions before and after are reliable.
			if p := r.Metadata.ProgressPages; p != nil {
				was := 0
				if r.Metadata.ProgressPagesWas != nil {
					was = int(*r.Metadata.ProgressPagesWas)
				}
				e.Pages = max(int(*p)-was, 0)
			}
			all = append(all, e)
			after = e.ID
		}
		if len(out.Journals) < limit {
			break
		}
	}
	return all, nil
}

// Goal is one of the user's reading goals on Hardcover.
type Goal struct {
	ID          int64
	Metric      string // book | page | ...
	Goal        int
	Progress    float64
	StartDate   string
	EndDate     string
	Description string
	State       string
	Archived    bool
	CompletedAt *time.Time
}

// Goals returns the user's goals.
func (c *Client) Goals(ctx context.Context) ([]Goal, error) {
	var out struct {
		Me json.RawMessage `json:"me"`
	}
	if err := c.Do(ctx, Background, "BookServerGoals", qGoals, nil, &out); err != nil {
		return nil, err
	}
	var me struct {
		Goals []struct {
			ID          flexInt   `json:"id"`
			Metric      string    `json:"metric"`
			Goal        flexInt   `json:"goal"`
			Progress    flexNum   `json:"progress"`
			StartDate   string    `json:"start_date"`
			EndDate     string    `json:"end_date"`
			State       string    `json:"state"`
			Archived    bool      `json:"archived"`
			Description string    `json:"description"`
			CompletedAt *flexTime `json:"completed_at"`
		} `json:"goals"`
	}
	if err := decodeOne(out.Me, &me); err != nil {
		return nil, err
	}
	goals := make([]Goal, len(me.Goals))
	for i, g := range me.Goals {
		goals[i] = Goal{ID: int64(g.ID), Metric: g.Metric, Goal: int(g.Goal), Progress: float64(g.Progress),
			StartDate: g.StartDate, EndDate: g.EndDate, State: g.State, Archived: g.Archived,
			Description: g.Description, CompletedAt: g.CompletedAt.ptr()}
	}
	return goals, nil
}

// refreshJournalAndGoals copies new journal events and all goals. Called by
// refresh; a failure is logged there and does not fail the refresh.
func (s *Service) refreshJournalAndGoals(ctx context.Context, userID int64) error {
	goals, err := s.Client.Goals(ctx)
	if err != nil {
		return fmt.Errorf("goals: %w", err)
	}
	var after int64
	if err := s.Store.R.QueryRowContext(ctx, `SELECT COALESCE(MAX(hc_journal_id), 0) FROM reading_log`).Scan(&after); err != nil {
		return err
	}
	entries, err := s.Client.Journal(ctx, userID, after)
	if err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	t := now()
	err = s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM hc_goals`); err != nil {
			return err
		}
		for _, g := range goals {
			if _, err := tx.ExecContext(ctx, `INSERT INTO hc_goals (id, metric, goal, progress, start_date, end_date,
				description, state, archived, completed_at, fetched_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
				g.ID, g.Metric, g.Goal, g.Progress, g.StartDate, g.EndDate, g.Description, g.State, g.Archived,
				g.CompletedAt, t); err != nil {
				return err
			}
		}
		// A completion step is journaled on the day it was entered; a read
		// finished on an earlier day (entered later) belongs to that day.
		finished := map[int64]string{}
		for _, e := range entries {
			if e.Event == "user_book_read_finished" && e.ReadID != 0 && e.Finished != "" {
				finished[e.ReadID] = e.Finished
			}
		}
		for _, e := range entries {
			if e.Event != "progress_updated" || e.Pages == 0 {
				continue
			}
			day := e.Day
			if e.Source == "completion" {
				if f := finished[e.ReadID]; f != "" && f < day {
					day = f
				}
			}
			at := e.At
			if at.IsZero() {
				at = t
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO reading_log (source, at, day, hc_book_id, pages, hc_journal_id)
				VALUES ('hardcover', ?, ?, ?, ?, ?) ON CONFLICT (hc_journal_id) DO NOTHING`,
				at, day, e.BookID, e.Pages, e.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(entries) > 0 || len(goals) > 0 {
		s.publish(Event{What: "journal"})
	}
	return nil
}

// DropJournal forgets the copied journal and goals (another account).
func (s *Service) dropJournal(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM reading_log WHERE source = 'hardcover'`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM hc_goals`)
	return err
}
