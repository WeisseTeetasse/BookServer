package kepub

import (
	"bytes"
	"database/sql"
	"encoding/xml"
	"io"
	"reflect"
	"strings"
	"testing"

	"bookserver/internal/store"
)

// metaElem is one child of <metadata> as an XML reader sees it.
type metaElem struct {
	Space, Local string
	Attrs        map[string]string // by local name
	Text         string
}

// readMetadata parses a package document strictly and returns the children
// of <metadata>, in order. It fails the test if the document is not
// well-formed XML.
func readMetadata(t *testing.T, opf []byte) []metaElem {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(opf))
	var out []metaElem
	depth, metaDepth := 0, -1
	var cur *metaElem
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("not well-formed: %v\n%s", err, opf)
		}
		switch e := tok.(type) {
		case xml.StartElement:
			depth++
			if e.Name.Local == "metadata" && metaDepth < 0 {
				metaDepth = depth
			} else if metaDepth > 0 && depth == metaDepth+1 {
				out = append(out, metaElem{Space: e.Name.Space, Local: e.Name.Local, Attrs: map[string]string{}})
				cur = &out[len(out)-1]
				for _, a := range e.Attr {
					cur.Attrs[a.Name.Local] = a.Value
				}
			}
		case xml.CharData:
			if cur != nil {
				cur.Text += string(e)
			}
		case xml.EndElement:
			if depth == metaDepth+1 {
				cur = nil
			}
			if depth == metaDepth {
				metaDepth = -2
			}
			depth--
		}
	}
	return out
}

func dcAll(ms []metaElem, local string) []metaElem {
	var out []metaElem
	for _, m := range ms {
		if m.Space == nsDC && m.Local == local {
			out = append(out, m)
		}
	}
	return out
}

func metaNamed(ms []metaElem, name string) []string {
	var out []string
	for _, m := range ms {
		if m.Local == "meta" && m.Attrs["name"] == name {
			out = append(out, m.Attrs["content"])
		}
	}
	return out
}

const opf3 = `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="3.0">
  <metadata xmlns:d="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
    <d:identifier id="uid">urn:uuid:0f7a6c2e-1111-2222-3333-444455556666</d:identifier>
    <d:identifier id="isbn-id">urn:isbn:978-0-306-40615-7</d:identifier>
    <meta refines="#isbn-id" property="identifier-type" scheme="onix:codelist5">15</meta>
    <d:title id="t1">Old Title</d:title>
    <meta refines="#t1" property="title-type">main</meta>
    <d:title id="t2">Old Subtitle</d:title>
    <meta refines="#t2" property="title-type">subtitle</meta>
    <d:creator id="c1">Old Author</d:creator>
    <meta refines="#c1" property="role" scheme="marc:relators">aut</meta>
    <meta refines="#c1" property="file-as">Author, Old</meta>
    <meta property="belongs-to-collection" id="s1">Old Series</meta>
    <meta refines="#s1" property="collection-type">series</meta>
    <meta refines="#s1" property="group-position">7</meta>
    <meta name="calibre:series" content="Old Calibre Series"/>
    <meta name="calibre:series_index" content="7"/>
    <meta name="calibre:title_sort" content="Title, Old"/>
    <d:language>en</d:language>
    <d:publisher>Old Publisher</d:publisher>
    <d:date>1999</d:date>
    <d:description>Old description.</d:description>
    <d:subject>Kept Subject</d:subject>
    <meta name="cover" content="cover-img"/>
    <meta property="dcterms:modified">2020-01-01T00:00:00Z</meta>
  </metadata>
  <manifest>
    <item id="cover-img" href="images/c.jpg" media-type="image/jpeg" properties="cover-image"/>
    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
  </manifest>
  <spine><itemref idref="nav"/></spine>
</package>`

