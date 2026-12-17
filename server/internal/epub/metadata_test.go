package epub_test

import (
	"reflect"
	"strings"
	"testing"

	"bookserver/internal/epub"
	"bookserver/internal/epub/epubtest"
)

// openOPF writes an EPUB with the given package document (and extra zip
// entries) and opens it.
func openOPF(t *testing.T, opf string, entries map[string]string) *epub.Book {
	t.Helper()
	b, err := epub.Open(write(t, epubtest.Package(opf, entries)))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// pkg wraps metadata children in a package document of the given version.
func pkg(version, metadata string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="` + version + `" unique-identifier="uid">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">` + metadata + `</metadata>
  <manifest/>
</package>`
}

// EPUB 2 / Calibre metadata: roles, file-as, de-duplicated authors, series
// metas, the ISBN among other identifiers, language, publisher, the
// publication date (not the modification date), description and subjects.
func TestEPUB2Metadata(t *testing.T) {
	long := strings.Repeat("x", 101)
	b := openOPF(t, pkg("2.0", `
    <dc:title>  The Dispossessed  </dc:title>
    <dc:creator opf:role="aut" opf:file-as="Le Guin, Ursula K.">Ursula K.   Le Guin</dc:creator>
    <dc:creator opf:role="edt">An Editor</dc:creator>
    <dc:creator opf:role="trl" opf:file-as="Translator, A">A Translator</dc:creator>
    <dc:creator>Second Author</dc:creator>
    <dc:creator opf:role="aut">ursula k. le guin</dc:creator>
    <dc:contributor opf:role="bkp">calibre (7.0)</dc:contributor>
    <dc:identifier opf:scheme="uuid">urn:uuid:12345678-9780-3064-0615-700000000000</dc:identifier>
    <dc:identifier opf:scheme="GOODREADS">0306406152</dc:identifier>
    <dc:identifier opf:scheme="AMAZON">9780547773742</dc:identifier>
    <dc:identifier opf:scheme="ISBN">0-306-40615-2</dc:identifier>
    <dc:language>und</dc:language>
    <dc:language>EN_us</dc:language>
    <dc:publisher>  Harper &amp;
       Row </dc:publisher>
    <dc:date opf:event="modification">2020-02-02</dc:date>
    <dc:date opf:event="publication">1974-05</dc:date>
    <dc:description>
      A &lt;b&gt;tale&lt;/b&gt;.
    </dc:description>
    <dc:subject>Science Fiction</dc:subject>
    <dc:subject>science   fiction</dc:subject>
    <dc:subject>`+long+`</dc:subject>
    <dc:subject>Utopia</dc:subject>
    <meta name="calibre:title_sort" content="Dispossessed, The"/>
    <meta name="calibre:series" content=" Hainish   Cycle "/>
    <meta name="calibre:series_index" content="5"/>`), nil)
	md := b.Metadata
	if md.Title != "The Dispossessed" || md.SortTitle != "Dispossessed, The" || md.Version != "2.0" {
		t.Errorf("title/sort/version: %q %q %q", md.Title, md.SortTitle, md.Version)
	}
	wantAuthors := []epub.Author{{Name: "Ursula K. Le Guin", FileAs: "Le Guin, Ursula K."}, {Name: "Second Author"}}
	if !reflect.DeepEqual(md.Authors, wantAuthors) {
		t.Errorf("authors: %+v, want %+v", md.Authors, wantAuthors)
	}
	if md.ISBN != "9780306406157" {
		t.Errorf("isbn: %q (only the identifier marked ISBN is one)", md.ISBN)
	}
	if md.Series != "Hainish Cycle" || md.SeriesIndex == nil || *md.SeriesIndex != 5 {
		t.Errorf("series: %q %v", md.Series, md.SeriesIndex)
	}
	if md.Language != "en-us" || md.Publisher != "Harper & Row" || md.Date != "1974-05" {
		t.Errorf("language/publisher/date: %q %q %q", md.Language, md.Publisher, md.Date)
	}
	if md.Description != "A <b>tale</b>." {
		t.Errorf("description: %q", md.Description)
	}
	if !reflect.DeepEqual(md.Subjects, []string{"Science Fiction", "Utopia"}) {
		t.Errorf("subjects: %q", md.Subjects)
	}
}

// EPUB 3 metadata: title-type refinements (subtitle listed first), roles
// and file-as as refinements, an ISBN-10 marked by identifier-type,
// belongs-to-collection of type series (a "set" is not a series).
func TestEPUB3Metadata(t *testing.T) {
	b := openOPF(t, pkg("3.0", `
    <dc:title id="sub">A Novel</dc:title>
    <meta refines="#sub" property="title-type">subtitle</meta>
    <dc:title id="main">Piranesi</dc:title>
    <meta refines="#main" property="title-type">main</meta>
    <dc:creator id="c1">Jane Translator</dc:creator>
    <meta refines="#c1" property="role" scheme="marc:relators">trl</meta>
    <dc:creator id="c2">Susanna Clarke</dc:creator>
    <meta refines="#c2" property="role" scheme="marc:relators">aut</meta>
    <meta refines="#c2" property="file-as">Clarke, Susanna</meta>
    <dc:identifier id="uid">urn:uuid:0f7a6c2e-1111-2222-3333-444455556666</dc:identifier>
    <dc:identifier id="i2">0306406152</dc:identifier>
    <meta refines="#i2" property="identifier-type" scheme="onix:codelist5">02</meta>
    <meta property="belongs-to-collection" id="set1">Best of the Decade</meta>
    <meta refines="#set1" property="collection-type">set</meta>
    <meta property="belongs-to-collection" id="ser">Standalones</meta>
    <meta refines="#ser" property="collection-type">series</meta>
    <meta refines="#ser" property="group-position">2.5</meta>
    <dc:language>de-AT</dc:language>
    <dc:date>2020-09-15T00:00:00Z</dc:date>
    <meta property="dcterms:modified">2021-01-01T00:00:00Z</meta>`), nil)
	md := b.Metadata
	if md.Title != "Piranesi" || md.Subtitle != "A Novel" || md.Version != "3.0" {
		t.Errorf("titles: %q / %q (%s)", md.Title, md.Subtitle, md.Version)
	}
	if want := []epub.Author{{Name: "Susanna Clarke", FileAs: "Clarke, Susanna"}}; !reflect.DeepEqual(md.Authors, want) {
		t.Errorf("authors: %+v", md.Authors)
	}
	if md.ISBN != "9780306406157" {
		t.Errorf("isbn: %q", md.ISBN)
	}
	if md.Series != "Standalones" || md.SeriesIndex == nil || *md.SeriesIndex != 2.5 {
		t.Errorf("series: %q %v", md.Series, md.SeriesIndex)
	}
	if md.Language != "de-at" || md.Date != "2020-09-15" {
		t.Errorf("language/date: %q %q", md.Language, md.Date)
	}
}

// A book whose only creators have other roles still gets an author (the
// first creator); with no creator at all there is none.
func TestAuthorFallback(t *testing.T) {
	b := openOPF(t, pkg("2.0", `<dc:title>T</dc:title>
    <dc:creator opf:role="edt">First Editor</dc:creator><dc:creator opf:role="ill">An Artist</dc:creator>`), nil)
	if want := []epub.Author{{Name: "First Editor"}}; !reflect.DeepEqual(b.Metadata.Authors, want) {
		t.Errorf("only editors: %+v", b.Metadata.Authors)
	}
	b = openOPF(t, pkg("2.0", `<dc:title>T</dc:title>`), nil)
	if len(b.Metadata.Authors) != 0 {
		t.Errorf("no creators: %+v", b.Metadata.Authors)
	}
}

// Series: Calibre's metas win over an EPUB 3 collection; a collection
// without a type counts as a series; a bad index gives no index.
func TestSeriesSources(t *testing.T) {
	idx := func(f float64) *float64 { return &f }
	cases := []struct {
		name, meta string
		series     string
		index      *float64
	}{
		{"calibre wins", `<meta name="calibre:series" content="Calibre Series"/><meta name="calibre:series_index" content="3"/>
			<meta property="belongs-to-collection" id="s">Other Series</meta><meta refines="#s" property="group-position">9</meta>`,
			"Calibre Series", idx(3)},
		{"untyped collection", `<meta property="belongs-to-collection" id="s">Only Series</meta><meta refines="#s" property="group-position">1</meta>`,
			"Only Series", idx(1)},
		{"bad index", `<meta name="calibre:series" content="S"/><meta name="calibre:series_index" content="first"/>`, "S", nil},
		{"negative index", `<meta name="calibre:series" content="S"/><meta name="calibre:series_index" content="-1"/>`, "S", nil},
		{"no index", `<meta name="calibre:series" content="S"/>`, "S", nil},
		{"none", ``, "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			md := openOPF(t, pkg("3.0", `<dc:title>T</dc:title>`+c.meta), nil).Metadata
			if md.Series != c.series || !reflect.DeepEqual(md.SeriesIndex, c.index) {
				t.Errorf("got %q %v, want %q %v", md.Series, md.SeriesIndex, c.series, c.index)
			}
		})
	}
}

// ISBNs come from identifiers in their usual spellings; ids of other
// schemes (and bare ISBN-10 shapes without a scheme) are never ISBNs.
func TestISBNIdentifiers(t *testing.T) {
	cases := []struct {
		name, ids, want string
	}{
		{"bare ISBN-13", `<dc:identifier>9780306406157</dc:identifier>`, "9780306406157"},
		{"bare ISBN-10 shape", `<dc:identifier>0306406152</dc:identifier>`, ""},
		{"scheme isbn lower case", `<dc:identifier opf:scheme="isbn">0306406152</dc:identifier>`, "9780306406157"},
		{"urn:isbn", `<dc:identifier>urn:isbn:0306406152</dc:identifier>`, "9780306406157"},
		{"ISBN prefix with hyphens", `<dc:identifier>ISBN 978-0-306-40615-7</dc:identifier>`, "9780306406157"},
		{"isbn: prefix", `<dc:identifier>isbn:9780306406157</dc:identifier>`, "9780306406157"},
		{"identifier-type 15", `<dc:identifier id="x">9780306406157</dc:identifier><meta refines="#x" property="identifier-type">15</meta>`, "9780306406157"},
		{"other scheme", `<dc:identifier opf:scheme="MOBI-ASIN">9780306406157</dc:identifier>`, ""},
		{"bad check digit", `<dc:identifier opf:scheme="ISBN">978-0-306-40615-8</dc:identifier>`, ""},
		{"after other ids", `<dc:identifier opf:scheme="calibre">abc</dc:identifier><dc:identifier>urn:uuid:0f7a6c2e-1111</dc:identifier>
			<dc:identifier opf:scheme="ISBN">080442957X</dc:identifier>`, "9780804429573"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := openOPF(t, pkg("2.0", `<dc:title>T</dc:title>`+c.ids), nil).Metadata.ISBN; got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// NormalizeISBN: ISBN-10 to ISBN-13 with check digits, the X check digit,
// 978/979 only, and bare ISBN-10 shapes only when trusted.
func TestNormalizeISBNMore(t *testing.T) {
	cases := []struct {
		in      string
		trusted bool
		want    string
	}{
		{"978 0 306 40615 7", false, "9780306406157"},
		{"  URN:ISBN:978-0-306-40615-7 ", false, "9780306406157"},
		{"ISBN 0-306-40615-2", false, "9780306406157"}, // "ISBN" makes it trusted
		{"isbn:0306406152", false, "9780306406157"},
		{"080442957x", true, "9780804429573"}, // lower-case check digit
		{"08044295X7", true, ""},              // X only as the check digit
		{"0306406153", true, ""},              // wrong ISBN-10 check digit
		{"979-10-90636-07-1", false, "9791090636071"},
		{"4006381333931", false, ""}, // a valid EAN-13 that is not a book
		{"9780306406158", true, ""},  // wrong ISBN-13 check digit
		{"978030640615", true, ""},   // 12 digits
		{"97803064061571", true, ""}, // 14 digits
		{"", true, ""},
	}
	for _, c := range cases {
		if got := epub.NormalizeISBN(c.in, c.trusted); got != c.want {
			t.Errorf("NormalizeISBN(%q, %v) = %q, want %q", c.in, c.trusted, got, c.want)
		}
	}
}

// NormalizeDate keeps YYYY[-MM[-DD]] and drops anything it cannot vouch for.
func TestNormalizeDateMore(t *testing.T) {
	for in, want := range map[string]string{
		"1999-12-31T23:59:59Z": "1999-12-31",
		"  2004 ":              "2004",
		"2004-05-32":           "2004-05",
		"2004-00-10":           "2004",
		"2004/05/01":           "2004",
		"3000-01-01":           "",
		"999":                  "",
		"0999":                 "",
		"abcd-01-01":           "",
	} {
		if got := epub.NormalizeDate(in); got != want {
			t.Errorf("NormalizeDate(%q) = %q, want %q", in, got, want)
		}
	}
}
