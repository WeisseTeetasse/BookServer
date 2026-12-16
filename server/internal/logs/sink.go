package logs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

const (
	flushEvery = time.Second
	bufSize    = 4096
	levelKey   = "log_level" // settings row
)

// Sink stores entries in SQLite in batches (one write a second at most, so
// logging never competes with real work for the single writer) and hands
// each stored batch to OnStored, which the server turns into a `log` event.
type Sink struct {
	l        *Logger
	st       *store.Store
	onStored func([]Entry)
	ch       chan Entry
	dropped  atomic.Int64
}

// Attach starts storing entries in st. Call Run to write them.
func (l *Logger) Attach(st *store.Store, onStored func([]Entry)) *Sink {
	s := &Sink{l: l, st: st, onStored: onStored, ch: make(chan Entry, bufSize)}
	l.sink.Store(s)
	return s
}

func (s *Sink) add(e Entry) {
	select {
	case s.ch <- e:
	default:
		s.dropped.Add(1) // burst larger than the buffer; journald still has the line
	}
}

// Run writes entries until ctx ends, then writes what is left and detaches.
// It also deletes entries older than KeepFor, hourly.
func (s *Sink) Run(ctx context.Context) {
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	nextPrune := time.Now()
	var batch []Entry
	for {
		select {
		case e := <-s.ch:
			batch = append(batch, e)
			if len(batch) < 500 {
				continue
			}
		case <-tick.C:
		case <-ctx.Done():
			s.l.sink.Store(nil)
			for {
				select {
				case e := <-s.ch:
					batch = append(batch, e)
					continue
				default:
				}
				break
			}
			s.flush(batch)
			return
		}
		batch = s.flush(batch)
		if time.Now().After(nextPrune) {
			nextPrune = time.Now().Add(time.Hour)
			s.prune()
		}
	}
}

func (s *Sink) flush(batch []Entry) []Entry {
	if n := s.dropped.Swap(0); n > 0 {
		batch = append(batch, Entry{At: time.Now().UTC(), Level: slog.LevelWarn, Area: "logs", Code: "LOG-201",
			Message: fmt.Sprintf("%d log lines came in too fast and were not saved for the app (they are still in the system journal).", n),
			Details: map[string]string{}})
	}
	if len(batch) == 0 {
		return batch
	}
	err := s.st.InTx(context.Background(), func(q *dbq.Queries, _ *sql.Tx) error {
		for i := range batch {
			e := &batch[i]
			details, _ := json.Marshal(e.Details)
			id, err := q.InsertLogEntry(context.Background(), dbq.InsertLogEntryParams{
				At: e.At, Level: int64(e.Level), Area: e.Area, Code: e.Code, Message: e.Message,
				BookID:  sql.NullInt64{Int64: e.BookID, Valid: e.BookID != 0},
				JobID:   sql.NullInt64{Int64: e.JobID, Valid: e.JobID != 0},
				Details: string(details),
			})
			if err != nil {
				return err
			}
			e.ID = id
		}
		return nil
	})
	if err != nil {
		// Not through slog: that would come straight back here.
		s.l.Stderr(fmt.Sprintf("Could not save %d log lines for the app: %v", len(batch), err))
		return batch[:0]
	}
	if s.onStored != nil {
		s.onStored(batch)
	}
	return batch[:0]
}

func (s *Sink) prune() {
	n, err := s.st.WQ.PruneLogEntries(context.Background(), time.Now().UTC().Add(-KeepFor))
	if err != nil {
		s.l.Stderr(fmt.Sprintf("Could not delete old log lines: %v", err))
		return
	}
	if n > 0 {
		slog.Debug(fmt.Sprintf("Deleted %d log lines older than %d days.", n, int(KeepFor.Hours()/24)), "code", "LOG-101")
	}
}

// LoadLevel applies the level saved in the settings (unless forced to debug).
func (l *Logger) LoadLevel(ctx context.Context, st *store.Store) error {
	if l.Forced {
		return nil
	}
	row, err := st.RQ.GetSetting(ctx, levelKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if lvl, ok := ParseLevel(row.Value); ok {
		l.Level.Set(lvl)
	}
	return nil
}

// SetLevel changes the level now and keeps it for the next start.
func (l *Logger) SetLevel(ctx context.Context, st *store.Store, lvl slog.Level) error {
	if err := st.WQ.UpsertSetting(ctx, dbq.UpsertSettingParams{Key: levelKey, Value: LevelName(lvl), UpdatedAt: time.Now().UTC()}); err != nil {
		return err
	}
	if l.Forced {
		slog.Info(fmt.Sprintf("Log level set to %s; it applies after the next restart, since the server was started in debug mode.", LevelName(lvl)), "code", "LOG-002")
		return nil
	}
	old := l.Level.Level()
	if old == lvl {
		return nil
	}
	// Log under the more talkative of the two levels, so the change shows up.
	msg := fmt.Sprintf("Log level changed from %s to %s.", LevelName(old), LevelName(lvl))
	if lvl < old {
		l.Level.Set(lvl)
	}
	slog.Info(msg, "code", "LOG-001")
	l.Level.Set(lvl)
	return nil
}
