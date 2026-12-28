package kepub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"bookserver/internal/epub"
)

// Filling in a KEPUB's contents list when the book's own one lacks chapters
// (epub.FullContents finds them). Only the list is written; every chapter
// stays byte for byte as it was, so reading places and highlights, which
// name a spot in a chapter's file, still fit.

// ContentsChange says what became of a contents list, in lines.
type ContentsChange struct {
	Before, After int
}

// FillContents writes the KEPUB src to dst with a whole contents list, if
// its own one lacks chapters. It returns nil, and writes nothing, when the
// list is fine as it is. The file appears at once (a temporary file in
// tmpDir, then a rename).
func FillContents(src, dst, tmpDir string) (*ContentsChange, error) {
	book, err := epub.Open(src)
	if err != nil {
		return nil, fmt.Errorf("contents list: %w", err)
	}
	defer book.Close()
	list, ok := book.FullContents()
	if !ok {
		return nil, nil
	}
	change := &ContentsChange{Before: len(book.ListedContents()), After: len(list)}
	opf, nav, ncx := book.ContentsFiles()

	zr, err := zip.OpenReader(src)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	files := map[string][]byte{} // new contents
	if nav != "" {
		data, err := readEntry(&zr.Reader, nav)
		if err != nil {
			return nil, err
		}
		files[nav] = withNavList(data, nav, book.Metadata.Title, list)
	}
	if ncx != "" {
		data, err := readEntry(&zr.Reader, ncx)
		if err != nil {
			return nil, err
		}
		files[ncx] = withNavMap(data, ncx, book.Metadata.Title, list)
	}
	if nav == "" && ncx == "" {
		data, err := readEntry(&zr.Reader, opf)
		if err != nil {
			return nil, err
		}
		if files[opf], err = withNCXItem(data); err != nil {
			return nil, err
		}
		ncx = path.Join(path.Dir(opf), newNCX)
		files[ncx] = ncxDocument(ncx, book.Metadata.Title, list)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(tmpDir, "kepub-*.epub")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := copyWith(tmp, &zr.Reader, files); err != nil {
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return nil, err
	}
	return change, nil
}

func readEntry(zr *zip.Reader, name string) ([]byte, error) {
	f, err := zr.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// copyWith copies a zip, still compressed, but for the files that have new
// contents; those that were not in it come last.
func copyWith(w io.Writer, zr *zip.Reader, files map[string][]byte) error {
	zw := zip.NewWriter(w)
	write := func(name string) error {
		e, err := zw.Create(name)
		if err == nil {
			_, err = e.Write(files[name])
		}
		return err
	}
	written := map[string]bool{}
	for _, f := range zr.File {
		if _, ok := files[f.Name]; !ok {
			if err := zw.Copy(f); err != nil {
				return err
			}
		} else if !written[f.Name] {
			written[f.Name] = true
			if err := write(f.Name); err != nil {
				return err
			}
		}
	}
	for name := range files { // at most one, see FillContents
		if !written[name] {
			if err := write(name); err != nil {
				return err
			}
		}
	}
	return zw.Close()
}

// href is the link from the document doc to a line's target.
func href(doc string, e epub.ContentsEntry) string {
	from := strings.Split(path.Dir(doc), "/")
	if from[0] == "." {
		from = nil
	}
	to := strings.Split(e.File, "/")
	for len(from) > 0 && len(to) > 1 && from[0] == to[0] {
		from, to = from[1:], to[1:]
	}
	u := url.URL{Path: strings.Repeat("../", len(from)) + strings.Join(to, "/"), Fragment: e.ID}
	return u.String()
}

// ---- EPUB 3: the nav document ----

// withNavList replaces the list in a nav document's table of contents. The
// rest of the document stays: its heading, the page list, the landmarks. A
// document without such a list is written anew.
func withNavList(doc []byte, name, title string, list []epub.ContentsEntry) []byte {
	from, to := findNavList(doc)
	if to == 0 {
		return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>` + esc(title) + `</title></head><body><nav epub:type="toc">` +
			navList(name, list, 0) + `</nav></body></html>
`)
	}
	// The page may be one of the book's: then its words are in numbered
	// spans, like all the KEPUB's text, and the new ones need free numbers.
	next := 0
	for _, m := range koboSpan.FindAllSubmatch(doc, -1) {
		if n, err := strconv.Atoi(string(m[1])); err == nil {
			next = max(next, n+1)
		}
	}
	var out bytes.Buffer
	out.Write(doc[:from])
	out.WriteString(navList(name, list, next))
	out.Write(doc[to:])
	return out.Bytes()
}

var koboSpan = regexp.MustCompile(`id="kobo\.(\d+)\.\d+"`)

// navList is the list as nested <ol>s; span numbers the first line's text, 0
// = no spans.
func navList(doc string, list []epub.ContentsEntry, span int) string {
	var b strings.Builder
	b.WriteString("<ol>")
	for i, e := range list {
		if i > 0 {
			if prev := list[i-1].Depth; e.Depth > prev {
				b.WriteString("\n<ol>")
			} else {
				b.WriteString("</li>" + strings.Repeat("</ol></li>", prev-e.Depth))
			}
		}
		text := esc(e.Label)
		if span > 0 {
			text = fmt.Sprintf(`<span class="koboSpan" id="kobo.%d.1">%s</span>`, span+i, text)
		}
		fmt.Fprintf(&b, "\n<li><a href=\"%s\">%s</a>", esc(href(doc, e)), text)
	}
	b.WriteString("</li>" + strings.Repeat("</ol></li>", list[len(list)-1].Depth) + "\n</ol>")
	return b.String()
}

// findNavList finds the outermost <ol> of the table of contents: of the nav
// element that says it is one, else of one that does not say what it is (as
// epub.Contents reads it). to is 0 when there is none.
func findNavList(doc []byte) (from, to int) {
	z := html.NewTokenizer(bytes.NewReader(doc))
	inNav, isTOC, untyped := false, false, true
	depth, start, pos := 0, 0, 0
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return from, to
		}
		before := pos
		pos += len(z.Raw())
		if kind != html.StartTagToken && kind != html.EndTagToken {
			continue
		}
		t := z.Token()
		switch {
		case t.Data == "nav" && kind == html.StartTagToken:
			inNav, isTOC, untyped, depth, start = true, false, true, 0, -1
			for _, a := range t.Attr {
				if a.Key == "epub:type" || a.Key == "type" {
					untyped = strings.TrimSpace(a.Val) == ""
					for _, w := range strings.Fields(a.Val) {
						isTOC = isTOC || w == "toc"
					}
				}
			}
		case t.Data == "nav":
			inNav = false
		case t.Data == "ol" && inNav && kind == html.StartTagToken:
			if depth == 0 && start < 0 {
				start = before
			}
			depth++
		case t.Data == "ol" && inNav:
			depth--
			if depth != 0 || start < 0 {
				continue
			}
			if isTOC {
				return start, pos
			}
			if untyped && to == 0 {
				from, to = start, pos
			}
			inNav = false // its first list is the one
		}
	}
}

// ---- EPUB 2: the NCX ----

// newNCX is the file name of the contents list added to a book without one.
const newNCX = "bookserver-toc.ncx"

var (
	ncxDepth    = regexp.MustCompile(`(name="dtb:depth"\s+content=")[^"]*(")|(content=")[^"]*("\s+name="dtb:depth")`)
	xmlEncoding = regexp.MustCompile(`^[^>]*encoding=["']([^"']+)`)
)

// withNavMap replaces the navMap of an NCX; its head and its page list stay.
// One that can't be edited is written anew.
func withNavMap(doc []byte, name, title string, list []epub.ContentsEntry) []byte {
	if m := xmlEncoding.FindSubmatch(doc); m != nil && !strings.EqualFold(string(m[1]), "utf-8") {
		return ncxDocument(name, title, list)
	}
	tag, from, to := findElement(doc, "navMap")
	if to == 0 {
		return ncxDocument(name, title, list)
	}
	var out bytes.Buffer
	out.Write(ncxDepth.ReplaceAll(doc[:from], fmt.Appendf(nil, "${1}${3}%d${2}${4}", levels(list))))
	out.WriteString(navPoints(name, prefix(tag), list))
	out.Write(doc[to:])
	return out.Bytes()
}

func ncxDocument(name, title string, list []epub.ContentsEntry) []byte {
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><head><meta name="dtb:depth" content="%d"/></head><docTitle><text>%s</text></docTitle><navMap>%s</navMap></ncx>
`, levels(list), esc(title), navPoints(name, "", list)))
}

func levels(list []epub.ContentsEntry) int {
	n := 0
	for _, e := range list {
		n = max(n, e.Depth+1)
	}
	return n
}

// navPoints is the list as nested navPoints; ns is the prefix ("ncx:") of
// the document's elements.
func navPoints(doc, ns string, list []epub.ContentsEntry) string {
	var b strings.Builder
	end := "</" + ns + "navPoint>"
	for i, e := range list {
		if i > 0 && e.Depth <= list[i-1].Depth {
			b.WriteString(strings.Repeat(end, list[i-1].Depth-e.Depth+1))
		}
		fmt.Fprintf(&b, "\n<%[1]snavPoint id=\"contents-%[2]d\" playOrder=\"%[2]d\"><%[1]snavLabel><%[1]stext>%[3]s</%[1]stext></%[1]snavLabel><%[1]scontent src=\"%[4]s\"/>",
			ns, i+1, esc(e.Label), esc(href(doc, e)))
	}
	b.WriteString(strings.Repeat(end, list[len(list)-1].Depth+1) + "\n")
	return b.String()
}

// ---- The package document ----

var tocAttr = regexp.MustCompile(`\stoc\s*=\s*("[^"]*"|'[^']*')`)

// withNCXItem lists newNCX, next to the package document, as the book's
// contents list.
func withNCXItem(opf []byte) ([]byte, error) {
	tag, _, end := findElement(opf, "manifest")
	if end == 0 {
		return nil, fmt.Errorf("package document has no <manifest>")
	}
	var out bytes.Buffer
	out.Write(opf[:end])
	fmt.Fprintf(&out, `<%sitem id="bookserver-toc" href="%s" media-type="application/x-dtbncx+xml"/>`, prefix(tag), newNCX)
	out.Write(opf[end:])

	opf = out.Bytes()
	tag, start, end := findElement(opf, "spine")
	if end == 0 {
		return nil, fmt.Errorf("package document has no <spine>")
	}
	open := start - len(tag)
	name := 1 + len(prefix(tag)) + len("spine")
	return bytes.Join([][]byte{opf[:open], tag[:name], []byte(` toc="bookserver-toc"`), tocAttr.ReplaceAll(tag[name:], nil), opf[start:]}, nil), nil
}

// findElement finds the first element with a local name in an XML document:
// its start tag as written, and where its content is. end is 0 when there is
// none, or when it is an empty tag.
func findElement(doc []byte, local string) (tag []byte, start, end int) {
	d := xml.NewDecoder(bytes.NewReader(doc))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		before := int(d.InputOffset())
		tok, err := d.RawToken()
		if err != nil {
			return nil, 0, 0
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == local && tag == nil {
				start = int(d.InputOffset())
				tag = doc[before:start]
				if bytes.HasSuffix(tag, []byte("/>")) {
					return nil, 0, 0
				}
			}
		case xml.EndElement:
			if t.Name.Local == local && tag != nil {
				return tag, start, before
			}
		}
	}
}

// prefix is a start tag's namespace prefix, with its colon.
func prefix(tag []byte) string {
	name := bytes.FieldsFunc(tag, func(r rune) bool { return strings.ContainsRune("<> \t\r\n/", r) })[0]
	if i := bytes.IndexByte(name, ':'); i >= 0 {
		return string(name[:i+1])
	}
	return ""
}
