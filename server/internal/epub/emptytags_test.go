package epub_test

import (
	"testing"

	"bookserver/internal/epub"
)

// In XHTML a tag that HTML reads raw text after (title, script, style,
// textarea) can be empty. The page goes on after it.
func TestTextAfterEmptyTags(t *testing.T) {
	const body = "<body><h1>One</h1><p>The keeper slept.</p></body></html>"
	for _, head := range []string{
		"<title/>", "<title />", `<script src="a.js"/>`, `<style type="text/css"/>`,
		`<title/><script src="a.js"/>`, `<title>A book</title><script src="a.js"/>`, "<title></title>",
	} {
		title, text := epub.HTMLText([]byte(`<html xmlns="http://www.w3.org/1999/xhtml"><head>` + head + "</head>" + body))
		if title != "One" || text != "One\nThe keeper slept." {
			t.Errorf("%s: title %q, text %q", head, title, text)
		}
	}
	if _, text := epub.HTMLText([]byte("<html><body><p>Before</p><textarea/><p>After</p></body></html>")); text != "Before\nAfter" {
		t.Errorf("textarea: %q", text)
	}
	// Not empty: what is inside is still no text of the page.
	if _, text := epub.HTMLText([]byte("<html><head><script>if (a < b) {}</script></head>" + body)); text != "One\nThe keeper slept." {
		t.Errorf("script: %q", text)
	}
}
