package shapes

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// Op is what the question asks for.
type Op string

const (
	OpSum   Op = "sum"
	OpCount Op = "count"
)

// Question is a parsed prompt.
type Question struct {
	Op     Op
	Colour string
	Shape  string
	Raw    string
}

// ParseQuestion is the reference parse_q: sum if the text mentions "sum",
// otherwise count; the first colour name that appears; the first shape name.
func ParseQuestion(q string) (Question, error) {
	out := Question{Raw: q}
	s := strings.ToLower(strings.TrimSpace(q))
	s = strings.TrimSpace(strings.TrimRight(s, "?"))
	s = strings.TrimSpace(s)
	if strings.Contains(s, "sum") {
		out.Op = OpSum
	} else {
		out.Op = OpCount
	}
	for _, c := range ColourNames() {
		if strings.Contains(s, c) {
			out.Colour = c
			break
		}
	}
	switch {
	case strings.Contains(s, "triangle"):
		out.Shape = "triangle"
	case strings.Contains(s, "circle"):
		out.Shape = "circle"
	case strings.Contains(s, "square"):
		out.Shape = "square"
	}
	if out.Colour == "" || out.Shape == "" {
		return out, fmt.Errorf("question names no known colour or shape: %q", q)
	}
	return out, nil
}

// Answer is one reading of a challenge.
type Answer struct {
	Value  int
	Detail string
	Hits   []Hit
}

// Hit is the exportable view of a detected shape.
type Hit struct {
	Digit  float64 `json:"digit"`
	X      int     `json:"x"`
	Y      int     `json:"y"`
	Width  int     `json:"w"`
	Height int     `json:"h"`
}

// SolveImage answers a question about an encoded image. The model is loaded
// once and cached; a nil model falls back to the shipped asset.
func SolveImage(raster []byte, question string) (*Answer, error) {
	q, err := ParseQuestion(question)
	if err != nil {
		return nil, err
	}
	img, err := DecodeRGB(bytes.NewReader(raster))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return Solve(img, q)
}

// Solve runs the pipeline on a decoded image.
func Solve(img *RGB, q Question) (*Answer, error) {
	model, err := DefaultSVM()
	if err != nil {
		return nil, err
	}
	if img == nil || img.W == 0 {
		return nil, errors.New("empty image")
	}
	hsv := img.ToHSV()
	hits := findShapes(img, hsv, q.Colour, q.Shape, model)

	out := &Answer{Hits: make([]Hit, 0, len(hits))}
	for _, h := range hits {
		x, y, w, hh := h.BoundingRect()
		out.Hits = append(out.Hits, Hit{Digit: h.Digit, X: x, Y: y, Width: w, Height: hh})
	}

	if q.Op == OpCount {
		out.Value = len(hits)
		out.Detail = fmt.Sprintf("%d %s %s(s)", len(hits), q.Colour, q.Shape)
		return out, nil
	}

	digits := make([]int, 0, len(hits))
	for _, h := range hits {
		if h.Digit > 0 {
			digits = append(digits, int(h.Digit))
		}
	}
	sum := 0
	for _, d := range digits {
		sum += d
	}
	out.Value = sum
	out.Detail = fmt.Sprintf("%s %ss digits=%v sum=%d", q.Colour, q.Shape, digits, sum)
	return out, nil
}
