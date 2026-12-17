package hardcover

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

// Metadata from Hardcover (docs/hardcover.md "Metadata from Hardcover"):
// per field replace | fill | off, the file's values kept and switchable per
// book.

// metaField is one detail of a book as merge() sees it.
type metaField struct {
	name   string
	mode   func(*MetadataSettings, FieldMode)
	file   func(*fileValues)    // the file has a value
	hc     func(*Book)          // Hardcover has a value
	source func(details) string // "file", "hardcover" or what was shown
}

var metaFields = []metaField{
	{"title", func(m *MetadataSettings, v FieldMode) { m.Title = v },
		func(f *fileValues) { f.Title = "The Hobbit" },
		func(b *Book) { b.Title = "The Hobbit: or There and Back Again" },
		func(d details) string {
			return pickSource(d.Title, "The Hobbit", "The Hobbit: or There and Back Again")
		}},
	{"subtitle", func(m *MetadataSettings, v FieldMode) { m.Subtitle = v },
		func(f *fileValues) { f.Subtitle = "A Novel" },
		func(b *Book) { b.Subtitle = "There and Back Again" },
		func(d details) string { return pickSource(d.Subtitle, "A Novel", "There and Back Again") }},
	{"authors", func(m *MetadataSettings, v FieldMode) { m.Authors = v },
		func(f *fileValues) { f.Authors = []string{"J. R. R. Tolkien"} },
		func(b *Book) { b.Authors = []string{"John Ronald Reuel Tolkien"} },
		func(d details) string {
			return pickSource(strings.Join(d.Authors, "|"), "J. R. R. Tolkien", "John Ronald Reuel Tolkien")
		}},
	{"series", func(m *MetadataSettings, v FieldMode) { m.Series = v },
		func(f *fileValues) { f.Series, f.SeriesIndex = "Middle-earth", ptr(1.0) },
		func(b *Book) { b.SeriesName, b.SeriesPosition = "Legendarium", ptr(0.5) },
		func(d details) string {
			s := pickSource(d.Series, "Middle-earth", "Legendarium")
			if s == "hardcover" && (d.SeriesIndex == nil || *d.SeriesIndex != 0.5) {
				return "hardcover series with the file's number"
			}
			return s
		}},
	{"description", func(m *MetadataSettings, v FieldMode) { m.Description = v },
		func(f *fileValues) { f.Description = "<p>Own words.</p>" },
		func(b *Book) { b.Description = "Words from Hardcover." },
		func(d details) string {
			switch {
			case d.Description == "<p>Own words.</p>" || d.Description == "":
				return "file"
			case strings.Contains(d.Description, "Words from Hardcover."):
				return "hardcover"
			}
			return d.Description
		}},
	{"pages", func(m *MetadataSettings, v FieldMode) { m.Pages = v },
		func(f *fileValues) { f.Pages = 310 },
		func(b *Book) { b.Pages = 300 },
		func(d details) string {
			return map[int64]string{0: "file", 310: "file", 300: "hardcover"}[d.Pages]
		}},
	{"published", func(m *MetadataSettings, v FieldMode) { m.Published = v },
		func(f *fileValues) { f.Published = "1937-09-21" },
		func(b *Book) { b.ReleaseYear = 1951 },
		func(d details) string { return pickSource(d.Published, "1937-09-21", "1951") }},
	{"cover", func(m *MetadataSettings, v FieldMode) { m.Cover = v },
		func(f *fileValues) { f.HadCover = true },
		func(b *Book) { b.ImageURL = "https://covers.example.invalid/1.jpg" },
		func(d details) string { return d.cover }},
}

// pickSource says whose value v is ("" counts as the file's: nothing to show).
func pickSource(v, file, hc string) string {
	switch v {
	case file, "":
		return "file"
	case hc:
		return "hardcover"
	}
	return v
}

// Per metadata field: replace takes Hardcover's value, fill only when the file has none, off never.
func TestMergeFieldModes(t *testing.T) {
	for _, f := range metaFields {
		for _, mode := range []FieldMode{Replace, Fill, Off} {
			for _, fileHas := range []bool{true, false} {
				for _, hcHas := range []bool{true, false} {
					want := "file"
					switch {
					case mode == Replace && hcHas, mode == Fill && hcHas && !fileHas:
						want = "hardcover"
					}
					set := MetadataSettings{Off, Off, Off, Off, Off, Off, Off, Off}
					f.mode(&set, mode)
					fv := fileValues{Authors: []string{}}
					if fileHas {
						f.file(&fv)
					}
					var hc Book
					if hcHas {
						f.hc(&hc)
					}
					if got := f.source(merge(fv, hc, set, false)); got != want {
						t.Errorf("%s %s (file has %v, Hardcover has %v): %s, want %s", f.name, mode, fileHas, hcHas, got, want)
					}
				}
			}
		}
	}
}

