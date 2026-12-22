// Package epubtest builds small EPUB files for tests.
package epubtest

import (
	"archive/zip"
	"bytes"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"sort"
	"strings"
)

// Book describes a test EPUB.
type Book struct {
	Version     string // "2.0" (default) or "3.0"
	Title       string
	Subtitle    string // EPUB 3 only
	Authors     []string
	Series      string
	SeriesIndex string
	ISBN        string
	Description string // written escaped, as Calibre does
	Language    string
	Date        string
	Subjects    []string
	Cover       []byte // image bytes; nil = no cover
	CoverExt    string // "jpg" (default) or "png"
	Extra       string // a unique marker in the content, to make the file's hash unique
	// Chapters, when given, are the reading order, each a file of its own with
	// a line in the table of contents. Extra then stands before the first.
	Chapters []Chapter
}

// Chapter is one chapter of a test book.
type Chapter struct {
	Title string
	Body  string // XHTML after the heading
}

// Make returns the EPUB's bytes.
func Make(b Book) []byte {
	if b.Version == "" {
		b.Version = "2.0"
	}
	if b.CoverExt == "" {
		b.CoverExt = "jpg"
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// The mimetype entry comes first and uncompressed.
	w, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	w.Write([]byte("application/epub+zip"))
	add := func(name string, data []byte) {
		w, _ := zw.Create(name)
		w.Write(data)
	}
	add("META-INF/container.xml", []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`))
	if len(b.Chapters) == 0 {
		add("OEBPS/text.xhtml", []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p>`+html.EscapeString(b.Extra)+`</p></body></html>`))
	} else {
		var ncx strings.Builder
		for i, c := range b.Chapters {
			name := fmt.Sprintf("chapter%d.xhtml", i+1)
			before := ""
			if i == 0 {
				before = `<p>` + html.EscapeString(b.Extra) + `</p>`
			}
			add("OEBPS/"+name, []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><head><title>`+html.EscapeString(c.Title)+`</title></head><body>`+
				before+`<h2>`+html.EscapeString(c.Title)+`</h2>`+c.Body+`</body></html>`))
			fmt.Fprintf(&ncx, `<navPoint id="n%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="%s"/></navPoint>`, i+1, i+1, html.EscapeString(c.Title), name)
		}
		add("OEBPS/toc.ncx", []byte(`<?xml version="1.0"?><ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><navMap>`+ncx.String()+`</navMap></ncx>`))
	}
	if b.Cover != nil {
		add("OEBPS/images/front."+b.CoverExt, b.Cover)
	}
	add("OEBPS/content.opf", []byte(opf(b)))
	zw.Close()
	return buf.Bytes()
}

