// Package covers stores book covers: the original as full.jpg, a small
// pre-made thumb.jpg for grids, a smaller small.jpg for charts, and the cover's dominant colour for
// placeholders. Files live where config.Paths.CoverPath says.
package covers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io/fs"
	"os"
	"path/filepath"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"bookserver/internal/config"
)

const (
	// ThumbWidth x ThumbHeight is the box a thumbnail fits in: about twice
	// the size a cover takes in a grid, so it stays sharp on HiDPI screens.
	ThumbWidth  = 360
	ThumbHeight = 540

	// SmallWidth x SmallHeight is the box of the picture for charts that show
	// hundreds of covers at once, none wider than 48 points.
	SmallWidth  = 144
	SmallHeight = 216

	thumbQuality = 82
	fullQuality  = 90
	maxPixels    = 50_000_000 // refuse decoding anything larger
)

var ErrTooLarge = errors.New("cover image too large")

// Result describes a stored cover.
type Result struct {
	Color         string // #rrggbb
	Width, Height int    // of the original
}

// Save decodes img (JPEG, PNG, GIF or WebP), writes full.jpg (JPEG input is
// kept byte for byte) and thumb.jpg for the book, and returns its colour.
func Save(p config.Paths, bookUUID string, data []byte) (Result, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Result{}, fmt.Errorf("cover: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return Result{}, ErrTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Result{}, fmt.Errorf("cover: %w", err)
	}

	full := data
	if format != "jpeg" {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, flatten(img), &jpeg.Options{Quality: fullQuality}); err != nil {
			return Result{}, err
		}
		full = buf.Bytes()
	}
	dir := filepath.Dir(p.CoverPath(bookUUID, "full"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Result{}, err
	}
	if err := writeAtomic(p.CoverPath(bookUUID, "full"), full); err != nil {
		return Result{}, err
	}
	col, err := writeThumb(p, bookUUID, img)
	if err != nil {
		return Result{}, err
	}
	return Result{Color: col, Width: cfg.Width, Height: cfg.Height}, nil
}

// RebuildThumb makes thumb.jpg again from the stored full.jpg.
func RebuildThumb(p config.Paths, bookUUID string) (string, error) {
	f, err := os.Open(p.CoverPath(bookUUID, "full"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return "", err
	}
	if cfg.Width*cfg.Height > maxPixels {
		return "", ErrTooLarge
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return "", err
	}
	return writeThumb(p, bookUUID, img)
}

// Remove deletes a book's cover folder.
func Remove(p config.Paths, bookUUID string) error {
	return os.RemoveAll(filepath.Dir(p.CoverPath(bookUUID, "full")))
}

func writeThumb(p config.Paths, bookUUID string, img image.Image) (string, error) {
	thumb := Thumbnail(img)
	small := p.CoverPath(bookUUID, "small")
	if err := os.Remove(small); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err // it would go on showing the old picture
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, thumb, &jpeg.Options{Quality: thumbQuality}); err != nil {
		return "", err
	}
	if err := writeAtomic(p.CoverPath(bookUUID, "thumb"), buf.Bytes()); err != nil {
		return "", err
	}
	if err := writeJPEG(small, fit(thumb, SmallWidth, SmallHeight)); err != nil {
		return "", err
	}
	return DominantColor(thumb), nil
}

func writeJPEG(path string, img image.Image) error {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: thumbQuality}); err != nil {
		return err
	}
	return writeAtomic(path, buf.Bytes())
}

// FillSmall makes the small picture of every cover that has none yet: covers
// saved before there were small ones. It returns how many it made.
func FillSmall(ctx context.Context, p config.Paths) (int, error) {
	dirs, err := os.ReadDir(p.Covers)
	if err != nil {
		return 0, err
	}
	made := 0
	var failed []error
	for _, d := range dirs {
		if ctx.Err() != nil {
			return made, ctx.Err()
		}
		small := p.CoverPath(d.Name(), "small")
		if _, err := os.Stat(small); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		f, err := os.Open(p.CoverPath(d.Name(), "thumb"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			var img image.Image
			img, _, err = image.Decode(f)
			f.Close()
			if err == nil {
				// A cover saved meanwhile has made its own.
				if _, gone := os.Stat(small); errors.Is(gone, fs.ErrNotExist) {
					err = writeJPEG(small, fit(img, SmallWidth, SmallHeight))
				}
			}
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", d.Name(), err))
			continue
		}
		made++
	}
	return made, errors.Join(failed...)
}

// Thumbnail scales img down to fit ThumbWidth x ThumbHeight (never up).
func Thumbnail(img image.Image) image.Image { return fit(img, ThumbWidth, ThumbHeight) }

func fit(img image.Image, maxW, maxH int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := min(float64(maxW)/float64(w), float64(maxH)/float64(h), 1)
	tw, th := max(1, int(float64(w)*scale+0.5)), max(1, int(float64(h)*scale+0.5))
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src) // transparent PNGs on white
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
	return dst
}

// flatten puts img on white for the JPEG encoder. Images the encoder can take
// as they are skip the full-size copy (a 2800x4200 cover is ~47 MiB as RGBA):
// opaque RGBA, opaque NRGBA (with alpha 255 its bytes are the same as RGBA's,
// so it is read in place as RGBA) and YCbCr (lossy WebP; the encoder reads
// it directly instead of converting it to RGB and back). Everything else,
// such as transparent images, gray, 16-bit and palette images, takes the
// copy: gray would turn the JPEG grayscale and the others would hit the
// encoder's slow generic path.
func flatten(img image.Image) image.Image {
	switch m := img.(type) {
	case *image.RGBA:
		if m.Opaque() {
			return m
		}
	case *image.NRGBA:
		if m.Opaque() {
			return &image.RGBA{Pix: m.Pix, Stride: m.Stride, Rect: m.Rect}
		}
	case *image.YCbCr:
		return m
	}
	return onWhite(img)
}

// onWhite draws img over white into a new RGBA image.
func onWhite(img image.Image) *image.RGBA {
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Over)
	return dst
}

// DominantColor returns the most common colour of img (after coarse
// quantisation), as #rrggbb. Good for placeholders and tints.
func DominantColor(img image.Image) string {
	small := image.NewRGBA(image.Rect(0, 0, 32, 48))
	xdraw.ApproxBiLinear.Scale(small, small.Bounds(), img, img.Bounds(), xdraw.Src, nil)
	type acc struct{ n, r, g, b int }
	buckets := map[int]*acc{}
	best := -1
	for y := 0; y < 48; y++ {
		for x := 0; x < 32; x++ {
			c := small.RGBAAt(x, y)
			k := int(c.R>>4)<<8 | int(c.G>>4)<<4 | int(c.B>>4)
			a := buckets[k]
			if a == nil {
				a = &acc{}
				buckets[k] = a
			}
			a.n++
			a.r += int(c.R)
			a.g += int(c.G)
			a.b += int(c.B)
			if best < 0 || a.n > buckets[best].n {
				best = k
			}
		}
	}
	a := buckets[best]
	c := color.RGBA{uint8(a.r / a.n), uint8(a.g / a.n), uint8(a.b / a.n), 255}
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

func writeAtomic(name string, data []byte) error {
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}
