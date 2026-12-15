package covers

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
)

func TestSave(t *testing.T) {
	p := config.NewPaths(t.TempDir())
	png := epubtest.PNG(1200, 1800, color.RGBA{20, 60, 200, 255})
	res, err := Save(p, "u1", png)
	if err != nil {
		t.Fatal(err)
	}
	if res.Color != "#143cc8" || res.Width != 1200 {
		t.Fatalf("result: %+v", res)
	}
	full, _ := os.ReadFile(p.CoverPath("u1", "full"))
	if _, err := jpeg.Decode(bytes.NewReader(full)); err != nil {
		t.Fatalf("full is not a JPEG: %v", err)
	}
	thumb, _ := os.ReadFile(p.CoverPath("u1", "thumb"))
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(thumb))
	if err != nil || cfg.Width != ThumbWidth || cfg.Height != ThumbHeight {
		t.Fatalf("thumb %dx%d: %v", cfg.Width, cfg.Height, err)
	}

	// A JPEG original is kept byte for byte.
	jpg := epubtest.JPEG(100, 150, color.White)
	if _, err := Save(p, "u2", jpg); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p.CoverPath("u2", "full")); !bytes.Equal(got, jpg) {
		t.Fatal("JPEG original was re-encoded")
	}
	// Small covers are not scaled up.
	if b := Thumbnail(image.NewRGBA(image.Rect(0, 0, 100, 150))).Bounds(); b.Dx() != 100 {
		t.Fatalf("thumb of a small cover: %v", b)
	}
	if _, err := Save(p, "u3", []byte("not an image")); err == nil {
		t.Fatal("expected an error")
	}
}
