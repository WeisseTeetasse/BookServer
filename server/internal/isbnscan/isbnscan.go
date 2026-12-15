// Package isbnscan finds ISBNs printed inside a book: on the copyright page
// near the front, or in the back matter. Many EPUBs carry no ISBN (or a
// wrong one) in their metadata, but the copyright page usually lists the
// ebook's and the print editions' ISBNs.
//
// Only checksum-valid ISBNs are returned, normalised to ISBN-13, best first:
// ISBNs labelled as the ebook's, then other labelled ones, then unlabelled
// 978/979 numbers.
package isbnscan

import (
	"archive/zip"
	"encoding/xml"
	"html"
	"io"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
)

const (
	frontPages  = 8       // spine documents read from the start
	backPages   = 4       // and from the end
	maxPageSize = 2 << 20 // bytes read per document
	maxISBNs    = 8
)

// Scan opens an EPUB and returns the ISBNs printed in its front and back
// matter. A file it cannot read gives an error; a book without ISBNs gives
// an empty list.
func Scan(epubPath string) ([]string, error) {
	zr, err := zip.OpenReader(epubPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	pages := spine(files)
	if len(pages) > frontPages+backPages {
		pages = append(pages[:frontPages:frontPages], pages[len(pages)-backPages:]...)
	}
	var text strings.Builder
	for _, p := range pages {
		f := files[p]
		if f == nil {
			continue
		}
		b, err := readFile(f, maxPageSize)
		if err != nil {
			continue
		}
		text.WriteString(pageText(string(b)))
		text.WriteString("\n")
	}
	return FromText(text.String()), nil
}

// spine returns the reading order (zip paths), or every (X)HTML file in
// name order when the package document cannot be read.
func spine(files map[string]*zip.File) []string {
	var opfPath string
	if f := files["META-INF/container.xml"]; f != nil {
		if b, err := readFile(f, 1<<20); err == nil {
			var c struct {
				Rootfiles []struct {
					FullPath string `xml:"full-path,attr"`
				} `xml:"rootfiles>rootfile"`
			}
			if xml.Unmarshal(b, &c) == nil && len(c.Rootfiles) > 0 {
				opfPath = c.Rootfiles[0].FullPath
			}
		}
	}
	if f := files[opfPath]; f != nil {
		if b, err := readFile(f, 8<<20); err == nil {
			var pkg struct {
				Items []struct {
					ID   string `xml:"id,attr"`
					Href string `xml:"href,attr"`
				} `xml:"manifest>item"`
				Refs []struct {
					IDRef string `xml:"idref,attr"`
				} `xml:"spine>itemref"`
			}
			if xml.Unmarshal(b, &pkg) == nil && len(pkg.Refs) > 0 {
				href := map[string]string{}
				for _, it := range pkg.Items {
					href[it.ID] = it.Href
				}
				dir := path.Dir(opfPath)
				var out []string
				for _, r := range pkg.Refs {
					h := href[r.IDRef]
					if h == "" {
						continue
					}
					if u, err := url.PathUnescape(h); err == nil {
						h = u
					}
					if i := strings.IndexByte(h, '#'); i >= 0 {
						h = h[:i]
					}
					out = append(out, path.Clean(path.Join(dir, h)))
				}
				if len(out) > 0 {
					return out
				}
			}
		}
	}
	var out []string
	for name := range files {
		l := strings.ToLower(name)
		if strings.HasSuffix(l, ".xhtml") || strings.HasSuffix(l, ".html") || strings.HasSuffix(l, ".htm") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func readFile(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, limit))
}

var (
	reScriptStyle = regexp.MustCompile(`(?is)<(script|style)\b.*?</(script|style)>`)
	reBlockTag    = regexp.MustCompile(`(?i)<(br|/p|/div|/li|/h\d|/tr)\b[^>]*>`)
	reTag         = regexp.MustCompile(`(?s)<[^>]*>`)
)

// pageText turns an (X)HTML page into plain text, one line per block.
func pageText(s string) string {
	s = reScriptStyle.ReplaceAllString(s, " ")
	s = reBlockTag.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	return html.UnescapeString(s)
}

var (
	// "ISBN 978-3-16-148410-0", "ISBN-13: 9783161484100", "ISBN: 0 571 08989 5",
	// "eISBN 978...", "ISBN (ebook) 978...".
	reLabelled = regexp.MustCompile(`(?i)(e-?)?ISBN(?:[- ]?1[03])?\b([^0-9\n]{0,40}?)((?:97[89][\s\-‐‑–.]?)?[0-9](?:[\s\-‐‑–.]?[0-9]){8}[\s\-‐‑–.]?[0-9Xx])`)
	// Unlabelled 13-digit EAN starting 978/979.
	reBare     = regexp.MustCompile(`\b97[89](?:[\s\-‐‑–]?[0-9]){10}\b`)
	reEbookTag = regexp.MustCompile(`(?i)\b(e-?book|ebook|epub|e-pub|digital|electronic|kindle|kobo|e-?isbn)\b`)
)

type found struct {
	isbn string
	rank int // 0 ebook-labelled, 1 labelled, 2 bare
	pos  int
}

// FromText returns the valid ISBNs in text, best first, as ISBN-13.
func FromText(text string) []string {
	var hits []found
	for _, m := range reLabelled.FindAllStringSubmatchIndex(text, -1) {
		isbn := normalize(text[m[6]:m[7]])
		if isbn == "" {
			continue
		}
		rank := 1
		// The qualifier sits around the number: "ISBN (ebook) 978…",
		// "eISBN 978…", "978… (epub)", or on the same line before it.
		lineStart := strings.LastIndexByte(text[:m[0]], '\n') + 1
		end := min(len(text), m[1]+30)
		if nl := strings.IndexByte(text[m[1]:end], '\n'); nl >= 0 {
			end = m[1] + nl
		}
		if m[2] >= 0 || reEbookTag.MatchString(text[lineStart:end]) {
			rank = 0
		}
		hits = append(hits, found{isbn, rank, m[0]})
	}
	for _, m := range reBare.FindAllStringIndex(text, -1) {
		if isbn := normalize(text[m[0]:m[1]]); isbn != "" {
			hits = append(hits, found{isbn, 2, m[0]})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].rank != hits[j].rank {
			return hits[i].rank < hits[j].rank
		}
		return hits[i].pos < hits[j].pos
	})
	var out []string
	seen := map[string]bool{}
	for _, h := range hits {
		if !seen[h.isbn] {
			seen[h.isbn] = true
			out = append(out, h.isbn)
			if len(out) == maxISBNs {
				break
			}
		}
	}
	return out
}

// normalize returns the ISBN-13 for a valid ISBN-10 or ISBN-13, else "".
func normalize(s string) string {
	var d []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			d = append(d, c)
		case c == 'X' || c == 'x':
			d = append(d, 'X')
		}
	}
	switch len(d) {
	case 13:
		if (string(d[:3]) == "978" || string(d[:3]) == "979") && d[12] != 'X' && check13(d[:12]) == d[12] {
			return string(d)
		}
	case 10:
		sum := 0
		for i, c := range d {
			v := int(c - '0')
			if c == 'X' {
				if i != 9 {
					return ""
				}
				v = 10
			}
			sum += (10 - i) * v
		}
		if sum%11 == 0 {
			core := append([]byte("978"), d[:9]...)
			return string(append(core, check13(core)))
		}
	}
	return ""
}

func check13(d []byte) byte {
	sum := 0
	for i, c := range d[:12] {
		if c < '0' || c > '9' {
			return 0
		}
		w := 1
		if i%2 == 1 {
			w = 3
		}
		sum += w * int(c-'0')
	}
	return byte('0' + (10-sum%10)%10)
}
