package kobosim

import (
	"strings"
	"testing"
)

// Every command is listed and the list fits the pane at common widths.
func TestCommandPane(t *testing.T) {
	for _, w := range []int{50, 74, 103, 150, 200} {
		lines := commandPane(w, 20)
		if len(lines) < 2 {
			t.Fatalf("width %d: no pane", w)
		}
		text := ""
		for _, l := range lines {
			plain := ansi.ReplaceAllString(l, "")
			if n := width(plain); n > w {
				t.Errorf("width %d: line is %d wide: %q", w, n, plain)
			}
			text += plain + "\n"
		}
		if w >= 74 {
			for _, c := range Commands {
				if !strings.Contains(text, c.Use) {
					t.Errorf("width %d: %q missing:\n%s", w, c.Use, text)
				}
			}
		}
	}
}

// Every listed command is one Exec knows.
func TestCommandsKnown(t *testing.T) {
	dev, err := NewDevice("t", t.TempDir(), "http://127.0.0.1:1", &Log{})
	if err != nil {
		t.Fatal(err)
	}
	s := New(dev)
	for _, c := range Commands {
		word := strings.Fields(c.Use)[0]
		if word == "quit" || word == "sync" {
			continue
		}
		if _, err := s.Exec(word, "test"); err != nil && strings.Contains(err.Error(), "unknown command") {
			t.Errorf("%s: %v", word, err)
		}
	}
}
