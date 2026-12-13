package shapes

import (
	"math"
	"sort"
)

// Point is a pixel coordinate.
type Point struct {
	X, Y int
}

// Contour is an ordered ring of points, the same shape cv2.findContours hands
// back with CHAIN_APPROX_SIMPLE.
type Contour []Point

// FindContours traces the outer boundary of every connected blob in the mask
// with 8-connectivity, which is cv2.RETR_EXTERNAL + CHAIN_APPROX_SIMPLE.
//
// The tracing is Moore-neighbour following: walk the outer edge of each blob
// until the start point comes round again, then drop the points that lie on a
// straight run. The reference only needs the ring, its area, its perimeter and
// an approximate polygon, so the ordering is enough.
func FindContours(m *Mask) []Contour {
	seen := make([]bool, len(m.P))
	var out []Contour
	for j := 0; j < m.H; j++ {
		for i := 0; i < m.W; i++ {
			idx := j*m.W + i
			if m.P[idx] == 0 || seen[idx] {
				continue
			}
			if c, ok := trace(m, i, j, seen); ok && len(c) >= 3 {
				out = append(out, c)
			}
		}
	}
	return out
}

// The eight neighbours in clockwise order starting at east. cv2 walks the same
// ring.
var moore = [8]Point{{1, 0}, {1, 1}, {0, 1}, {-1, 1}, {-1, 0}, {-1, -1}, {0, -1}, {1, -1}}

// trace follows one connected blob from a starting pixel. seen is marked for
// every pixel the blob owns so the outer scan does not revisit it.
func trace(m *Mask, sx, sy int, seen []bool) (Contour, bool) {
	// Flood the blob first: the ring plus the interior is the blob, and marking
	// it here keeps the outer loop linear.
	blob := floodBlob(m, sx, sy)
	if len(blob) == 0 {
		return nil, false
	}
	for _, p := range blob {
		seen[p.Y*m.W+p.X] = true
	}
	if len(blob) < 4 {
		return nil, false
	}

	// Start at the blob pixel with the smallest y then x, which is where OpenCV
	// starts its trace: the topmost-leftmost boundary point.
	start := blob[0]
	for _, p := range blob[1:] {
		if p.Y < start.Y || (p.Y == start.Y && p.X < start.X) {
			start = p
		}
	}

	var ring Contour
	cur := start
	dir := 7                       // came from the west
	limit := 8 * len(blob.dedup()) // a ring visits each boundary pixel once
	if limit < 16 {
		limit = 16
	}
	for step := 0; step < limit; step++ {
		ring = append(ring, cur)
		found := false
		// Sweep the eight neighbours starting just behind the entry direction.
		for k := 0; k < 8; k++ {
			d := (dir + 6 + k) % 8
			nx := cur.X + moore[d].X
			ny := cur.Y + moore[d].Y
			if !m.On(nx, ny) {
				continue
			}
			cur = Point{nx, ny}
			dir = d
			found = true
			break
		}
		if !found {
			break
		}
		if cur == start {
			break
		}
	}
	if len(ring) < 3 {
		return nil, false
	}
	return ring.simplify(), true
}

type blobSet []Point

func (b blobSet) dedup() blobSet { return b }

// floodBlob collects every pixel reachable from (sx, sy) with 8-connectivity.
func floodBlob(m *Mask, sx, sy int) blobSet {
	if !m.On(sx, sy) {
		return nil
	}
	visited := make([]bool, len(m.P))
	out := make(blobSet, 0, 64)
	stack := []Point{{sx, sy}}
	visited[sy*m.W+sx] = true
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		out = append(out, p)
		for _, d := range moore {
			nx, ny := p.X+d.X, p.Y+d.Y
			if nx < 0 || ny < 0 || nx >= m.W || ny >= m.H {
				continue
			}
			ni := ny*m.W + nx
			if visited[ni] || m.P[ni] == 0 {
				continue
			}
			visited[ni] = true
			stack = append(stack, Point{nx, ny})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Y != out[j].Y {
			return out[i].Y < out[j].Y
		}
		return out[i].X < out[j].X
	})
	return out
}

// simplify drops points that sit on a straight run between their neighbours,
// which is what CHAIN_APPROX_SIMPLE does. It keeps the ring usable for the
// area and perimeter formulas.
func (c Contour) simplify() Contour {
	if len(c) < 3 {
		return c
	}
	out := make(Contour, 0, len(c))
	for i := range c {
		prev := c[(i-1+len(c))%len(c)]
		next := c[(i+1)%len(c)]
		// Straight runs in any of the eight directions collapse to their ends,
		// which is what CHAIN_APPROX_SIMPLE keeps.
		if c[i].X-prev.X == next.X-c[i].X && c[i].Y-prev.Y == next.Y-c[i].Y {
			continue
		}
		out = append(out, c[i])
	}
	if len(out) < 3 {
		// A one-pixel-wide blob degenerates; the ring itself is still correct
		// for area and perimeter, so keep the unsimplified version.
		return c
	}
	return out
}

