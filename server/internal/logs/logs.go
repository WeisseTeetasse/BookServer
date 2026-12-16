// Package logs is the server's logging: readable lines to stderr (journald
// on the server host) and the same entries into SQLite for the app's log page.
//
// Write log lines with the standard log/slog functions. Every message is a
// sentence a person can read without knowing the code; add a "code" attribute
// that names the exact call site, so a line can be traced back with grep:
//
//	slog.Info(fmt.Sprintf("Imported %q.", title), "code", "IMP-110", "book", id)
//	slog.Warn("Could not make the KEPUB", "code", "KEP-210", "book", id, "err", err)
//
// Codes are AREA-NNN; the prefix decides the area shown in the app (see
// Areas). Each code is used in exactly one place (a test checks this).
// Attributes with special meaning: "code", "err" (appended to the message),
// "book" and "job" (ids, filterable in the app), "area" (overrides the area
// from the code). Everything else becomes a detail.
package logs

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// KeepFor is how long entries stay in the database.
const KeepFor = 14 * 24 * time.Hour

// Area is a part of the server, for filtering.
type Area struct {
	ID     string
	Label  string
	Prefix string // code prefix
}

// Areas in the order the app lists them.
var Areas = []Area{
	{"server", "Server", "SYS"},
	{"http", "Web requests", "HTTP"},
	{"jobs", "Jobs", "JOB"},
	{"import", "Import", "IMP"},
	{"kepub", "KEPUB", "KEP"},
	{"thumbnails", "Thumbnails", "THM"},
	{"palette", "Cover colours", "PAL"},
	{"library", "Library", "LIB"},
	{"review", "Review", "REV"},
	{"hardcover", "Hardcover", "HC"},
	{"sync", "Hardcover sync", "HCS"},
	{"kobo", "Kobo", "KOB"},
	{"highlights", "Highlights", "HIL"},
	{"search", "Search", "SRC"},
	{"logs", "Log", "LOG"},
}

func areaOf(code string) string {
	prefix, _, _ := strings.Cut(code, "-")
	for _, a := range Areas {
		if a.Prefix == prefix {
			return a.ID
		}
	}
	return "server"
}

// Entry is one log line as stored and shown in the app.
type Entry struct {
	ID      int64
	At      time.Time
	Level   slog.Level
	Area    string
	Code    string
	Message string // with the error appended
	BookID  int64
	JobID   int64
	Details map[string]string
}

// LevelName is the API name of a level: debug, info, warn or error.
func LevelName(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "error"
	case l >= slog.LevelWarn:
		return "warn"
	case l >= slog.LevelInfo:
		return "info"
	default:
		return "debug"
	}
}

// ParseLevel reads an API level name.
func ParseLevel(s string) (slog.Level, bool) {
	switch s {
	case "debug":
		return slog.LevelDebug, true
	case "info":
		return slog.LevelInfo, true
	case "warn":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	}
	return 0, false
}

// Logger owns the level and where entries go. One per process.
type Logger struct {
	Level  *slog.LevelVar
	Forced bool // started with -debug: the level stays debug

	out     io.Writer
	outMu   sync.Mutex
	journal bool // stderr is journald: no timestamps, priority prefixes
	sink    atomic.Pointer[Sink]
}

// New makes the logger and installs it as slog's default.
func New(out io.Writer, debug bool) *Logger {
	l := &Logger{Level: new(slog.LevelVar), Forced: debug, out: out}
	// systemd sets JOURNAL_STREAM when stderr goes to the journal; it adds
	// the time itself and reads "<N>" prefixes as the priority.
	l.journal = os.Getenv("JOURNAL_STREAM") != ""
	if debug {
		l.Level.Set(slog.LevelDebug)
	}
	slog.SetDefault(slog.New(&handler{l: l}))
	return l
}

type handler struct {
	l      *Logger
	attrs  []slog.Attr
	prefix string // group prefix for later attributes
}

func (h *handler) Enabled(_ context.Context, lvl slog.Level) bool { return lvl >= h.l.Level.Level() }

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	n := *h
	n.attrs = append(append([]slog.Attr{}, h.attrs...), prefixed(h.prefix, as)...)
	return &n
}

func (h *handler) WithGroup(name string) slog.Handler {
	n := *h
	n.prefix = h.prefix + name + "."
	return &n
}

func prefixed(prefix string, as []slog.Attr) []slog.Attr {
	if prefix == "" {
		return as
	}
	out := make([]slog.Attr, len(as))
	for i, a := range as {
		out[i] = slog.Attr{Key: prefix + a.Key, Value: a.Value}
	}
	return out
}

type jobKey struct{}

