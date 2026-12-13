package shapes

import (
	"math"
	"sort"
)

// Colour definitions on OpenCV's 0..180 hue scale: the centre of the hue band
// and its half-width, exactly as the reference table lists them.
var hueBands = []struct {
	Name string
	Hues [][2]int // centre, half width
}{
	{"red", [][2]int{{5, 18}, {175, 18}}},
	{"yellow", [][2]int{{27, 14}}},
	{"green", [][2]int{{62, 26}}},
	{"blue", [][2]int{{112, 22}}},
	{"purple", [][2]int{{147, 22}}},
}

// ColourNames is the family's colour vocabulary, in the order the reference
// walks it when it parses a question. Order matters: "red" is tested before
// "green", which is what makes a question that names both resolve the same way.
func ColourNames() []string {
	out := make([]string, 0, len(hueBands))
	for _, b := range hueBands {
		out = append(out, b.Name)
	}
	return out
}

func hueDistance(h, centre int) int {
	d := h - centre
	if d < 0 {
		d = -d
	}
	if 180-d < d {
		return 180 - d
	}
	return d
}

// identifyColour is the reference _identify_colour_pixels: nearest hue band
// inside its own half width, with a low-saturation and low-value veto.
func identifyColour(hMed, sMed, vMed float64) string {
	if sMed < 35 || vMed < 35 {
		return ""
	}
	best := ""
	bestD := 999
	for _, band := range hueBands {
		for _, hd := range band.Hues {
			d := hueDistance(int(hMed), hd[0])
			if d < hd[1]+5 && d < bestD {
				bestD = d
				best = band.Name
			}
		}
	}
	return best
}

// buildColourMask is _build_colour_mask: saturation at least 50, value at least
// 50, hue inside one of the bands (wrapping through 180 where it has to).
func buildColourMask(hsv *HSV, colour string) *Mask {
	m := NewMask(hsv.W, hsv.H)
	lo := [3]uint8{0, 50, 50}
	hi := [3]uint8{180, 255, 255}
	for _, band := range hueBands {
		if band.Name != colour {
			continue
		}
		for _, hd := range band.Hues {
			hLo := (hd[0] - hd[1] + 180) % 180
			hHi := (hd[0] + hd[1]) % 180
			if hLo < hHi {
				sub := hsv.InRange([3]uint8{uint8(hLo), lo[1], lo[2]}, [3]uint8{uint8(hHi), hi[1], hi[2]})
				m = Or(m, sub)
			} else {
				sub := hsv.InRange([3]uint8{uint8(hLo), lo[1], lo[2]}, hi)
				m = Or(m, sub)
				sub = hsv.InRange(lo, [3]uint8{uint8(hHi), hi[1], hi[2]})
				m = Or(m, sub)
			}
		}
	}
	return m
}

// classifyShape is the reference _classify_shape: solidity, aspect and
// circularity gates, then a vertex count from approxPolyDP.
func classifyShape(c Contour) string {
	peri := c.Perimeter()
	area := c.Area()
	if area < 500 || peri < 50 {
		return ""
	}
	hull := c.ConvexHull()
	hullArea := hull.Area()
	hullPeri := hull.Perimeter()
	solidity := area / (hullArea + 1e-6)
	if solidity < 0.65 {
		return ""
	}
	_, _, w, h := c.BoundingRect()
	aspect := float64(maxInt(w, h)) / (float64(minInt(w, h)) + 1e-6)
	if aspect > 2.5 {
		return ""
	}
	circ := 4 * math.Pi * area / (peri*peri + 1e-6)
	approx := c.ApproxPolyDP(0.035 * peri)
	nv := len(approx)

	if nv == 3 && circ < 0.72 {
		return "triangle"
	}
	if circ < 0.58 && nv <= 4 && aspect < 1.6 {
		return "triangle"
	}
	if nv == 4 && circ < 0.62 && aspect < 1.5 {
		return "triangle"
	}
	if circ > 0.82 && nv >= 5 {
		return "circle"
	}

	result := ""
	switch {
	case nv == 4 && circ >= 0.60 && circ <= 0.85 && aspect < 2.0:
		result = "square"
	case nv == 5 && circ < 0.78 && aspect < 1.8:
		result = "square"
	case nv == 6 && circ < 0.72 && aspect < 1.8:
		result = "square"
	case nv == 5 && circ >= 0.78:
		return "circle"
	case nv == 6 && circ >= 0.72:
		return "circle"
	case nv >= 7 && circ > 0.60:
		result = "circle"
	default:
		return ""
	}

	hullCirc := 4 * math.Pi * hullArea / (hullPeri*hullPeri + 1e-6)
	if result == "square" && hullCirc > 0.90 && aspect < 1.25 {
		return "circle"
	}
	return result
}

