// Package htmlclean turns untrusted book descriptions into a small, safe
// subset of HTML: paragraphs, line breaks, emphasis, lists, quotes and
// headings, with no attributes at all. Anything else is reduced to its text;
// script and style contents are dropped. Plain text is turned into
// paragraphs.
package htmlclean

import (
	"html"
	"regexp"
	"strings"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var allowed = map[atom.Atom]string{
	atom.P: "p", atom.Br: "br", atom.B: "b", atom.Strong: "strong", atom.I: "i", atom.Em: "em",
	atom.U: "u", atom.S: "s", atom.Sub: "sub", atom.Sup: "sup", atom.Small: "small",
	atom.Ul: "ul", atom.Ol: "ol", atom.Li: "li", atom.Blockquote: "blockquote",
	atom.H1: "h3", atom.H2: "h3", atom.H3: "h3", atom.H4: "h4", atom.H5: "h5", atom.H6: "h6",
	atom.Hr: "hr",
	// Block wrappers become paragraphs.
	atom.Div: "p",
}

var blocks = map[string]bool{"p": true, "ul": true, "ol": true, "blockquote": true, "h3": true, "h4": true, "h5": true, "h6": true}

var dropContent = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Head: true, atom.Title: true,
	atom.Iframe: true, atom.Object: true, atom.Noscript: true, atom.Template: true,
}

// tagLike finds a real tag: no white space after "<", so text such as
// "x < y … y > z" stays plain text.
var tagLike = regexp.MustCompile(`</?[a-zA-Z][a-zA-Z0-9]*(\s[^>]*)?/?>`)

// Clean returns sanitised HTML, or "" if nothing readable is left.
func Clean(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !tagLike.MatchString(s) {
		return fromText(html.UnescapeString(s))
	}

	var b strings.Builder
	z := xhtml.NewTokenizer(strings.NewReader(s))
	skip := 0          // inside a dropped element
	open := []string{} // emitted open tags, for balancing
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			break
		}
		tok := z.Token()
		a := tok.DataAtom
		switch tt {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			if dropContent[a] {
				if tt == xhtml.StartTagToken {
					skip++
				}
				continue
			}
			if skip > 0 {
				continue
			}
			name, ok := allowed[a]
			if !ok {
				continue
			}
			if name == "br" || name == "hr" {
				b.WriteString("<" + name + ">")
				continue
			}
			if tt == xhtml.SelfClosingTagToken {
				continue
			}
			if blocks[name] {
				// A block inside a paragraph (Calibre's <div><p>): close the
				// paragraph first, as a browser would.
				for i := len(open) - 1; i >= 0; i-- {
					if open[i] == "p" {
						for j := len(open) - 1; j >= i; j-- {
							b.WriteString("</" + open[j] + ">")
						}
						open = open[:i]
						break
					}
				}
			}
			b.WriteString("<" + name + ">")
			open = append(open, name)
		case xhtml.EndTagToken:
			if dropContent[a] {
				if skip > 0 {
					skip--
				}
				continue
			}
			if skip > 0 {
				continue
			}
			name, ok := allowed[a]
			if !ok || name == "br" || name == "hr" {
				continue
			}
			// Close up to the matching open tag; ignore strays.
			for i := len(open) - 1; i >= 0; i-- {
				if open[i] == name {
					for j := len(open) - 1; j >= i; j-- {
						b.WriteString("</" + open[j] + ">")
					}
					open = open[:i]
					break
				}
			}
		case xhtml.TextToken:
			if skip == 0 {
				b.WriteString(html.EscapeString(tok.Data))
			}
		}
	}
	for i := len(open) - 1; i >= 0; i-- {
		b.WriteString("</" + open[i] + ">")
	}
	out := strings.TrimSpace(b.String())
	if strings.TrimSpace(Text(out)) == "" {
		return ""
	}
	return removeEmpty(out)
}

var emptyPara = regexp.MustCompile(`<p>(\s|\x{00a0}|&nbsp;|&#160;|<br>)*</p>`)

func removeEmpty(s string) string {
	return strings.TrimSpace(emptyPara.ReplaceAllString(s, ""))
}

func fromText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for _, para := range regexp.MustCompile(`\n\s*\n`).Split(s, -1) {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		lines := strings.Split(para, "\n")
		for i := range lines {
			lines[i] = html.EscapeString(strings.TrimSpace(lines[i]))
		}
		b.WriteString("<p>" + strings.Join(lines, "<br>") + "</p>")
	}
	return b.String()
}

// Text strips all markup, for search or previews.
func Text(s string) string {
	var b strings.Builder
	z := xhtml.NewTokenizer(strings.NewReader(s))
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			break
		}
		if tt == xhtml.TextToken {
			b.Write(z.Text())
		}
	}
	return b.String()
}
