// Command devseed fills a development data folder with sample books, so UI
// work can start before real imports exist. Never run it on real data.
//
//	go run ./cmd/devseed -data ../../tmp/devdata -covers ../../prototypes/r3-fable/covers -extra 3000
//
// The first books come from catalog.json (with their covers, looked up by
// ISBN in -covers). -extra adds that many generated books on top, reusing
// the covers at random, to test the UI with a large library.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bookserver/internal/store"
)

//go:embed catalog.json
var catalogJSON []byte

type entry struct {
	Title       string   `json:"title"`
	Author      string   `json:"author"`
	ISBN        string   `json:"isbn"`
	Year        int      `json:"year"`
	Pages       int      `json:"pages"`
	Series      string   `json:"series"`
	Index       float64  `json:"index"`
	Status      string   `json:"status"`
	Progress    float64  `json:"progress"`
	Rating      float64  `json:"rating"`
	Tags        []string `json:"tags"`
	Added       string   `json:"added"`
	Finished    string   `json:"finished"`
	Description string   `json:"description"`
	Color       string   `json:"color"`
}

func main() {
	data := flag.String("data", "", "data folder (required; created if missing)")
	covers := flag.String("covers", "", "folder with <isbn>.jpg covers")
	extra := flag.Int("extra", 0, "generated books to add on top of the catalog")
	flag.Parse()
	if *data == "" {
		log.Fatal("-data is required")
	}
	ctx := context.Background()
	if err := os.MkdirAll(*data, 0o755); err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(*data, "bookserver.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	var n int
	_ = st.R.QueryRowContext(ctx, "SELECT COUNT(*) FROM books").Scan(&n)
	if n > 0 {
		log.Fatalf("%s already has %d books; use an empty data folder", *data, n)
	}

	var cat []entry
	if err := json.Unmarshal(catalogJSON, &cat); err != nil {
		log.Fatal(err)
	}
	var coverFiles []string
	if *covers != "" {
		coverFiles, _ = filepath.Glob(filepath.Join(*covers, "*.jpg"))
	}

	rng := rand.New(rand.NewPCG(1, 2))
	all := append([]entry{}, cat...)
	all = append(all, generate(rng, *extra, coverFiles)...)

	tx, err := st.W.BeginTx(ctx, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer tx.Rollback()
	authors, series := map[string]int64{}, map[string]int64{}
	id := func(m map[string]int64, table, name string) int64 {
		if v, ok := m[name]; ok {
			return v
		}
		sortName := name
		if table == "authors" {
			if i := strings.LastIndex(name, " "); i > 0 {
				sortName = name[i+1:] + ", " + name[:i]
			}
		} else {
			sortName = strings.TrimPrefix(name, "The ")
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO "+table+" (name, sort_name) VALUES (?, ?)", name, sortName)
		if err != nil {
			log.Fatal(err)
		}
		v, _ := res.LastInsertId()
		m[name] = v
		return v
	}

	now := time.Now().UTC()
	for i, e := range all {
		uuid := fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		added, err := time.Parse("2006-01-02", e.Added)
		if err != nil {
			added = now.Add(-time.Duration(i) * time.Hour)
		}
		added = added.Add(time.Duration(i) * time.Second)
		coverVersion := 0
		if src := coverFor(e, *covers, coverFiles); src != "" {
			dir := filepath.Join(*data, "covers", uuid)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				log.Fatal(err)
			}
			copyFile(src, filepath.Join(dir, "full.jpg"))
			copyFile(src, filepath.Join(dir, "thumb.jpg"))
			coverVersion = 1
		}
		var seriesID any
		var seriesIndex any
		if e.Series != "" {
			seriesID = id(series, "series", e.Series)
			seriesIndex = e.Index
		}
		pub := ""
		if e.Year > 0 {
			pub = fmt.Sprintf("%04d", e.Year)
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO books (uuid, title, sort_title, description, language,
				published_date, isbn, page_count, series_id, series_index, cover_version, cover_color, added_at, updated_at)
			VALUES (?, ?, ?, ?, 'en', NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?)`,
			uuid, e.Title, sortTitle(e.Title), e.Description, pub, e.ISBN, e.Pages, seriesID, seriesIndex,
			coverVersion, e.Color, added, added)
		if err != nil {
			log.Fatal(err)
		}
		bookID, _ := res.LastInsertId()
		for pos, a := range strings.Split(e.Author, " & ") {
			if _, err := tx.ExecContext(ctx, "INSERT INTO book_authors (book_id, author_id, position) VALUES (?, ?, ?)",
				bookID, id(authors, "authors", a), pos); err != nil {
				log.Fatal(err)
			}
		}
		for _, t := range e.Tags {
			if _, err := tx.ExecContext(ctx, "INSERT INTO tags (name) VALUES (?) ON CONFLICT DO NOTHING", t); err != nil {
				log.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO book_tags (book_id, tag_id) SELECT ?, id FROM tags WHERE name = ?", bookID, t); err != nil {
				log.Fatal(err)
			}
		}
		if e.Status != "" && e.Status != "unread" {
			var fin any
			if t, err := time.Parse("2006-01-02", e.Finished); err == nil {
				fin = t
			}
			var prog, rating any
			if e.Progress > 0 {
				prog = e.Progress
			}
			if e.Rating > 0 {
				rating = e.Rating
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO reading_states (book_id, status, progress, rating, finished_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?)`, bookID, e.Status, prog, rating, fin, now); err != nil {
				log.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		log.Fatal(err)
	}
	log.Printf("seeded %d books, %d authors, %d series into %s", len(all), len(authors), len(series), *data)
}

func coverFor(e entry, dir string, files []string) string {
	if dir == "" {
		return ""
	}
	if e.ISBN != "" {
		p := filepath.Join(dir, e.ISBN+".jpg")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if strings.HasPrefix(e.ISBN, "gen-") && len(files) > 0 {
		var k int
		fmt.Sscanf(e.ISBN, "gen-%d", &k)
		if k%9 == 0 {
			return "" // some books without a cover, like real libraries
		}
		return files[k%len(files)]
	}
	return ""
}

func copyFile(src, dst string) {
	in, err := os.Open(src)
	if err != nil {
		log.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		log.Fatal(err)
	}
	if err := out.Close(); err != nil {
		log.Fatal(err)
	}
}

func sortTitle(t string) string {
	for _, a := range []string{"The ", "A ", "An "} {
		if strings.HasPrefix(t, a) {
			return strings.TrimPrefix(t, a) + ", " + strings.TrimSpace(a)
		}
	}
	return t
}

var (
	adjectives = []string{"Silent", "Hollow", "Burning", "Last", "Glass", "Northern", "Quiet", "Broken", "Golden", "Distant",
		"Hidden", "Iron", "Paper", "Salt", "Winter", "Long", "Lost", "Bright", "Drowned", "Second"}
	nouns = []string{"Harbour", "Archive", "Orchard", "Lantern", "Kingdom", "Machine", "River", "Garden", "Tide", "Atlas",
		"Signal", "Tower", "Station", "Library", "Forest", "Engine", "Compass", "Island", "Mirror", "Choir"}
	first = []string{"Ada", "Bruno", "Clara", "Dmitri", "Elena", "Farid", "Greta", "Hugo", "Ines", "Jonas", "Kaito", "Lena",
		"Malik", "Nora", "Otto", "Priya", "Quinn", "Rosa", "Samir", "Tove", "Ulla", "Viktor", "Wen", "Yara"}
	last = []string{"Abernathy", "Brandt", "Castell", "Dahl", "Ekwueme", "Fontaine", "Gallo", "Halvorsen", "Ivers", "Juarez",
		"Kowalski", "Lindqvist", "Moreau", "Nakamura", "Okafor", "Petrov", "Quast", "Rahman", "Sato", "Tanaka", "Ueda", "Varga"}
	palette = []string{"#bc5839", "#242320", "#638865", "#393837", "#68606d", "#322829", "#786462", "#616f86", "#475348",
		"#62746e", "#334237", "#62471b", "#8a6f4d", "#2f4a5e", "#9a3b3b", "#c79a4a"}
	statuses = []string{"unread", "unread", "unread", "want", "want", "read", "read", "reading", "dnf"}
)

func generate(rng *rand.Rand, n int, covers []string) []entry {
	out := make([]entry, 0, n)
	authorPool := make([]string, 0, 300)
	for len(authorPool) < 300 {
		authorPool = append(authorPool, first[rng.IntN(len(first))]+" "+last[rng.IntN(len(last))])
	}
	var seriesName string
	var seriesLeft int
	var seriesAuthor string
	var seriesIdx float64
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range n {
		e := entry{
			ISBN:        fmt.Sprintf("gen-%d", i+1),
			Year:        1950 + rng.IntN(76),
			Pages:       150 + rng.IntN(700),
			Color:       palette[rng.IntN(len(palette))],
			Added:       base.Add(time.Duration(rng.IntN(700*24)) * time.Hour).Format("2006-01-02"),
			Status:      statuses[rng.IntN(len(statuses))],
			Description: "A generated book for testing large libraries.",
		}
		e.Title = adjectives[rng.IntN(len(adjectives))] + " " + nouns[rng.IntN(len(nouns))]
		if rng.IntN(3) == 0 {
			e.Title = "The " + e.Title
		}
		if seriesLeft == 0 && rng.IntN(5) == 0 {
			seriesName = "The " + nouns[rng.IntN(len(nouns))] + " " + []string{"Cycle", "Trilogy", "Chronicles", "Saga", "Quartet"}[rng.IntN(5)]
			seriesLeft = 2 + rng.IntN(5)
			seriesAuthor = authorPool[rng.IntN(len(authorPool))]
			seriesIdx = 0
		}
		if seriesLeft > 0 {
			seriesLeft--
			seriesIdx++
			e.Series, e.Index, e.Author = seriesName, seriesIdx, seriesAuthor
		} else {
			e.Author = authorPool[rng.IntN(len(authorPool))]
		}
		switch e.Status {
		case "reading":
			e.Progress = float64(rng.IntN(95)+1) / 100
		case "dnf":
			e.Progress = float64(rng.IntN(60)+1) / 100
		case "read":
			e.Progress = 1
			e.Rating = float64(rng.IntN(9)+2) / 2
		}
		out = append(out, e)
	}
	return out
}
