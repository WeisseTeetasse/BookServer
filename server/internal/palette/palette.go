// Package palette finds the main colours of a book cover, so a UI can tint
// itself to match the book (backgrounds, landscapes, accents).
package palette

import (
	"fmt"
	"image"
	"math"
	"sort"
)

// lab is a colour in OKLab (perceptual: equal distances look equally different).
type lab struct{ L, A, B float64 }

func toLinear(c uint32) float64 {
	v := float64(c) / 0xffff
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

// linear is toLinear for the 256 values an 8-bit channel can have: a cover
// asks for tens of thousands of them.
var linear = func() (t [256]float64) {
	for i := range t {
		t[i] = toLinear(uint32(i) * 0x101)
	}
	return t
}()

func fromLinear(v float64) uint8 {
	if v <= 0.0031308 {
		v *= 12.92
	} else {
		v = 1.055*math.Pow(v, 1/2.4) - 0.055
	}
	return uint8(math.Round(math.Max(0, math.Min(1, v)) * 255))
}

func toLab(r, g, b uint32) lab {
	lr, lg, lb := linear[r>>8], linear[g>>8], linear[b>>8]
	l := math.Cbrt(0.4122214708*lr + 0.5363325363*lg + 0.0514459929*lb)
	m := math.Cbrt(0.2119034982*lr + 0.6806995451*lg + 0.1073969566*lb)
	s := math.Cbrt(0.0883024619*lr + 0.2817188376*lg + 0.6299787005*lb)
	return lab{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

func (c lab) hex() string {
	l := math.Pow(c.L+0.3963377774*c.A+0.2158037573*c.B, 3)
	m := math.Pow(c.L-0.1055613458*c.A-0.0638541728*c.B, 3)
	s := math.Pow(c.L-0.0894841775*c.A-1.2914855480*c.B, 3)
	r := 4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	g := -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	b := -0.0041960863*l - 0.7034186147*m + 1.7076147010*s
	return fmt.Sprintf("#%02x%02x%02x", fromLinear(r), fromLinear(g), fromLinear(b))
}

func dist2(a, b lab) float64 {
	dl, da, db := a.L-b.L, a.A-b.A, a.B-b.B
	return dl*dl + da*da + db*db
}

// FromImage returns up to max colours of img, the most prominent first, as
// #rrggbb. Colours that cover less than 4 % of the image (1 % for vivid
// ones), or that look almost the same as a more prominent one, are left out.
func FromImage(img image.Image, max int) []string {
	px := sample(img, 48, 72)
	if len(px) == 0 || max <= 0 {
		return nil
	}
	const k = 8
	centers := seeds(px, k)
	assign := make([]int, len(px))
	for iter := 0; iter < 12; iter++ {
		moved := false
		for i, p := range px {
			best, bd := 0, math.Inf(1)
			for j, c := range centers {
				if d := dist2(p, c); d < bd {
					best, bd = j, d
				}
			}
			if assign[i] != best {
				assign[i], moved = best, true
			}
		}
		sum := make([]lab, len(centers))
		n := make([]int, len(centers))
		for i, p := range px {
			j := assign[i]
			sum[j].L += p.L
			sum[j].A += p.A
			sum[j].B += p.B
			n[j]++
		}
		for j := range centers {
			if n[j] > 0 {
				centers[j] = lab{sum[j].L / float64(n[j]), sum[j].A / float64(n[j]), sum[j].B / float64(n[j])}
			}
		}
		if !moved && iter > 0 {
			break
		}
	}

	type cluster struct {
		c lab
		n int
	}
	cl := make([]cluster, len(centers))
	for j := range centers {
		cl[j].c = centers[j]
	}
	for _, j := range assign {
		cl[j].n++
	}
	sort.SliceStable(cl, func(a, b int) bool { return cl[a].n > cl[b].n })

	var out []lab
	minN := len(px) * 4 / 100
	minVivid := len(px) / 100 // a small but vivid accent (a red title, a yellow pencil) still counts
	for _, c := range cl {
		vivid := math.Hypot(c.c.A, c.c.B) >= 0.1
		if len(out) > 0 && c.n < minN && !(vivid && c.n >= minVivid) {
			continue
		}
		similar := false
		for _, o := range out {
			if dist2(o, c.c) < 0.07*0.07 {
				similar = true
				break
			}
		}
		if !similar {
			out = append(out, c.c)
		}
		if len(out) == max {
			break
		}
	}
	hex := make([]string, len(out))
	for i, c := range out {
		hex[i] = c.hex()
	}
	return hex
}

// sample reads about w x h evenly spaced pixels (nearest neighbour; enough for colour statistics).
func sample(img image.Image, w, h int) []lab {
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		return nil
	}
	w, h = min(w, b.Dx()), min(h, b.Dy())
	px := make([]lab, 0, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+(2*x+1)*b.Dx()/(2*w), b.Min.Y+(2*y+1)*b.Dy()/(2*h)).RGBA()
			if a < 0x8000 {
				continue // transparent: not part of the cover
			}
			px = append(px, toLab(r, g, bl))
		}
	}
	return px
}

// seeds picks k starting centres spread over the colours (deterministic farthest-point).
func seeds(px []lab, k int) []lab {
	var mean lab
	for _, p := range px {
		mean.L += p.L
		mean.A += p.A
		mean.B += p.B
	}
	n := float64(len(px))
	centers := []lab{{mean.L / n, mean.A / n, mean.B / n}}
	d := make([]float64, len(px))
	for i, p := range px {
		d[i] = dist2(p, centers[0])
	}
	for len(centers) < k {
		far := 0
		for i := range px {
			if d[i] > d[far] {
				far = i
			}
		}
		if d[far] == 0 {
			break
		}
		c := px[far]
		centers = append(centers, c)
		for i, p := range px {
			d[i] = math.Min(d[i], dist2(p, c))
		}
	}
	return centers
}
