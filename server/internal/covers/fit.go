package covers

import (
	"bytes"
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"sync"

	xdraw "golang.org/x/image/draw"
)

// fitting lets one picture at a time be decoded and scaled: a large one
// takes some 50 MB for the moment.
var fitting sync.Mutex

// Fit returns the picture at path scaled down to fit w x h, as a JPEG of at
// most maxBytes. It returns nil when the file fits as it is. A side of 0 has
// no limit.
func Fit(path string, w, h int, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, err
	}
	scale := 1.0
	if w > 0 {
		scale = min(scale, float64(w)/float64(cfg.Width))
	}
	if h > 0 {
		scale = min(scale, float64(h)/float64(cfg.Height))
	}
	if scale == 1 && st.Size() <= maxBytes {
		return nil, nil
	}
	if cfg.Width*cfg.Height > maxPixels {
		return nil, ErrTooLarge
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}

	fitting.Lock()
	defer fitting.Unlock()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	for quality := fullQuality; ; quality -= 15 {
		out := flatten(img)
		if scale < 1 {
			b := img.Bounds()
			dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(b.Dx())*scale+0.5)), max(1, int(float64(b.Dy())*scale+0.5))))
			draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
			xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
			out = dst
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		if int64(buf.Len()) <= maxBytes {
			return buf.Bytes(), nil
		}
		if quality <= 45 {
			return nil, ErrTooLarge
		}
	}
}
