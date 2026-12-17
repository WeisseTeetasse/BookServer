package logs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The API level names are debug, info, warn and error (docs/logging.md);
// they round-trip, and anything else is refused.
func TestLevelNames(t *testing.T) {
	for _, name := range []string{"debug", "info", "warn", "error"} {
		lvl, ok := ParseLevel(name)
		if !ok || LevelName(lvl) != name {
			t.Errorf("ParseLevel(%q) = %v %v, LevelName back %q", name, lvl, ok, LevelName(lvl))
		}
	}
	for _, junk := range []string{"", "INFO", "Debug", "warning", "err", "fatal", " info", "info ", "0", "verbose"} {
		if _, ok := ParseLevel(junk); ok {
			t.Errorf("ParseLevel(%q) accepted", junk)
		}
	}
	// Levels between the named ones belong to the one below.
	for lvl, want := range map[slog.Level]string{
		slog.LevelDebug - 4: "debug", slog.LevelDebug: "debug", -1: "debug",
		slog.LevelInfo: "info", 2: "info",
		slog.LevelWarn: "warn", 6: "warn",
		slog.LevelError: "error", 12: "error",
	} {
		if got := LevelName(lvl); got != want {
			t.Errorf("LevelName(%d) = %q, want %q", lvl, got, want)
		}
	}
}

// Durations in messages are readable: whole ms (100 ms steps from 10 s), µs below 1 ms.
func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                       "0s",
		1200 * time.Millisecond: "1.2s",
		340 * time.Millisecond:  "340ms",
		340*time.Millisecond + 400*time.Microsecond: "340ms",
		1234400 * time.Microsecond:                  "1.234s",
		12345678 * time.Microsecond:                 "12.3s",
		2*time.Minute + 3456*time.Millisecond:       "2m3.5s",
		999400 * time.Nanosecond:                    "999µs",
		1400 * time.Nanosecond:                      "1µs",
		10 * time.Second:                            "10s",
	} {
		if got := Duration(d); got != want {
			t.Errorf("Duration(%v) = %q, want %q", d, got, want)
		}
	}
}

// capture installs a logger with a sink that is never run, so the entries
// the handler makes can be read straight from its channel.
func capture(t *testing.T, debug bool) (*Logger, *Sink, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	l := New(&buf, debug)
	s := l.Attach(nil, nil)
	t.Cleanup(func() { l.sink.Store(nil) })
	return l, s, &buf
}

func drain(s *Sink) []Entry {
	var out []Entry
	for {
		select {
		case e := <-s.ch:
			out = append(out, e)
		default:
			return out
		}
	}
}

