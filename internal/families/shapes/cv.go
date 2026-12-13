// Package shapes reads the OwnCaptcha challenge: coloured triangles, circles and
// squares carrying one digit each, with a question about a colour and a shape.
//
// The pipeline is the reference one: HSV colour segmentation, dual contour
// detection, vertex-count shape classification, digit extraction from the
// shape interior, and an RBF SVM over pixel, Hu-moment and projection features.
// Everything runs in-process, so no OpenCV, no Python and no cgo.
package shapes

import (
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
)

// RGB is an interleaved 8-bit colour raster, one slice, row-major.
type RGB struct {
	W, H int
	Pix  []uint8 // R, G, B triples
}

// NewRGB allocates a black raster.
func NewRGB(w, h int) *RGB {
	return &RGB{W: w, H: h, Pix: make([]uint8, w*h*3)}
}

// At reads one pixel.
func (im *RGB) At(x, y int) (r, g, b uint8) {
	i := (y*im.W + x) * 3
	return im.Pix[i], im.Pix[i+1], im.Pix[i+2]
}

// Set writes one pixel.
func (im *RGB) Set(x, y int, r, g, b uint8) {
	i := (y*im.W + x) * 3
	im.Pix[i], im.Pix[i+1], im.Pix[i+2] = r, g, b
}

// Crop returns a copy of the rectangle, clamped to the raster.
func (im *RGB) Crop(x, y, w, h int) *RGB {
	out := NewRGB(w, h)
	for j := 0; j < h; j++ {
		sy := y + j
		if sy < 0 || sy >= im.H {
			continue
		}
		for i := 0; i < w; i++ {
			sx := x + i
			if sx < 0 || sx >= im.W {
				continue
			}
			r, g, b := im.At(sx, sy)
			out.Set(i, j, r, g, b)
		}
	}
	return out
}

// DecodeRGB reads a PNG, JPEG or GIF (first frame) into an RGB raster. This is
// cv2.imdecode with IMREAD_COLOR: alpha is dropped, not composited.
func DecodeRGB(r io.Reader) (*RGB, error) {
	src, _, err := image.Decode(r)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil, errors.New("image has no pixels")
	}
	out := NewRGB(w, h)
	// Fast path: an image already holding one of the recognised colour models
	// can be read plane by plane instead of through the generic converter.
	if cm, ok := src.(*image.NRGBA); ok {
		for j := 0; j < h; j++ {
			row := cm.Pix[j*cm.Stride:]
			for i := 0; i < w; i++ {
				out.Pix[(j*w+i)*3] = row[i*4]
				out.Pix[(j*w+i)*3+1] = row[i*4+1]
				out.Pix[(j*w+i)*3+2] = row[i*4+2]
			}
		}
		return out, nil
	}
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			r16, g16, b16, _ := src.At(b.Min.X+i, b.Min.Y+j).RGBA()
			out.Set(i, j, uint8(r16>>8), uint8(g16>>8), uint8(b16>>8))
		}
	}
	return out, nil
}

// HSV is OpenCV's 8-bit HSV: hue in 0..180, saturation and value in 0..255.
type HSV struct {
	W, H int
	Hue  []uint8
	Sat  []uint8
	Val  []uint8
}

// At reads one HSV pixel.
func (h *HSV) At(x, y int) (hue, sat, val uint8) {
	i := y*h.W + x
	return h.Hue[i], h.Sat[i], h.Val[i]
}

// ToHSV converts an RGB raster the way cv2.COLOR_BGR2HSV does for 8-bit data.
func (im *RGB) ToHSV() *HSV {
	out := &HSV{W: im.W, H: im.H,
		Hue: make([]uint8, im.W*im.H), Sat: make([]uint8, im.W*im.H), Val: make([]uint8, im.W*im.H)}
	for i := 0; i < im.W*im.H; i++ {
		r := float64(im.Pix[i*3]) / 255
		g := float64(im.Pix[i*3+1]) / 255
		b := float64(im.Pix[i*3+2]) / 255
		max := math.Max(r, math.Max(g, b))
		min := math.Min(r, math.Min(g, b))
		delta := max - min

		v := max
		var s float64
		if max > 0 {
			s = delta / max
		}
		var hue float64
		switch {
		case delta == 0:
			hue = 0
		case max == r:
			hue = 60 * math.Mod((g-b)/delta, 6)
		case max == g:
			hue = 60 * ((b-r)/delta + 2)
		default:
			hue = 60 * ((r-g)/delta + 4)
		}
		if hue < 0 {
			hue += 360
		}
		out.Hue[i] = uint8(math.Round(hue / 2))
		out.Sat[i] = uint8(math.Round(s * 255))
		out.Val[i] = uint8(math.Round(v * 255))
	}
	return out
}