// Area is cv2.contourArea with the default oriented=false: half the absolute
// shoelace sum.
func (c Contour) Area() float64 {
	if len(c) < 3 {
		return 0
	}
	s := 0.0
	for i := range c {
		j := (i + 1) % len(c)
		s += float64(c[i].X)*float64(c[j].Y) - float64(c[j].X)*float64(c[i].Y)
	}
	return math.Abs(s) / 2
}

// Perimeter is cv2.arcLength with closed=true.
func (c Contour) Perimeter() float64 {
	if len(c) < 2 {
		return 0
	}
	s := 0.0
	for i := range c {
		j := (i + 1) % len(c)
		dx := float64(c[i].X - c[j].X)
		dy := float64(c[i].Y - c[j].Y)
		s += math.Hypot(dx, dy)
	}
	return s
}

// BoundingRect is cv2.boundingRect: the upright box around the contour.
func (c Contour) BoundingRect() (x, y, w, h int) {
	if len(c) == 0 {
		return
	}
	x0, y0 := math.MaxInt32, math.MaxInt32
	x1, y1 := math.MinInt32, math.MinInt32
	for _, p := range c {
		if p.X < x0 {
			x0 = p.X
		}
		if p.Y < y0 {
			y0 = p.Y
		}
		if p.X > x1 {
			x1 = p.X
		}
		if p.Y > y1 {
			y1 = p.Y
		}
	}
	return x0, y0, x1 - x0 + 1, y1 - y0 + 1
}

// Moments is cv2.moments: spatial moments up to order three.
type Moments struct {
	M00, M10, M01, M20, M11, M02, M30, M21, M12, M03 float64
}

// MomentsOf computes the spatial moments of a contour. OpenCV uses Green's
// theorem on the polygon, so the result is exact for a filled ring and matches
// what the reference reads back through M["m00"], M["m10"], M["m01"].
func (c Contour) Moments() Moments {
	var m Moments
	if len(c) < 3 {
		return m
	}
	n := len(c)
	for i := 0; i < n; i++ {
		j := (i + 1) % n
		x0, y0 := float64(c[i].X), float64(c[i].Y)
		x1, y1 := float64(c[j].X), float64(c[j].Y)
		cross := x0*y1 - x1*y0
		m.M00 += cross
		m.M10 += (x0 + x1) * cross
		m.M01 += (y0 + y1) * cross
		m.M20 += (x0*x0 + x0*x1 + x1*x1) * cross
		m.M11 += (x0*x1*2 + x0*x0 + x1*x1 + x0*y1 + x1*y0 + y0*y1*2) * cross
		m.M02 += (y0*y0 + y0*y1 + y1*y1) * cross
	}
	// The shoelace sums carry a factor of six for M00 and the centroid terms.
	m.M00 /= 2
	m.M10 /= 6
	m.M01 /= 6
	m.M20 /= 12
	m.M11 /= 24
	m.M02 /= 12
	if m.M00 < 0 {
		m.M00, m.M10, m.M01 = -m.M00, -m.M10, -m.M01
		m.M20, m.M11, m.M02 = -m.M20, -m.M11, -m.M02
	}
	return m
}

// Centroid is the first-order centroid, or ok=false for a zero-area ring.
func (c Contour) Centroid() (x, y float64, ok bool) {
	m := c.Moments()
	if m.M00 == 0 {
		return 0, 0, false
	}
	return m.M10 / m.M00, m.M01 / m.M00, true
}

// ConvexHull is cv2.convexHull: the monotone-chain hull of the contour points.
func (c Contour) ConvexHull() Contour {
	pts := make(Contour, len(c))
	copy(pts, c)
	if len(pts) < 3 {
		return pts
	}
	sort.Slice(pts, func(i, j int) bool {
		if pts[i].X != pts[j].X {
			return pts[i].X < pts[j].X
		}
		return pts[i].Y < pts[j].Y
	})
	cross := func(o, a, b Point) int {
		return (a.X-o.X)*(b.Y-o.Y) - (a.Y-o.Y)*(b.X-o.X)
	}
	lower := make(Contour, 0, len(pts))
	for _, p := range pts {
		for len(lower) >= 2 && cross(lower[len(lower)-2], lower[len(lower)-1], p) <= 0 {
			lower = lower[:len(lower)-1]
		}
		lower = append(lower, p)
	}
	upper := make(Contour, 0, len(pts))
	for i := len(pts) - 1; i >= 0; i-- {
		p := pts[i]
		for len(upper) >= 2 && cross(upper[len(upper)-2], upper[len(upper)-1], p) <= 0 {
			upper = upper[:len(upper)-1]
		}
		upper = append(upper, p)
	}
	hull := append(lower[:len(lower)-1], upper[:len(upper)-1]...)
	if len(hull) < 3 {
		return pts
	}
	return hull
}

