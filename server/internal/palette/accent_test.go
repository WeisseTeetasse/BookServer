package palette

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/events"
	"bookserver/internal/store/storetest"
)

func rgb(t *testing.T, hex string) (r, g, b int64) {
	t.Helper()
	if len(hex) != 7 {
		t.Fatalf("colour %q", hex)
	}
	n, err := strconv.ParseInt(hex[1:], 16, 32)
	if err != nil {
		t.Fatal(err)
	}
	return n >> 16, n >> 8 & 255, n & 255
}

// The colour people see in a cover wins over the paper, black and grey around
// it, and is dark enough to read on light paper.
func TestAccent(t *testing.T) {
	paper, black, grey := color.RGBA{246, 241, 231, 255}, color.RGBA{12, 12, 14, 255}, color.RGBA{128, 128, 128, 255}
	teal, red, gold := color.RGBA{20, 180, 170, 255}, color.RGBA{220, 30, 40, 255}, color.RGBA{240, 190, 60, 255}
	for name, c := range map[string]struct {
		img  image.Image
		want func(r, g, b int64) bool
	}{
		"teal on paper":        {bands(200, band{250, paper}, band{50, teal}), func(r, g, b int64) bool { return r < 60 && g > 90 && b > 80 }},
		"red on black":         {bands(200, band{260, black}, band{40, red}), func(r, g, b int64) bool { return r > 130 && g < 80 && b < 80 }},
		"more red than teal":   {bands(200, band{160, red}, band{140, teal}), func(r, g, b int64) bool { return r > 130 && g < 80 }},
		"light gold gets dark": {bands(200, band{300, gold}), func(r, g, b int64) bool { return r > g && g > b && r < 170 }},
		"grey":                 {bands(200, band{299, grey}, band{1, red}), func(r, g, b int64) bool { return max(r, g, b)-min(r, g, b) < 25 }},
	} {
		got := Accent(c.img)
		r, g, b := rgb(t, got)
		if !c.want(r, g, b) {
			t.Errorf("%s: %s", name, got)
		}
		// WCAG contrast on the card's cream (#fbf2df), for large figures.
		l := func(v int64) float64 { return toLinear(uint32(v * 257)) }
		lum := func(r, g, b int64) float64 { return 0.2126*l(r) + 0.7152*l(g) + 0.0722*l(b) }
		if ratio := (lum(0xfb, 0xf2, 0xdf) + .05) / (lum(r, g, b) + .05); ratio < 4.5 {
			t.Errorf("%s: contrast %.1f", name, ratio)
		}
	}
	if got := Accent(image.NewRGBA(image.Rect(0, 0, 50, 50))); got != "" {
		t.Errorf("transparent image: %s", got)
	}
}

// A palette from before there were accents is worked out once more, and only
// once, even when the cover cannot be read.
func TestWorkerFillsAccent(t *testing.T) {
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
	if _, err := st.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, cover_version, added_at, updated_at) VALUES
		(1, 'u1', 'Red', 'Red', 1, ?1, ?1), (2, 'u2', 'Gone', 'Gone', 1, ?1, ?1)`, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO cover_palettes (book_id, cover_version, colors) VALUES (1, 1, '["#c80a0a"]'), (2, 1, '["#123456"]')`); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.CoverPath("u1", "thumb")), 0o755); err != nil {
		t.Fatal(err)
	}
	writePNG(t, paths.CoverPath("u1", "thumb"), color.RGBA{200, 10, 10, 255})
	if err := (Worker{Store: st, Events: events.NewBroker(), Paths: paths}).fill(ctx); err != nil {
		t.Fatal(err)
	}
	accent := func(id int) (a string) {
		if err := st.R.QueryRowContext(ctx, `SELECT accent FROM cover_palettes WHERE book_id = ?`, id).Scan(&a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	if r, g, b := rgb(t, accent(1)); r < 130 || g > 80 || b > 80 {
		t.Errorf("accent of the red cover: %s", accent(1))
	}
	var kept string
	if err := st.R.QueryRowContext(ctx, `SELECT colors FROM cover_palettes WHERE book_id = 2`).Scan(&kept); err != nil || kept != `["#123456"]` {
		t.Errorf("colours of a cover that cannot be read now: %s %v", kept, err)
	}
	if accent(2) != "" {
		t.Errorf("accent without a cover file: %s", accent(2))
	}
	if left, err := st.RQ.BooksMissingPalette(ctx, 10); err != nil || len(left) != 0 {
		t.Errorf("still missing: %v %v", left, err)
	}
}

func BenchmarkAccent(b *testing.B) {
	img := bands(400, band{300, color.RGBA{20, 180, 170, 255}}, band{300, color.RGBA{220, 30, 40, 255}})
	b.ReportAllocs()
	for b.Loop() {
		Accent(img)
	}
}
