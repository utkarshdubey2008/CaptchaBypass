// Package owncaptcha answers the coloured-shapes family: a raster holding
// triangles, circles and squares drawn in one of five colours, each carrying a
// single digit, plus a question such as "Sum of numbers in green squares?".
//
// Detection, digit extraction and recognition all run in process through
// internal/families/shapes; there is no external service, no model download and
// no cgo.
package owncaptcha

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
	"captchabypass/internal/families/shapes"
	"captchabypass/internal/registry"
)

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "shapes" }

// Modes lists every type spelling this solver answers.
func (Solver) Modes() []string {
	return []string{"shapes", "owncaptcha", "coloured_shapes", "shape_math"}
}

// Solve reads one challenge. The raster comes from image_base64, image_url or a
// raw body; the question comes from question or q.
func (Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	question := firstNonEmpty(req.Get("question"), req.Get("q"), req.Get("prompt"))
	if strings.TrimSpace(question) == "" {
		return envelope.Failed("shapes", "pass question, for example \"Sum of numbers in green squares?\"").Done(start)
	}
	parsed, err := shapes.ParseQuestion(question)
	if err != nil {
		return envelope.Failed("shapes", err.Error()).Done(start)
	}
	raw, err := load(ctx, req)
	if err != nil {
		return envelope.Failed("shapes", err.Error()).Done(start)
	}
	ans, err := shapes.SolveImage(raw, question)
	if err != nil {
		return envelope.Failed("shapes", err.Error()).Done(start)
	}

	e := envelope.Solved("shapes", fmt.Sprint(ans.Value))
	e.Method = "in-process-shapes"
	e.Put("answer", ans.Value).
		Put("question", question).
		Put("operation", string(parsed.Op)).
		Put("colour", parsed.Colour).
		Put("shape", parsed.Shape).
		Put("reads", ans.Hits).
		Put("detail", ans.Detail)
	if c := candidates(ans, parsed); len(c) > 0 {
		e.Put("candidates", c)
	}
	return e.Done(start)
}

// candidates is the reference retry ladder: verification endpoints that allow
// re-submission accept a neighbour of the first answer, so they are listed
// nearest first. Sums stay inside 1..45, counts inside 0..10.
func candidates(ans *shapes.Answer, q shapes.Question) []int {
	var out []int
	seen := map[int]bool{ans.Value: true}
	push := func(v, lo, hi int) {
		if v < lo || v > hi || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	if q.Op == shapes.OpSum {
		for delta := 1; delta <= 8; delta++ {
			push(ans.Value+delta, 1, 45)
			push(ans.Value-delta, 1, 45)
		}
		return out
	}
	for _, delta := range []int{1, -1, 2, -2} {
		push(ans.Value+delta, 0, 10)
	}
	return out
}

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
	return nil, errors.New("pass image_base64, image_url, or a raw image body")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