// ApproxPolyDP is cv2.approxPolyDP with closed=true. It keeps the points whose
// distance to the chord between the current anchors exceeds epsilon, which is
// the Douglas-Peucker rule and is what decides triangle versus circle.
func (c Contour) ApproxPolyDP(eps float64) Contour {
	if len(c) < 3 {
		return c
	}
	// A closed ring needs the same two-anchor start OpenCV uses: the point
	// farthest from index 0, then the point farthest from that. Treating the
	// slice as an open polyline leaves an extra vertex on every corner.
	n := len(c)
	keep := make([]bool, n)
	dist2 := func(a, b Point) float64 {
		dx := float64(a.X - b.X)
		dy := float64(a.Y - b.Y)
		return dx*dx + dy*dy
	}
	first, bd := 0, 0.0
	for i := 1; i < n; i++ {
		if d := dist2(c[0], c[i]); d > bd {
			bd, first = d, i
		}
	}
	second, bd := 0, 0.0
	for i := 0; i < n; i++ {
		if d := dist2(c[first], c[i]); d > bd {
			bd, second = d, i
		}
	}
	keep[first] = true
	keep[second] = true

	var rec func(lo, hi int)
	rec = func(lo, hi int) {
		if hi-lo < 2 {
			return
		}
		x0, y0 := float64(c[lo%n].X), float64(c[lo%n].Y)
		x1, y1 := float64(c[hi%n].X), float64(c[hi%n].Y)
		dx, dy := x1-x0, y1-y0
		norm := math.Hypot(dx, dy)
		best := -1
		bestD := 0.0
		for i := lo + 1; i < hi; i++ {
			px, py := float64(c[i%n].X), float64(c[i%n].Y)
			var d float64
			if norm < 1e-12 {
				d = math.Hypot(px-x0, py-y0)
			} else {
				d = math.Abs(dy*px-dx*py+x1*y0-y1*x0) / norm
			}
			if d > bestD {
				bestD = d
				best = i
			}
		}
		if best >= 0 && bestD > eps {
			keep[best%n] = true
			rec(lo, best)
			rec(best, hi)
		}
	}
	// Both arcs, taken in ring order and wrapped past the end with modulo
	// indexing, so a ring that straddles index 0 simplifies correctly.
	if first < second {
		rec(first, second)
		rec(second, first+n)
	} else {
		rec(second, first)
		rec(first, second+n)
	}
	out := make(Contour, 0, len(c))
	for i := range c {
		if keep[i] {
			out = append(out, c[i])
		}
	}
	if len(out) < 3 {
		return c
	}
	return out
}

// DrawFilled is cv2.drawContours with thickness=-1: paint the ring into a mask.
func (c Contour) DrawFilled(m *Mask) {
	if len(c) < 3 {
		return
	}
	// Scanline fill with the even-odd rule, which matches OpenCV's fill for a
	// simple ring.
	_, y0, _, h := c.BoundingRect()
	if y0 < 0 {
		y0 = 0
	}
	for y := y0; y < y0+h; y++ {
		if y < 0 || y >= m.H {
			continue
		}
		var xs []float64
		n := len(c)
		for i := 0; i < n; i++ {
			j := (i + 1) % n
			ay, by := float64(c[i].Y), float64(c[j].Y)
			fy := float64(y)
			if (ay <= fy && by > fy) || (by <= fy && ay > fy) {
				t := (fy - ay) / (by - ay)
				xs = append(xs, float64(c[i].X)+t*float64(c[j].X-c[i].X))
			}
		}
		if len(xs) < 2 {
			continue
		}
		sort.Float64s(xs)
		for k := 0; k+1 < len(xs); k += 2 {
			x1 := int(math.Round(xs[k]))
			x2 := int(math.Round(xs[k+1]))
			if x1 > x2 {
				x1, x2 = x2, x1
			}
			for x := x1; x <= x2; x++ {
				if x < 0 || x >= m.W {
					continue
				}
				m.P[y*m.W+x] = 255
			}
		}
	}
}