// The handler turns attributes into the entry: code, area, err/error, book
// and job ids, groups as "g.k", other attributes as details.
func TestHandlerEntries(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "8:1")
	_, s, buf := capture(t, false)
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.FixedZone("x", 3600))

	slog.InfoContext(WithJob(context.Background(), 7), "Imported a book.", "code", "IMP-110", "book", "42",
		"took", 1234567*time.Microsecond, "at", at, slog.Group("req", "method", "GET", "status", 200))
	slog.Error("Could not read.", "code", "SYS-900", "error", errors.New("boom"))
	slog.Warn("Something to look at:", "code", "SYS-200", "err", errors.New("disk full"), "area", "kobo")
	slog.Info("Unknown prefix.", "code", "ZZZ-1", "job", uint64(5))
	slog.InfoContext(WithJob(context.Background(), 7), "Explicit job wins.", "code", "JOB-1", "job", int64(9))
	slog.Default().With("code", "HC-110", "book", 3).WithGroup("q").Info("Grouped.", "page", 2)
	slog.Info("Repeated key.", "code", "LIB-1", "k", "a", "k", "b")
	slog.Debug("Not recorded at info level.", "code", "SYS-1")

	es := drain(s)
	if len(es) != 7 {
		t.Fatalf("got %d entries: %+v", len(es), es)
	}
	e := es[0]
	if e.Code != "IMP-110" || e.Area != "import" || e.BookID != 42 || e.JobID != 7 || e.Level != slog.LevelInfo {
		t.Errorf("entry 1: %+v", e)
	}
	wantDetails := map[string]string{"took": "1.235s", "at": "2026-12-17T09:00:00Z", "req.method": "GET", "req.status": "200"}
	if len(e.Details) != len(wantDetails) {
		t.Errorf("details %v", e.Details)
	}
	for k, v := range wantDetails {
		if e.Details[k] != v {
			t.Errorf("detail %s = %q, want %q", k, e.Details[k], v)
		}
	}
	if es[1].Message != "Could not read: boom" || es[1].Area != "server" || len(es[1].Details) != 0 {
		t.Errorf("error entry: %+v", es[1])
	}
	if es[2].Message != "Something to look at: disk full" || es[2].Area != "kobo" || es[2].Code != "SYS-200" {
		t.Errorf("area override: %+v", es[2])
	}
	if es[3].Area != "server" || es[3].JobID != 5 {
		t.Errorf("unknown prefix: %+v", es[3])
	}
	if es[4].JobID != 9 {
		t.Errorf("explicit job: %+v", es[4])
	}
	if es[5].Code != "HC-110" || es[5].Area != "hardcover" || es[5].BookID != 3 || es[5].Details["q.page"] != "2" || len(es[5].Details) != 1 {
		t.Errorf("With + WithGroup: %+v", es[5])
	}
	if es[6].Details["k"] != "b" || len(es[6].Details) != 1 {
		t.Errorf("repeated key: %+v", es[6])
	}
	for _, e := range es {
		if e.At.Location() != time.UTC || e.At.IsZero() {
			t.Errorf("time not UTC: %v", e.At)
		}
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("lines: %q", buf.String())
	}
	for i, want := range []string{
		`<6>Imported a book. [IMP-110 book=42 job=7 took=1.235s at=2026-12-17T09:00:00Z req.method=GET req.status=200]`,
		`<3>Error: Could not read: boom [SYS-900]`,
		`<4>Warning: Something to look at: disk full [SYS-200]`,
	} {
		if lines[i] != want {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, lines[i], want)
		}
	}
	if want := `<6>Grouped. [HC-110 book=3 q.page=2]`; lines[5] != want {
		t.Errorf("grouped line:\n got %s\nwant %s", lines[5], want)
	}
}

// Without the journal, a line starts with the local time and a level word;
// details with spaces or nothing in them are quoted.
func TestPlainLines(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "")
	var buf bytes.Buffer
	New(&buf, true)
	slog.Warn("Disk low.", "code", "SYS-200", "free", "1 GB", "empty", "")
	slog.Error("Broke.", "code", "SYS-900")
	slog.Info("Fine.", "code", "SYS-100")
	slog.Debug("Detail.", "code", "SYS-102")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("lines %q", buf.String())
	}
	ts := `\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} `
	for i, re := range []string{
		`^` + ts + `Warning: Disk low\. \[SYS-200 free="1 GB" empty=""\]$`,
		`^` + ts + `Error: Broke\. \[SYS-900\]$`,
		`^` + ts + `Fine\. \[SYS-100\]$`,
		`^` + ts + `debug: Detail\. \[SYS-102\]$`,
	} {
		if !regexp.MustCompile(re).MatchString(lines[i]) {
			t.Errorf("line %d %q does not match %s", i+1, lines[i], re)
		}
	}
}

// Debug lines carry journal priority 7 (docs/logging.md levels table).
func TestJournalDebugPriority(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "8:1")
	var buf bytes.Buffer
	New(&buf, true)
	slog.Debug("Every request.", "code", "HTTP-100")
	if got, want := strings.TrimSpace(buf.String()), `<7>debug: Every request. [HTTP-100]`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// Stderr writes an error line straight to the output, never to the sink.
func TestStderrBypassesSink(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "8:1")
	l, s, buf := capture(t, false)
	l.Stderr("Could not save 3 log lines for the app: disk full")
	if got := strings.TrimSpace(buf.String()); got != `<3>Error: Could not save 3 log lines for the app: disk full [LOG-901]` {
		t.Fatalf("line %q", got)
	}
	if es := drain(s); len(es) != 0 {
		t.Fatalf("Stderr reached the sink: %+v", es)
	}
}
