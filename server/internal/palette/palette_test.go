package palette

import (
	"image"
	"image/color"
	"testing"
)

func fill(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func TestFromImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 300))
	fill(img, image.Rect(0, 0, 200, 180), color.RGBA{20, 40, 120, 255})     // 60 % navy
	fill(img, image.Rect(0, 180, 200, 270), color.RGBA{230, 120, 40, 255})  // 30 % orange
	fill(img, image.Rect(0, 270, 200, 300), color.RGBA{250, 250, 245, 255}) // 10 % white
	got := FromImage(img, 5)
	want := []string{"#142878", "#e67828", "#fafaf5"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestOneColour(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	fill(img, img.Bounds(), color.RGBA{200, 10, 10, 255})
	if got := FromImage(img, 5); len(got) != 1 || got[0] != "#c80a0a" {
		t.Fatalf("got %v", got)
	}
}

func TestRoundTrip(t *testing.T) {
	for _, c := range []color.RGBA{{0, 0, 0, 255}, {255, 255, 255, 255}, {12, 200, 99, 255}} {
		r, g, b, _ := c.RGBA()
		want := (&hexer{c}).String()
		if got := toLab(r, g, b).hex(); got != want {
			t.Errorf("%v: got %s want %s", c, got, want)
		}
	}
}

type hexer struct{ c color.RGBA }

func (h *hexer) String() string {
	const d = "0123456789abcdef"
	b := []byte{'#', d[h.c.R>>4], d[h.c.R&15], d[h.c.G>>4], d[h.c.G&15], d[h.c.B>>4], d[h.c.B&15]}
	return string(b)
}
