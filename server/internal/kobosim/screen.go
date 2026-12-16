package kobosim

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// The pretend Kobo's screen, drawn in text. ScreenWidth is the outer width
// including the frame.
const ScreenWidth = 46

const inner = ScreenWidth - 4 // text width inside "│ " … " │"

// Render draws the device screen for st at the given height (rows).
func Render(st Status, height int, now time.Time) []string {
	if height < 12 {
		height = 12
	}
	body := height - 2 - 4 // frame top/bottom, status bar + rule, rule + nav bar
	var lines []string
	if st.Syncing != "" {
		lines = append(lines, center("⟳ "+st.Syncing), "")
	}
	switch st.View.Screen {
	case "library":
		lines = append(lines, libraryScreen(st, body-len(lines))...)
	case "collections":
		lines = append(lines, collectionsScreen(st)...)
	case "collection":
		lines = append(lines, collectionScreen(st, body-len(lines))...)
	case "book":
		lines = append(lines, bookScreen(st)...)
	default:
		lines = append(lines, homeScreen(st, now)...)
	}
	if len(lines) > body {
		lines = lines[:body]
	}
	for len(lines) < body {
		lines = append(lines, "")
	}

	out := []string{"╭" + strings.Repeat("─", ScreenWidth-2) + "╮"}
	row := func(s string) { out = append(out, "│ "+pad(s, inner)+" │") }
	status := now.Format("15:04")
	right := "Wi-Fi ▂▄▆ 82%"
	row(status + strings.Repeat(" ", max(1, inner-width(status)-width(right))) + right)
	row(strings.Repeat("┄", inner))
	for _, l := range lines {
		row(l)
	}
	row(strings.Repeat("┄", inner))
	row(navBar(st.View.Screen))
	out = append(out, "╰"+strings.Repeat("─", ScreenWidth-2)+"╯")
	return out
}

func navBar(screen string) string {
	tab := func(name, label string) string {
		if screen == name || (name == "library" && screen == "book") || (name == "collections" && screen == "collection") {
			return "[" + label + "]"
		}
		return " " + label + " "
	}
	return center(tab("home", "Home") + "   " + tab("library", "Library") + "   " + tab("collections", "Collections"))
}

func homeScreen(st Status, now time.Time) []string {
	books := st.State.Sorted()
	if len(books) == 0 {
		return []string{"", center("Your library is empty."), "", center("Type  sync  to get your books"), center("from BookServer.")}
	}
	var out []string
	var reading []*Book
	for _, b := range books {
		if b.Status == "Reading" {
			reading = append(reading, b)
		}
	}
	sort.SliceStable(reading, func(i, j int) bool { return reading[i].Opened.After(reading[j].Opened) })
	out = append(out, "CONTINUE READING")
	if len(reading) == 0 {
		out = append(out, "  Nothing open. Try  read <#> <percent>")
	}
	for i, b := range reading {
		if i == 3 {
			out = append(out, fmt.Sprintf("  … and %d more", len(reading)-3))
			break
		}
		out = append(out, fmt.Sprintf("▣ #%d %s", b.N, b.Title))
		if a := authors(b); a != "" {
			out = append(out, "  "+a)
		}
		out = append(out, "  "+bar(b.Progress, inner-8)+fmt.Sprintf(" %3.0f%%", b.Progress))
	}
	out = append(out, "", "RECENTLY ADDED")
	recent := append([]*Book{}, books...)
	sort.SliceStable(recent, func(i, j int) bool {
		if !recent[i].Added.Equal(recent[j].Added) {
			return recent[i].Added.After(recent[j].Added)
		}
		return recent[i].N > recent[j].N
	})
	for i, b := range recent {
		if i == 5 {
			break
		}
		out = append(out, bookRow(b))
	}
	finished := 0
	for _, b := range books {
		if b.Status == "Finished" {
			finished++
		}
	}
	out = append(out, "", fmt.Sprintf("%d books · %d reading · %d finished", len(books), len(reading), finished))
	out = append(out, "Last sync: "+ago(st.State.LastSync, now))
	if st.AutoSync > 0 {
		out = append(out, fmt.Sprintf("Syncs by itself every %.0f min", st.AutoSync.Minutes()))
	}
	return out
}

func libraryScreen(st Status, rows int) []string {
	books := st.State.Sorted()
	return pagedBooks(fmt.Sprintf("LIBRARY · %d books", len(books)), books, st.View.Page, rows)
}

func pagedBooks(title string, books []*Book, page, rows int) []string {
	per := max(rows-2, 1)
	pages := max((len(books)+per-1)/per, 1)
	page = min(max(page, 1), pages)
	head := title
	if pages > 1 {
		p := fmt.Sprintf("page %d/%d", page, pages)
		head = title + strings.Repeat(" ", max(1, inner-width(title)-width(p))) + p
	}
	out := []string{head, ""}
	if len(books) == 0 {
		out = append(out, "  (no books)")
	}
	for _, b := range books[min((page-1)*per, len(books)):min(page*per, len(books))] {
		out = append(out, bookRow(b))
	}
	return out
}

