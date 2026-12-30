package covers

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
)

func decodeJPEG(t *testing.T, path string) image.Image {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("%s is not a JPEG: %v", filepath.Base(path), err)
	}
	return img
}

// near reports whether two colours differ by at most tol per channel
// (JPEG is lossy).
func near(c color.Color, r, g, b uint8, tol int) bool {
	cr, cg, cb, _ := c.RGBA()
	d := func(x uint32, y uint8) bool { v := int(x>>8) - int(y); return v >= -tol && v <= tol }
	return d(cr, r) && d(cg, g) && d(cb, b)
}

// Thumbnail fits the cover into 360x540 keeping its aspect ratio, never
// scales up, and never crops.
func TestThumbnailFits(t *testing.T) {
	cases := []struct{ w, h, tw, th int }{
		{720, 1080, 360, 540}, // same shape as the box
		{600, 600, 360, 360},  // square: limited by the width
		{800, 200, 360, 90},   // wide
		{200, 1200, 90, 540},  // tall: limited by the height
		{360, 540, 360, 540},  // exactly the box
		{100, 150, 100, 150},  // small: not scaled up
		{4000, 1, 360, 1},     // a sliver keeps at least one pixel
	}
	for _, c := range cases {
		b := Thumbnail(image.NewRGBA(image.Rect(0, 0, c.w, c.h))).Bounds()
		if b.Dx() != c.tw || b.Dy() != c.th {
			t.Errorf("%dx%d -> %dx%d, want %dx%d", c.w, c.h, b.Dx(), b.Dy(), c.tw, c.th)
		}
	}
}

// Transparent covers are put on white, in the thumbnail and in full.jpg,
// and their colour is white.
func TestTransparentCoverOnWhite(t *testing.T) {
	p := config.NewPaths(t.TempDir())
	img := image.NewNRGBA(image.Rect(0, 0, 200, 300)) // fully transparent
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	res, err := Save(p, "u", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if res.Color != "#ffffff" {
		t.Errorf("colour %s, want white", res.Color)
	}
	for _, size := range []string{"full", "thumb"} {
		if c := decodeJPEG(t, p.CoverPath("u", size)).At(10, 10); !near(c, 255, 255, 255, 4) {
			t.Errorf("%s: pixel %v, want white", size, c)
		}
	}
	// A half-transparent red is blended onto white (pink), not shown black.
	half := image.NewNRGBA(image.Rect(0, 0, 10, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			half.SetNRGBA(x, y, color.NRGBA{255, 0, 0, 128})
		}
	}
	if c := Thumbnail(half).At(5, 5); !near(c, 255, 127, 127, 3) {
		t.Errorf("half-transparent red on white: %v", c)
	}
}

// Save stores full.jpg and a 360x540 thumb.jpg for PNG, GIF and JPEG
// input, with the original's size and the dominant colour.
func TestSaveFormats(t *testing.T) {
	p := config.NewPaths(t.TempDir())
	gifImg := image.NewPaletted(image.Rect(0, 0, 480, 720), color.Palette{color.RGBA{0, 128, 0, 255}})
	var gifBuf bytes.Buffer
	if err := gif.Encode(&gifBuf, gifImg, nil); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		data    []byte
		w, h    int
		r, g, b uint8
	}{
		{"png", epubtest.PNG(720, 1080, color.RGBA{200, 30, 30, 255}), 720, 1080, 200, 30, 30},
		{"gif", gifBuf.Bytes(), 480, 720, 0, 128, 0},
		{"jpeg", epubtest.JPEG(540, 810, color.RGBA{30, 30, 200, 255}), 540, 810, 30, 30, 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := "book-" + c.name
			res, err := Save(p, u, c.data)
			if err != nil {
				t.Fatal(err)
			}
			if res.Width != c.w || res.Height != c.h {
				t.Errorf("size %dx%d", res.Width, res.Height)
			}
			if !near(hexColor(t, res.Color), c.r, c.g, c.b, 6) {
				t.Errorf("colour %s", res.Color)
			}
			if b := decodeJPEG(t, p.CoverPath(u, "full")).Bounds(); b.Dx() != c.w || b.Dy() != c.h {
				t.Errorf("full.jpg %v", b)
			}
			thumb := decodeJPEG(t, p.CoverPath(u, "thumb"))
			if b := thumb.Bounds(); b.Dx() != ThumbWidth || b.Dy() != ThumbHeight {
				t.Errorf("thumb.jpg %v", b)
			}
			if !near(thumb.At(180, 270), c.r, c.g, c.b, 8) {
				t.Errorf("thumb pixel %v", thumb.At(180, 270))
			}
		})
	}
}

func hexColor(t *testing.T, s string) color.Color {
	t.Helper()
	var r, g, b uint8
	if len(s) != 7 || s[0] != '#' {
		t.Fatalf("not #rrggbb: %q", s)
	}
	for i, dst := range []*uint8{&r, &g, &b} {
		var v uint8
		for _, ch := range s[1+2*i : 3+2*i] {
			v <<= 4
			switch {
			case ch >= '0' && ch <= '9':
				v |= uint8(ch - '0')
			case ch >= 'a' && ch <= 'f':
				v |= uint8(ch-'a') + 10
			default:
				t.Fatalf("not lower-case hex: %q", s)
			}
		}
		*dst = v
	}
	return color.RGBA{r, g, b, 255}
}

