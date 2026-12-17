package kobosim

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A fixed clock: the screen and the log never read the wall clock in these tests.
var now = time.Date(2026, 3, 14, 20, 6, 0, 0, time.UTC)

// testState is a device with books in every state, two collections and
// highlights.
func testState() State {
	st := State{Books: map[string]*Book{}, Tags: map[string]*Tag{}, Annotations: map[string]*Annotation{}, LastSync: now.Add(-5 * time.Minute)}
	add := func(b *Book) { st.Books[b.UUID] = b }
	add(&Book{N: 1, UUID: "u1", Title: "Reading One", Authors: []string{"Ann Writer"}, Status: "Reading", Progress: 42,
		Added: now.Add(-10 * time.Hour), Opened: now.Add(-1 * time.Hour), Format: "KEPUB", FileSize: 1536 << 10, CoverOK: true,
		Series: "Saga", SeriesNum: "2", Minutes: 65})
	add(&Book{N: 2, UUID: "u2", Title: "Reading Two", Authors: []string{"Bo Author", "Cy Author"}, Status: "Reading", Progress: 7,
		Added: now.Add(-9 * time.Hour), Opened: now.Add(-2 * time.Hour)})
	add(&Book{N: 3, UUID: "u3", Title: "Finished Three", Status: "Finished", Progress: 100, Added: now.Add(-8 * time.Hour)})
	add(&Book{N: 4, UUID: "u4", Title: "Waiting Four", Status: "ReadyToRead", NeedsFile: true, Added: now.Add(-7 * time.Hour)})
	add(&Book{N: 5, UUID: "u5", Title: "Store Five", Store: true, Status: "ReadyToRead", Added: now.Add(-6 * time.Hour)})
	add(&Book{N: 6, UUID: "u6", Title: "Reading Six", Status: "Reading", Progress: 90, Added: now.Add(-5 * time.Hour), Opened: now.Add(-3 * time.Hour)})
	add(&Book{N: 7, UUID: "u7", Title: "Reading Seven", Status: "Reading", Progress: 1, Added: now.Add(-4 * time.Hour), Opened: now.Add(-4 * time.Hour)})
	st.Tags["t1"] = &Tag{ID: "t1", Name: "zebra shelf", Items: []string{"u1"}}
	st.Tags["t2"] = &Tag{ID: "t2", Name: "Apple shelf", Items: []string{"u3", "gone-uuid", "u1"}}
	for i, text := range []string{"First words.", "Second words.", "", "Fourth words."} {
		a := &Annotation{ID: fmt.Sprintf("a%d-0000-0000", i), Book: "u1", Type: "highlight", Text: text, Modified: now.Add(time.Duration(i) * time.Minute)}
		if text == "" {
			a.Type = "dogear"
		}
		st.Annotations[a.ID] = a
	}
	return st
}

func screenText(lines []string) string { return strings.Join(lines, "\n") }

// Render always draws a frame of the screen width and the asked height
// (at least 12 rows), with the time, and marks the current tab.
func TestRenderFrame(t *testing.T) {
	for _, screen := range []string{"home", "library", "collections", "collection", "book", "unknown"} {
		for _, h := range []int{3, 12, 30} {
			st := Status{State: testState(), View: View{Screen: screen, Page: 1, Item: 1}}
			lines := Render(st, h, now)
			if want := max(h, 12); len(lines) != want {
				t.Errorf("%s/%d: %d lines, want %d", screen, h, len(lines), want)
			}
			for i, l := range lines {
				if width(l) != ScreenWidth {
					t.Errorf("%s/%d: line %d is %d wide: %q", screen, h, i, width(l), l)
				}
			}
			if !strings.HasPrefix(lines[0], "╭") || !strings.HasPrefix(lines[len(lines)-1], "╰") || !strings.Contains(lines[1], "20:06") {
				t.Errorf("%s/%d: frame %q … %q", screen, h, lines[1], lines[len(lines)-1])
			}
		}
	}
	tab := map[string]string{"home": "[Home]", "library": "[Library]", "book": "[Library]", "collections": "[Collections]", "collection": "[Collections]"}
	for screen, want := range tab {
		lines := Render(Status{State: testState(), View: View{Screen: screen, Page: 1, Item: 1}}, 20, now)
		nav := lines[len(lines)-2]
		if !strings.Contains(nav, want) || strings.Count(nav, "[") != 1 {
			t.Errorf("%s: nav bar %q", screen, nav)
		}
	}
	// A sync in progress is shown at the top.
	lines := Render(Status{State: testState(), View: View{Screen: "home"}, Syncing: "Downloading 3 of 9"}, 20, now)
	if !strings.Contains(lines[3], "⟳ Downloading 3 of 9") {
		t.Errorf("syncing: %q", lines[3])
	}
}

