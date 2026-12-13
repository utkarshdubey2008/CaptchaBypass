package shapes

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
)

// The reference implementation was run on this raster and answered every
// question below. Detection, resampling and the classifier all have to agree
// for the numbers to land, so this doubles as the parity check against the
// original pipeline.
func TestSolveSample(t *testing.T) {
	raw, err := os.ReadFile("testdata/test_captcha.png")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		q    string
		want int
	}{
		{"How many red circles?", 0},
		{"Sum of numbers in blue triangles?", 8},
		{"How many blue triangles?", 1},
		{"Sum of numbers in yellow circles?", 0},
		{"How many yellow squares?", 0},
		{"Sum of numbers in green squares?", 13},
		{"How many green squares?", 2},
	}
	for _, c := range cases {
		a, err := SolveImage(raw, c.q)
		if err != nil {
			t.Errorf("%s: %v", c.q, err)
			continue
		}
		if a.Value != c.want {
			t.Errorf("%s: got %d want %d (%s)", c.q, a.Value, c.want, a.Detail)
		}
	}
}

func TestParseQuestion(t *testing.T) {
	cases := []struct {
		q      string
		op     Op
		colour string
		shape  string
	}{
		{"Sum of numbers in green squares?", OpSum, "green", "square"},
		{"how many red circles", OpCount, "red", "circle"},
		{"SUM OF NUMBERS IN BLUE TRIANGLES?", OpSum, "blue", "triangle"},
		{"How many purple circles?", OpCount, "purple", "circle"},
	}
	for _, c := range cases {
		got, err := ParseQuestion(c.q)
		if err != nil {
			t.Errorf("%s: %v", c.q, err)
			continue
		}
		if got.Op != c.op || got.Colour != c.colour || got.Shape != c.shape {
			t.Errorf("%s: got %+v want %s/%s/%s", c.q, got, c.op, c.colour, c.shape)
		}
	}
	if _, err := ParseQuestion("How many blobs?"); err == nil {
		t.Error("question without a colour or shape should not parse")
	}
}

func TestColourVocabulary(t *testing.T) {
	want := []string{"red", "yellow", "green", "blue", "purple"}
	got := ColourNames()
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestEdgeCases(t *testing.T) {
	if _, err := ParseQuestion(""); err == nil {
		t.Error("empty question should parse-fail")
	}
	if _, err := SolveImage([]byte("not an image"), "How many red circles?"); err == nil {
		t.Error("garbage raster should fail")
	}
	if _, err := SolveImage(nil, "How many red circles?"); err == nil {
		t.Error("nil raster should fail")
	}
	im := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for j := 0; j < 32; j++ {
		for i := 0; i < 32; i++ {
			im.Set(i, j, color.RGBA{0, 128, 255, 255})
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, im)
	a, err := SolveImage(buf.Bytes(), "Sum of numbers in blue circles?")
	if err != nil {
		t.Fatalf("plain raster: %v", err)
	}
	if a.Value != 0 {
		t.Errorf("plain raster answered %d, want 0", a.Value)
	}
}
