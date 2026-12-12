package image

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
)

// gray is an 8-bit single-channel raster. Every preprocessing step works on it,
// which keeps the port of the reference pipeline straightforward and avoids a
// dependency on image processing libraries.
type gray struct {
	w, h int
	pix  []uint8
}

func newGray(w, h int) *gray {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return &gray{w: w, h: h, pix: make([]uint8, w*h)}
}

func (g *gray) at(x, y int) uint8 {
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	if x >= g.w {
		x = g.w - 1
	}
	if y >= g.h {
		y = g.h - 1
	}
	return g.pix[y*g.w+x]
}

func (g *gray) set(x, y int, v uint8) {
	if x < 0 || y < 0 || x >= g.w || y >= g.h {
		return
	}
	g.pix[y*g.w+x] = v
}

func (g *gray) toImage() *image.Gray {
	out := image.NewGray(image.Rect(0, 0, g.w, g.h))
	copy(out.Pix, g.pix)
	return out
}

// decode reads PNG, JPEG or GIF from raw bytes.
func decode(raw []byte) (image.Image, error) {
	if len(raw) < 8 {
		return nil, errors.New("image is too small to be a picture")
	}
	if img, err := png.Decode(bytes.NewReader(raw)); err == nil {
		return img, nil
	}
	if img, err := jpeg.Decode(bytes.NewReader(raw)); err == nil {
		return img, nil
	}
	if img, err := gif.Decode(bytes.NewReader(raw)); err == nil {
		return img, nil
	}
	return nil, errors.New("image is not PNG, JPEG or GIF")
}

// encode renders a raster as PNG for the OCR process.
func encode(g *gray) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, g.toImage()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// toGray applies Rec. 601 luma, matching what PIL's convert("L") produces
// closely enough for thresholding.
func toGray(src image.Image) *gray {
	b := src.Bounds()
	g := newGray(b.Dx(), b.Dy())
	for y := 0; y < g.h; y++ {
		for x := 0; x < g.w; x++ {
			r, gg, bb, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			// RGBA returns 16-bit alpha-premultiplied values.
			luma := (0.299*float64(r) + 0.587*float64(gg) + 0.114*float64(bb)) / 257.0
			g.set(x, y, clamp8(luma))
		}
	}
	return g
}

func clamp8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

// resizeBilinear scales to an exact size. The reference pipeline used LANCZOS
// for upscaling; bilinear keeps the strokes the same width for thresholding at
// a fraction of the work.
func resizeBilinear(src *gray, w, h int) *gray {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	dst := newGray(w, h)
	sx := float64(src.w) / float64(w)
	sy := float64(src.h) / float64(h)
	for y := 0; y < h; y++ {
		fy := (float64(y)+0.5)*sy - 0.5
		y0 := int(math.Floor(fy))
		wy := fy - float64(y0)
		for x := 0; x < w; x++ {
			fx := (float64(x)+0.5)*sx - 0.5
			x0 := int(math.Floor(fx))
			wx := fx - float64(x0)
			p00 := float64(src.at(x0, y0))
			p10 := float64(src.at(x0+1, y0))
			p01 := float64(src.at(x0, y0+1))
			p11 := float64(src.at(x0+1, y0+1))
			top := p00*(1-wx) + p10*wx
			bot := p01*(1-wx) + p11*wx
			dst.set(x, y, clamp8(top*(1-wy)+bot*wy))
		}
	}
	return dst
}

// median3 removes salt-and-pepper noise without eroding strokes.
func median3(src *gray) *gray {
	dst := newGray(src.w, src.h)
	var win [9]uint8
	for y := 0; y < src.h; y++ {
		for x := 0; x < src.w; x++ {
			i := 0
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					win[i] = src.at(x+dx, y+dy)
					i++
				}
			}
			// insertion sort of nine values
			for i := 1; i < 9; i++ {
				v := win[i]
				j := i - 1
				for j >= 0 && win[j] > v {
					win[j+1] = win[j]
					j--
				}
				win[j+1] = v
			}
			dst.set(x, y, win[4])
		}
	}
	return dst
}

