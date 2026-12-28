package kepub

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bookserver/internal/epub/epubtest"
)

const opf2 = `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uid" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
    <dc:identifier id="uid">urn:uuid:1234</dc:identifier>
    <dc:title id="t1">Old &amp; Wrong</dc:title>
    <meta refines="#t1" property="title-type">main</meta>
    <dc:creator id="c1" opf:role="aut">Someone Else</dc:creator>
    <meta refines="#c1" property="file-as">Else, Someone</meta>
    <dc:language>en</dc:language>
    <meta name="cover" content="cover-img"/>
    <meta name="calibre:series" content="Wrong Series"/>
    <meta property="dcterms:modified">2020-01-01T00:00:00Z</meta>
  </metadata>
  <manifest><item id="cover-img" href="c.jpg" media-type="image/jpeg"/></manifest>
  <spine/>
</package>`

func TestPatchOPF(t *testing.T) {
	idx := 2.5
	out, err := PatchOPF([]byte(opf2), Metadata{
		Title:   "Right <Title>",
		Authors: []Author{{Name: "Ursula K. Le Guin", FileAs: "Le Guin, Ursula K."}},
		Series:  "Earthsea", SeriesIndex: &idx, ISBN: "9780000000002", Language: "de",
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, gone := range []string{"Old &amp; Wrong", "title-type", "Someone Else", "Else, Someone", "Wrong Series", ">en<"} {
		if strings.Contains(s, gone) {
			t.Errorf("still contains %q:\n%s", gone, s)
		}
	}
	for _, want := range []string{"Right &lt;Title&gt;", `opf:file-as="Le Guin, Ursula K."`, `content="Earthsea"`,
		`content="2.5"`, "urn:isbn:9780000000002", ">de</dc:language>", `<meta name="cover" content="cover-img"/>`,
		"dcterms:modified", `<dc:identifier id="uid">urn:uuid:1234</dc:identifier>`, "<manifest>"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q:\n%s", want, s)
		}
	}
	// Still well-formed and readable.
	if _, err := PatchOPF(out, Metadata{Title: "Again"}); err != nil {
		t.Fatal(err)
	}
}

func TestConvert(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "in.epub")
	if err := os.WriteFile(src, epubtest.Make(epubtest.Book{Title: "Original", Authors: []string{"A. Writer"}, Version: "3.0", Extra: "Some words. More words."}), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out", "book.kepub.epub")
	res, err := Convert(context.Background(), src, dst, dir, Metadata{Title: "From Library", Authors: []Author{{Name: "B. Writer"}}})
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dst)
	if err != nil || st.Size() != res.Size || len(res.SHA256) != 64 {
		t.Fatalf("result %+v, stat %v %v", res, st, err)
	}
	zr, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var opf, content string
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		switch {
		case strings.HasSuffix(f.Name, ".opf"):
			opf = string(b)
		case strings.HasSuffix(f.Name, "html"):
			content += string(b)
		}
	}
	if !strings.Contains(opf, "From Library") || strings.Contains(opf, ">Original<") || !strings.Contains(opf, "B. Writer") {
		t.Errorf("metadata not replaced:\n%s", opf)
	}
	if !strings.Contains(content, "koboSpan") {
		t.Errorf("no kobo spans in content")
	}
}

// TestConvertSamples converts real books when BOOKSERVER_SAMPLE_EPUBS names
// a folder of EPUBs.
func TestConvertSamples(t *testing.T) {
	folder := os.Getenv("BOOKSERVER_SAMPLE_EPUBS")
	if folder == "" {
		t.Skip("BOOKSERVER_SAMPLE_EPUBS not set")
	}
	files, _ := filepath.Glob(filepath.Join(folder, "*.epub"))
	if len(files) == 0 {
		t.Fatalf("BOOKSERVER_SAMPLE_EPUBS=%s holds no .epub files: nothing would be tested", folder)
	}
	dir := t.TempDir()
	for _, f := range files {
		res, err := Convert(context.Background(), f, filepath.Join(dir, "out.kepub.epub"), dir, Metadata{Title: "T"})
		if err != nil || res.ContentsErr != nil {
			t.Errorf("%s: %v, contents list: %v", filepath.Base(f), err, res.ContentsErr)
		} else if c := res.Contents; c != nil {
			t.Logf("%s: contents list filled in, %d to %d lines", filepath.Base(f), c.Before, c.After)
		}
	}
}