// pngHeader is a PNG that declares w x h pixels but holds no image data:
// enough for a decoder to read the size.
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 2 // 8-bit RGB
	binary.Write(&b, binary.BigEndian, uint32(len(ihdr)))
	chunk := append([]byte("IHDR"), ihdr...)
	b.Write(chunk)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return b.Bytes()
}

// An image too large to decode safely is refused before decoding, and
// nothing is written.
func TestSaveTooLarge(t *testing.T) {
	p := config.NewPaths(t.TempDir())
	if _, err := Save(p, "huge", pngHeader(10000, 10000)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	if _, err := os.Stat(p.CoverPath("huge", "full")); !os.IsNotExist(err) {
		t.Errorf("full.jpg written: %v", err)
	}
	if _, err := Save(p, "cut", pngHeader(10, 10)); err == nil || errors.Is(err, ErrTooLarge) {
		t.Errorf("a PNG without pixels: %v", err)
	}
}

// RebuildThumb makes thumb.jpg again from full.jpg (same colour); Remove
// deletes the book's cover folder; both fail cleanly without a cover.
func TestRebuildThumbAndRemove(t *testing.T) {
	p := config.NewPaths(t.TempDir())
	res, err := Save(p, "u", epubtest.JPEG(800, 1200, color.RGBA{10, 160, 90, 255}))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.CoverPath("u", "thumb")); err != nil {
		t.Fatal(err)
	}
	col, err := RebuildThumb(p, "u")
	if err != nil {
		t.Fatal(err)
	}
	if col != res.Color {
		t.Errorf("rebuilt colour %s, saved %s", col, res.Color)
	}
	if b := decodeJPEG(t, p.CoverPath("u", "thumb")).Bounds(); b.Dx() != ThumbWidth || b.Dy() != ThumbHeight {
		t.Errorf("rebuilt thumb %v", b)
	}
	if _, err := RebuildThumb(p, "nobody"); err == nil {
		t.Error("RebuildThumb without a cover: no error")
	}
	if err := os.WriteFile(p.CoverPath("u", "full"), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RebuildThumb(p, "u"); err == nil {
		t.Error("RebuildThumb of a broken full.jpg: no error")
	}

	if err := Remove(p, "u"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(p.CoverPath("u", "full"))); !os.IsNotExist(err) {
		t.Errorf("cover folder still there: %v", err)
	}
	if err := Remove(p, "never-had-one"); err != nil {
		t.Errorf("Remove without a cover: %v", err)
	}
}

// DominantColor is the most common colour, not the average.
func TestDominantColor(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 150))
	for y := 0; y < 150; y++ {
		for x := 0; x < 100; x++ {
			c := color.RGBA{0, 0, 200, 255} // blue
			if y < 100 {
				c = color.RGBA{240, 200, 0, 255} // two thirds yellow
			}
			img.SetRGBA(x, y, c)
		}
	}
	if got := DominantColor(img); got != "#f0c800" {
		t.Errorf("got %s, want the yellow #f0c800", got)
	}
}

// Every way to a new thumbnail makes the small picture too, and FillSmall
// makes the ones that are missing, no others.
func TestSmall(t *testing.T) {
	p := config.NewPaths(t.TempDir())
	if err := os.MkdirAll(p.Covers, 0o755); err != nil {
		t.Fatal(err)
	}
	red, green := color.RGBA{200, 20, 20, 255}, color.RGBA{10, 160, 90, 255}
	isGreen := func(id string) bool {
		img := decodeJPEG(t, p.CoverPath(id, "small"))
		if b := img.Bounds(); b.Dx() != SmallWidth || b.Dy() != SmallHeight {
			t.Errorf("small picture of %s is %v", id, b)
		}
		r, g, _, _ := img.At(5, 5).RGBA()
		return g > r
	}
	for _, id := range []string{"a", "b"} {
		if _, err := Save(p, id, epubtest.JPEG(800, 1200, red)); err != nil {
			t.Fatal(err)
		}
	}
	if isGreen("a") {
		t.Error("small picture is not the cover")
	}
	if _, err := Save(p, "a", epubtest.JPEG(800, 1200, green)); err != nil {
		t.Fatal(err)
	}
	if !isGreen("a") {
		t.Error("a new cover kept the old small picture")
	}

	if err := os.Remove(p.CoverPath("b", "small")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p.CoverPath("none", "thumb")), 0o755); err != nil {
		t.Fatal(err)
	}
	if n, err := FillSmall(t.Context(), p); n != 1 || err != nil {
		t.Errorf("FillSmall made %d (%v), want the one that was missing", n, err)
	}
	if isGreen("b") {
		t.Error("the filled picture is not the cover")
	}
	if n, err := FillSmall(t.Context(), p); n != 0 || err != nil {
		t.Errorf("FillSmall again made %d (%v)", n, err)
	}

	// One broken thumbnail does not keep the others from theirs.
	for _, id := range []string{"a", "b"} {
		if err := os.Remove(p.CoverPath(id, "small")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(p.CoverPath("a", "thumb"), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := FillSmall(t.Context(), p); n != 1 || err == nil {
		t.Errorf("FillSmall beside a broken one made %d (%v)", n, err)
	}
}
