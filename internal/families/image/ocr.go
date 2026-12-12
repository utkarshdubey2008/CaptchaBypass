package image

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultWhitelist is the alphabet a classic alphanumeric captcha draws from.
const DefaultWhitelist = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

var (
	binOnce sync.Once
	binPath string
	binErr  error
)

// tesseract resolves the OCR binary once.
func tesseract() (string, error) {
	binOnce.Do(func() {
		if p := strings.TrimSpace(os.Getenv("TESSERACT_BIN")); p != "" {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				binPath = p
				return
			}
		}
		binPath, binErr = exec.LookPath("tesseract")
		if binErr != nil {
			binErr = fmt.Errorf("tesseract not installed: %w", binErr)
		}
	})
	return binPath, binErr
}

// Available reports whether the OCR engine can run on this host.
func Available() bool {
	_, err := tesseract()
	return err == nil
}

// ocrLine is one scored reading.
type ocrLine struct {
	Text  string  `json:"text"`
	Conf  float64 `json:"conf"`
	Word  string  `json:"-"`
	PSM   int     `json:"psm"`
	Label string  `json:"variant"`
}

// ocr runs tesseract on one raster and averages the word confidences. The TSV
// output is parsed rather than the plain text because the confidence column is
// the only way to compare two candidates.
func ocr(ctx context.Context, g *gray, whitelist string, psm int, timeout time.Duration) (string, float64) {
	bin, err := tesseract()
	if err != nil {
		return "", 0
	}
	raw, err := encode(g)
	if err != nil {
		return "", 0
	}
	dir, err := os.MkdirTemp("", "img-ocr-")
	if err != nil {
		return "", 0
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "in.png")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", 0
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, path, "stdout",
		"--psm", strconv.Itoa(psm),
		"-l", "eng",
		"-c", "tessedit_char_whitelist="+whitelist,
		"tsv")
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		return "", 0
	}

	var words []string
	var confs []float64
	for i, line := range strings.Split(out.String(), "\n") {
		if i == 0 {
			continue // header
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 12 {
			continue
		}
		text := strings.TrimSpace(parts[11])
		if text == "" {
			continue
		}
		if conf, err := strconv.ParseFloat(strings.TrimSpace(parts[10]), 64); err == nil {
			confs = append(confs, conf)
		}
		words = append(words, text)
	}
	joined := strings.Join(words, "")
	joined = strings.Join(strings.Fields(joined), "")
	if len(confs) == 0 {
		return joined, 0
	}
	var sum float64
	for _, c := range confs {
		sum += c
	}
	return joined, sum / float64(len(confs))
}

// scoreOne runs the whole-word sweep: every preprocessing variant against every
// page-segmentation mode the reference pipeline used.
func scoreOne(ctx context.Context, base *gray, whitelist string, length int, timeout time.Duration) []ocrLine {
	var out []ocrLine
	for _, v := range variants(base) {
		for _, psm := range []int{7, 8, 6, 13} {
			text, conf := ocr(ctx, v.Img, whitelist, psm, timeout)
			if text == "" {
				continue
			}
			if length > 0 && len(text) != length {
				conf -= 25
			}
			out = append(out, ocrLine{Text: text, Conf: conf, PSM: psm, Label: v.Name})
		}
	}
	// When the caller states a length, a reading of that length outranks a
	// longer one even at lower confidence: tesseract merging two glyphs is a
	// common failure, and the caller's own count is better information than
	// character count.
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if length > 0 {
			aOK, bOK := len(a.Text) == length, len(b.Text) == length
			if aOK != bOK {
				return aOK
			}
		}
		if len(a.Text) != len(b.Text) {
			return len(a.Text) > len(b.Text)
		}
		return a.Conf > b.Conf
	})
	return out
}

// segmentGlyphs splits the raster into glyph boxes by connected components.
func segmentGlyphs(base *gray, minPixels int) []*gray {
	bin := threshold(autocontrast(base), otsuThreshold(autocontrast(base)), true)
	w, h := bin.w, bin.h
	seen := make([]bool, w*h)
	type box struct{ x0, y0, x1, y1, n int }
	var comps []box
	stack := make([]int, 0, 256)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := y*w + x
			if bin.pix[idx] == 0 || seen[idx] {
				continue
			}
			seen[idx] = true
			stack = append(stack[:0], idx)
			x0, y0, x1, y1, n := x, y, x, y, 0
			for len(stack) > 0 {
				cur := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				cx, cy := cur%w, cur/w
				n++
				if cx < x0 {
					x0 = cx
				}
				if cy < y0 {
					y0 = cy
				}
				if cx > x1 {
					x1 = cx
				}
				if cy > y1 {
					y1 = cy
				}
				for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					nx, ny := cx+d[0], cy+d[1]
					if nx < 0 || ny < 0 || nx >= w || ny >= h {
						continue
					}
					ni := ny*w + nx
					if bin.pix[ni] != 0 && !seen[ni] {
						seen[ni] = true
						stack = append(stack, ni)
					}
				}
			}
			if n >= minPixels {
				comps = append(comps, box{x0, y0, x1, y1, n})
			}
		}
	}
	if len(comps) == 0 {
		return nil
	}
	heights := make([]int, len(comps))
	for i, c := range comps {
		heights[i] = c.y1 - c.y0 + 1
	}
	sort.Ints(heights)
	med := heights[len(heights)/2]
	keep := comps[:0]
	for _, c := range comps {
		if c.y1-c.y0+1 >= int(float64(med)*0.45) {
			keep = append(keep, c)
		}
	}
	sort.Slice(keep, func(i, j int) bool { return keep[i].x0 < keep[j].x0 })

	const pad = 6
	out := make([]*gray, 0, len(keep))
	for _, c := range keep {
		x0 := maxInt(0, c.x0-pad)
		y0 := maxInt(0, c.y0-pad)
		x1 := minInt(w, c.x1+pad)
		y1 := minInt(h, c.y1+pad)
		crop := newGray(x1-x0, y1-y0)
		for yy := y0; yy < y1; yy++ {
			for xx := x0; xx < x1; xx++ {
				crop.set(xx-x0, yy-y0, 255-bin.at(xx, yy))
			}
		}
		out = append(out, padSquare(resizeBilinear(crop, 64, 64), 16))
	}
	return out
}

// padSquare adds a white border, which tesseract reads better than a crop that
// touches the edge.
func padSquare(src *gray, border int) *gray {
	dst := newGray(src.w+2*border, src.h+2*border)
	for i := range dst.pix {
		dst.pix[i] = 255
	}
	for y := 0; y < src.h; y++ {
		for x := 0; x < src.w; x++ {
			dst.set(x+border, y+border, src.at(x, y))
		}
	}
	return dst
}
