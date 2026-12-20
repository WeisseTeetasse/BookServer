package covers

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/color/palette"
	"image/jpeg"
	"image/png"
	"os"
	"testing"

	"bookserver/internal/config"
)

// rawPNG writes an 8-bit PNG of the given colour type (2 RGB, 6 RGBA) by hand,
// because image/png never writes an RGBA PNG whose alpha is all 255.
func rawPNG(t *testing.T, w, h int, colorType byte, px func(x, y int) []byte) []byte {
	t.Helper()
	chunk := func(buf *bytes.Buffer, typ string, data []byte) {
		binary.Write(buf, binary.BigEndian, uint32(len(data)))
		c := crc32.NewIEEE()
		c.Write([]byte(typ))
		c.Write(data)
		buf.WriteString(typ)
		buf.Write(data)
		binary.Write(buf, binary.BigEndian, c.Sum32())
	}
	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = 8, colorType
	chunk(&out, "IHDR", ihdr)
	var raw bytes.Buffer
	zw := zlib.NewWriter(&raw)
	for y := 0; y < h; y++ {
		zw.Write([]byte{0})
		for x := 0; x < w; x++ {
			zw.Write(px(x, y))
		}
	}
	zw.Close()
	chunk(&out, "IDAT", raw.Bytes())
	chunk(&out, "IEND", nil)
	return out.Bytes()
}

func encPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func encJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: fullQuality}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// coverFiles are covers of every kind a book or Hardcover can bring, encoded
// as real files, with the image type Go decodes them to and whether flatten
// may use them without the full-size copy.
func coverFiles(t *testing.T) []struct {
	name   string
	data   []byte
	typ    string
	direct bool
} {
	const w, h = 48, 72
	grad := func(x, y int) color.NRGBA { return color.NRGBA{uint8(x * 5), uint8(y * 3), uint8(x + y), 255} }
	rgb := image.NewRGBA(image.Rect(0, 0, w, h))
	transparent := image.NewNRGBA(image.Rect(0, 0, w, h))
	lastAlpha := image.NewNRGBA(image.Rect(0, 0, w, h))
	gray := image.NewGray(image.Rect(0, 0, w, h))
	deep := image.NewRGBA64(image.Rect(0, 0, w, h))
	pal := image.NewPaletted(image.Rect(0, 0, w, h), palette.WebSafe)
	palT := image.NewPaletted(image.Rect(0, 0, w, h), append(color.Palette{color.NRGBA{}}, palette.WebSafe[1:]...))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := grad(x, y)
			rgb.Set(x, y, c)
			transparent.Set(x, y, color.NRGBA{c.R, c.G, c.B, uint8(x * 5)})
			lastAlpha.Set(x, y, c)
			gray.Set(x, y, color.Gray{uint8(x + y)})
			deep.Set(x, y, color.RGBA64{uint16(x) * 1000, uint16(y) * 900, 0x1234, 0xffff})
			pal.Set(x, y, c)
			palT.Set(x, y, c)
		}
	}
	lastAlpha.Set(w-1, h-1, color.NRGBA{10, 20, 30, 128})
	palT.SetColorIndex(0, 0, 0)
	opaqueRGBA := rawPNG(t, w, h, 6, func(x, y int) []byte { c := grad(x, y); return []byte{c.R, c.G, c.B, 255} })
	return []struct {
		name   string
		data   []byte
		typ    string
		direct bool
	}{
		{"RGB PNG", encPNG(t, rgb), "*image.RGBA", true},
		{"RGBA PNG, fully opaque", opaqueRGBA, "*image.NRGBA", true},
		{"RGBA PNG, transparent", encPNG(t, transparent), "*image.NRGBA", false},
		{"RGBA PNG, alpha only on the last pixel", encPNG(t, lastAlpha), "*image.NRGBA", false},
		{"gray PNG", encPNG(t, gray), "*image.Gray", false},
		{"16-bit PNG", encPNG(t, deep), "*image.RGBA64", false},
		{"palette PNG", encPNG(t, pal), "*image.Paletted", false},
		{"palette PNG, transparent", encPNG(t, palT), "*image.Paletted", false},
		{"lossy WebP", readFile(t, "testdata/lossy.webp"), "*image.YCbCr", true},
		{"lossy WebP with alpha", readFile(t, "testdata/alpha.webp"), "*image.NYCbCrA", false},
	}
}

func pix0(img image.Image) *uint8 {
	switch m := img.(type) {
	case *image.RGBA:
		return &m.Pix[0]
	case *image.NRGBA:
		return &m.Pix[0]
	case *image.YCbCr:
		return &m.Y[0]
	}
	return nil
}

