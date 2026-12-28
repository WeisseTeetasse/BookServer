package kepub

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"bookserver/internal/epub/epubtest"
)

// A page without a heading that only one of the book's lists leads to keeps a
// line when chapters are added, whatever the line is called.
func TestFillContentsKeepsPlaces(t *testing.T) {
	for _, label := range []string{"Translator's Note", "Untitled", "Start"} {
		t.Run(label, func(t *testing.T) {
			var points strings.Builder
			for i, l := range []string{"Part One", "Chapter 1", "Chapter 2", "Part Two", "Chapter 3", "Chapter 4"} {
				fmt.Fprintf(&points, `<navPoint><navLabel><text>%s</text></navLabel><content src="text/page%%20%d.xhtml"/></navPoint>`, l, i)
			}
			ncx := `<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap>` + points.String() + `</navMap></ncx>`
			if label != "Translator's Note" {
				ncx = ""
			}
			note := `<li><a href="../text/note.xhtml">` + label + `</a></li>`
			nav := strings.Replace(shortNav, `</h1><ol>`, `</h1><ol>`+note, 1)
			if label == "Start" { // all there is
				from, to := strings.Index(shortNav, "</h1><ol>"), strings.Index(shortNav, "</ol></nav>\n<nav epub:type=\"landmarks")
				nav = shortNav[:from] + "</h1><ol>" + note + shortNav[to:]
			}
			data := boatBook(nav, ncx, `<itemref idref="note"/>`)
			zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]string{}
			for _, f := range zr.File {
				v, err := readEntry(zr, f.Name)
				if err != nil {
					t.Fatal(err)
				}
				files[f.Name] = string(v)
			}
			files["OEBPS/content.opf"] = strings.Replace(files["OEBPS/content.opf"], "</manifest>", `<item id="note" href="text/note.xhtml" media-type="application/xhtml+xml"/></manifest>`, 1)
			files["OEBPS/text/note.xhtml"] = `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>x</title></head><body>` + strings.Repeat("<p>Some prose without a heading.</p>", 120) + "</body></html>"
			d := t.TempDir()
			a, b := d+"/a", d+"/b"
			plain(t, epubtest.Zip(files), a)
			before := contentsOf(t, a)
			if !strings.Contains(strings.Join(before, " "), label+"|OEBPS/text/note") {
				t.Fatal(before)
			}
			change, err := FillContents(a, b, d)
			if err != nil || change == nil {
				t.Fatal(change, err)
			}
			after := strings.Join(contentsOf(t, b), " ")
			if !strings.Contains(after, "|OEBPS/text/note") || !strings.Contains(after, "Chapter 4") {
				t.Errorf("%v -> %v", before, after)
			}
			t.Log(after)
			if c, err := FillContents(b, d+"/c", d); err != nil || c != nil {
				t.Errorf("second rewrite %v %v", c, err)
			}
		})
	}
}