// Home: books being read (most recently opened first, three at most),
// recently added books, the counts, the last sync and automatic sync.
func TestHomeScreen(t *testing.T) {
	st := testState()
	lines := homeScreen(Status{State: st, AutoSync: 15 * time.Minute}, now)
	text := screenText(lines)
	order := []string{"CONTINUE READING", "#1 Reading One", "Ann Writer", "#2 Reading Two", "Bo Author, Cy Author", "#6 Reading Six",
		"… and 1 more", "RECENTLY ADDED", "Reading Seven", "Reading Six", "Store Five", "Waiting Four", "Finished Three",
		"7 books · 4 reading · 1 finished", "Last sync: 5 min ago", "Syncs by itself every 15 min"}
	pos := 0
	for _, want := range order {
		i := strings.Index(text[pos:], want)
		if i < 0 {
			t.Fatalf("%q missing or out of order:\n%s", want, text)
		}
		pos += i + len(want)
	}
	if strings.Contains(text, "#7 Reading Seven") || strings.Contains(text, "Reading Two —") {
		t.Errorf("too many books shown:\n%s", text)
	}
	if !strings.Contains(text, bar(42, inner-8)+"  42%") {
		t.Errorf("progress bar missing:\n%s", text)
	}

	empty := screenText(homeScreen(Status{State: State{Books: map[string]*Book{}}}, now))
	if !strings.Contains(empty, "Your library is empty.") {
		t.Errorf("empty: %s", empty)
	}
	none := State{Books: map[string]*Book{"x": {N: 1, UUID: "x", Title: "Unread", Status: "ReadyToRead"}}}
	if text := screenText(homeScreen(Status{State: none}, now)); !strings.Contains(text, "Nothing open.") || !strings.Contains(text, "Last sync: never") {
		t.Errorf("nothing open:\n%s", text)
	}
}

// The library is paged to fit the screen; the page number is shown and
// kept in range; rows mark reading, finished and not yet downloaded books.
func TestLibraryPaging(t *testing.T) {
	st := State{Books: map[string]*Book{}}
	for i := 1; i <= 30; i++ {
		st.Books[fmt.Sprint(i)] = &Book{N: i, UUID: fmt.Sprint(i), Title: fmt.Sprintf("Book %02d", i)}
	}
	// 20 rows: 14 for the screen body, a title and a blank line, 12 books a page.
	lines := libraryScreen(Status{State: st, View: View{Screen: "library", Page: 2}}, 14)
	if !strings.HasPrefix(lines[0], "LIBRARY · 30 books") || !strings.HasSuffix(lines[0], "page 2/3") || width(lines[0]) != inner {
		t.Fatalf("header %q", lines[0])
	}
	if len(lines) != 14 || !strings.Contains(lines[2], "Book 13") || !strings.Contains(lines[13], "Book 24") {
		t.Fatalf("page 2: %q", lines)
	}
	if last := libraryScreen(Status{State: st, View: View{Page: 99}}, 14); !strings.HasSuffix(last[0], "page 3/3") || len(last) != 2+6 {
		t.Fatalf("past the end: %q", last)
	}
	if first := libraryScreen(Status{State: st, View: View{Page: -3}}, 14); !strings.HasSuffix(first[0], "page 1/3") {
		t.Fatalf("before the start: %q", first[0])
	}
	if one := libraryScreen(Status{State: State{}}, 14); !reflect.DeepEqual(one, []string{"LIBRARY · 0 books", "", "  (no books)"}) {
		t.Fatalf("no books: %q", one)
	}

	rows := map[string]*Book{
		" 12 ▶ 42% Title — A, B": {N: 12, Title: "Title", Authors: []string{"A", "B"}, Status: "Reading", Progress: 42},
		"  3 ✓     Done":         {N: 3, Title: "Done", Status: "Finished"},
		"  4 ↓     Later":        {N: 4, Title: "Later", NeedsFile: true, Status: "Reading"},
		"  5       Plain":        {N: 5, Title: "Plain", Status: "ReadyToRead"},
	}
	for want, b := range rows {
		if got := bookRow(b); got != want {
			t.Errorf("bookRow = %q, want %q", got, want)
		}
	}
}

