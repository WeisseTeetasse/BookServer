package palette

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/events"
	"bookserver/internal/store/storetest"
)

// bands paints horizontal bands of the given heights, top to bottom.
func bands(w int, parts ...struct {
	h int
	c color.RGBA
}) *image.RGBA {
	total := 0
	for _, p := range parts {
		total += p.h
	}
	img := image.NewRGBA(image.Rect(0, 0, w, total))
	y := 0
	for _, p := range parts {
		fill(img, image.Rect(0, y, w, y+p.h), p.c)
		y += p.h
	}
	return img
}

type band = struct {
	h int
	c color.RGBA
}

// FromImage returns at most max colours, the most prominent first, and
// nothing for max <= 0, an empty or a fully transparent image.
func TestFromImageMax(t *testing.T) {
	img := bands(200,
		band{120, color.RGBA{20, 40, 120, 255}},  // 40 % navy
		band{75, color.RGBA{230, 120, 40, 255}},  // 25 % orange
		band{45, color.RGBA{250, 250, 245, 255}}, // 15 % white
		band{30, color.RGBA{30, 160, 60, 255}},   // 10 % green
		band{30, color.RGBA{200, 20, 120, 255}})  // 10 % magenta
	for max := 1; max <= 8; max++ {
		got := FromImage(img, max)
		if len(got) == 0 || len(got) > max || got[0] != "#142878" {
			t.Errorf("max %d: %v", max, got)
		}
	}
	if got := FromImage(img, 2); !reflect.DeepEqual(got, []string{"#142878", "#e67828"}) {
		t.Errorf("two most prominent: %v", got)
	}
	if got := FromImage(img, 5); len(got) != 5 {
		t.Errorf("five clear colours, got %v", got)
	}
	if got := FromImage(img, 0); got != nil {
		t.Errorf("max 0: %v", got)
	}
	if got := FromImage(image.NewRGBA(image.Rect(0, 0, 0, 0)), 5); got != nil {
		t.Errorf("empty image: %v", got)
	}
	if got := FromImage(image.NewNRGBA(image.Rect(0, 0, 50, 50)), 5); got != nil {
		t.Errorf("transparent image: %v", got)
	}
}

// The same image always gives the same palette, even a noisy one.
func TestFromImageDeterministic(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 450))
	seed := uint32(12345)
	for y := 0; y < 450; y++ {
		for x := 0; x < 300; x++ {
			seed = seed*1664525 + 1013904223
			img.SetRGBA(x, y, color.RGBA{uint8(seed >> 24), uint8(seed >> 16), uint8(seed >> 8), 255})
		}
	}
	first := FromImage(img, MaxColors)
	if len(first) == 0 || len(first) > MaxColors {
		t.Fatalf("palette %v", first)
	}
	for i := 0; i < 5; i++ {
		if got := FromImage(img, MaxColors); !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d: %v, first %v", i, got, first)
		}
	}
}

// A colour covering under 4 % is left out unless it is vivid (then 1 %
// is enough), and a colour that looks almost like a more prominent one is
// left out.
func TestFromImageSmallAndSimilar(t *testing.T) {
	// 480x720 is sampled every 10 pixels: 20-row bands are about 2.8 %.
	img := bands(480,
		band{20, color.RGBA{220, 20, 20, 255}},    // small vivid red: kept
		band{20, color.RGBA{120, 120, 120, 255}},  // small dull grey: left out
		band{680, color.RGBA{200, 200, 200, 255}}) // light grey background
	if got := FromImage(img, 5); !reflect.DeepEqual(got, []string{"#c8c8c8", "#dc1414"}) {
		t.Errorf("small areas: %v", got)
	}

	img = bands(200,
		band{150, color.RGBA{20, 40, 120, 255}},  // navy
		band{120, color.RGBA{22, 42, 124, 255}},  // almost the same navy
		band{30, color.RGBA{250, 250, 245, 255}}) // white
	if got := FromImage(img, 5); !reflect.DeepEqual(got, []string{"#142878", "#fafaf5"}) {
		t.Errorf("similar colours: %v", got)
	}
}

// FromFile reads an image file; missing or unreadable files give nil.
func TestFromFile(t *testing.T) {
	dir := t.TempDir()
	if c, a := FromFile(filepath.Join(dir, "missing.jpg")); c != nil || a != "" {
		t.Error("missing file")
	}
	bad := filepath.Join(dir, "bad.jpg")
	if err := os.WriteFile(bad, []byte("not an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, a := FromFile(bad); c != nil || a != "" {
		t.Error("garbage file")
	}
	good := filepath.Join(dir, "thumb.png")
	writePNG(t, good, color.RGBA{200, 10, 10, 255})
	if got, accent := FromFile(good); !reflect.DeepEqual(got, []string{"#c80a0a"}) || accent == "" {
		t.Errorf("png: %v", got)
	}
}

func writePNG(t *testing.T, path string, c color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 36, 54))
	fill(img, img.Bounds(), c)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

