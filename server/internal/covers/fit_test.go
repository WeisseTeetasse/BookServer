package covers

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestFit(t *testing.T) {
	// Noise makes a large file; a plain picture a small one.
	noise := image.NewRGBA(image.Rect(0, 0, 600, 900))
	r := rand.New(rand.NewSource(1))
	r.Read(noise.Pix)
	for i := 3; i < len(noise.Pix); i += 4 {
		noise.Pix[i] = 255
	}
	plain := image.NewRGBA(image.Rect(0, 0, 600, 900))
	for i := range 600 * 900 {
		plain.Set(i%600, i/600, color.RGBA{200, 30, 40, 255})
	}
	file := func(img image.Image) (string, int64) {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "full.jpg")
		if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return p, int64(buf.Len())
	}
	noisy, noisySize := file(noise)
	flat, flatSize := file(plain)

	for _, c := range []struct {
		name     string
		path     string
		w, h     int
		max      int64
		ww, wh   int // 0: the file fits as it is
		tooLarge bool
	}{
		{"fits", flat, 600, 900, flatSize, 0, 0, false},
		{"never scaled up", flat, 1264, 1680, 1 << 20, 0, 0, false},
		{"no box", flat, 0, 0, 1 << 20, 0, 0, false},
		{"too tall", flat, 1264, 450, 1 << 20, 300, 450, false},
		{"too wide", flat, 200, 1680, 1 << 20, 200, 300, false},
		{"too many bytes", noisy, 600, 900, noisySize - 1, 600, 900, false},
		{"both", noisy, 300, 900, noisySize / 5, 300, 450, false},
		{"cannot get that small", noisy, 600, 900, 1000, 0, 0, true},
	} {
		got, err := Fit(c.path, c.w, c.h, c.max)
		if c.tooLarge {
			if !errors.Is(err, ErrTooLarge) {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.ww == 0 {
			if got != nil {
				t.Errorf("%s: made a new picture of %d bytes", c.name, len(got))
			}
			continue
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(got))
		if err != nil || format != "jpeg" || cfg.Width != c.ww || cfg.Height != c.wh || int64(len(got)) > c.max {
			t.Errorf("%s: %s %dx%d, %d bytes, %v", c.name, format, cfg.Width, cfg.Height, len(got), err)
		}
	}

	bad := filepath.Join(t.TempDir(), "bad.jpg")
	os.WriteFile(bad, []byte("not a picture"), 0o644)
	if _, err := Fit(bad, 10, 10, 10); err == nil {
		t.Error("no error for a broken file")
	}
}
