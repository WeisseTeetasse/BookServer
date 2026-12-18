// Package isbnscan finds ISBNs printed inside a book: on the copyright page
// near the front, or in the back matter. Many EPUBs carry no ISBN (or a
// wrong one) in their metadata, but the copyright page usually lists the
// ebook's and the print editions' ISBNs.
//
// Only checksum-valid ISBNs are returned, normalised to ISBN-13, best first:
// ISBNs labelled as the ebook's, then other labelled ones, then ones
// labelled as a print source ("Source ISBN", "paperback"), then unlabelled
// 978/979 numbers. ISBNs of other books are left out: those in "Also by",
// "Coming next" or excerpt pages.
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
		text.WriteString(pageBreak)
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

const pageBreak = "\n\f\n"

var (
	// "ISBN 978-3-16-148410-0", "ISBN-13: 9783161484100", "ISBN: 0 571 08989 5",
	// "eISBN 978...", "ISBN (ebook) 978...".
	reLabelled = regexp.MustCompile(`(?i)(e-?)?ISBN(?:[- ]?1[03])?\b([^0-9\n]{0,40}?)((?:97[89][\s\-‐‑–.]?)?[0-9](?:[\s\-‐‑–.]?[0-9]){8}[\s\-‐‑–.]?[0-9Xx])`)
	// Unlabelled 13-digit EAN starting 978/979.
	reBare     = regexp.MustCompile(`\b97[89](?:[\s\-‐‑–]?[0-9]){10}\b`)
	reEbookTag = regexp.MustCompile(`(?i)\b(e-?book|ebook|epub|e-pub|digital|electronic|kindle|kobo|e-?isbn)\b`)
	// A print edition the ebook was made from, not the ebook itself.
	reSourceTag = regexp.MustCompile(`(?i)\b(source|print|printed|paperback|hardback|hardcover|hard cover|trade|mass[- ]market|audio(book)?|cloth)\b`)
	// A qualifier right after the number: "(epub)", "[paperback]", ", ebook",
	// or a few words up to the end of the line ("EPUB", "in Adobe Digital
	// Editions format"). Words running on into more text belong to what
	// follows ("Source ISBN: 978… Ebook Edition © 2010 ISBN: 978…").
	reQualifier = regexp.MustCompile(`^[ \t]*(?:[(\[][^)\]\n]{0,30}[)\]]|[,;–-][ \t]*[A-Za-z-]+|(?:[A-Za-z-]+[ \t]*){1,5}(?:\n|$))`)
	// Pages and sections that list other books.
	reOtherBooks = regexp.MustCompile(`(?i)\b(also by|also available|by the same author|other (books|titles|works) by|more (books )?(by|from)|coming (soon|next)|next (in|book in) the|look out for|available now|now available|forthcoming|read (an excerpt|on|more)|excerpt|sneak peek|preview|in this series|the series continues|order (now|today)|praise for)\b`)
	// The copyright or imprint page: where the book's own ISBNs are.
	reCopyright = regexp.MustCompile(`(?i)(copyright|©|\(c\) ?\d{4}|all rights reserved|first published|published by|cataloging|catalogue record|library of congress|british library)`)
)

type found struct {
	isbn string
	rank int // 0 ebook-labelled, 1 labelled, 2 print source, 3 bare
	pos  int
}

// FromText returns the valid ISBNs in text, best first, as ISBN-13. Pages
// are separated by a form feed line (as Scan joins them).
func FromText(text string) []string {
	var hits []found
	pageStart := 0
	for _, pg := range strings.Split(text, "\f") {
		hits = append(hits, pageHits(pg, pageStart)...)
		pageStart += len(pg) + 1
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

// pageHits finds the ISBNs on one page, ranked, without those of other books.
func pageHits(text string, offset int) []found {
	type m struct {
		start, end, numStart, numEnd int
		e                            bool
	}
	var ms []m
	for _, x := range reLabelled.FindAllStringSubmatchIndex(text, -1) {
		ms = append(ms, m{x[0], x[1], x[6], x[7], x[2] >= 0})
	}
	labelledAt := map[int]bool{}
	for _, x := range ms {
		for i := x.numStart; i < x.numEnd; i++ {
			labelledAt[i] = true
		}
	}
	for _, x := range reBare.FindAllStringIndex(text, -1) {
		if !labelledAt[x[0]] {
			ms = append(ms, m{x[0], x[1], x[0], x[1], false})
		}
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].start < ms[j].start })

	copyrightPage := reCopyright.MatchString(text)
	var out []found
	for i, x := range ms {
		isbn := normalize(text[x.numStart:x.numEnd])
		if isbn == "" {
			continue
		}
		// Its own words: from the end of the previous ISBN (or the line
		// start) to the end of this one, plus a short qualifier after it
		// that stops at the next ISBN or line end ("978… (epub)").
		from := strings.LastIndexByte(text[:x.start], '\n') + 1
		if i > 0 && ms[i-1].end > from {
			from = ms[i-1].end
		}
		own := text[from:x.end] + reQualifier.FindString(text[x.end:])

		// Other books: a list of them shortly before (unless that is the
		// copyright page talking about editions), or a page of them.
		before := text[max(0, x.start-400):x.start]
		if reOtherBooks.MatchString(before) && !reCopyright.MatchString(before) {
			continue
		}
		if !copyrightPage && reOtherBooks.MatchString(text) {
			continue
		}

		rank := 3
		labelled := x.numStart != x.start
		switch {
		case x.e || reEbookTag.MatchString(own):
			rank = 0
		case reSourceTag.MatchString(own):
			rank = 2
		case labelled:
			rank = 1
		}
		out = append(out, found{isbn, rank, offset + x.start})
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