// Collections are listed by name (case ignored) with their sizes; a
// collection shows the books on the device only; one that is gone says so.
func TestCollectionScreens(t *testing.T) {
	st := testState()
	text := screenText(collectionsScreen(Status{State: st}))
	if !strings.Contains(text, "COLLECTIONS · 2") || strings.Index(text, "1  Apple shelf (3)") > strings.Index(text, "2  zebra shelf (1)") ||
		!strings.Contains(text, "Open one with  collection <#>") {
		t.Errorf("collections:\n%s", text)
	}
	if text := screenText(collectionsScreen(Status{State: State{}})); !strings.Contains(text, "No collections yet.") {
		t.Errorf("none:\n%s", text)
	}
	lines := collectionScreen(Status{State: st, View: View{Screen: "collection", Page: 1, Item: 1}}, 14)
	if lines[0] != "APPLE SHELF" || len(lines) != 4 || !strings.Contains(lines[2], "Finished Three") || !strings.Contains(lines[3], "Reading One") {
		t.Errorf("collection: %q", lines)
	}
	for _, item := range []int{0, 3} {
		if got := collectionScreen(Status{State: st, View: View{Item: item}}, 14); !reflect.DeepEqual(got, []string{"This collection is gone."}) {
			t.Errorf("item %d: %q", item, got)
		}
	}
}

// A book's page: title, authors, series, reading state, time read, file,
// cover, collections it is in, its last three highlights (a bookmark says
// so) and the commands for it.
func TestBookScreen(t *testing.T) {
	st := testState()
	text := screenText(bookScreen(Status{State: st, View: View{Screen: "book", Item: 1}}))
	for _, want := range []string{"Reading One", "by Ann Writer", "Series: Saga #2", "Reading  ", " 42%", "Time read: 1h 05m",
		"File: KEPUB, 1.5 MB", "Cover: ok", "In: Apple shelf, zebra shelf", "Highlights: 4", "“Second words.”", "“(bookmark)”",
		"“Fourth words.”", "read 1 <percent> · finish 1", "unread 1 · remove 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q missing:\n%s", want, text)
		}
	}
	if strings.Contains(text, "First words.") {
		t.Errorf("more than three highlights:\n%s", text)
	}
	for n, want := range map[int][]string{
		3: {"Finished ✓", "File: not downloaded yet", "Cover: none"},
		5: {"Unread", "Kobo store book"},
	} {
		text := screenText(bookScreen(Status{State: st, View: View{Item: n}}))
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("book %d: %q missing:\n%s", n, w, text)
			}
		}
	}
	if got := bookScreen(Status{State: st, View: View{Item: 99}}); !reflect.DeepEqual(got, []string{"This book is no longer on the device."}) {
		t.Errorf("gone: %q", got)
	}
	long := State{Books: map[string]*Book{"l": {N: 1, UUID: "l", Title: strings.Repeat("Word ", 20)}}}
	for _, l := range bookScreen(Status{State: long, View: View{Item: 1}}) {
		if width(l) > inner {
			t.Errorf("line wider than the screen: %q", l)
		}
	}
}