// Decode reads a stored palette; bad data gives nil.
func TestDecode(t *testing.T) {
	if got := Decode(`["#112233","#445566"]`); !reflect.DeepEqual(got, []string{"#112233", "#445566"}) {
		t.Errorf("good: %v", got)
	}
	for _, bad := range []string{"", "not json", `{"a":1}`, `[1,2]`, `["#112233"`} {
		if got := Decode(bad); got != nil {
			t.Errorf("Decode(%q) = %v", bad, got)
		}
	}
}

// The worker fills in the palettes of covers that have none (or an old
// one), stores an empty palette for an unreadable cover so it is not
// retried, skips books without a cover, and announces the books it updated.
func TestWorkerFill(t *testing.T) {
	ctx := context.Background()
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := storetest.Open(ctx, paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, cover_version, added_at, updated_at) VALUES
		(1, 'u1', 'Red', 'Red', 1, ?1, ?1), (2, 'u2', 'Broken', 'Broken', 1, ?1, ?1), (3, 'u3', 'None', 'None', 0, ?1, ?1)`, now); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"u1", "u2"} {
		if err := os.MkdirAll(filepath.Dir(paths.CoverPath(u, "thumb")), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writePNG(t, paths.CoverPath("u1", "thumb"), color.RGBA{200, 10, 10, 255})
	if err := os.WriteFile(paths.CoverPath("u2", "thumb"), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}

	broker := events.NewBroker()
	_, _, ch, cancel := broker.Subscribe(0)
	defer cancel()
	w := Worker{Store: st, Events: broker, Paths: paths}
	if err := w.fill(ctx); err != nil {
		t.Fatal(err)
	}
	palettes := func() map[int64]string {
		rows, err := st.R.QueryContext(ctx, `SELECT book_id, cover_version, colors FROM cover_palettes`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[int64]string{}
		for rows.Next() {
			var id, v int64
			var c string
			if err := rows.Scan(&id, &v, &c); err != nil {
				t.Fatal(err)
			}
			out[id] = c
		}
		return out
	}
	if got := palettes(); !reflect.DeepEqual(got, map[int64]string{1: `["#c80a0a"]`, 2: `[]`}) {
		t.Fatalf("palettes %v", got)
	}
	select {
	case ev := <-ch:
		var le struct {
			Action  string  `json:"action"`
			BookIDs []int64 `json:"bookIds"`
		}
		if ev.Name != "library" || json.Unmarshal(ev.Data, &le) != nil || le.Action != "updated" || !reflect.DeepEqual(le.BookIDs, []int64{1, 2}) {
			t.Fatalf("event %s %s", ev.Name, ev.Data)
		}
	default:
		t.Fatal("no library event")
	}

	// A new cover version is worked out again; nothing else is touched.
	writePNG(t, paths.CoverPath("u1", "thumb"), color.RGBA{10, 10, 200, 255})
	if _, err := st.W.ExecContext(ctx, `UPDATE books SET cover_version = 2 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := w.fill(ctx); err != nil {
		t.Fatal(err)
	}
	if got := palettes(); got[1] != `["#0a0ac8"]` || got[2] != `[]` {
		t.Fatalf("after a new cover: %v", got)
	}
	select {
	case ev := <-ch:
		if string(ev.Data) != `{"action":"updated","bookIds":[1]}` {
			t.Fatalf("event %s", ev.Data)
		}
	default:
		t.Fatal("no library event for the new cover")
	}
}

// Run fills missing palettes at start and again after a library event.
func TestWorkerRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := storetest.Open(ctx, paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	add := func(id int64, u string, c color.RGBA) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, cover_version, added_at, updated_at) VALUES (?, ?, 'T', 'T', 1, ?, ?)`,
			id, u, time.Now().UTC(), time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(paths.CoverPath(u, "thumb")), 0o755); err != nil {
			t.Fatal(err)
		}
		writePNG(t, paths.CoverPath(u, "thumb"), c)
	}
	has := func(id int64) bool {
		var n int
		_ = st.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM cover_palettes WHERE book_id = ?`, id).Scan(&n)
		return n == 1
	}
	waitFor := func(id int64) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); !has(id); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no palette for book %d", id)
			}
		}
	}
	add(1, "u1", color.RGBA{200, 10, 10, 255})
	broker := events.NewBroker()
	stopped := make(chan struct{})
	go func() { Worker{Store: st, Events: broker, Paths: paths}.Run(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }()
	waitFor(1)
	add(2, "u2", color.RGBA{10, 200, 10, 255})
	broker.Publish("library", map[string]any{"action": "added", "bookIds": []int64{2}})
	waitFor(2)
}
