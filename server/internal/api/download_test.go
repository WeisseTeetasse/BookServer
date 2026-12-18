package api

import "testing"

// File names: "Title - Author", the Kobo version as .kepub.epub, nothing a file system refuses.
func TestDownloadName(t *testing.T) {
	for _, c := range []struct{ title, author, format, want string }{
		{"Golden Son", "Pierce Brown", "epub", "Golden Son - Pierce Brown.epub"},
		{"Golden Son", "Pierce Brown", "kepub", "Golden Son - Pierce Brown.kepub.epub"},
		{"AC/DC: Live? \"Yes\"", "", "epub", "AC DC Live Yes.epub"},
		{"  ...  ", "Ann", "epub", "Book - Ann.epub"},
		{"Tab\there", "Zoë Ödön", "epub", "Tabhere - Zoë Ödön.epub"},
	} {
		if got := downloadName(c.title, c.author, c.format); got != c.want {
			t.Errorf("downloadName(%q, %q, %q) = %q, want %q", c.title, c.author, c.format, got, c.want)
		}
	}
	long := ""
	for range 40 {
		long += "Word "
	}
	if got := []rune(downloadName(long, "", "epub")); len(got) > 160 {
		t.Errorf("long title gives %d characters", len(got))
	}
}

// Every browser gets a name: an ASCII fallback and the UTF-8 original.
func TestContentDisposition(t *testing.T) {
	got := contentDisposition(`Zoë "Q".epub`)
	want := `attachment; filename="Zo_ _Q_.epub"; filename*=UTF-8''Zo%C3%AB%20%22Q%22.epub`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
