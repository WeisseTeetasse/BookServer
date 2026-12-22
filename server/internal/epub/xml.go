package epub

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"golang.org/x/net/html/charset"
)

// node is a minimal XML tree. Names are local names (namespace prefixes are
// ignored), attributes are keyed by local name; the first one wins.
type node struct {
	name     string
	attrs    map[string]string
	children []*node
	chars    strings.Builder
}

// textName names the nodes that hold text.
const textName = "#text"

func parseXML(data []byte) (*node, error) { return parse(data, false) }

// parseHTML is for (X)HTML pages, which may leave void elements open.
func parseHTML(data []byte) (*node, error) { return parse(data, true) }

func parse(data []byte, htmlish bool) (*node, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	if htmlish {
		// Only for pages: in a package document <meta> has content.
		d.AutoClose = xml.HTMLAutoClose
	}
	d.Entity = xml.HTMLEntity
	d.CharsetReader = charset.NewReaderLabel

	root := &node{name: "#root"}
	stack := []*node{root}
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// Keep what was read if the root element is complete enough.
			if len(root.children) > 0 {
				break
			}
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &node{name: strings.ToLower(t.Name.Local), attrs: map[string]string{}}
			for _, a := range t.Attr {
				k := strings.ToLower(a.Name.Local)
				if _, seen := n.attrs[k]; !seen {
					n.attrs[k] = a.Value
				}
			}
			top := stack[len(stack)-1]
			top.children = append(top.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			// Pop to the matching element; ignore stray end tags.
			name := strings.ToLower(t.Name.Local)
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == name {
					stack = stack[:i]
					break
				}
			}
		case xml.CharData:
			// Text is a child of its own, so that "<a><b>1</b> Title</a>"
			// reads in the order it was written.
			if top := stack[len(stack)-1]; top != root {
				last := len(top.children) - 1
				if last < 0 || top.children[last].name != textName {
					top.children = append(top.children, &node{name: textName})
					last++
				}
				top.children[last].chars.Write(t)
			}
		}
	}
	if len(root.children) == 0 {
		return nil, errors.New("empty document")
	}
	return root.children[0], nil
}

func (n *node) attr(k string) string { return strings.TrimSpace(n.attrs[k]) }

// text is the element's character data and that of its descendants, in the
// order of the document.
func (n *node) text() string {
	var b strings.Builder
	n.walk(func(c *node) bool { b.WriteString(c.chars.String()); return true })
	return strings.TrimSpace(b.String())
}

// child is the first direct child with this local name.
func (n *node) child(name string) *node {
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

// findAll returns every descendant with this local name, in document order.
func (n *node) findAll(name string) []*node {
	var out []*node
	n.walk(func(c *node) bool {
		if c != n && c.name == name {
			out = append(out, c)
		}
		return true
	})
	return out
}

// walk visits n and its descendants depth-first until fn returns false.
func (n *node) walk(fn func(*node) bool) bool {
	if !fn(n) {
		return false
	}
	for _, c := range n.children {
		if !c.walk(fn) {
			return false
		}
	}
	return true
}
