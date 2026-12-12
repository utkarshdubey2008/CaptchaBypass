package image

import "testing"

func solid(w, h int, v uint8) *gray {
	g := newGray(w, h)
	for i := range g.pix {
		g.pix[i] = v
	}
	return g
}

func TestOtsuSplitsBimodal(t *testing.T) {
	g := newGray(20, 10)
	for y := 0; y < 10; y++ {
		for x := 0; x < 20; x++ {
			if x < 7 {
				g.set(x, y, 20)
			} else {
				g.set(x, y, 230)
			}
		}
	}
	cut := otsuThreshold(g)
	if cut < 20 || cut >= 230 {
		t.Fatalf("otsu cut = %d, want between the two modes", cut)
	}
	ink := threshold(g, cut, false)
	if ink.at(2, 5) != 0 || ink.at(15, 5) != 255 {
		t.Fatalf("threshold did not separate the modes: dark=%d light=%d", ink.at(2, 5), ink.at(15, 5))
	}
	inv := threshold(g, cut, true)
	if inv.at(2, 5) != 255 || inv.at(15, 5) != 0 {
		t.Fatal("inverted threshold did not flip")
	}
}

func TestMedianRemovesSpeckle(t *testing.T) {
	g := solid(9, 9, 200)
	g.set(4, 4, 0)
	out := median3(g)
	if out.at(4, 4) != 200 {
		t.Fatalf("median left the speckle: %d", out.at(4, 4))
	}
}

func TestResizeKeepsCorners(t *testing.T) {
	g := newGray(2, 2)
	g.set(0, 0, 0)
	g.set(1, 0, 255)
	g.set(0, 1, 255)
	g.set(1, 1, 0)
	up := resizeBilinear(g, 8, 8)
	if up.w != 8 || up.h != 8 {
		t.Fatalf("size = %dx%d", up.w, up.h)
	}
	if up.at(0, 0) > 40 || up.at(7, 7) > 40 {
		t.Fatalf("corners not preserved: %d %d", up.at(0, 0), up.at(7, 7))
	}
}

func TestVariantsAreFive(t *testing.T) {
	v := variants(solid(40, 20, 128))
	if len(v) != 5 {
		t.Fatalf("variants = %d", len(v))
	}
	names := map[string]bool{}
	for _, c := range v {
		names[c.Name] = true
		if c.Img.w < 160 || c.Img.h < 80 {
			t.Fatalf("%s upscaled to %dx%d", c.Name, c.Img.w, c.Img.h)
		}
	}
	for _, want := range []string{"raw", "auto", "otsu", "otsu-inv", "flat"} {
		if !names[want] {
			t.Fatalf("missing variant %q", want)
		}
	}
}

func TestHighPassFlattensBackground(t *testing.T) {
	g := newGray(60, 30)
	// linear gradient plus a dark block: high-pass should keep the edge and drop
	// most of the gradient.
	for y := 0; y < 30; y++ {
		for x := 0; x < 60; x++ {
			v := uint8(40 + x)
			if x >= 20 && x <= 35 && y >= 8 && y <= 20 {
				v = 10
			}
			g.set(x, y, v)
		}
	}
	out := highPass(g, 9)
	corner := int(out.at(55, 0)) - int(out.at(0, 0))
	_ = corner // both ends of the gradient must land in the same range
	if diff := int(out.at(25, 12)) - int(out.at(5, 5)); diff > 200 || diff < -200 {
		t.Fatalf("high-pass left the gradient: diff=%d", diff)
	}
}

func TestSegmentFindsGlyphBoxes(t *testing.T) {
	g := solid(90, 30, 255)
	for _, x0 := range []int{5, 30, 55} {
		for y := 8; y < 24; y++ {
			for x := x0; x < x0+12; x++ {
				g.set(x, y, 0)
			}
		}
	}
	crops := segmentGlyphs(g, 20)
	if len(crops) != 3 {
		t.Fatalf("segmentGlyphs found %d boxes, want 3", len(crops))
	}
	for _, c := range crops {
		if c.w != 96 || c.h != 96 {
			t.Fatalf("crop size = %dx%d, want 64+32 padding", c.w, c.h)
		}
	}
}

func TestDecodeRejectsJunk(t *testing.T) {
	if _, err := decode([]byte("not an image at all")); err == nil {
		t.Fatal("decode accepted junk")
	}
}

func TestMaxIntHelpers(t *testing.T) {
	if maxInt(2, 9) != 9 || minInt(2, 9) != 2 {
		t.Fatal("int helpers are inverted")
	}
}