// PatchOPF writes the library's metadata (escaped, as real XML), takes out
// what it replaces (titles, creators, collections, Calibre metas and the
// refinements of removed elements), keeps everything else (identifiers and
// their refinements, subjects, cover meta, dcterms:modified, manifest and
// spine byte for byte) and adds no ISBN that an identifier already carries.
func TestPatchOPFReplacesAndKeeps(t *testing.T) {
	one := 1.0
	md := Metadata{
		Title:       `Fish & Chips <Deluxe> "Edition"`,
		Authors:     []Author{{Name: `O'Brien & Sons`, FileAs: `O"Brien, & <Sons>`}, {Name: "Second Writer"}},
		Series:      "Series & Co",
		SeriesIndex: &one,
		ISBN:        "9780306406157",
		Description: `<p>Rich & "quoted"</p>`,
		Language:    "fr",
		Publisher:   "Pub <House>",
		Date:        "2001-02",
	}
	out, err := PatchOPF([]byte(opf3), md)
	if err != nil {
		t.Fatal(err)
	}
	ms := readMetadata(t, out)

	texts := func(local string) []string {
		var s []string
		for _, m := range dcAll(ms, local) {
			s = append(s, m.Text)
		}
		return s
	}
	if got := texts("title"); !reflect.DeepEqual(got, []string{md.Title}) {
		t.Errorf("titles %q", got)
	}
	creators := dcAll(ms, "creator")
	if len(creators) != 2 || creators[0].Text != md.Authors[0].Name || creators[1].Text != "Second Writer" ||
		creators[0].Attrs["role"] != "aut" || creators[0].Attrs["file-as"] != md.Authors[0].FileAs ||
		creators[1].Attrs["role"] != "aut" {
		t.Errorf("creators %+v", creators)
	}
	if _, has := creators[1].Attrs["file-as"]; has {
		t.Errorf("empty file-as written: %+v", creators[1])
	}
	for local, want := range map[string]string{"language": "fr", "publisher": md.Publisher, "date": "2001-02", "description": md.Description, "subject": "Kept Subject"} {
		if got := texts(local); !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("%s: %q, want %q", local, got, want)
		}
	}
	if got := texts("identifier"); !reflect.DeepEqual(got, []string{"urn:uuid:0f7a6c2e-1111-2222-3333-444455556666", "urn:isbn:978-0-306-40615-7"}) {
		t.Errorf("identifiers %q (the ISBN is already there, nothing added)", got)
	}
	if got := metaNamed(ms, "calibre:series"); !reflect.DeepEqual(got, []string{"Series & Co"}) {
		t.Errorf("series %q", got)
	}
	if got := metaNamed(ms, "calibre:series_index"); !reflect.DeepEqual(got, []string{"1"}) {
		t.Errorf("series index %q", got)
	}
	if got := metaNamed(ms, "calibre:title_sort"); got != nil {
		t.Errorf("title_sort kept: %q", got)
	}
	if got := metaNamed(ms, "cover"); !reflect.DeepEqual(got, []string{"cover-img"}) {
		t.Errorf("cover meta %q", got)
	}
	var refines []string
	modified := false
	for _, m := range ms {
		if m.Local != "meta" {
			continue
		}
		if r := m.Attrs["refines"]; r != "" {
			refines = append(refines, r+" "+m.Attrs["property"])
		}
		if m.Attrs["property"] == "belongs-to-collection" {
			t.Errorf("collection kept: %+v", m)
		}
		if m.Attrs["property"] == "dcterms:modified" && m.Text == "2020-01-01T00:00:00Z" {
			modified = true
		}
	}
	if !reflect.DeepEqual(refines, []string{"#isbn-id identifier-type"}) {
		t.Errorf("refinements left: %q", refines)
	}
	if !modified {
		t.Error("dcterms:modified lost")
	}
	tail := opf3[strings.Index(opf3, "<manifest>"):]
	if !strings.HasSuffix(string(out), tail) {
		t.Errorf("manifest and spine changed:\n%s", out)
	}
}

