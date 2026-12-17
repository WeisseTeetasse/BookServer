package htmlclean

import (
	"strings"
	"testing"
)

// Descriptions keep their structure (paragraphs, lists, quotes, emphasis,
// headings, rules) without any attribute; scripts, styles, frames and other
// dropped elements lose their content; any other tag is reduced to its text;
// text stays escaped.
func TestCleanKeepsStructureDropsUnsafe(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<p style="color:red" class="x" id="y">Hi</p>`, "<p>Hi</p>"},
		{`<b onmouseover="steal()">B</b> and <i>I</i>`, "<b>B</b> and <i>I</i>"},
		{`<ul><li>One</li><li>Two</li></ul>`, "<ul><li>One</li><li>Two</li></ul>"},
		{`<ol type="a"><li>A</li></ol>`, "<ol><li>A</li></ol>"},
		{`<blockquote cite="x">Q</blockquote>`, "<blockquote>Q</blockquote>"},
		{`<p>a</p><hr/><p>b</p>`, "<p>a</p><hr><p>b</p>"},
		{`<p>one<br/>two</p>`, "<p>one<br>two</p>"},
		{`<h2>Sub</h2><h5>Small</h5>`, "<h3>Sub</h3><h5>Small</h5>"},
		{`<P>Up</P>`, "<p>Up</p>"},
		{`<style>p { x: y }</style><p>a</p>`, "<p>a</p>"},
		{`<SCRIPT>bad()</SCRIPT><p>text</p>`, "<p>text</p>"},
		{`<iframe src="https://example.com">inside</iframe><p>b</p>`, "<p>b</p>"},
		{`<noscript><p>no</p></noscript><p>yes</p>`, "<p>yes</p>"},
		{`<template><script>x()</script>y</template><p>z</p>`, "<p>z</p>"},
		{`<object data="x.swf">fallback</object><p>c</p>`, "<p>c</p>"},
		{`<p>ok</p><script>alert(1)`, "<p>ok</p>"},
		{`<span class="s">plain</span> text`, "plain text"},
		{`<a href="javascript:alert(1)">link</a> and <img src=y onerror=z>`, "link and"},
		{`<p>1 &lt; 2 &amp;&amp; 3 &gt; 2</p>`, "<p>1 &lt; 2 &amp;&amp; 3 &gt; 2</p>"},
		{`<p><b>bold <i>both</b> italic</i></p>`, "<p><b>bold <i>both</i></b> italic</p>"},
		{`</p>stray</b> end`, "stray end"},
		{`<p>&nbsp;</p>`, ""},
		{`<script>only()</script>`, ""},
	}
	for _, c := range cases {
		if got := Clean(c.in); got != c.want {
			t.Errorf("Clean(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// No output of Clean carries a script, an event handler, a link or any
// attribute, whatever the input.
func TestCleanOutputHasNoAttributes(t *testing.T) {
	for _, in := range []string{
		`<p onclick=x>a</p>`, `<div style="x"><p class=y>b</p></div>`, `<<p>>c<</p>>`,
		`<p title='<script>'>d</p>`, `<svg onload=alert(1)><p>e</p></svg>`, `<math><mi xlink:href="javascript:x">f</mi></math>`,
		`<p>g<!-- <script>x</script> --></p>`, `<![CDATA[<script>h</script>]]><p>i</p>`,
	} {
		out := Clean(in)
		low := strings.ToLower(out)
		for _, bad := range []string{"<script", "onclick", "onload", "style=", "class=", "href", "javascript:", " title="} {
			if strings.Contains(low, bad) {
				t.Errorf("Clean(%q) = %q contains %q", in, out, bad)
			}
		}
		// Every tag is one of the allowed ones, bare.
		for _, tag := range tagLike.FindAllString(out, -1) {
			name := strings.Trim(tag, "</>")
			if _, ok := map[string]bool{"p": true, "br": true, "b": true, "strong": true, "i": true, "em": true, "u": true, "s": true,
				"sub": true, "sup": true, "small": true, "ul": true, "ol": true, "li": true, "blockquote": true,
				"h3": true, "h4": true, "h5": true, "h6": true, "hr": true}[name]; !ok {
				t.Errorf("Clean(%q) = %q has tag %q", in, out, tag)
			}
		}
	}
}

// Plain text becomes paragraphs (blank lines) and line breaks (single
// newlines), with entities read and special characters escaped.
func TestCleanPlainText(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Tom &amp; Jerry", "<p>Tom &amp; Jerry</p>"},
		{"First.\r\n\r\nSecond.\r\nThird.", "<p>First.</p><p>Second.<br>Third.</p>"},
		{"One.\n   \n\n  Two.  ", "<p>One.</p><p>Two.</p>"},
		{"  \n\t ", ""},
	}
	for _, c := range cases {
		if got := Clean(c.in); got != c.want {
			t.Errorf("Clean(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Plain text that merely contains "<" and ">" is still plain text: its
// paragraphs become <p> elements and the brackets are escaped.
func TestCleanPlainTextWithAngleBrackets(t *testing.T) {
	in := "Where x < y holds.\n\nAnd y > z as well."
	want := "<p>Where x &lt; y holds.</p><p>And y &gt; z as well.</p>"
	if got := Clean(in); got != want {
		t.Errorf("Clean(%q)\n got %q\nwant %q", in, got, want)
	}
}

// Text gives the plain text of HTML, entities decoded.
func TestText(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<p>Tom &amp; <b>Jerry</b></p>`, "Tom & Jerry"},
		{`plain words`, "plain words"},
		{`<p class="x">a <i>b</i> c</p>`, "a b c"},
		{``, ""},
	}
	for _, c := range cases {
		if got := Text(c.in); got != c.want {
			t.Errorf("Text(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
