package kobosim

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Level of a log line.
type Level int

const (
	Info Level = iota
	Good
	Warn
	Bad
	Cmd
)

// Line is one line of the simulator's log.
type Line struct {
	At    time.Time `json:"at"`
	Level string    `json:"level"`
	Text  string    `json:"text"`
	lvl   Level
}

var levelNames = map[Level]string{Info: "info", Good: "ok", Warn: "warn", Bad: "error", Cmd: "cmd"}

// Log keeps the last lines and hands new ones to watchers (the console).
type Log struct {
	mu       sync.Mutex
	lines    []Line
	watchers []func(Line)
}

const keepLines = 1000

func (l *Log) Watch(f func(Line)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.watchers = append(l.watchers, f)
}

func (l *Log) add(lvl Level, format string, args ...any) {
	ln := Line{At: time.Now(), Level: levelNames[lvl], Text: fmt.Sprintf(format, args...), lvl: lvl}
	l.mu.Lock()
	l.lines = append(l.lines, ln)
	if len(l.lines) > keepLines {
		l.lines = l.lines[len(l.lines)-keepLines:]
	}
	ws := append([]func(Line){}, l.watchers...)
	l.mu.Unlock()
	for _, w := range ws {
		w(ln)
	}
}

func (l *Log) Infof(f string, a ...any) { l.add(Info, f, a...) }
func (l *Log) Goodf(f string, a ...any) { l.add(Good, f, a...) }
func (l *Log) Warnf(f string, a ...any) { l.add(Warn, f, a...) }
func (l *Log) Badf(f string, a ...any)  { l.add(Bad, f, a...) }

// Last returns up to n of the newest lines.
func (l *Log) Last(n int) []Line {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n <= 0 || n > len(l.lines) {
		n = len(l.lines)
	}
	return append([]Line{}, l.lines[len(l.lines)-n:]...)
}

// Problems counts warnings and errors since the given time.
func (l *Log) Problems(since time.Time) (warn, bad int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ln := range l.lines {
		if ln.At.Before(since) {
			continue
		}
		switch ln.lvl {
		case Warn:
			warn++
		case Bad:
			bad++
		}
	}
	return
}

// Format renders a line for a terminal, with colour when color is true.
func Format(ln Line, color bool) string {
	prefix := map[Level]string{Info: "  ", Good: "✓ ", Warn: "! ", Bad: "✗ ", Cmd: "▶ "}[ln.lvl]
	text := ln.At.Format("15:04:05") + " " + prefix + ln.Text
	if !color {
		return text
	}
	code := map[Level]string{Info: "", Good: "32", Warn: "33", Bad: "31", Cmd: "36;1"}[ln.lvl]
	if code == "" {
		return text
	}
	return "\x1b[" + code + "m" + strings.ReplaceAll(text, "\n", "\x1b[0m\n\x1b["+code+"m") + "\x1b[0m"
}