// Every kind of cover gives exactly the JPEG the full-size copy on white
// gives, and only the kinds the encoder takes as they are skip that copy.
// Lossy WebP is the exception to byte-identical: it is encoded from its own
// YCbCr instead of after a round trip through RGB, so it may differ by
// rounding only.
func TestFlattenSkipsCopyOnlyWhereSafe(t *testing.T) {
	for _, c := range coverFiles(t) {
		t.Run(c.name, func(t *testing.T) {
			img, _, err := image.Decode(bytes.NewReader(c.data))
			if err != nil {
				t.Fatal(err)
			}
			if got := typeName(img); got != c.typ {
				t.Fatalf("decoded as %s, want %s", got, c.typ)
			}
			flat := flatten(img)
			direct := pix0(img) != nil && pix0(flat) == pix0(img)
			if direct != c.direct {
				t.Fatalf("no copy: %v, want %v", direct, c.direct)
			}
			if !c.direct {
				if m, ok := flat.(*image.RGBA); !ok || !m.Opaque() {
					t.Fatalf("copy is %T, opaque RGBA expected", flat)
				}
			}
			got, want := encJPEG(t, flat), encJPEG(t, onWhite(img))
			if _, isYCbCr := img.(*image.YCbCr); isYCbCr {
				if d := maxDiff(t, got, want); d > 3 {
					t.Fatalf("WebP JPEG differs by up to %d", d)
				}
				return
			}
			if !bytes.Equal(got, want) {
				t.Fatal("JPEG differs from the one made from the copy on white")
			}
		})
	}
}

// Transparent parts still land on white, and a gray cover stays a colour JPEG
// (the encoder would write a one-channel JPEG for *image.Gray).
func TestFlattenTransparentOnWhiteGrayInColour(t *testing.T) {
	for _, c := range coverFiles(t) {
		img, _, _ := image.Decode(bytes.NewReader(c.data))
		out, err := jpeg.Decode(bytes.NewReader(encJPEG(t, flatten(img))))
		if err != nil {
			t.Fatal(c.name, err)
		}
		if _, gray := out.(*image.Gray); gray {
			t.Errorf("%s: JPEG is grayscale", c.name)
		}
		if c.name == "palette PNG, transparent" || c.name == "RGBA PNG, transparent" {
			r, g, b, _ := out.At(0, 0).RGBA()
			if r>>8 < 235 || g>>8 < 235 || b>>8 < 235 {
				t.Errorf("%s: transparent corner is %d,%d,%d, want white", c.name, r>>8, g>>8, b>>8)
			}
		}
	}
}

// Save stores every kind of cover as a JPEG and keeps a JPEG as it is.
func TestSaveEveryKind(t *testing.T) {
	p := testPaths(t)
	for i, c := range coverFiles(t) {
		uuid := "k" + string(rune('a'+i))
		if _, err := Save(p, uuid, c.data); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		full := readFile(t, p.CoverPath(uuid, "full"))
		if _, err := jpeg.Decode(bytes.NewReader(full)); err != nil {
			t.Fatalf("%s: full is not a JPEG: %v", c.name, err)
		}
		if c.name == "RGBA PNG, fully opaque" {
			img, _, _ := image.Decode(bytes.NewReader(c.data))
			if !bytes.Equal(full, encJPEG(t, onWhite(img))) {
				t.Fatal("opaque RGBA PNG: full.jpg changed")
			}
		}
	}
	jpg := encJPEG(t, image.NewYCbCr(image.Rect(0, 0, 30, 40), image.YCbCrSubsampleRatio420))
	if _, err := Save(p, "j", jpg); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFile(t, p.CoverPath("j", "full")), jpg) {
		t.Fatal("JPEG original was re-encoded")
	}
}

func testPaths(t *testing.T) config.Paths { return config.NewPaths(t.TempDir()) }

func typeName(img image.Image) string { return fmt.Sprintf("%T", img) }

func maxDiff(t *testing.T, a, b []byte) int {
	t.Helper()
	ia, err1 := jpeg.Decode(bytes.NewReader(a))
	ib, err2 := jpeg.Decode(bytes.NewReader(b))
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	d := 0
	r := ia.Bounds()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			r1, g1, b1, _ := ia.At(x, y).RGBA()
			r2, g2, b2, _ := ib.At(x, y).RGBA()
			for _, v := range []int{int(r1>>8) - int(r2>>8), int(g1>>8) - int(g2>>8), int(b1>>8) - int(b2>>8)} {
				d = max(d, v, -v)
			}
		}
	}
	return d
}