// Mask is a single-channel binary image: 0 or 255.
type Mask struct {
	W, H int
	P    []uint8
}

// NewMask allocates an empty (all zero) mask.
func NewMask(w, h int) *Mask {
	return &Mask{W: w, H: h, P: make([]uint8, w*h)}
}

// At reads one byte.
func (m *Mask) At(x, y int) uint8 { return m.P[y*m.W+x] }

// On reports whether the pixel is set.
func (m *Mask) On(x, y int) bool {
	if x < 0 || y < 0 || x >= m.W || y >= m.H {
		return false
	}
	return m.P[y*m.W+x] != 0
}

// SetByte writes one byte.
func (m *Mask) SetByte(x, y int, v uint8) { m.P[y*m.W+x] = v }

// CountNonZero is cv2.countNonZero.
func (m *Mask) CountNonZero() int {
	n := 0
	for _, v := range m.P {
		if v != 0 {
			n++
		}
	}
	return n
}

// Bounds is the tight rectangle around the set pixels. ok is false when the
// mask is empty.
func (m *Mask) Bounds() (x, y, w, h int, ok bool) {
	x0, y0, x1, y1 := math.MaxInt32, math.MaxInt32, -1, -1
	for j := 0; j < m.H; j++ {
		for i := 0; i < m.W; i++ {
			if m.P[j*m.W+i] == 0 {
				continue
			}
			if i < x0 {
				x0 = i
			}
			if j < y0 {
				y0 = j
			}
			if i > x1 {
				x1 = i
			}
			if j > y1 {
				y1 = j
			}
		}
	}
	if x1 < 0 {
		return 0, 0, 0, 0, false
	}
	return x0, y0, x1 - x0 + 1, y1 - y0 + 1, true
}

// InRange keeps pixels whose three channels all fall inside [lo, hi].
func (h *HSV) InRange(lo, hi [3]uint8) *Mask {
	m := NewMask(h.W, h.H)
	for i := range h.Hue {
		hue, sat, val := h.Hue[i], h.Sat[i], h.Val[i]
		if hue >= lo[0] && hue <= hi[0] &&
			sat >= lo[1] && sat <= hi[1] &&
			val >= lo[2] && val <= hi[2] {
			m.P[i] = 255
		}
	}
	return m
}

// And is cv2.bitwise_and on two masks.
func And(a, b *Mask) *Mask {
	out := NewMask(a.W, a.H)
	for i := range out.P {
		if a.P[i] != 0 && b.P[i] != 0 {
			out.P[i] = 255
		}
	}
	return out
}

// Or is cv2.bitwise_or on two masks.
func Or(a, b *Mask) *Mask {
	out := NewMask(a.W, a.H)
	for i := range out.P {
		if a.P[i] != 0 || b.P[i] != 0 {
			out.P[i] = 255
		}
	}
	return out
}

// Sub is cv2.subtract on two masks.
func Sub(a, b *Mask) *Mask {
	out := NewMask(a.W, a.H)
	for i := range out.P {
		if a.P[i] != 0 && b.P[i] == 0 {
			out.P[i] = 255
		}
	}
	return out
}

// Kernel is a structuring element.
type Kernel struct {
	W, H int
	P    []uint8
}

// RectKernel is getStructuringElement(MORPH_RECT).
func RectKernel(w, h int) *Kernel {
	k := &Kernel{W: w, H: h, P: make([]uint8, w*h)}
	for i := range k.P {
		k.P[i] = 1
	}
	return k
}