// interior is _interior: the contour filled, then eroded by a kernel sized from
// the shape's smallest dimension.
func interior(h, w int, c Contour) *Mask {
	m := NewMask(w, h)
	c.DrawFilled(m)
	_, _, bw, bh := c.BoundingRect()
	md := minInt(bw, bh)
	var iters, ksz int
	switch {
	case md < 35:
		iters, ksz = 1, 3
	case md < 50:
		iters, ksz = 1, 5
	default:
		iters, ksz = 2, 5
	}
	return Erode(m, EllipseKernel(ksz, ksz), iters)
}

// hasDigit is _has_digit: enough white body or dark outline inside the mask.
func hasDigit(roi *HSV, roiMask *Mask) bool {
	total := roiMask.CountNonZero()
	if total < 20 {
		return false
	}
	body := And(roi.InRange([3]uint8{0, 0, 110}, [3]uint8{180, 100, 255}), roiMask)
	dark := And(roi.InRange([3]uint8{0, 0, 0}, [3]uint8{180, 255, 85}), roiMask)
	return float64(Or(body, dark).CountNonZero())/float64(total) > 0.03
}

// extractDigit is _extract_digit: white body plus dark outline, closed, opened,
// then the largest connected component.
func extractDigit(roi *HSV, roiMask *Mask) *Mask {
	body := And(roi.InRange([3]uint8{0, 0, 90}, [3]uint8{180, 120, 255}), roiMask)
	dark := And(roi.InRange([3]uint8{0, 0, 0}, [3]uint8{180, 255, 95}), roiMask)
	digit := Or(body, dark)
	digit = Close(digit, RectKernel(3, 3), 1)
	digit = Open(digit, RectKernel(2, 2), 1)

	labels := connectedComponents(digit)
	if labels.Count < 2 {
		return nil
	}
	best := labels.Largest()
	if best < 0 || labels.Area[best] < 20 {
		return nil
	}
	out := NewMask(digit.W, digit.H)
	for i, l := range labels.Label {
		if l == best {
			out.P[i] = 255
		}
	}
	return out
}

// components is connectedComponentsWithStats with 8-connectivity.
type components struct {
	Label []int
	Area  []int
	W, H  int
	Count int
}

// Largest is the label with the biggest area, excluding the background.
func (c components) Largest() int {
	best := -1
	for i := 1; i < c.Count; i++ {
		if best < 0 || c.Area[i] > c.Area[best] {
			best = i
		}
	}
	return best
}

func connectedComponents(m *Mask) components {
	c := components{Label: make([]int, len(m.P)), W: m.W, H: m.H, Count: 1}
	c.Area = []int{0}
	stack := make([]int, 0, 64)
	next := 1
	for start := 0; start < len(m.P); start++ {
		if m.P[start] == 0 || c.Label[start] != 0 {
			continue
		}
		label := next
		next++
		c.Area = append(c.Area, 0)
		stack = stack[:0]
		stack = append(stack, start)
		c.Label[start] = label
		area := 0
		for len(stack) > 0 {
			idx := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			area++
			x, y := idx%m.W, idx/m.W
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					if dx == 0 && dy == 0 {
						continue
					}
					nx, ny := x+dx, y+dy
					if nx < 0 || ny < 0 || nx >= m.W || ny >= m.H {
						continue
					}
					ni := ny*m.W + nx
					if m.P[ni] == 0 || c.Label[ni] != 0 {
						continue
					}
					c.Label[ni] = label
					stack = append(stack, ni)
				}
			}
		}
		c.Area[label] = area
	}
	c.Count = next
	return c
}

// hit is one detected shape: its digit and the contour that found it.
type hit struct {
	Digit float64
	Contour
	CX, CY int
}