// bookRow: "#12 ▶ 42% Title — Author"
func bookRow(b *Book) string {
	mark := "      "
	switch {
	case b.NeedsFile:
		mark = " ↓    "
	case b.Status == "Reading":
		mark = fmt.Sprintf(" ▶%3.0f%%", b.Progress)
	case b.Status == "Finished":
		mark = " ✓    "
	}
	s := fmt.Sprintf("%3d%s %s", b.N, mark, b.Title)
	if a := authors(b); a != "" {
		s += " — " + a
	}
	return s
}

func collectionsScreen(st Status) []string {
	tags := st.State.SortedTags()
	out := []string{fmt.Sprintf("COLLECTIONS · %d", len(tags)), ""}
	if len(tags) == 0 {
		out = append(out, "  No collections yet. Shelves on BookServer", "  show up here after a sync.")
	}
	for i, t := range tags {
		out = append(out, fmt.Sprintf("%3d  %s (%d)", i+1, t.Name, len(t.Items)))
	}
	if len(tags) > 0 {
		out = append(out, "", "Open one with  collection <#>")
	}
	return out
}

func collectionScreen(st Status, rows int) []string {
	tags := st.State.SortedTags()
	if st.View.Item < 1 || st.View.Item > len(tags) {
		return []string{"This collection is gone."}
	}
	t := tags[st.View.Item-1]
	var books []*Book
	for _, u := range t.Items {
		if b := st.State.Books[u]; b != nil {
			books = append(books, b)
		}
	}
	return pagedBooks(strings.ToUpper(t.Name), books, st.View.Page, rows)
}

func bookScreen(st Status) []string {
	b := st.State.ByN(st.View.Item)
	if b == nil {
		return []string{"This book is no longer on the device."}
	}
	var out []string
	out = append(out, wrap(b.Title, inner)...)
	if a := authors(b); a != "" {
		out = append(out, wrap("by "+a, inner)...)
	}
	if b.Series != "" {
		out = append(out, "Series: "+b.Series+" #"+b.SeriesNum)
	}
	out = append(out, "")
	switch b.Status {
	case "Reading":
		out = append(out, fmt.Sprintf("Reading  %s %3.0f%%", bar(b.Progress, inner-14), b.Progress))
	case "Finished":
		out = append(out, "Finished ✓")
	default:
		out = append(out, "Unread")
	}
	if b.Minutes > 0 {
		out = append(out, fmt.Sprintf("Time read: %dh %02dm", b.Minutes/60, b.Minutes%60))
	}
	out = append(out, "")
	switch {
	case b.Store:
		out = append(out, "Kobo store book")
	case b.FileSize > 0:
		out = append(out, fmt.Sprintf("File: %s, %s", b.Format, kb(b.FileSize)))
	default:
		out = append(out, "File: not downloaded yet")
	}
	cover := "Cover: none (the Kobo draws its own)"
	if b.CoverOK {
		cover = "Cover: ok"
	}
	out = append(out, cover)
	var in []string
	for _, t := range st.State.SortedTags() {
		for _, u := range t.Items {
			if u == b.UUID {
				in = append(in, t.Name)
				break
			}
		}
	}
	if len(in) > 0 {
		out = append(out, wrap("In: "+strings.Join(in, ", "), inner)...)
	}
	if hl := st.State.AnnotationsOf(b.UUID); len(hl) > 0 {
		out = append(out, "", fmt.Sprintf("Highlights: %d", len(hl)))
		for _, a := range hl[max(len(hl)-3, 0):] {
			text := a.Text
			if a.Type == "dogear" {
				text = "(bookmark)"
			}
			out = append(out, clip("  “"+text+"”", inner))
		}
	}
	out = append(out, "", fmt.Sprintf("read %d <percent> · finish %d", b.N, b.N), fmt.Sprintf("unread %d · remove %d", b.N, b.N),
		fmt.Sprintf("highlight %d · note %d <text> · bookmark %d", b.N, b.N, b.N))
	return out
}

// ---- text helpers ----

func authors(b *Book) string { return strings.Join(b.Authors, ", ") }

func bar(pct float64, w int) string {
	w = max(w, 4)
	full := int(pct/100*float64(w) + 0.5)
	full = min(max(full, 0), w)
	return strings.Repeat("█", full) + strings.Repeat("░", w-full)
}

func ago(t, now time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return t.Format("2 Jan 15:04")
}

func width(s string) int { return utf8.RuneCountInString(s) }

// pad cuts or fills s to exactly w runes.
func pad(s string, w int) string {
	n := width(s)
	if n > w {
		r := []rune(s)
		return string(r[:w-1]) + "…"
	}
	return s + strings.Repeat(" ", w-n)
}

func center(s string) string {
	n := width(s)
	if n >= inner {
		return s
	}
	return strings.Repeat(" ", (inner-n)/2) + s
}

func wrap(s string, w int) []string {
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		switch {
		case line == "":
			line = word
		case width(line)+1+width(word) <= w:
			line += " " + word
		default:
			out = append(out, line)
			line = word
		}
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}