// Text helpers: bars, padding, centring, wrapping, clipping, sizes, times.
func TestTextHelpers(t *testing.T) {
	for _, c := range []struct {
		pct  float64
		w    int
		want string
	}{
		{42, 10, "████░░░░░░"}, {0, 5, "░░░░░"}, {100, 5, "█████"}, {-5, 4, "░░░░"}, {150, 4, "████"}, {50, 2, "██░░"},
	} {
		if got := bar(c.pct, c.w); got != c.want {
			t.Errorf("bar(%v, %d) = %q, want %q", c.pct, c.w, got, c.want)
		}
	}
	if got := pad("abc", 5); got != "abc  " {
		t.Errorf("pad short: %q", got)
	}
	if got := pad("abcdef", 4); got != "abc…" {
		t.Errorf("pad long: %q", got)
	}
	if got := pad("äöü", 3); got != "äöü" {
		t.Errorf("pad runes: %q", got)
	}
	if got := center("ab"); got != strings.Repeat(" ", (inner-2)/2)+"ab" {
		t.Errorf("center: %q", got)
	}
	if long := strings.Repeat("x", inner+3); center(long) != long {
		t.Error("center of a long line changed it")
	}
	if got := wrap("one two three four", 9); !reflect.DeepEqual(got, []string{"one two", "three", "four"}) {
		t.Errorf("wrap: %q", got)
	}
	if got := wrap("supercalifragilistic is long", 8); !reflect.DeepEqual(got, []string{"supercalifragilistic", "is long"}) {
		t.Errorf("wrap long word: %q", got)
	}
	if got := wrap("   ", 8); got != nil {
		t.Errorf("wrap blank: %q", got)
	}
	if got := clip("hello", 3); got != "he…" {
		t.Errorf("clip: %q", got)
	}
	if got := clip("hi", 3); got != "hi" {
		t.Errorf("clip short: %q", got)
	}
	for n, want := range map[int64]string{0: "0 KB", 1: "1 KB", 1024: "1 KB", 1025: "2 KB", 1 << 20: "1.0 MB", 7<<20 + 1<<19: "7.5 MB"} {
		if got := kb(n); got != want {
			t.Errorf("kb(%d) = %q, want %q", n, got, want)
		}
	}
	if short("1234567890ab") != "12345678" || short("abc") != "abc" {
		t.Error("short")
	}
	for d, want := range map[time.Duration]string{30 * time.Second: "just now", 5 * time.Minute: "5 min ago", 3 * time.Hour: "3 h ago"} {
		if got := ago(now.Add(-d), now); got != want {
			t.Errorf("ago(%v) = %q, want %q", d, got, want)
		}
	}
	if got := ago(time.Date(2026, 3, 10, 9, 5, 0, 0, time.UTC), now); got != "10 Mar 09:05" {
		t.Errorf("ago days: %q", got)
	}
	if got := ago(time.Time{}, now); got != "never" {
		t.Errorf("ago zero: %q", got)
	}
	if statusWord("Reading") != "reading" || statusWord("Finished") != "finished" || statusWord("ReadyToRead") != "unread" {
		t.Error("statusWord")
	}
	if progressWord(&Book{Status: "Reading", Progress: 41.6}) != " (42%)" || progressWord(&Book{Status: "Finished", Progress: 100}) != "" {
		t.Error("progressWord")
	}
	if got := bookLine(&Book{N: 3, Title: "T", Authors: []string{"A", "B"}}); got != `#3 "T" by A, B` {
		t.Errorf("bookLine: %q", got)
	}
	if got := describe(SyncResult{New: 1}, SyncResult{New: 3, Removed: 1, Tags: 1, Store: 2}); got != "2 new books, 1 removed book, 1 collection change, 2 Kobo store entries." {
		t.Errorf("describe: %q", got)
	}
	if got := describe(SyncResult{}, SyncResult{}); got != "nothing new." {
		t.Errorf("describe nothing: %q", got)
	}
}

