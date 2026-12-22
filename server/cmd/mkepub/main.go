// Command mkepub writes the small made-up EPUBs the browser end-to-end tests
// upload (web/e2e). Nothing in them is real book text.
//
//	go run ./cmd/mkepub -out /path/to/folder
package main

import (
	"flag"
	"fmt"
	"image/color"
	"log"
	"os"
	"path/filepath"
	"strings"

	"bookserver/internal/epub/epubtest"
)

// Books are the e2e fixtures. The tests refer to them by title and file name.
type fixture struct {
	file string
	book epubtest.Book
}

var books = []fixture{
	{"lighthouse.epub", epubtest.Book{Title: "The Lighthouse Keeper", Authors: []string{"Ada Example"}, ISBN: "9780306406157",
		Series: "Coast Stories", SeriesIndex: "1", Language: "en", Date: "2001", Extra: "the gulls counted every wave",
		Cover: epubtest.JPEG(300, 450, color.RGBA{30, 60, 120, 255})}},
	{"harbour.epub", epubtest.Book{Title: "Harbour Lights", Authors: []string{"Ben Sample"}, Language: "en", Date: "2005",
		Extra: "a quiet ferry crossed at dawn", Cover: epubtest.JPEG(300, 450, color.RGBA{120, 60, 30, 255})}},
	{"orchard.epub", epubtest.Book{Title: "The Orchard Year", Authors: []string{"Cleo Placeholder"}, Language: "de", Date: "2019",
		Extra: "apples fell in october", Cover: epubtest.JPEG(300, 450, color.RGBA{40, 110, 60, 255})}},
	// Same ISBN as the first, different file: a suspected duplicate.
	{"lighthouse-again.epub", epubtest.Book{Title: "The Lighthouse Keeper", Authors: []string{"Ada Example"}, ISBN: "9780306406157",
		Language: "en", Date: "2001", Extra: "second edition marker", Cover: epubtest.JPEG(300, 450, color.RGBA{10, 10, 10, 255})}},
	// Uploaded through the API while the library is open (live updates).
	{"live.epub", epubtest.Book{Title: "Live Arrival", Authors: []string{"Dee Mockup"}, Language: "en", Date: "2024",
		Extra: "arrived while you watched", Cover: epubtest.JPEG(300, 450, color.RGBA{150, 40, 90, 255})}},
	// Dropped onto the window together (several files in one drop).
	{"drop-north.epub", epubtest.Book{Title: "North Window", Authors: []string{"Eve Fixture"}, Language: "en", Date: "2010",
		Extra: "frost on the glass", Cover: epubtest.JPEG(300, 450, color.RGBA{70, 90, 140, 255})}},
	{"drop-south.epub", epubtest.Book{Title: "South Window", Authors: []string{"Eve Fixture"}, Language: "en", Date: "2012",
		Extra: "sun on the sill", Cover: epubtest.JPEG(300, 450, color.RGBA{160, 120, 40, 255})}},
}

// voyage is a book long enough to read in the web reader: every sentence says
// where it is ("Chapter 2, sentence 14 …"), so a test can tell what a page shows.
var voyage = epubtest.Book{Title: "The Long Voyage", Authors: []string{"Fay Fictive"}, Language: "en", Date: "2015",
	Extra: "salt and rope", Cover: epubtest.JPEG(300, 450, color.RGBA{20, 80, 90, 255}), Chapters: chapters("Setting out", "Open water", "The calm", "Landfall")}

func chapters(titles ...string) []epubtest.Chapter {
	var out []epubtest.Chapter
	for c, title := range titles {
		var body strings.Builder
		for p := 0; p < 10; p++ {
			body.WriteString("<p>")
			for n := 1; n <= 6; n++ {
				fmt.Fprintf(&body, "Chapter %d, sentence %d, where the sail stands full and the water goes by. ", c+1, p*6+n)
			}
			body.WriteString("</p>")
		}
		out = append(out, epubtest.Chapter{Title: title, Body: body.String()})
	}
	return out
}

func main() {
	out := flag.String("out", "", "folder to write the EPUBs to")
	flag.Parse()
	if *out == "" {
		log.Fatal("-out is required")
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		log.Fatal(err)
	}
	books = append(books, fixture{"voyage.epub", voyage})
	for _, b := range books {
		if err := os.WriteFile(filepath.Join(*out, b.file), epubtest.Make(b.book), 0o644); err != nil {
			log.Fatal(err)
		}
	}
}
