package isbnscan

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The usual ways an ISBN is printed on a copyright page are all found and
// normalised to ISBN-13: "ISBN-13:", "ISBN-10:", "ISBN13", spaces, dots,
// hyphens of every kind, a lower-case x check digit, 979 numbers.
func TestFromTextSpellings(t *testing.T) {
	cases := map[string]string{
		"ISBN-13: 978-0-306-40615-7":   "9780306406157",
		"ISBN-10: 0-306-40615-2":       "9780306406157",
		"ISBN13 9780306406157":         "9780306406157",
		"ISBN: 0 306 40615 2":          "9780306406157",
		"isbn 978.0.306.40615.7":       "9780306406157",
		"ISBN 080442957x":              "9780804429573",
		"e-ISBN 978-0-306-40615-7":     "9780306406157",
		"ISBN 979-10-90636-07-1":       "9791090636071",
		"ISBN 978‑0‑306‑40615‑7":       "9780306406157", // no-break space, non-breaking hyphens
		"ISBN 978–0–306–40615–7":       "9780306406157", // en dashes
		"ISBN (paperback): 0306406152": "9780306406157",
	}
	for text, want := range cases {
		if got := FromText(text); !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("FromText(%q) = %v, want [%s]", text, got, want)
		}
	}
}

// The ISBN is the top signal for matching a book on Hardcover, so numbers
// that only look like one must not be returned: phone numbers (even with a
// 978 area code), other EAN-13 codes, unlabelled ISBN-10 shapes, digits
// inside longer numbers, bad check digits, ISBNs inside scripts.
func TestFromTextFalsePositives(t *testing.T) {
	for _, text := range []string{
		"Customer service: (978) 555-0123, open daily.",
		"Phone +1 978 555 0123 or fax 978-555-0199",
		"EAN 4006381333931",           // a valid EAN-13, not a book
		"ISBN 4006381333931",          // labelled, but neither an ISBN-13 nor an ISBN-10
		"Printed 2019. 0306406152",    // a bare ISBN-10 shape is not taken
		"Order no. 97803064061571234", // an ISBN inside a longer number
		"SKU 9780306406158",           // wrong check digit
		"Batch 20240101123045",
		"Copyright 1997–2023. All rights reserved. 1 3 5 7 9 10 8 6 4 2",
	} {
		if got := FromText(text); len(got) != 0 {
			t.Errorf("FromText(%q) = %v, want none", text, got)
		}
	}
}

// Best first: ebook-labelled, then other labelled, then bare 978/979
// numbers; the same ISBN printed as ISBN-10 and ISBN-13 is listed once.
func TestFromTextOrder(t *testing.T) {
	text := "9791090636071\n" +
		"ISBN 978-0-547-77374-2 (hardcover)\n" +
		"ISBN 0-306-40615-2 (e-book)\n" +
		"ISBN 978-0-306-40615-7\n"
	want := []string{"9780306406157", "9780547773742", "9791090636071"}
	if got := FromText(text); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// The ISBN on a colophon in the back matter is found; one hidden in a
// script or style of the copyright page is not.
func TestScanBackMatterAndScripts(t *testing.T) {
	var pages []string
	for i := 0; i < 20; i++ {
		pages = append(pages, page(fmt.Sprintf("<p>Chapter %d.</p>", i)))
	}
	pages[1] = page(`<p>Copyright 2001</p><script>var isbn = "ISBN 978-0-547-77374-2";</script><style>/* ISBN 9791090636071 */</style>`)
	pages[19] = page("<p>Colophon</p><p>ISBN&#160;978-0-306-40615-7</p>")
	got, err := Scan(writeEPUB(t, pages, true))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"9780306406157"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// A file that is not a zip is an error; an EPUB without ISBNs is an
// empty result, not an error.
func TestScanNoISBN(t *testing.T) {
	got, err := Scan(writeEPUB(t, []string{page("<p>Just a story.</p>")}, true))
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	notZip := filepath.Join(t.TempDir(), "b.epub")
	if err := os.WriteFile(notZip, []byte("ISBN 978-0-306-40615-7"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := Scan(notZip); err == nil {
		t.Fatalf("not a zip: %v, no error", got)
	}
}