// WithJob marks ctx as belonging to a job: lines logged with
// slog.InfoContext(ctx, ...) and friends carry the job id.
func WithJob(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, jobKey{}, id)
}

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	e := Entry{At: r.Time.UTC(), Level: r.Level, Message: r.Message, Details: map[string]string{}}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	var errText, area string
	var order []string // detail keys in the order given
	add := func(a slog.Attr) {
		a.Value = a.Value.Resolve()
		if a.Equal(slog.Attr{}) {
			return
		}
		if a.Value.Kind() == slog.KindGroup {
			for _, g := range a.Value.Group() {
				order = append(order, a.Key+"."+g.Key)
				e.Details[a.Key+"."+g.Key] = valueText(g.Value)
			}
			return
		}
		switch a.Key {
		case "code":
			e.Code = a.Value.String()
		case "err", "error":
			errText = valueText(a.Value)
		case "area":
			area = a.Value.String()
		case "book":
			e.BookID = intOf(a.Value)
		case "job":
			e.JobID = intOf(a.Value)
		default:
			if _, seen := e.Details[a.Key]; !seen {
				order = append(order, a.Key)
			}
			e.Details[a.Key] = valueText(a.Value)
		}
	}
	for _, a := range h.attrs {
		add(a)
	}
	r.Attrs(func(a slog.Attr) bool {
		for _, p := range prefixed(h.prefix, []slog.Attr{a}) {
			add(p)
		}
		return true
	})
	if e.JobID == 0 && ctx != nil {
		if id, ok := ctx.Value(jobKey{}).(int64); ok {
			e.JobID = id
		}
	}
	if errText != "" {
		e.Message = strings.TrimRight(e.Message, ".:") + ": " + errText
	}
	e.Area = area
	if e.Area == "" {
		e.Area = areaOf(e.Code)
	}

	h.l.write(e, order)
	if s := h.l.sink.Load(); s != nil {
		s.add(e)
	}
	return nil
}

// write prints one readable line: the sentence first, then in brackets the
// code and ids for tracing, e.g.
//
//	Imported "Dune" by Frank Herbert. [IMP-110 book=42 job=7]
func (l *Logger) write(e Entry, order []string) {
	var b strings.Builder
	if l.journal {
		b.WriteString(map[string]string{"error": "<3>", "warn": "<4>", "info": "<6>", "debug": "<7>"}[LevelName(e.Level)])
	} else {
		b.WriteString(e.At.Local().Format("2006-01-02 15:04:05 "))
	}
	switch LevelName(e.Level) {
	case "error":
		b.WriteString("Error: ")
	case "warn":
		b.WriteString("Warning: ")
	case "debug":
		b.WriteString("debug: ")
	}
	b.WriteString(e.Message)
	if tail := e.trace(order); tail != "" {
		b.WriteString(" [" + tail + "]")
	}
	b.WriteByte('\n')
	l.outMu.Lock()
	_, _ = io.WriteString(l.out, b.String())
	l.outMu.Unlock()
}

// trace is the bracketed part of a line: code, ids and details.
func (e Entry) trace(order []string) string {
	var parts []string
	if e.Code != "" {
		parts = append(parts, e.Code)
	}
	if e.BookID != 0 {
		parts = append(parts, "book="+strconv.FormatInt(e.BookID, 10))
	}
	if e.JobID != 0 {
		parts = append(parts, "job="+strconv.FormatInt(e.JobID, 10))
	}
	for _, k := range order {
		v := e.Details[k]
		if strings.ContainsAny(v, " \t\n\"=") || v == "" {
			v = strconv.Quote(v)
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, " ")
}

func valueText(v slog.Value) string {
	switch v.Kind() {
	case slog.KindDuration:
		return roundDuration(v.Duration()).String()
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339)
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			return err.Error()
		}
		return fmt.Sprint(v.Any())
	}
	return v.String()
}

func roundDuration(d time.Duration) time.Duration {
	switch {
	case d >= 10*time.Second:
		return d.Round(100 * time.Millisecond)
	case d >= time.Millisecond:
		return d.Round(time.Millisecond)
	}
	return d.Round(time.Microsecond)
}

func intOf(v slog.Value) int64 {
	switch v.Kind() {
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return int64(v.Uint64())
	}
	n, _ := strconv.ParseInt(v.String(), 10, 64)
	return n
}

// Duration is a readable duration for messages ("1.2s", "340ms").
func Duration(d time.Duration) string { return roundDuration(d).String() }

// Stderr writes straight to the output, bypassing slog. Used where logging
// through slog could loop (the database sink failing).
func (l *Logger) Stderr(msg string) {
	l.write(Entry{At: time.Now().UTC(), Level: slog.LevelError, Message: msg, Code: "LOG-901"}, nil)
}
