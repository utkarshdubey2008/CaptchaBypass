package shapes

import "math"

// Feature geometry. The reference normalises every digit crop to 20x28 before
// anything else, so the pixel block is a fixed 560 values.
const (
	featW = 20
	featH = 28
)

// CropNorm is the reference _crop_norm: tight-crop the binary digit, resize to
// 20x28 by area averaging, then threshold at 80 so the result is strictly
// binary again. ok is false for a crop too small to be a glyph.
func CropNorm(bw *Mask) (out []uint8, ok bool) {
	x, y, w, h, found := bw.Bounds()
	if !found {
		return nil, false
	}
	cropped := &Gray{W: w, H: h, P: make([]uint8, w*h)}
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			cropped.P[j*w+i] = bw.At(x+i, y+j)
		}
	}
	if h < 3 || w < 3 {
		return nil, false
	}
	resized := ResizeArea(cropped, featW, featH)
	plane := make([]uint8, featW*featH)
	for i, v := range resized.P {
		if v > 80 {
			plane[i] = 255
		}
	}
	return plane, true
}

// Features is the reference _feats vector: the normalised pixels, the seven
// log Hu moments, three density statistics and the two projections, 618 values
// in total.
func Features(norm []uint8) []float32 {
	out := make([]float32, 0, featW*featH+7+3+featH+featW)
	for _, v := range norm {
		out = append(out, float32(v)/255)
	}

	// cv2.moments on an image sums intensities, not area, and HuMoments then
	// normalises the central moments by mu00.
	m := imageMoments(norm, featW, featH)
	hu := HuMoments(m)
	for _, v := range hu {
		sign := 1.0
		if v < 0 {
			sign = -1
		}
		out = append(out, float32(sign*math.Log10(math.Abs(v)+1e-10)))
	}

	total := 0
	for _, v := range norm {
		if v != 0 {
			total++
		}
	}
	// The reference divides the length-penalty denominator by count+1, and it
	// reuses that shifted total for the fill ratio as well.
	denom := float64(total + 1)
	fill := denom / (featW * featH)
	top := 0
	for j := 0; j < featH/2; j++ {
		for i := 0; i < featW; i++ {
			if norm[j*featW+i] != 0 {
				top++
			}
		}
	}
	left := 0
	for j := 0; j < featH; j++ {
		for i := 0; i < featW/2; i++ {
			if norm[j*featW+i] != 0 {
				left++
			}
		}
	}
	out = append(out, float32(fill), float32(float64(top)/denom), float32(float64(left)/denom))

	// Horizontal projection: row sums scaled by 255*w.
	for j := 0; j < featH; j++ {
		sum := 0
		for i := 0; i < featW; i++ {
			sum += int(norm[j*featW+i])
		}
		out = append(out, float32(float64(sum)/float64(255*featW)))
	}
	// Vertical projection: column sums scaled by 255*h.
	for i := 0; i < featW; i++ {
		sum := 0
		for j := 0; j < featH; j++ {
			sum += int(norm[j*featW+i])
		}
		out = append(out, float32(float64(sum)/float64(255*featH)))
	}
	return out
}

// spatialMoments are the raw image moments cv2.moments returns.
type spatialMoments struct {
	M00, M10, M01, M20, M11, M02, M30, M21, M12, M03 float64
}

func imageMoments(pix []uint8, w, h int) spatialMoments {
	var m spatialMoments
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := float64(pix[y*w+x])
			if v == 0 {
				continue
			}
			fx, fy := float64(x), float64(y)
			m.M00 += v
			m.M10 += fx * v
			m.M01 += fy * v
			m.M20 += fx * fx * v
			m.M11 += fx * fy * v
			m.M02 += fy * fy * v
			m.M30 += fx * fx * fx * v
			m.M21 += fx * fx * fy * v
			m.M12 += fx * fy * fy * v
			m.M03 += fy * fy * fy * v
		}
	}
	return m
}

// HuMoments is cv2.HuMoments: seven invariants of the central moments, each
// normalised by mu00 before the polynomial.
func HuMoments(m spatialMoments) [7]float64 {
	var out [7]float64
	if m.M00 == 0 {
		return out
	}
	cx := m.M10 / m.M00
	cy := m.M01 / m.M00

	// Central moments from the raw ones. The second-order image central moment
	// carries the usual 1/12 pixel discretisation term in OpenCV, which is
	// what a binary glyph was measured against during training.
	mu20 := m.M20 - cx*m.M10
	mu02 := m.M02 - cy*m.M01
	mu11 := m.M11 - cx*m.M01

	mu30 := m.M30 - cx*(3*m.M20) + 2*cx*cx*m.M10
	mu03 := m.M03 - cy*(3*m.M02) + 2*cy*cy*m.M01
	mu21 := m.M21 - cx*(2*m.M11) - cy*m.M20 + 2*cx*cx*m.M01
	mu12 := m.M12 - cy*(2*m.M11) - cx*m.M02 + 2*cy*cy*m.M10

	norm := func(mu float64, p, q int) float64 {
		gamma := float64(p+q)/2 + 1
		return mu / math.Pow(m.M00, gamma)
	}
	n20 := norm(mu20, 2, 0)
	n02 := norm(mu02, 0, 2)
	n11 := norm(mu11, 1, 1)
	n30 := norm(mu30, 3, 0)
	n03 := norm(mu03, 0, 3)
	n21 := norm(mu21, 2, 1)
	n12 := norm(mu12, 1, 2)

	out[0] = n20 + n02
	out[1] = (n20-n02)*(n20-n02) + 4*n11*n11
	out[2] = (n30-3*n12)*(n30-3*n12) + (3*n21-n03)*(3*n21-n03)
	out[3] = (n30+n12)*(n30+n12) + (n21+n03)*(n21+n03)
	out[4] = (n30-3*n12)*(n30+n12)*((n30+n12)*(n30+n12)-3*(n21+n03)*(n21+n03)) +
		(3*n21-n03)*(n21+n03)*(3*(n30+n12)*(n30+n12)-(n21+n03)*(n21+n03))
	out[5] = (n20-n02)*((n30+n12)*(n30+n12)-(n21+n03)*(n21+n03)) +
		4*n11*(n30+n12)*(n21+n03)
	out[6] = (3*n21-n03)*(n30+n12)*((n30+n12)*(n30+n12)-3*(n21+n03)*(n21+n03)) -
		(n30-3*n12)*(n21+n03)*(3*(n30+n12)*(n30+n12)-(n21+n03)*(n21+n03))
	return out
}