// Merge guards: same-year date kept, other-language title only when confirmed, fewer authors ignored.
func TestMergeGuardsPerRule(t *testing.T) {
	set := DefaultMetadataSettings()
	d := merge(fileValues{Title: "Piranesi", Published: "2020-09-15", Authors: []string{}}, Book{Title: "Piranesi", ReleaseYear: 2020}, set, false)
	if d.Published != "2020-09-15" {
		t.Errorf("same year: %q", d.Published)
	}
	d = merge(fileValues{Title: "Der kleine Prinz", Authors: []string{}}, Book{Title: "The Little Prince"}, set, false)
	if d.Title != "Der kleine Prinz" {
		t.Errorf("automatic match, other language: %q", d.Title)
	}
	d = merge(fileValues{Title: "Der kleine Prinz", Authors: []string{}}, Book{Title: "The Little Prince"}, set, true)
	if d.Title != "The Little Prince" {
		t.Errorf("confirmed match: %q", d.Title)
	}
	d = merge(fileValues{Title: "Good Omens", Authors: []string{"Terry Pratchett", "Neil Gaiman"}}, Book{Title: "Good Omens", Authors: []string{"Neil Gaiman"}}, set, false)
	if strings.Join(d.Authors, "|") != "Terry Pratchett|Neil Gaiman" {
		t.Errorf("fewer authors on Hardcover: %v", d.Authors)
	}
}

// Stored metadata settings fall back to replace per field; unknown modes are refused.
func TestMetadataSettingsStored(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	if got := f.svc.MetadataSettings(ctx); got != DefaultMetadataSettings() {
		t.Fatalf("nothing stored: %+v", got)
	}
	execSQL(t, f.st, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)`, keyMetadata, `{"title":"off","cover":"fill"}`, t0)
	want := DefaultMetadataSettings()
	want.Title, want.Cover = Off, Fill
	if got := f.svc.MetadataSettings(ctx); got != want {
		t.Errorf("partial: %+v", got)
	}
	execSQL(t, f.st, `UPDATE settings SET value = ? WHERE key = ?`, `{"title":"maybe"}`, keyMetadata)
	if got := f.svc.MetadataSettings(ctx); got != DefaultMetadataSettings() {
		t.Errorf("unknown mode stored: %+v", got)
	}
	bad := DefaultMetadataSettings()
	bad.Pages = "sometimes"
	if _, err := f.svc.SetMetadataSettings(ctx, bad); !errors.Is(err, ErrBadSettings) {
		t.Errorf("unknown mode accepted: %v", err)
	}
	offTitle := DefaultMetadataSettings()
	offTitle.Title = Off
	if j, err := f.svc.SetMetadataSettings(ctx, offTitle); err != nil {
		t.Fatal(err)
	} else if j == nil {
		t.Error("a change of settings starts no job")
	}
	if j, err := f.svc.SetMetadataSettings(ctx, offTitle); err != nil || j != nil {
		t.Errorf("unchanged settings: job %v err %v", j, err)
	}
}

// Each linked book can keep its file's details or take Hardcover's, switchable both ways.
func TestMetadataSourcePerBook(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	f.linked(t, 1, 100, 200)
	execSQL(t, f.st, `UPDATE hc_books SET title = 'Book 1', subtitle = 'As Hardcover Has It' WHERE id = 100`)
	subtitle := func() string {
		var s sql.NullString
		if err := f.st.R.QueryRow(`SELECT subtitle FROM books WHERE id = 1`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s.String
	}
	set := f.svc.MetadataSettings(ctx)

	if _, err := f.svc.SetMetadataSource(ctx, 1, "file"); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.svc.applyOne(ctx, 1, set, true); err != nil || changed {
		t.Fatalf("apply with the file's details chosen: changed %v %v", changed, err)
	}
	if s := subtitle(); s != "" || f.svc.MetadataSource(ctx, 1) != "file" {
		t.Fatalf("file's details: subtitle %q source %s", s, f.svc.MetadataSource(ctx, 1))
	}

	if _, err := f.svc.SetMetadataSource(ctx, 1, "hardcover"); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.svc.applyOne(ctx, 1, set, true); err != nil || !changed {
		t.Fatalf("apply Hardcover's: changed %v %v", changed, err)
	}
	if s := subtitle(); s != "As Hardcover Has It" || f.svc.MetadataSource(ctx, 1) != "hardcover" {
		t.Fatalf("Hardcover's details: subtitle %q source %s", s, f.svc.MetadataSource(ctx, 1))
	}

	if _, err := f.svc.SetMetadataSource(ctx, 1, "both"); !errors.Is(err, ErrBadSettings) {
		t.Errorf("unknown source: %v", err)
	}
	if _, err := f.svc.SetMetadataSource(ctx, 99, "file"); err == nil {
		t.Error("unknown book accepted")
	}
}