// EllipseKernel is getStructuringElement(MORPH_ELLIPSE), including OpenCV's
// small-size quirks that the reference pipeline relies on.
func EllipseKernel(w, h int) *Kernel {
	k := &Kernel{W: w, H: h, P: make([]uint8, w*h)}
	switch {
	case w == 3 && h == 3:
		k.P = []uint8{0, 1, 0, 1, 1, 1, 0, 1, 0}
		return k
	case w == 5 && h == 5:
		k.P = []uint8{
			0, 0, 1, 0, 0,
			1, 1, 1, 1, 1,
			1, 1, 1, 1, 1,
			1, 1, 1, 1, 1,
			0, 0, 1, 0, 0,
		}
		return k
	}
	// General case: every cell whose centre lies inside the inscribed ellipse.
	rx, ry := float64(w)/2, float64(h)/2
	cx, cy := rx-0.5, ry-0.5
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			dx := (float64(i) - cx) / rx
			dy := (float64(j) - cy) / ry
			if dx*dx+dy*dy <= 1.0 {
				k.P[j*w+i] = 1
			}
		}
	}
	return k
}

// Erode is cv2.erode with a local-minimum over the kernel, repeated iters times.
func Erode(m *Mask, k *Kernel, iters int) *Mask {
	cur := m
	for it := 0; it < iters; it++ {
		out := NewMask(cur.W, cur.H)
		ox, oy := k.W/2, k.H/2
		for j := 0; j < cur.H; j++ {
			for i := 0; i < cur.W; i++ {
				keep := true
				for kj := 0; kj < k.H && keep; kj++ {
					for ki := 0; ki < k.W; ki++ {
						if k.P[kj*k.W+ki] == 0 {
							continue
						}
						x, y := i+ki-ox, j+kj-oy
						// Pixels outside the image count as background, which is
						// OpenCV's BORDER_CONSTANT default for morphology.
						if x < 0 || y < 0 || x >= cur.W || y >= cur.H || cur.P[y*cur.W+x] == 0 {
							keep = false
							break
						}
					}
				}
				if keep {
					out.P[j*cur.W+i] = 255
				}
			}
		}
		cur = out
	}
	return cur
}

// Dilate is cv2.dilate with a local-maximum over the kernel.
func Dilate(m *Mask, k *Kernel, iters int) *Mask {
	cur := m
	for it := 0; it < iters; it++ {
		out := NewMask(cur.W, cur.H)
		ox, oy := k.W/2, k.H/2
		for j := 0; j < cur.H; j++ {
			for i := 0; i < cur.W; i++ {
				hit := false
				for kj := 0; kj < k.H && !hit; kj++ {
					for ki := 0; ki < k.W; ki++ {
						if k.P[kj*k.W+ki] == 0 {
							continue
						}
						x, y := i+ki-ox, j+kj-oy
						if x < 0 || y < 0 || x >= cur.W || y >= cur.H {
							continue
						}
						if cur.P[y*cur.W+x] != 0 {
							hit = true
							break
						}
					}
				}
				if hit {
					out.P[j*cur.W+i] = 255
				}
			}
		}
		cur = out
	}
	return cur
}

// Close is morphologyEx(MORPH_CLOSE): dilate, then erode.
func Close(m *Mask, k *Kernel, iters int) *Mask {
	return Erode(Dilate(m, k, iters), k, iters)
}

// Open is morphologyEx(MORPH_OPEN): erode, then dilate.
func Open(m *Mask, k *Kernel, iters int) *Mask {
	return Dilate(Erode(m, k, iters), k, iters)
}

// ThresholdBinary is cv2.threshold(THRESH_BINARY): pixels above thresh become
// 255, everything else 0.
func ThresholdBinary(gray []uint8, thresh uint8) *Mask {
	m := &Mask{W: len(gray), H: 1, P: make([]uint8, len(gray))}
	for i, v := range gray {
		if v > thresh {
			m.P[i] = 255
		}
	}
	return m
}

// Gray is a single-channel 8-bit image.
type Gray struct {
	W, H int
	P    []uint8
}

// At reads one pixel.
func (g *Gray) At(x, y int) uint8 { return g.P[y*g.W+x] }

// GrayFromRGB converts with the Rec.601 luma weights, which is what PIL's "L"
// conversion uses and therefore what the reference model was trained on.
func GrayFromRGB(im *RGB) *Gray {
	g := &Gray{W: im.W, H: im.H, P: make([]uint8, im.W*im.H)}
	for i := range g.P {
		r := float64(im.Pix[i*3])
		gg := float64(im.Pix[i*3+1])
		b := float64(im.Pix[i*3+2])
		g.P[i] = uint8(math.Round(0.299*r + 0.587*gg + 0.114*b))
	}
	return g
}

