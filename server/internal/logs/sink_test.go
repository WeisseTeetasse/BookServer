package logs

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// Stopping the sink writes what is still waiting, publishes it as one batch
// with ids, and detaches the sink.
func TestSinkRunWritesRestAndDetaches(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, false)
	st := openStore(t)
	var mu sync.Mutex
	var batches [][]Entry
	sink := l.Attach(st, func(es []Entry) {
		mu.Lock()
		batches = append(batches, append([]Entry(nil), es...))
		mu.Unlock()
	})

	slog.Info("First.", "code", "SYS-100", "book", 4)
	slog.Warn("Second", "code", "KOB-200", "job", 8, "device", "Libra")
	slog.Debug("Not recorded.", "code", "SYS-101")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sink.Run(ctx) // returns once everything waiting is written

	rows, err := st.ListLogs(context.Background(), store.LogQuery{MinLevel: int(slog.LevelDebug)})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	second, first := rows[0], rows[1] // newest first
	if first.Message != "First." || first.Code != "SYS-100" || first.Area != "server" || first.BookID.Int64 != 4 || first.JobID.Valid {
		t.Errorf("first row %+v", first)
	}
	if second.Level != int(slog.LevelWarn) || second.Area != "kobo" || second.JobID.Int64 != 8 || !strings.Contains(second.Details, `"device":"Libra"`) {
		t.Errorf("second row %+v", second)
	}
	mu.Lock()
	if len(batches) != 1 || len(batches[0]) != 2 || batches[0][0].ID != first.ID || batches[0][1].ID != second.ID {
		t.Errorf("published batches %+v", batches)
	}
	mu.Unlock()

	if l.sink.Load() != nil {
		t.Fatal("sink still attached after Run returned")
	}
	slog.Info("After the stop.", "code", "SYS-102")
	if len(sink.ch) != 0 {
		t.Fatal("a line logged after the stop reached the sink")
	}
	if !strings.Contains(buf.String(), "After the stop.") {
		t.Fatal("the line did not reach the output")
	}
}

// A burst larger than the buffer is counted, and the next write records how
// many lines were not saved (LOG-201).
func TestSinkDroppedLinesWarning(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, false)
	st := openStore(t)
	var published []Entry
	sink := l.Attach(st, func(es []Entry) { published = append(published, es...) })
	defer l.sink.Store(nil)
	for i := 0; i < bufSize+3; i++ {
		sink.add(Entry{At: time.Now().UTC(), Level: slog.LevelInfo, Message: "x", Details: map[string]string{}})
	}
	if n := sink.dropped.Load(); n != 3 {
		t.Fatalf("dropped %d", n)
	}
	for len(sink.ch) > 0 {
		<-sink.ch
	}
	sink.flush(nil)
	rows, err := st.ListLogs(context.Background(), store.LogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Code != "LOG-201" || rows[0].Level != int(slog.LevelWarn) || rows[0].Area != "logs" ||
		!strings.Contains(rows[0].Message, "3 log lines") {
		t.Fatalf("rows %+v", rows)
	}
	if len(published) != 1 || published[0].ID != rows[0].ID {
		t.Fatalf("published %+v", published)
	}
	// The count starts again.
	sink.flush(nil)
	if rows, _ := st.ListLogs(context.Background(), store.LogQuery{}); len(rows) != 1 {
		t.Fatalf("warning written twice: %+v", rows)
	}
}

// Entries older than 14 days are deleted; newer ones stay.
func TestSinkPrune(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, false)
	st := openStore(t)
	sink := l.Attach(st, nil)
	defer l.sink.Store(nil)
	now := time.Now().UTC()
	for _, age := range []time.Duration{
		KeepFor + 24*time.Hour, // 15 days
		KeepFor + time.Hour,
		KeepFor - time.Hour,
		24 * time.Hour,
	} {
		if _, err := st.WQ.InsertLogEntry(context.Background(), dbq.InsertLogEntryParams{
			At: now.Add(-age), Level: 0, Area: "server", Code: "SYS-100", Message: age.String(), Details: "{}",
		}); err != nil {
			t.Fatal(err)
		}
	}
	sink.prune()
	rows, err := st.ListLogs(context.Background(), store.LogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, r := range rows {
		kept = append(kept, r.Message)
	}
	if len(rows) != 2 || kept[0] != (24*time.Hour).String() || kept[1] != (KeepFor-time.Hour).String() {
		t.Fatalf("kept %v", kept)
	}
	if KeepFor != 14*24*time.Hour {
		t.Fatalf("KeepFor = %v, docs/logging.md says 14 days", KeepFor)
	}
}

