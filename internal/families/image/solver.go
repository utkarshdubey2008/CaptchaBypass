// Package image reads classic image captchas with tesseract.
//
// There is no model download and no external service: the raster is decoded,
// preprocessed into several candidates, read at four page-segmentation modes,
// and the best-scoring reading wins. Two extra strategies — glyph segmentation
// and column projection — cover distortion that defeats whole-word OCR.
package image

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/httpx"
	"captchabypass/internal/registry"
	"captchabypass/internal/vision"
)

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "image" }

// Modes lists every type spelling this solver answers.
func (Solver) Modes() []string {
	return []string{"image", "captcha", "ocr", "image_captcha"}
}

// Solve reads one image. The raster comes from image_base64, image_url or a raw
// body; the answer is the decoded text.
func (Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	if !Available() && !vision.Available() {
		return envelope.Failed("image", "no OCR engine available: install tesseract or build cfvision").Done(start)
	}
	raw, err := load(ctx, req)
	if err != nil {
		return envelope.Failed("image", err.Error()).Done(start)
	}
	src, err := decode(raw)
	if err != nil {
		return envelope.Failed("image", err.Error()).Done(start)
	}
	base := toGray(src)
	if base.w < 8 || base.h < 8 {
		return envelope.Failed("image", "image is smaller than 8x8").Done(start)
	}

	whitelist := req.Get("whitelist")
	if whitelist == "" {
		whitelist = DefaultWhitelist
	}
	length := 0
	if v := req.Get("length"); v != "" {
		fmt.Sscanf(v, "%d", &length)
	}
	timeout := time.Duration(maxInt(req.Timeout, 30)) * time.Second
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var candidates []map[string]any
	best := ocrLine{}
	have := false

	// The CTC engine first: it is trained on this class of raster, so when it
	// is confident and the reading fits the alphabet it beats every tesseract
	// variant. Anything weaker is kept as a candidate and compared.
	var neural *vision.OCResult
	if vision.Available() && strings.ToLower(req.Get("engine")) != "tesseract" {
		if res, err := vision.AskOCR(cctx, raw); err == nil && res.Text != "" {
			neural = &res
			candidates = append(candidates, map[string]any{
				"text": res.Text, "conf": round1(res.Confidence * 100),
				"variant": "ddddocr", "strategy": "ctc",
			})
			if fitsAlphabet(res.Text, whitelist, length) && res.Confidence >= 0.5 {
				e := envelope.Solved("image", res.Text)
				e.Method = "ddddocr-ctc"
				e.Put("text", res.Text).
					Put("confidence", round1(res.Confidence*100)).
					Put("strategy", "ctc").
					Put("engine", "ddddocr").
					Put("width", base.w).
					Put("height", base.h)
				return e.Done(start)
			}
		}
	}

	if !Available() {
		if neural != nil {
			e := envelope.Solved("image", neural.Text)
			e.Method = "ddddocr-ctc"
			e.Put("text", neural.Text).
				Put("confidence", round1(neural.Confidence*100)).
				Put("engine", "ddddocr")
			return e.Done(start)
		}
		return envelope.Failed("image", "tesseract is not installed on this host").Done(start)
	}

	for _, c := range scoreOne(cctx, base, whitelist, length, 20*time.Second) {
		candidates = append(candidates, map[string]any{
			"text": c.Text, "conf": round1(c.Conf), "variant": c.Label, "psm": c.PSM, "strategy": "variants",
		})
		if !have {
			best, have = c, true
		}
	}

	if !have || best.Conf < 0 {
		if c, ok := segmented(cctx, base, whitelist); ok {
			candidates = append(candidates, map[string]any{
				"text": c.Text, "conf": round1(c.Conf), "strategy": "segmented",
			})
			if !have || c.Conf > best.Conf || len(c.Text) > 0 {
				best, have = c, true
			}
		}
	}
	if (!have || best.Text == "") && neural != nil && neural.Text != "" {
		e := envelope.Solved("image", neural.Text)
		e.Method = "ddddocr-ctc"
		e.Put("text", neural.Text).
			Put("confidence", round1(neural.Confidence*100)).
			Put("engine", "ddddocr")
		return e.Done(start)
	}
	if !have || best.Text == "" {
		e := envelope.Failed("image", "no text could be read")
		e.Put("candidates", candidates)
		return e.Done(start)
	}

	e := envelope.Solved("image", best.Text)
	e.Method = "tesseract-" + best.Label
	if e.Method == "tesseract-" {
		e.Method = "tesseract-segmented"
	}
	e.Put("text", best.Text).
		Put("confidence", round1(best.Conf)).
		Put("strategy", best.Label).
		Put("candidates", firstN(candidates, 5)).
		Put("width", base.w).
		Put("height", base.h)
	return e.Done(start)
}

// load accepts the three ways a caller supplies a raster.
func load(ctx context.Context, req registry.Request) ([]byte, error) {
	if b64 := firstNonEmpty(req.Get("image_base64"), req.Get("image"), req.Get("body_base64")); b64 != "" {
		if i := strings.Index(b64, ","); strings.HasPrefix(b64, "data:") && i > 0 {
			b64 = b64[i+1:]
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			if raw, err2 := base64.RawStdEncoding.DecodeString(strings.TrimSpace(b64)); err2 == nil {
				return raw, nil
			}
			return nil, fmt.Errorf("image_base64: %w", err)
		}
		return raw, nil
	}
	if u := firstNonEmpty(req.Get("image_url"), req.Get("url")); u != "" {
		client := &http.Client{Timeout: 30 * time.Second}
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("image_url: %w", err)
		}
		resp, err := client.Do(r)
		if err != nil {
			return nil, fmt.Errorf("image_url: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("image_url returned %d", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, fmt.Errorf("image_url: %w", err)
		}
		return body, nil
	}
	_ = httpx.DefaultUA
	return nil, errors.New("pass image_base64, image_url, or a raw image body")
}

func segmented(ctx context.Context, base *gray, whitelist string) (ocrLine, bool) {
	crops := segmentGlyphs(base, 40)
	if len(crops) == 0 {
		return ocrLine{}, false
	}
	var chars []string
	var confs []float64
	for _, crop := range crops {
		bestText, bestConf := "", -100.0
		for _, psm := range []int{10, 8} {
			text, conf := ocr(ctx, crop, whitelist, psm, 15*time.Second)
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			if len(text) > 1 {
				conf -= 20 * float64(len(text)-1)
			}
			if conf > bestConf {
				bestConf, bestText = conf, text[:1]
			}
		}
		if bestText != "" {
			chars = append(chars, bestText)
			confs = append(confs, bestConf)
		}
	}
	if len(chars) == 0 {
		return ocrLine{}, false
	}
	var sum float64
	for _, c := range confs {
		sum += c
	}
	return ocrLine{Text: strings.Join(chars, ""), Conf: sum / float64(len(confs)), Label: "segmented"}, true
}

func firstN(in []map[string]any, n int) []map[string]any {
	if len(in) <= n {
		return in
	}
	return in[:n]
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func round1(v float64) float64 {
	return float64(int(v*10)) / 10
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

// fitsAlphabet reports whether a reading is plausible for the caller's
// constraints: within the whitelist and, when one was requested, exactly the
// expected length.
func fitsAlphabet(text, whitelist string, length int) bool {
	if text == "" {
		return false
	}
	if length > 0 && len([]rune(text)) != length {
		return false
	}
	if whitelist == "" {
		return true
	}
	allowed := map[rune]bool{}
	for _, r := range whitelist {
		allowed[r] = true
	}
	for _, r := range text {
		if !allowed[r] {
			return false
		}
	}
	return true
}
