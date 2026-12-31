package palette

import (
	"image"
	"math"
)

const (
	// The accent is one lightness for every book, so it reads equally well
	// on light paper, and never more colourful than this.
	accentL, accentC = 0.5, 0.15
	hueBins          = 24
	// greyAccent stands for a cover with hardly any colour in it.
	greyL, greyA, greyB = 0.5, -0.0068, -0.0188
	// Fewer coloured pixels than this share make a cover a grey one.
	minColoured = 0.02
)

// Accent is the colour a cover is remembered by, for details on light paper:
// the hue with the most colourful area, at a fixed lightness. Paper, greys,
// near black and near white do not count, however much of the cover they
// fill. "" for an image without a visible pixel.
func Accent(img image.Image) string {
	px := sample(img, 96, 144)
	if len(px) == 0 {
		return ""
	}
	// Sums per hue, weighted by chroma squared: a small vivid area counts as
	// much as a large dull one.
	type bin struct{ w, a, b, c float64 }
	var bins [hueBins]bin
	coloured := 0
	for _, p := range px {
		c := math.Hypot(p.A, p.B)
		if c < 0.06 || p.L < 0.25 || p.L > 0.92 {
			continue
		}
		coloured++
		h := math.Atan2(p.B, p.A)/(2*math.Pi) + 1
		b := &bins[int(h*hueBins)%hueBins]
		b.w += c * c
		b.a += c * p.A
		b.b += c * p.B
		b.c += c * c * c
	}
	if float64(coloured) < minColoured*float64(len(px)) {
		return lab{greyL, greyA, greyB}.hex()
	}
	// A hue on the border of two bins counts whole: each bin is taken with
	// its neighbours.
	var best bin
	for i := range bins {
		var s bin
		for _, j := range [3]int{(i + hueBins - 1) % hueBins, i, (i + 1) % hueBins} {
			s.w += bins[j].w
			s.a += bins[j].a
			s.b += bins[j].b
			s.c += bins[j].c
		}
		if s.w > best.w {
			best = s
		}
	}
	c := math.Min(best.c/best.w, accentC)
	n := math.Hypot(best.a, best.b)
	return lab{accentL, best.a / n * c, best.b / n * c}.hex()
}