// processContour is _process_contour: crop to the box, test for a digit, pull it
// out and read it. A nil result means the shape carries no digit; a hit with
// Digit 0 means a digit is present but could not be read.
func processContour(img *RGB, hsv *HSV, c Contour, model *SVM) *hit {
	x, y, w, h := c.BoundingRect()
	if w <= 0 || h <= 0 {
		return nil
	}
	inter := interior(img.H, img.W, c)
	cropHsv := &HSV{W: w, H: h,
		Hue: make([]uint8, w*h), Sat: make([]uint8, w*h), Val: make([]uint8, w*h)}
	cropMask := NewMask(w, h)
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			sx, sy := x+i, y+j
			if sx < 0 || sy < 0 || sx >= img.W || sy >= img.H {
				continue
			}
			si := sy*img.W + sx
			di := j*w + i
			cropHsv.Hue[di] = hsv.Hue[si]
			cropHsv.Sat[di] = hsv.Sat[si]
			cropHsv.Val[di] = hsv.Val[si]
			cropMask.P[di] = inter.P[si]
		}
	}
	if !hasDigit(cropHsv, cropMask) {
		return nil
	}
	dbw := extractDigit(cropHsv, cropMask)
	if dbw == nil {
		return &hit{Digit: 0}
	}
	return &hit{Digit: recognise(dbw, model)}
}

// recognise is _recognise: normalise, feature, predict.
func recognise(bw *Mask, model *SVM) float64 {
	norm, ok := CropNorm(bw)
	if !ok {
		return 0
	}
	return float64(model.Predict(Features(norm)))
}

// findShapes is find_shapes with both strategies: the colour mask first, then
// the saturation mask with an outer-ring colour sample as the second opinion.
func findShapes(img *RGB, hsv *HSV, targetColour, targetShape string, model *SVM) []hit {
	kk := EllipseKernel(5, 5)
	found := map[[2]int]hit{}

	addContour := func(c Contour, trustColour bool) {
		if classifyShape(c) != targetShape {
			return
		}
		cx, cy, ok := c.Centroid()
		if !ok {
			return
		}
		key := [2]int{int(cx), int(cy)}
		if _, dup := found[key]; dup {
			return
		}
		dc := processContour(img, hsv, c, model)
		if dc == nil {
			return
		}
		dc.CX, dc.CY = key[0], key[1]
		found[key] = *dc
	}

	maskA := Close(buildColourMask(hsv, targetColour), kk, 1)
	maskA = Open(maskA, kk, 1)
	for _, c := range FindContours(maskA) {
		addContour(c, true)
	}

	// Strategy B: every saturated blob, colour decided by the ring around it.
	sat := hsv.InRange([3]uint8{0, 50, 50}, [3]uint8{180, 255, 255})
	sat = Close(sat, kk, 1)
	sat = Open(sat, kk, 1)
	for _, c := range FindContours(sat) {
		if classifyShape(c) != targetShape {
			continue
		}
		full := NewMask(hsv.W, hsv.H)
		c.DrawFilled(full)
		inner := Erode(full, EllipseKernel(5, 5), 2)
		ring := Sub(full, inner)

		pix := samplePixels(hsv, ring)
		if len(pix) < 10 {
			pix = samplePixels(hsv, inner)
		}
		if len(pix) < 10 {
			continue
		}
		colour := identifyColour(median(pix, 0), median(pix, 1), median(pix, 2))
		if colour != targetColour {
			continue
		}
		// Cross-check against the other colour masks: if another colour covers
		// this blob three times as much, the blob belongs to it.
		targetCov := And(buildColourMask(hsv, targetColour), full).CountNonZero()
		skip := false
		for _, other := range ColourNames() {
			if other == targetColour {
				continue
			}
			if And(buildColourMask(hsv, other), full).CountNonZero() > targetCov*3 {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		cx, cy, ok := c.Centroid()
		if !ok {
			continue
		}
		near := false
		for key := range found {
			if iabs(key[0]-int(cx)) < 25 && iabs(key[1]-int(cy)) < 25 {
				near = true
				break
			}
		}
		if near {
			continue
		}
		addContour(c, false)
	}

	out := make([]hit, 0, len(found))
	for _, h := range found {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CY != out[j].CY {
			return out[i].CY < out[j].CY
		}
		return out[i].CX < out[j].CX
	})
	return out
}

func samplePixels(hsv *HSV, m *Mask) [][3]int {
	var out [][3]int
	for i, v := range m.P {
		if v == 0 {
			continue
		}
		out = append(out, [3]int{int(hsv.Hue[i]), int(hsv.Sat[i]), int(hsv.Val[i])})
	}
	return out
}

func median(px [][3]int, channel int) float64 {
	if len(px) == 0 {
		return 0
	}
	vals := make([]int, len(px))
	for i, p := range px {
		vals[i] = p[channel]
	}
	sort.Ints(vals)
	return float64(vals[len(vals)/2])
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func iabs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
