package epub_test

import (
	"image/color"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"bookserver/internal/epub"
	"bookserver/internal/epub/epubtest"
)

func write(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.epub")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCalibreEPUB2(t *testing.T) {
	cover := epubtest.JPEG(60, 90, color.RGBA{200, 30, 30, 255})
	p := write(t, epubtest.Make(epubtest.Book{
		Title: "The Left Hand of Darkness", Authors: []string{"Ursula K. Le Guin"},
		Series: "Hainish Cycle", SeriesIndex: "4.0", ISBN: "0-441-47812-3",
		Description: "<p>A <b>classic</b>.</p>", Language: "en", Date: "1969-03-01T00:00:00+00:00",
		Subjects: []string{"Science Fiction", "Classics", "science fiction"}, Cover: cover,
	}))
	b, err := epub.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	md := b.Metadata
	if md.Title != "The Left Hand of Darkness" || len(md.Authors) != 1 || md.Authors[0].Name != "Ursula K. Le Guin" {
		t.Fatalf("title/authors: %+v", md)
	}
	if md.Series != "Hainish Cycle" || md.SeriesIndex == nil || *md.SeriesIndex != 4 {
		t.Fatalf("series: %q %v", md.Series, md.SeriesIndex)
	}
	if md.ISBN != "9780441478125" {
		t.Fatalf("isbn: %q", md.ISBN)
	}
	if md.Description != "<p>A <b>classic</b>.</p>" || md.Language != "en" || md.Date != "1969-03-01" {
		t.Fatalf("desc/lang/date: %+v", md)
	}
	if !reflect.DeepEqual(md.Subjects, []string{"Science Fiction", "Classics"}) {
		t.Fatalf("subjects: %v", md.Subjects)
	}
	data, _, err := b.Cover()
	if err != nil || len(data) != len(cover) {
		t.Fatalf("cover: %v (%d bytes)", err, len(data))
	}
}

func TestEPUB3(t *testing.T) {
	p := write(t, epubtest.Make(epubtest.Book{
		Version: "3.0", Title: "Piranesi", Subtitle: "A Novel", Authors: []string{"Susanna Clarke", "Someone Else"},
		Series: "Standalones", SeriesIndex: "2.5", ISBN: "978-1-63557-563-7", Language: "EN_gb",
		Cover: epubtest.PNG(40, 60, color.White), CoverExt: "png",
	}))
	b, err := epub.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	md := b.Metadata
	if md.Title != "Piranesi" || md.Subtitle != "A Novel" || len(md.Authors) != 2 {
		t.Fatalf("%+v", md)
	}
	if md.Series != "Standalones" || *md.SeriesIndex != 2.5 || md.ISBN != "9781635575637" || md.Language != "en-gb" {
		t.Fatalf("%+v", md)
	}
	if !b.HasCover() {
		t.Fatal("cover not found")
	}
}

func TestNoCoverNoMetadata(t *testing.T) {
	p := write(t, epubtest.Make(epubtest.Book{Date: "0101-01-01T00:00:00+00:00"}))
	b, err := epub.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.HasCover() || b.Metadata.Date != "" || b.Metadata.ISBN != "" {
		t.Fatalf("%+v cover=%v", b.Metadata, b.HasCover())
	}
}

func TestNotEPUB(t *testing.T) {
	if _, err := epub.Open(write(t, []byte("hello"))); err == nil {
		t.Fatal("expected an error")
	}
}

func TestNormalizeISBN(t *testing.T) {
	cases := []struct {
		in      string
		trusted bool
		want    string
	}{
		{"978-0-441-47812-5", false, "9780441478125"},
		{"urn:isbn:0441478123", false, "9780441478125"},
		{"0441478123", true, "9780441478125"},
		{"0441478123", false, ""}, // bare ISBN-10 shapes are too common
		{"9780441478126", false, ""},
		{"080442957X", true, "9780804429573"},
		{"B00ABCDEF", true, ""},
	}
	for _, c := range cases {
		if got := epub.NormalizeISBN(c.in, c.trusted); got != c.want {
			t.Errorf("NormalizeISBN(%q, %v) = %q, want %q", c.in, c.trusted, got, c.want)
		}
	}
}

func TestNormalizeDate(t *testing.T) {
	for in, want := range map[string]string{
		"2004-05-01T00:00:00+00:00": "2004-05-01", "2004-05": "2004-05", "2004": "2004",
		"2004-13-01": "2004", "0101-01-01": "", "": "", "May 2004": "",
	} {
		if got := epub.NormalizeDate(in); got != want {
			t.Errorf("NormalizeDate(%q) = %q, want %q", in, got, want)
		}
	}
}