// An ISBN the identifiers don't carry is added; the other identifiers
// stay. No ISBN in the library: none added.
func TestPatchOPFAddsISBN(t *testing.T) {
	src := `<package xmlns="http://www.idpf.org/2007/opf" version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
		<dc:identifier opf:scheme="ISBN">0547773749</dc:identifier><dc:title>X</dc:title></metadata><manifest/></package>`
	out, err := PatchOPF([]byte(src), Metadata{Title: "X", ISBN: "9780306406157"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range dcAll(readMetadata(t, out), "identifier") {
		ids = append(ids, m.Text)
	}
	if !reflect.DeepEqual(ids, []string{"0547773749", "urn:isbn:9780306406157"}) {
		t.Errorf("identifiers %q", ids)
	}
	out, err = PatchOPF([]byte(src), Metadata{Title: "X"})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(dcAll(readMetadata(t, out), "identifier")); n != 1 {
		t.Errorf("%d identifiers without a library ISBN", n)
	}
}

// Patching an already patched document gives the same metadata: nothing
// is duplicated.
func TestPatchOPFTwice(t *testing.T) {
	idx := 3.5
	md := Metadata{Title: "T", Authors: []Author{{Name: "A", FileAs: "A"}}, Series: "S", SeriesIndex: &idx, ISBN: "9780306406157", Language: "de"}
	once, err := PatchOPF([]byte(opf3), md)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := PatchOPF(once, md)
	if err != nil {
		t.Fatal(err)
	}
	a, b := readMetadata(t, once), readMetadata(t, twice)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("second patch changed the metadata:\n%+v\n%+v", a, b)
	}
}

// A document without <metadata>, or one that is not XML, is an error.
func TestPatchOPFErrors(t *testing.T) {
	for _, src := range []string{"", "not xml", `<package version="3.0"><manifest/></package>`, `<package><metadata><dc:title>x</dc:title>`} {
		if out, err := PatchOPF([]byte(src), Metadata{Title: "T"}); err == nil {
			t.Errorf("PatchOPF(%q) = %q, no error", src, out)
		}
	}
}

// MetaHash is stable for equal metadata and changes when any field does.
func TestMetaHash(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	base := func() Metadata {
		return Metadata{Title: "T", Authors: []Author{{Name: "A", FileAs: "A, B"}}, Series: "S", SeriesIndex: f(1),
			ISBN: "9780306406157", Description: "D", Language: "en", Publisher: "P", Date: "2001"}
	}
	h := MetaHash(base())
	if len(h) != 32 || MetaHash(base()) != h {
		t.Fatalf("hash %q not stable", h)
	}
	changes := map[string]func(*Metadata){
		"title":        func(m *Metadata) { m.Title = "T2" },
		"author name":  func(m *Metadata) { m.Authors[0].Name = "Z" },
		"author sort":  func(m *Metadata) { m.Authors[0].FileAs = "Z" },
		"second":       func(m *Metadata) { m.Authors = append(m.Authors, Author{Name: "C"}) },
		"series":       func(m *Metadata) { m.Series = "S2" },
		"series index": func(m *Metadata) { m.SeriesIndex = f(2) },
		"no index":     func(m *Metadata) { m.SeriesIndex = nil },
		"isbn":         func(m *Metadata) { m.ISBN = "9780547773742" },
		"description":  func(m *Metadata) { m.Description = "D2" },
		"language":     func(m *Metadata) { m.Language = "de" },
		"publisher":    func(m *Metadata) { m.Publisher = "P2" },
		"date":         func(m *Metadata) { m.Date = "2002" },
	}
	for name, change := range changes {
		m := base()
		change(&m)
		if MetaHash(m) == h {
			t.Errorf("%s: hash unchanged", name)
		}
	}
}

// MetadataOf carries the library's fields (authors' sort names as file-as,
// the series index only when set) into the KEPUB metadata.
func TestMetadataOf(t *testing.T) {
	b := &store.BookMeta{Title: "T", Series: "S", SeriesIndex: sql.NullFloat64{Float64: 2, Valid: true}, ISBN: "I",
		Description: "D", Language: "en", Publisher: "P", PublishedDate: "2001-01",
		Authors: []store.MetaAuthor{{Name: "Ann Writer", SortName: "Writer, Ann"}}}
	md := MetadataOf(b)
	two := 2.0
	want := Metadata{Title: "T", Authors: []Author{{Name: "Ann Writer", FileAs: "Writer, Ann"}}, Series: "S", SeriesIndex: &two,
		ISBN: "I", Description: "D", Language: "en", Publisher: "P", Date: "2001-01"}
	if !reflect.DeepEqual(md, want) {
		t.Fatalf("got %+v\nwant %+v", md, want)
	}
	b.SeriesIndex = sql.NullFloat64{}
	if MetadataOf(b).SeriesIndex != nil {
		t.Fatal("index without a value")
	}
}

// Stale: a book needs converting when its KEPUB is missing or made from
// another EPUB, other metadata or another converter version; a failed
// conversion is not retried until one of those changes; a book without an
// EPUB never needs one.
func TestStale(t *testing.T) {
	book := func(mut func(*store.BookMeta)) *store.BookMeta {
		b := &store.BookMeta{Title: "T", Files: map[string]store.MetaFile{
			"epub":  {Path: "books/u/T.epub", SHA256: "epub-sha"},
			"kepub": {Path: "books/u/T.kepub.epub", SHA256: "kepub-sha"},
		}}
		b.Kepub = &store.KepubStatus{SourceSHA256: "epub-sha", MetaHash: MetaHash(MetadataOf(b)), Converter: ConverterVersion}
		if mut != nil {
			mut(b)
		}
		return b
	}
	cases := []struct {
		name  string
		mut   func(*store.BookMeta)
		stale bool
	}{
		{"current", nil, false},
		{"no epub", func(b *store.BookMeta) { delete(b.Files, "epub"); b.Kepub = nil }, false},
		{"never converted", func(b *store.BookMeta) { b.Kepub = nil; delete(b.Files, "kepub") }, true},
		{"other epub", func(b *store.BookMeta) { b.Files["epub"] = store.MetaFile{SHA256: "new-sha"} }, true},
		{"other metadata", func(b *store.BookMeta) { b.Title = "Renamed" }, true},
		{"other converter", func(b *store.BookMeta) { b.Kepub.Converter = "kepubify v0.0.1+bs0" }, true},
		{"kepub file gone", func(b *store.BookMeta) { delete(b.Files, "kepub") }, true},
		{"failed", func(b *store.BookMeta) { delete(b.Files, "kepub"); b.Kepub.Error = "kepubify: broken" }, false},
		{"failed, then new epub", func(b *store.BookMeta) {
			delete(b.Files, "kepub")
			b.Kepub.Error = "kepubify: broken"
			b.Files["epub"] = store.MetaFile{SHA256: "fixed-sha"}
		}, true},
		{"failed, then new metadata", func(b *store.BookMeta) {
			delete(b.Files, "kepub")
			b.Kepub.Error = "kepubify: broken"
			b.Language = "de"
		}, true},
	}
	for _, c := range cases {
		if got := Stale(book(c.mut)); got != c.stale {
			t.Errorf("%s: Stale = %v, want %v", c.name, got, c.stale)
		}
	}
}