// wrapHard keeps every line within the width, breaks at spaces where it
// can, indents continuation lines, and loses no words.
func TestWrapHard(t *testing.T) {
	s := "The quick brown fox jumps over the lazy dog and keeps running far away into the woods."
	for _, w := range []int{12, 20, 40} {
		lines := wrapHard(s, w, 4)
		for i, l := range lines {
			if width(l) > w {
				t.Errorf("w=%d: line %q too wide", w, l)
			}
			if i > 0 && w >= 14 && !strings.HasPrefix(l, "    ") {
				t.Errorf("w=%d: continuation %q not indented", w, l)
			}
		}
		if got := strings.Fields(strings.Join(lines, " ")); !reflect.DeepEqual(got, strings.Fields(s)) {
			t.Errorf("w=%d: words changed: %q", w, lines)
		}
	}
	if got := wrapHard("abcdefghijklmnop", 5, 0); !reflect.DeepEqual(got, []string{"abcde", "fghij", "klmno", "p"}) {
		t.Errorf("no spaces: %q", got)
	}
	if firstWord("  sync now") != "sync" || firstWord("") != "" {
		t.Error("firstWord")
	}
	if colorize(Info, "x") != "x" || colorize(Bad, "x") != "\x1b[31mx\x1b[0m" {
		t.Error("colorize")
	}
}

// Format: time, a mark per level, and colour (on every line of a
// multi-line text) only when asked and only for marked levels.
func TestFormat(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	cases := []struct {
		lvl   Level
		color bool
		want  string
	}{
		{Info, false, "03:04:05   hello"},
		{Good, false, "03:04:05 ✓ hello"},
		{Warn, false, "03:04:05 ! hello"},
		{Bad, false, "03:04:05 ✗ hello"},
		{Cmd, false, "03:04:05 ▶ hello"},
		{Info, true, "03:04:05   hello"},
		{Bad, true, "\x1b[31m03:04:05 ✗ hello\x1b[0m"},
	}
	for _, c := range cases {
		if got := Format(Line{At: at, Text: "hello", lvl: c.lvl}, c.color); got != c.want {
			t.Errorf("Format(%v, %v) = %q, want %q", c.lvl, c.color, got, c.want)
		}
	}
	if got := Format(Line{At: at, Text: "a\nb", lvl: Warn}, true); got != "\x1b[33m03:04:05 ! a\x1b[0m\n\x1b[33mb\x1b[0m" {
		t.Errorf("multi-line: %q", got)
	}
}

// The log keeps the newest 1000 lines with their level names, hands each
// new line to watchers, and counts warnings and errors since a time.
func TestLog(t *testing.T) {
	var l Log
	var seen []string
	l.Watch(func(ln Line) { seen = append(seen, ln.Level+":"+ln.Text) })
	start := time.Now()
	l.Infof("i %d", 1)
	l.Goodf("g")
	l.Warnf("w")
	l.Badf("b")
	l.add(Cmd, "c")
	if want := []string{"info:i 1", "ok:g", "warn:w", "error:b", "cmd:c"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("watched %q", seen)
	}
	if last := l.Last(2); len(last) != 2 || last[0].Text != "b" || last[1].Text != "c" {
		t.Fatalf("Last(2) = %+v", last)
	}
	if all := l.Last(0); len(all) != 5 {
		t.Fatalf("Last(0) = %d lines", len(all))
	}
	if w, b := l.Problems(start); w != 1 || b != 1 {
		t.Fatalf("problems %d %d", w, b)
	}
	if w, b := l.Problems(time.Now().Add(time.Hour)); w != 0 || b != 0 {
		t.Fatalf("problems later %d %d", w, b)
	}
	for i := 0; i < 1100; i++ {
		l.Infof("n%d", i)
	}
	if all := l.Last(5000); len(all) != 1000 || all[999].Text != "n1099" {
		t.Fatalf("kept %d lines, last %q", len(all), all[len(all)-1].Text)
	}
}