func opf(b Book) string {
	e := html.EscapeString
	var m strings.Builder
	v3 := b.Version == "3.0"
	if v3 {
		m.WriteString(`<dc:title id="t1">` + e(b.Title) + `</dc:title><meta refines="#t1" property="title-type">main</meta>`)
		if b.Subtitle != "" {
			m.WriteString(`<dc:title id="t2">` + e(b.Subtitle) + `</dc:title><meta refines="#t2" property="title-type">subtitle</meta>`)
		}
		for i, a := range b.Authors {
			fmt.Fprintf(&m, `<dc:creator id="c%d">%s</dc:creator><meta refines="#c%d" property="role" scheme="marc:relators">aut</meta>`, i, e(a), i)
		}
		if b.Series != "" {
			m.WriteString(`<meta property="belongs-to-collection" id="s1">` + e(b.Series) + `</meta><meta refines="#s1" property="collection-type">series</meta>`)
			if b.SeriesIndex != "" {
				m.WriteString(`<meta refines="#s1" property="group-position">` + b.SeriesIndex + `</meta>`)
			}
		}
		if b.ISBN != "" {
			m.WriteString(`<dc:identifier id="isbn">urn:isbn:` + b.ISBN + `</dc:identifier>`)
		}
	} else {
		m.WriteString(`<dc:title>` + e(b.Title) + `</dc:title>`)
		for _, a := range b.Authors {
			m.WriteString(`<dc:creator opf:role="aut">` + e(a) + `</dc:creator>`)
		}
		m.WriteString(`<dc:contributor opf:role="bkp">calibre (7.0)</dc:contributor>`)
		if b.Series != "" {
			m.WriteString(`<meta name="calibre:series" content="` + e(b.Series) + `"/>`)
			if b.SeriesIndex != "" {
				m.WriteString(`<meta name="calibre:series_index" content="` + b.SeriesIndex + `"/>`)
			}
		}
		if b.ISBN != "" {
			m.WriteString(`<dc:identifier opf:scheme="ISBN">` + b.ISBN + `</dc:identifier>`)
		}
		m.WriteString(`<dc:identifier opf:scheme="calibre">0f7a6c2e-1111-2222-3333-444455556666</dc:identifier>`)
		m.WriteString(`<dc:identifier opf:scheme="GOODREADS">1234567890</dc:identifier>`)
		if b.Cover != nil {
			m.WriteString(`<meta name="cover" content="cover-img"/>`)
		}
	}
	if b.Description != "" {
		m.WriteString(`<dc:description>` + e(b.Description) + `</dc:description>`)
	}
	if b.Language != "" {
		m.WriteString(`<dc:language>` + e(b.Language) + `</dc:language>`)
	}
	if b.Date != "" {
		m.WriteString(`<dc:date>` + e(b.Date) + `</dc:date>`)
	}
	for _, s := range b.Subjects {
		m.WriteString(`<dc:subject>` + e(s) + `</dc:subject>`)
	}

	var man, spine strings.Builder
	if len(b.Chapters) == 0 {
		man.WriteString(`<item id="text" href="text.xhtml" media-type="application/xhtml+xml"/>`)
		spine.WriteString(`<spine><itemref idref="text"/></spine>`)
	} else {
		man.WriteString(`<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>`)
		spine.WriteString(`<spine toc="ncx">`)
		for i := range b.Chapters {
			fmt.Fprintf(&man, `<item id="ch%d" href="chapter%d.xhtml" media-type="application/xhtml+xml"/>`, i+1, i+1)
			fmt.Fprintf(&spine, `<itemref idref="ch%d"/>`, i+1)
		}
		spine.WriteString(`</spine>`)
	}
	if b.Cover != nil {
		mt := "image/jpeg"
		if b.CoverExt == "png" {
			mt = "image/png"
		}
		props := ""
		if v3 {
			props = ` properties="cover-image"`
		}
		fmt.Fprintf(&man, `<item id="cover-img" href="images/front.%s" media-type="%s"%s/>`, b.CoverExt, mt, props)
	}
	return `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="` + b.Version + `" unique-identifier="uid">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">` + m.String() + `</metadata>
  <manifest>` + man.String() + `</manifest>
  ` + spine.String() + `
</package>`
}

// Zip returns a zip archive with the given entries (name -> content): the
// "mimetype" entry first and uncompressed when present, the rest in name
// order. For hand-made (or deliberately broken) EPUB layouts.
func Zip(entries map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if m, ok := entries["mimetype"]; ok {
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
		w.Write([]byte(m))
	}
	names := make([]string, 0, len(entries))
	for n := range entries {
		if n != "mimetype" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		w, _ := zw.Create(n)
		w.Write([]byte(entries[n]))
	}
	zw.Close()
	return buf.Bytes()
}

// Container is a META-INF/container.xml naming the package document at opfPath.
func Container(opfPath string) string {
	return `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="` + opfPath + `" media-type="application/oebps-package+xml"/></rootfiles>
</container>`
}

// Package returns an EPUB whose package document is opf, stored at
// OEBPS/content.opf, plus the other entries given (zip paths -> content).
func Package(opf string, entries map[string]string) []byte {
	all := map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": Container("OEBPS/content.opf"),
		"OEBPS/content.opf":      opf,
	}
	for n, c := range entries {
		all[n] = c
	}
	return Zip(all)
}

// JPEG returns a w x h JPEG filled with c.
func JPEG(w, h int, c color.Color) []byte {
	var buf bytes.Buffer
	jpeg.Encode(&buf, fill(w, h, c), &jpeg.Options{Quality: 90})
	return buf.Bytes()
}

// PNG returns a w x h PNG filled with c.
func PNG(w, h int, c color.Color) []byte {
	var buf bytes.Buffer
	png.Encode(&buf, fill(w, h, c))
	return buf.Bytes()
}

func fill(w, h int, c color.Color) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	return img
}
