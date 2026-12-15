package htmlclean

import "testing"

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "",
		"Plain text.\n\nSecond & last.": "<p>Plain text.</p><p>Second &amp; last.</p>",
		"Line one\nline two":            "<p>Line one<br>line two</p>",
		`<p class="x" onclick="evil()">Hi <b>there</b></p>`: "<p>Hi <b>there</b></p>",
		`<script>alert(1)</script><p>ok</p>`:                "<p>ok</p>",
		`<div><a href="javascript:x">link</a></div>`:        "<p>link</p>",
		`<p>unclosed <i>italic`:                             "<p>unclosed <i>italic</i></p>",
		`<p></p><p>&nbsp;</p><p>x</p>`:                      "<p>x</p>",
		`<img src=x onerror=alert(1)>`:                      "",
		"<div>\n<p>One</p><p>Two</p></div>":                 "<p>One</p><p>Two</p>",
		`<h1>Title</h1>`:                                    "<h3>Title</h3>",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}
