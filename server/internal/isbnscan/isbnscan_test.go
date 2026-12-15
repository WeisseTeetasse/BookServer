package isbnscan

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFromText(t *testing.T) {
	cases := []struct {
		name, text string
		want       []string
	}{
		{"labelled ebook first",
			"Copyright © 2020 by Someone\nISBN 978-0-547-77374-2 (hardcover)\nISBN 978-0-547-72202-3 (ebook)\n",
			[]string{"9780547722023", "9780547773742"}},
		{"eISBN and ISBN-10",
			"eISBN: 9780063285767\nISBN-10: 0-8044-2957-X",
			[]string{"9780063285767", "9780804429573"}},
		{"spaces and en dashes", "ISBN 978 1 4732 2681 4", []string{"9781473226814"}},
		{"bad checksum ignored", "ISBN 978-0-547-77374-3", nil},
		{"bare EAN", "Printed in Germany 9783161484100 www.example.com", []string{"9783161484100"}},
		{"labelled beats bare", "9783161484100\nISBN 0547773749", []string{"9780547773742", "9783161484100"}},
		{"phone numbers are not ISBNs", "Call 0800 123 4567 or 555-0100", nil},
		{"epub qualifier after number", "ISBN 978-0-547-77374-2 (print)\nISBN 978-1-4732-2681-4 (EPUB)", []string{"9781473226814", "9780547773742"}},
	}
	for _, c := range cases {
		if got := FromText(c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// writeEPUB builds a minimal EPUB whose spine is the given pages in order.
func writeEPUB(t *testing.T, pages []string, opf bool) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.epub")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, body string) {
		w, _ := zw.Create(name)
		fmt.Fprint(w, body)
	}
	add("mimetype", "application/epub+zip")
	items, refs := "", ""
	for i, body := range pages {
		// Name pages so that name order differs from spine order.
		name := fmt.Sprintf("p%02d.xhtml", len(pages)-i)
		add("OEBPS/text/"+name, body)
		items += fmt.Sprintf(`<item id="i%d" href="text/%s" media-type="application/xhtml+xml"/>`, i, name)
		refs += fmt.Sprintf(`<itemref idref="i%d"/>`, i)
	}
	if opf {
		add("META-INF/container.xml", `<?xml version="1.0"?><container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
		add("OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata/><manifest>`+items+`</manifest><spine>`+refs+`</spine></package>`)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return p
}

func page(body string) string {
	return `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>x</title><style>p{}</style></head><body>` + body + `</body></html>`
}

func TestScan(t *testing.T) {
	pages := []string{page("<h1>Cover</h1>"), page("<p>Copyright &#169; 2012</p><p>ISBN&nbsp;978-0-547-77374-2</p><p>eBook ISBN 978-0-547-72202-3</p>")}
	for i := 0; i < 30; i++ {
		body := fmt.Sprintf("<p>Chapter %d.</p>", i)
		if i == 15 {
			body += "<p>ISBN 978-3-16-148410-0 in the middle of the book is ignored.</p>"
		}
		pages = append(pages, page(body))
	}
	pages = append(pages, page("<p>Acknowledgements</p>"), page("<p>About the author</p>"), page("<p>Also by the author</p>"), page("<p>Colophon</p>"))

	got, err := Scan(writeEPUB(t, pages, true))
	if err != nil {
		t.Fatal(err)
	}
	// The ISBN in the middle of the book is not read.
	if want := []string{"9780547722023", "9780547773742"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Without a package document every page is read in name order.
	got, err = Scan(writeEPUB(t, []string{page("<p>ISBN 0547773749</p>")}, false))
	if err != nil || len(got) != 1 || got[0] != "9780547773742" {
		t.Fatalf("no opf: %v %v", err, got)
	}

	if _, err := Scan(filepath.Join(t.TempDir(), "missing.epub")); err == nil {
		t.Fatal("missing file: no error")
	}
}
