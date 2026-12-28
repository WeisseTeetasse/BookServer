package kepub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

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
// tmpDir, then a rename). An error is a StorageError or
// epub.ReadError, or it is about the book and will come again.
func FillContents(src, dst, tmpDir string) (*ContentsChange, error) {
	book, err := epub.Open(src)
	if err != nil {
		return nil, fmt.Errorf("contents list: %w", err)
	}
	defer book.Close()
	list, ok := book.FullContents()
	if err := book.ReadErr(); err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	change := &ContentsChange{Before: len(book.ListedContents()), After: len(list)}

	zr, err := epub.OpenZip(src)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	files, err := newLists(book, zr.Reader, list)
	if err != nil {
		return nil, fmt.Errorf("contents list: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, StorageError{err}
	}
	tmp, err := os.CreateTemp(tmpDir, "kepub-*.epub")
	if err != nil {
		return nil, StorageError{err}
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := copyWith(tmp, zr.Reader, files); zr.ReadErr() != nil {
		return nil, zr.ReadErr()
	} else if err != nil {
		return nil, StorageError{err}
	}
	if err := tmp.Sync(); err != nil {
		return nil, StorageError{err}
	}
	if err := tmp.Close(); err != nil {
		return nil, StorageError{err}
	}
	if err := checkList(tmp.Name(), list); err != nil {
		return nil, fmt.Errorf("contents list: %w", err)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return nil, StorageError{err}
	}
	return change, nil
}

// StorageError is a failure to write a file of the library: it says nothing
// about the book, and the next try can succeed. For one that can't be read
// there is epub.ReadError.
type StorageError struct{ error }

func (e StorageError) Unwrap() error { return e.error }

// newLists makes the files of the KEPUB that carry the list: its nav
// document and NCX, where it has them and they lack chapters.
func newLists(book *epub.Book, zr *zip.Reader, list []epub.ContentsEntry) (map[string][]byte, error) {
	opf, nav, ncx := book.ContentsFiles()
	title := book.Metadata.Title
	files := map[string][]byte{}
	if nav != "" {
		data, err := readEntry(zr, nav)
		if err != nil {
			return nil, err
		}
		if inSpine(book, nav) {
			// A page of the book stays as it is; its copy becomes the nav.
			pkg, err := readEntry(zr, opf)
			if err != nil {
				return nil, err
			}
			page := nav
			nav = freeName(zr, path.Join(path.Dir(nav), "contents-nav.xhtml"))
			if files[opf], err = withNavItem(pkg, href(opf, epub.ContentsEntry{File: nav}), func(ref string) bool {
				return book.Resolve(ref) == page
			}); err != nil {
				return nil, err
			}
		}
		files[nav] = withNavList(data, nav, title, list)
	}
	if ncx != "" && !slices.Equal(book.NCXContents(), list) {
		data, err := readEntry(zr, ncx)
		if err != nil {
			return nil, err
		}
		files[ncx] = withNavMap(data, ncx, title, list)
	}
	if nav == "" && ncx == "" {
		pkg, err := readEntry(zr, opf)
		if err != nil {
			return nil, err
		}
		ncx = freeName(zr, path.Join(path.Dir(opf), "contents.ncx"))
		if files[opf], err = withNCXItem(pkg, path.Base(ncx)); err != nil {
			return nil, err
		}
		files[ncx] = ncxDocument(ncx, title, list)
	}
	return files, nil
}

func inSpine(book *epub.Book, name string) bool {
	return slices.ContainsFunc(book.Chapters(), func(c epub.Chapter) bool { return c.File == name })
}

// freeName is name, or with a number in it when the book has such a file.
func freeName(zr *zip.Reader, name string) string {
	taken := func(n string) bool {
		return slices.ContainsFunc(zr.File, func(f *zip.File) bool { return strings.EqualFold(f.Name, n) })
	}
	ext := path.Ext(name)
	out := name
	for i := 2; taken(out); i++ {
		out = strings.TrimSuffix(name, ext) + strconv.Itoa(i) + ext
	}
	return out
}

// checkList opens a written KEPUB and reads its list back. A book put
// together so oddly that the list is not found there keeps its own.
func checkList(name string, want []epub.ContentsEntry) error {
	book, err := epub.Open(name)
	if err != nil {
		return err
	}
	defer book.Close()
	got := book.ListedContents()
	if err := book.ReadErr(); err != nil {
		return err
	}
	if !slices.Equal(got, want) {
		return errors.New("the new list does not come back from the book as it was written")
	}
	return nil
}

const maxListFile = 8 << 20 // bytes of a contents list or package document

func readEntry(zr *zip.Reader, name string) ([]byte, error) {
	f, err := zr.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxListFile+1))
	if err == nil && len(data) > maxListFile {
		err = fmt.Errorf("%s: too large", name)
	}
	return data, err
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
	for name := range files { // at most one, see newLists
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
// document without a table of contents gets one before everything else.
func withNavList(doc []byte, name, title string, list []epub.ContentsEntry) []byte {
	from, to, body := findNavList(doc)
	before, after := "", ""
	if to == 0 {
		before, after = `<nav xmlns:epub="http://www.idpf.org/2007/ops" epub:type="toc">`, `</nav>`
		from, to = body, body
	}
	if to == 0 {
		return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>` + esc(title) + `</title></head><body>` + before + navList(name, list, 0) + after + `</body></html>
`)
	}
	// Kepubify numbers the words of this document like all others; the new
	// ones need free numbers.
	next := 0
	for _, m := range koboSpan.FindAllSubmatch(doc, -1) {
		if n, err := strconv.Atoi(string(m[1])); err == nil {
			next = max(next, n+1)
		}
	}
	return slices.Concat(doc[:from], []byte(before+navList(name, list, next)+after), doc[to:])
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
		if e.File == "" { // a heading that leads nowhere
			fmt.Fprintf(&b, "\n<li><span>%s</span>", text)
		} else {
			fmt.Fprintf(&b, "\n<li><a href=\"%s\">%s</a>", esc(href(doc, e)), text)
		}
	}
	b.WriteString("</li>" + strings.Repeat("</ol></li>", list[len(list)-1].Depth) + "\n</ol>")
	return b.String()
}

// findNavList finds the outermost <ol> of the table of contents: of the nav
// element that says it is one, else of one that does not say what it is (as
// epub.Contents reads it). In one that says so but has no <ol>, it is the <ul>
// in its place, or the empty spot at its end. to is 0 when there is none. body
// is where the document's content begins.
func findNavList(doc []byte) (from, to, body int) {
	z := html.NewTokenizer(bytes.NewReader(doc))
	inNav, isTOC, untyped := false, false, true
	lists := map[string]*navSpan{} // the first <ol> and <ul> of this nav
	pos := 0
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return from, to, body
		}
		before := pos
		pos += len(z.Raw())
		if kind != html.StartTagToken && kind != html.EndTagToken {
			continue
		}
		t := z.Token()
		switch {
		case t.Data == "body" && kind == html.StartTagToken:
			body = pos
		case t.Data == "nav" && kind == html.StartTagToken:
			inNav, isTOC, untyped = true, false, true
			lists = map[string]*navSpan{"ol": {}, "ul": {}}
			for _, a := range t.Attr {
				if a.Key == "type" || strings.HasSuffix(a.Key, ":type") { // the prefix can be any
					untyped = strings.TrimSpace(a.Val) == ""
					for _, w := range strings.Fields(a.Val) {
						isTOC = isTOC || w == "toc"
					}
				}
			}
		case t.Data == "nav" && inNav:
			inNav = false
			ol, ul := lists["ol"], lists["ul"]
			switch {
			case isTOC && ol.to > 0:
				return ol.from, ol.to, body
			case isTOC && ul.to > 0:
				return ul.from, ul.to, body
			case isTOC:
				return before, before, body
			case untyped && to == 0:
				from, to = ol.from, ol.to
			}
		case inNav && lists[t.Data] != nil:
			lists[t.Data].tag(kind == html.StartTagToken, before, pos)
		}
	}
}

// navSpan is where the first outermost list of its kind is.
type navSpan struct{ from, to, depth int }

func (s *navSpan) tag(start bool, before, after int) {
	switch {
	case s.to > 0:
	case start:
		if s.depth == 0 {
			s.from = before
		}
		s.depth++
	case s.depth > 0:
		s.depth--
		if s.depth == 0 {
			s.to = after
		}
	}
}

// ---- EPUB 2: the NCX ----

var (
	ncxDepth    = regexp.MustCompile(`(name=["']dtb:depth["']\s+content=["'])[^"']*(["'])|(content=["'])[^"']*(["']\s+name=["']dtb:depth["'])`)
	xmlEncoding = regexp.MustCompile(`^([^>]*encoding=["'])([^"']+)`)
)

// withNavMap replaces the navMap of an NCX; its head and its page list stay.
// One that can't be edited is written anew.
func withNavMap(doc []byte, name, title string, list []epub.ContentsEntry) []byte {
	if m := xmlEncoding.FindSubmatch(doc); m != nil && !strings.EqualFold(string(m[2]), "utf-8") {
		r, err := charset.NewReaderLabel(string(m[2]), bytes.NewReader(doc[len(m[0]):]))
		if err != nil {
			return ncxDocument(name, title, list)
		}
		rest, err := io.ReadAll(r)
		if err != nil {
			return ncxDocument(name, title, list)
		}
		doc = slices.Concat(m[1], []byte("UTF-8"), rest)
	}
	tag, from, to := findElement(doc, "navMap")
	if to == 0 {
		return ncxDocument(name, title, list)
	}
	ns := prefix(tag)
	points := navPoints(name, ns, list)
	if bytes.HasSuffix(tag, []byte("/>")) { // empty: from and to are behind it
		from -= len(tag)
		points = "<" + ns + "navMap>" + points + "</" + ns + "navMap>"
	}
	head := ncxDepth.ReplaceAll(doc[:from], fmt.Appendf(nil, "${1}${3}%d${2}${4}", levels(list)))
	return slices.Concat(head, []byte(points), doc[to:])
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

var (
	mediaTypeAttr  = regexp.MustCompile(`(\smedia-type\s*=\s*["'])[^"']*(["'])`)
	tocAttr        = regexp.MustCompile(`\stoc\s*=\s*("[^"]*"|'[^']*')`)
	propertiesAttr = regexp.MustCompile(`(\sproperties\s*=\s*["'])([^"']*)(["'])`)
)

// withNCXType gives an NCX its media type. Some books call it a page, and
// kepubify would wrap it in one, so that no reader finds the list.
func withNCXType(opf []byte) []byte {
	var out bytes.Buffer
	pos := 0
	err := eachElement(opf, func(e xml.StartElement, from, to int) {
		if e.Name.Local != "item" || !strings.HasSuffix(strings.ToLower(attr(e, "href")), ".ncx") || attr(e, "media-type") == ncxType {
			return
		}
		out.Write(opf[pos:from])
		out.Write(mediaTypeAttr.ReplaceAll(opf[from:to], []byte("${1}"+ncxType+"${2}")))
		pos = to
	})
	if err != nil {
		return opf
	}
	out.Write(opf[pos:])
	return out.Bytes()
}

const ncxType = "application/x-dtbncx+xml"

// withNCXItem lists an NCX, next to the package document, as the book's
// contents list.
func withNCXItem(opf []byte, file string) ([]byte, error) {
	id := freeID(opf)
	opf, err := withItem(opf, fmt.Sprintf(`id="%s" href="%s" media-type="%s"`, id, file, ncxType))
	if err != nil {
		return nil, err
	}
	tag, start, end := findElement(opf, "spine")
	if end == 0 {
		return nil, errors.New("package document has no <spine>")
	}
	name := 1 + len(prefix(tag)) + len("spine")
	return slices.Concat(opf[:start-len(tag)], tag[:name], []byte(` toc="`+id+`"`), tocAttr.ReplaceAll(tag[name:], nil), opf[start:]), nil
}

// withNavItem makes the file at href the book's nav document in place of the
// one that isOld knows by its href.
func withNavItem(opf []byte, href string, isOld func(href string) bool) ([]byte, error) {
	var out bytes.Buffer
	pos := 0
	err := eachElement(opf, func(e xml.StartElement, from, to int) {
		if e.Name.Local != "item" || !isOld(attr(e, "href")) {
			return
		}
		out.Write(opf[pos:from])
		out.Write(propertiesAttr.ReplaceAllFunc(opf[from:to], func(a []byte) []byte {
			m := propertiesAttr.FindSubmatch(a)
			words := slices.DeleteFunc(strings.Fields(string(m[2])), func(w string) bool { return w == "nav" })
			if len(words) == 0 {
				return nil
			}
			return slices.Concat(m[1], []byte(strings.Join(words, " ")), m[3])
		}))
		pos = to
	})
	if err != nil {
		return nil, err
	}
	out.Write(opf[pos:])
	return withItem(out.Bytes(), fmt.Sprintf(`id="%s" href="%s" properties="nav" media-type="application/xhtml+xml"`, freeID(opf), esc(href)))
}

// withItem adds an item to the manifest.
func withItem(opf []byte, attrs string) ([]byte, error) {
	tag, _, end := findElement(opf, "manifest")
	if end == 0 {
		return nil, errors.New("package document has no <manifest>")
	}
	return slices.Concat(opf[:end], []byte("<"+prefix(tag)+"item "+attrs+"/>"), opf[end:]), nil
}

// freeID is an id the package document does not have.
func freeID(opf []byte) string {
	id := "full-contents"
	for i := 2; bytes.Contains(opf, []byte(id)); i++ {
		id = fmt.Sprintf("full-contents-%d", i)
	}
	return id
}

func rawDecoder(doc []byte) *xml.Decoder {
	d := xml.NewDecoder(bytes.NewReader(doc))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return d
}

// eachElement calls fn for each start tag of an XML document, with where it
// is.
func eachElement(doc []byte, fn func(e xml.StartElement, from, to int)) error {
	d := rawDecoder(doc)
	for {
		before := int(d.InputOffset())
		tok, err := d.RawToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if e, ok := tok.(xml.StartElement); ok {
			fn(e, before, int(d.InputOffset()))
		}
	}
}

// findElement finds the first element with a local name in an XML document:
// its start tag as written, and where its content is (behind the tag, when
// it is an empty one). end is 0 when there is none.
func findElement(doc []byte, local string) (tag []byte, start, end int) {
	d := rawDecoder(doc)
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