// When the database cannot take the lines, the failure goes to the output
// (not through slog) and nothing is published.
func TestSinkFlushFailure(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "8:1")
	var buf bytes.Buffer
	l := New(&buf, false)
	st, err := storetest.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	called := false
	sink := l.Attach(st, func([]Entry) { called = true })
	defer l.sink.Store(nil)
	sink.flush([]Entry{{At: time.Now().UTC(), Message: "lost", Details: map[string]string{}}})
	if called {
		t.Fatal("published a batch that was not stored")
	}
	if !strings.Contains(buf.String(), "<3>Error: Could not save 1 log lines for the app") || !strings.Contains(buf.String(), "[LOG-901]") {
		t.Fatalf("output %q", buf.String())
	}
	if len(sink.ch) != 0 {
		t.Fatal("the failure went back into the sink")
	}
}

// SetLevel stores the level and applies it now; the change itself is logged.
func TestSetLevelLogsChange(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, false)
	st := openStore(t)
	ctx := context.Background()
	if err := l.SetLevel(ctx, st, slog.LevelError); err != nil {
		t.Fatal(err)
	}
	if l.Level.Level() != slog.LevelError || !strings.Contains(buf.String(), "Log level changed from info to error.") {
		t.Fatalf("level %v, output %q", l.Level.Level(), buf.String())
	}
	if row, err := st.RQ.GetSetting(ctx, levelKey); err != nil || row.Value != "error" {
		t.Fatalf("setting %+v %v", row, err)
	}
	buf.Reset()
	if err := l.SetLevel(ctx, st, slog.LevelError); err != nil || buf.Len() != 0 {
		t.Fatalf("same level again: %v %q", err, buf.String())
	}
}

// Started with -debug, the level stays debug until restart: SetLevel only
// stores the choice (LOG-002) and LoadLevel does not apply it.
func TestForcedDebugKeepsLevel(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, true)
	st := openStore(t)
	ctx := context.Background()
	if err := l.SetLevel(ctx, st, slog.LevelWarn); err != nil {
		t.Fatal(err)
	}
	if l.Level.Level() != slog.LevelDebug {
		t.Fatalf("forced level changed to %v", l.Level.Level())
	}
	if !strings.Contains(buf.String(), "LOG-002") || !strings.Contains(buf.String(), "after the next restart") {
		t.Fatalf("output %q", buf.String())
	}
	if row, _ := st.RQ.GetSetting(ctx, levelKey); row.Value != "warn" {
		t.Fatalf("setting %q", row.Value)
	}
	if err := l.LoadLevel(ctx, st); err != nil || l.Level.Level() != slog.LevelDebug {
		t.Fatalf("LoadLevel on a forced logger: %v %v", err, l.Level.Level())
	}
}

// LoadLevel applies a stored level and ignores a missing or unreadable one.
func TestLoadLevel(t *testing.T) {
	var buf bytes.Buffer
	st := openStore(t)
	ctx := context.Background()
	l := New(&buf, false)
	if err := l.LoadLevel(ctx, st); err != nil || l.Level.Level() != slog.LevelInfo {
		t.Fatalf("no setting: %v %v", err, l.Level.Level())
	}
	set := func(v string) {
		t.Helper()
		if err := st.WQ.UpsertSetting(ctx, dbq.UpsertSettingParams{Key: levelKey, Value: v, UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	set("loud")
	if err := l.LoadLevel(ctx, st); err != nil || l.Level.Level() != slog.LevelInfo {
		t.Fatalf("junk setting: %v %v", err, l.Level.Level())
	}
	set("warn")
	if err := l.LoadLevel(ctx, st); err != nil || l.Level.Level() != slog.LevelWarn {
		t.Fatalf("warn setting: %v %v", err, l.Level.Level())
	}
}