// ToRGB expands a gray image to three identical channels.
func (g *Gray) ToRGB() *RGB {
	out := NewRGB(g.W, g.H)
	for i := range g.P {
		out.Pix[i*3] = g.P[i]
		out.Pix[i*3+1] = g.P[i]
		out.Pix[i*3+2] = g.P[i]
	}
	return out
}

// ResizeBilinear scales with bilinear interpolation, matching cv2.resize's
// behaviour when the target is larger than the source.
func ResizeBilinear(g *Gray, w, h int) *Gray {
	out := &Gray{W: w, H: h, P: make([]uint8, w*h)}
	if g.W == 0 || g.H == 0 || w == 0 || h == 0 {
		return out
	}
	sx := float64(g.W) / float64(w)
	sy := float64(g.H) / float64(h)
	for j := 0; j < h; j++ {
		fy := (float64(j)+0.5)*sy - 0.5
		if fy < 0 {
			fy = 0
		}
		y0 := int(fy)
		if y0 > g.H-1 {
			y0 = g.H - 1
		}
		y1 := y0 + 1
		if y1 > g.H-1 {
			y1 = g.H - 1
		}
		dy := fy - float64(y0)
		for i := 0; i < w; i++ {
			fx := (float64(i)+0.5)*sx - 0.5
			if fx < 0 {
				fx = 0
			}
			x0 := int(fx)
			if x0 > g.W-1 {
				x0 = g.W - 1
			}
			x1 := x0 + 1
			if x1 > g.W-1 {
				x1 = g.W - 1
			}
			dx := fx - float64(x0)
			p00 := float64(g.P[y0*g.W+x0])
			p10 := float64(g.P[y0*g.W+x1])
			p01 := float64(g.P[y1*g.W+x0])
			p11 := float64(g.P[y1*g.W+x1])
			top := p00 + (p10-p00)*dx
			bot := p01 + (p11-p01)*dx
			out.P[j*w+i] = clamp8(top + (bot-top)*dy)
		}
	}
	return out
}

// ResizeArea scales by averaging every source pixel that falls inside a target
// pixel, which is cv2.INTER_AREA. The reference pipeline resizes small digit
// crops, so this is the path that matters for accuracy.
func ResizeArea(g *Gray, w, h int) *Gray {
	out := &Gray{W: w, H: h, P: make([]uint8, w*h)}
	if g.W == 0 || g.H == 0 || w == 0 || h == 0 {
		return out
	}
	// Area averaging uses fractional coverage of the source box, not a rounded
	// integer window: on an upscale a destination pixel straddles two source
	// pixels and the partial overlap is what cv2 blends (255 and 0 at 1:6
	// coverage gives 36, not 128).
	sx := float64(g.W) / float64(w)
	sy := float64(g.H) / float64(h)
	for j := 0; j < h; j++ {
		fy0, fy1 := float64(j)*sy, float64(j+1)*sy
		for i := 0; i < w; i++ {
			fx0, fx1 := float64(i)*sx, float64(i+1)*sx
			sum, area := 0.0, 0.0
			for yy := int(math.Floor(fy0)); yy < int(math.Ceil(fy1)) && yy < g.H; yy++ {
				wy := math.Min(fy1, float64(yy+1)) - math.Max(fy0, float64(yy))
				if wy <= 0 {
					continue
				}
				for xx := int(math.Floor(fx0)); xx < int(math.Ceil(fx1)) && xx < g.W; xx++ {
					wx := math.Min(fx1, float64(xx+1)) - math.Max(fx0, float64(xx))
					if wx <= 0 {
						continue
					}
					w := wx * wy
					sum += float64(g.P[yy*g.W+xx]) * w
					area += w
				}
			}
			if area <= 0 {
				continue
			}
			out.P[j*w+i] = clamp8(sum / area)
		}
	}
	return out
}

// Resize picks the kernel the way cv2.resize does for the requested direction:
// area averaging when both axes shrink, bilinear otherwise.
func Resize(g *Gray, w, h int) *Gray {
	if w <= g.W && h <= g.H {
		return ResizeArea(g, w, h)
	}
	return ResizeBilinear(g, w, h)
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