// autocontrast stretches the used range to the full byte range.
func autocontrast(src *gray) *gray {
	lo, hi := uint8(255), uint8(0)
	for _, v := range src.pix {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	if hi <= lo {
		return src
	}
	dst := newGray(src.w, src.h)
	scale := 255.0 / float64(hi-lo)
	for i, v := range src.pix {
		dst.pix[i] = clamp8(float64(v-lo) * scale)
	}
	return dst
}

// otsuThreshold returns the split that maximises between-class variance.
func otsuThreshold(src *gray) uint8 {
	var hist [256]int
	for _, v := range src.pix {
		hist[v]++
	}
	total := len(src.pix)
	if total == 0 {
		return 128
	}
	var sumAll float64
	for i, c := range hist {
		sumAll += float64(i * c)
	}
	var sumB, wB float64
	best, thr := 0.0, uint8(128)
	for i := 0; i < 256; i++ {
		wB += float64(hist[i])
		if wB == 0 {
			continue
		}
		wF := float64(total) - wB
		if wF == 0 {
			break
		}
		sumB += float64(i * hist[i])
		mB := sumB / wB
		mF := (sumAll - sumB) / wF
		between := wB * wF * (mB - mF) * (mB - mF)
		if between > best {
			best, thr = between, uint8(i)
		}
	}
	return thr
}

// threshold maps each pixel to 0 or 255.
func threshold(src *gray, cut uint8, invert bool) *gray {
	dst := newGray(src.w, src.h)
	for i, v := range src.pix {
		ink := v > cut
		if invert {
			ink = !ink
		}
		if ink {
			dst.pix[i] = 255
		}
	}
	return dst
}

// boxBlur runs a separable blur, used by the high-pass variant.
func boxBlur(src *gray, radius int) *gray {
	tmp := newGray(src.w, src.h)
	for y := 0; y < src.h; y++ {
		var acc int
		count := 0
		for x := -radius; x < src.w+radius; x++ {
			if x-radius-1 >= 0 && x-radius-1 < src.w {
				acc -= int(src.at(x-radius-1, y))
				count--
			}
			if x+radius < src.w {
				acc += int(src.at(x+radius, y))
				count++
			}
			if x >= 0 && x < src.w {
				if count > 0 {
					tmp.set(x, y, clamp8(float64(acc)/float64(count)))
				}
			}
		}
	}
	dst := newGray(src.w, src.h)
	for x := 0; x < src.w; x++ {
		var acc int
		count := 0
		for y := -radius; y < src.h+radius; y++ {
			if y-radius-1 >= 0 && y-radius-1 < src.h {
				acc -= int(tmp.at(x, y-radius-1))
				count--
			}
			if y+radius < src.h {
				acc += int(tmp.at(x, y+radius))
				count++
			}
			if y >= 0 && y < src.h && count > 0 {
				dst.set(x, y, clamp8(float64(acc)/float64(count)))
			}
		}
	}
	return dst
}

// highPass keeps local contrast: pixel minus its blurred neighbourhood.
func highPass(src *gray, radius int) *gray {
	bg := boxBlur(src, radius)
	dst := newGray(src.w, src.h)
	min, max := 0, 0
	diff := make([]int, len(src.pix))
	for i := range src.pix {
		d := int(src.pix[i]) - int(bg.pix[i])
		diff[i] = d
		if d < min {
			min = d
		}
		if d > max {
			max = d
		}
	}
	span := max - min
	if span == 0 {
		span = 1
	}
	for i, d := range diff {
		dst.pix[i] = clamp8(float64(d-min) * 255.0 / float64(span))
	}
	return dst
}

// palette is the set of preprocessing candidates the reference pipeline scored.
func variants(base *gray) []struct {
	Name string
	Img  *gray
} {
	w := base.w * 4
	h := base.h * 4
	if w < 160 {
		w = 160
	}
	if h < 80 {
		h = 80
	}
	up := median3(resizeBilinear(base, w, h))
	auto := autocontrast(up)
	cut := otsuThreshold(auto)
	return []struct {
		Name string
		Img  *gray
	}{
		{"raw", up},
		{"auto", auto},
		{"otsu", threshold(auto, cut, false)},
		{"otsu-inv", threshold(auto, cut, true)},
		{"flat", highPass(up, 9)},
	}
}

// opaque is a compile-time guard that image/color stays imported for future
// palette work without leaving an unused import.
var _ = color.Gray{}
