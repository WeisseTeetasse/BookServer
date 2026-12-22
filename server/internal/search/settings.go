package search

import "slices"

// Setting is one server setting a person can look up. Section says which
// group of settings it is in; a UI maps it to where it shows that group
// (and Key to the control itself).
type Setting struct {
	Key          string // "<section>.<field>", the field as in the section's settings API
	Section      string // hardcoverSync | hardcoverMetadata | kobo | logs
	SectionLabel string
	Label        string
	Description  string
	Keywords     []string
}

var sectionLabels = map[string]string{
	"hardcoverSync":     "Hardcover sync",
	"hardcoverMetadata": "Book details from Hardcover",
	"kobo":              "Kobo",
	"logs":              "Activity log",
}

func setting(section, field, label, desc string, kw ...string) Setting {
	return Setting{Key: section + "." + field, Section: section, SectionLabel: sectionLabels[section],
		Label: label, Description: desc, Keywords: kw}
}

func metaField(field, label string) Setting {
	return setting("hardcoverMetadata", field, label+" from Hardcover",
		"Whether the book's "+lower(label)+" comes from Hardcover or the book file.",
		"metadata", "details", "file")
}

func lower(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]|0x20) + s[1:]
}

// Settings lists every setting the server has, by section.
var Settings = []Setting{
	setting("hardcoverSync", "enabled", "Two-way sync", "Master switch for syncing with Hardcover.", "hardcover", "on", "off", "sync"),
	setting("hardcoverSync", "status", "Reading status sync", "Which way reading statuses go between the library and Hardcover.", "want", "reading", "read", "dnf"),
	setting("hardcoverSync", "progress", "Reading progress sync", "Which way reading progress goes between the library and Hardcover.", "pages", "percent"),
	setting("hardcoverSync", "rating", "Rating sync", "Which way ratings go between the library and Hardcover.", "stars"),
	setting("hardcoverSync", "dates", "Start and finish dates sync", "Which way started and finished dates go.", "started", "finished"),
	setting("hardcoverSync", "lists", "Shelves and lists sync", "Shelves to Hardcover lists and back.", "collections"),
	setting("hardcoverSync", "statusFromHardcover", "Statuses taken from Hardcover", "Every status, or only “Read”.", "read only"),
	setting("hardcoverSync", "conflicts", "When both sides changed", "What wins when a field changed here and on Hardcover: newest, Hardcover, library, or ask.", "conflict", "conflicts", "newest wins", "ask me"),
	setting("hardcoverSync", "push", "Send changes to Hardcover", "Right away, every few minutes, or only on Sync now.", "push", "instant", "batched", "manual", "interval", "minutes"),
	setting("hardcoverSync", "addToHardcover", "Add library books to Hardcover", "Linked books on no Hardcover shelf go there as Want to read.", "want to read"),
	setting("hardcoverSync", "hardcoverOnly", "Books only on Hardcover", "List or ignore books on Hardcover shelves that are not in the library.", "one side", "missing"),
	setting("hardcoverSync", "libraryOnly", "Books not on Hardcover", "List or ignore library books not linked to Hardcover.", "one side", "unlinked"),

	metaField("title", "Title"),
	metaField("subtitle", "Subtitle"),
	metaField("authors", "Authors"),
	metaField("series", "Series"),
	metaField("cover", "Cover"),
	metaField("description", "Description"),
	metaField("pages", "Page count"),
	metaField("published", "Year"),

	setting("kobo", "proxyStore", "Kobo store", "Pass the Kobo store through, so the Kobo account, purchases and Kobo Plus keep working.", "proxy", "store", "kobo plus", "account"),
	setting("kobo", "readingMinutes", "When an opened book is being read", "How many minutes a day a book must be open on the Kobo to become Reading.", "look", "peek", "start", "threshold"),
	setting("kobo", "rereadMinutes", "When to ask about a reread", "How many minutes a day a read book must be open on the Kobo before Review asks whether you are rereading it.", "reread", "look", "again", "threshold"),

	setting("kobo", "webHighlights", "Web highlights on the Kobo", "Send highlights made in the web reader to the Kobo: none, one book's, or all.", "highlight", "highlights", "notes", "reader", "send"),

	setting("logs", "level", "Recording level", "How much the server writes to the activity log.", "log", "logging", "debug", "detailed", "errors"),
}

func settingsGroup(q string, terms []string, limit int) Group {
	g := Group{Kind: KindSetting}
	for i := range Settings {
		st := &Settings[i]
		sc := Score(q, st.Label)
		if sc == 0 {
			// Every word found among the label, section, keywords and description.
			text := st.Label + " " + st.SectionLabel + " " + st.Description
			for _, k := range st.Keywords {
				text += " " + k
			}
			if !allStop(terms) && termsIn(terms, text) == len(terms) {
				sc = 0.45
				if termsIn(terms, st.Label+" "+st.SectionLabel) == len(terms) {
					sc = 0.55
				}
			}
		}
		if sc > 0 {
			g.Hits = append(g.Hits, Hit{Kind: KindSetting, Score: sc, Setting: st})
		}
	}
	g.Total = len(g.Hits)
	slices.SortStableFunc(g.Hits, func(a, b Hit) int { return cmpDesc(a.Score, b.Score) })
	g.Hits = g.Hits[:min(limit, len(g.Hits))]
	return g
}

var stopWords = map[string]bool{"the": true, "a": true, "an": true, "of": true, "to": true, "and": true,
	"or": true, "in": true, "on": true, "is": true, "for": true, "it": true, "as": true, "at": true, "by": true}

// allStop: only short common words, too vague to search descriptions with.
func allStop(terms []string) bool {
	for _, t := range terms {
		if !stopWords[t] && len(t) > 1 {
			return false
		}
	}
	return true
}
