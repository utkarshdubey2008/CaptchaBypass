package recaptcha

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"strings"
	"time"

	"captchabypass/internal/browser"
	"captchabypass/internal/vision"
)

// The browser path exists for the one case the HTTPS handshake cannot cover:
// the key, the origin or the session is scored such that Google answers with a
// painted challenge. That challenge is an image grid, so it is solved the only
// way it can be — in a browser, with the tiles classified by the sidecar.

const (
	maxChallengeRounds = 3
	maxDynamicRounds   = 8
	tileThreshold      = 0.42
)

var errUnsupportedPrompt = errors.New("prompt is outside the tile model")

// browserSolve renders the widget at the caller's origin and clears the grid.
func browserSolve(ctx context.Context, opt Options) (Result, error) {
	var out Result
	if !browser.Available() {
		return out, errors.New("no chromium: install it or set CFSOLVE_CHROME")
	}
	if !vision.Available() {
		return out, errors.New("no cfvision: run `make rust` or set CFSOLVE_VISION_BIN")
	}
	origin, err := originOf(opt.Origin)
	if err != nil {
		return out, err
	}
	if origin == "" {
		return out, errors.New("origin is required")
	}

	cfg := browser.Config{
		Headless: os.Getenv("CFSOLVE_HEADLESS") != "0",
		Timeout:  30 * time.Second,
		Proxy:    opt.Proxy,
		Locale:   "en-US",
	}
	startCtx, cancelStart := context.WithTimeout(ctx, 45*time.Second)
	defer cancelStart()
	b, err := browser.Launch(startCtx, cfg)
	if err != nil {
		return out, err
	}
	defer b.Close()

	page, err := browser.NewPage(ctx, b.Client(), b.UserAgent(), "en-US")
	if err != nil {
		return out, err
	}
	page.SetDocument(embedHTML(opt))

	if err := page.Navigate(ctx, origin+"/"); err != nil {
		return out, fmt.Errorf("open widget page: %w", err)
	}

	anchor, err := page.WaitFrameURL(ctx, "/recaptcha/")
	if err != nil {
		return out, fmt.Errorf("widget did not render: %w", err)
	}
	anchorSel := `iframe[src*="/recaptcha/"]`
	anchorFrame := anchor
	// The anchor frame may be matched before it navigates; wait for its body.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if text, err := page.Eval(ctx, anchorFrame, "document.body ? document.body.innerText : ''"); err == nil && text != "" {
			if problem := keyProblem(text); problem != "" {
				return out, errors.New(problem)
			}
			break
		}
		time.Sleep(200 * time.Millisecond)
		anchorFrame = page.FindFrame("/recaptcha/")
	}

	if err := page.ClickSelector(ctx, anchorFrame, "#recaptcha-anchor", anchorSel, page.MainFrame()); err != nil {
		// Fall back to a scripted click; some keys repaint the checkbox.
		_, _ = page.Eval(ctx, anchorFrame, "document.querySelector('#recaptcha-anchor')?.click()")
	}

	out.Origin = origin
	for round := 1; round <= maxChallengeRounds; round++ {
		token, bframe := waitTokenOrChallenge(ctx, page, 25*time.Second)
		if token != "" {
			out.Token = token
			out.Flag = "browser-grid"
			out.Size = "normal"
			return out, nil
		}
		if bframe == "" {
			return out, errors.New("checkbox produced neither a token nor a challenge")
		}

		cleared, err := clearGrid(ctx, page, bframe)
		if err != nil {
			if errors.Is(err, errUnsupportedPrompt) {
				// Outside the 14 classes: reload the widget and hope for a
				// prompt the model knows.
				_ = page.ClickSelector(ctx, page.FindFrame("/recaptcha/"), "#recaptcha-anchor", anchorSel, page.MainFrame())
				continue
			}
			return out, err
		}
		_ = cleared
		if token := harvest(ctx, page, 12*time.Second); token != "" {
			out.Token = token
			out.Flag = "browser-grid"
			out.Size = "normal"
			return out, nil
		}
	}

	return out, errors.New("no token after browser attempts")
}

// embedHTML renders the v2 checkbox widget on the intercepted origin.
func embedHTML(opt Options) string {
	lib := "https://www.google.com/recaptcha/api.js"
	if opt.Enterprise {
		lib = "https://www.google.com/recaptcha/enterprise.js"
	}
	size := ""
	if opt.Invisible {
		size = ` data-size="invisible" data-callback="__cfsolve_cb"`
	}
	return `<!doctype html><html><head><meta charset="utf-8"><title>v</title>
<style>html,body{margin:0;padding:0;background:#fff}#w{padding:24px}</style>
<script>window.__cfsolve_token=null;window.__cfsolve_cb=function(t){window.__cfsolve_token=t};</script>
</head><body><div id="w"><div class="g-recaptcha" data-sitekey="` + opt.SiteKey + `"` + size + `></div></div>
<script src="` + lib + `?hl=en" async defer></script></body></html>`
}

// waitTokenOrChallenge polls until a token lands or the challenge frame opens.
func waitTokenOrChallenge(ctx context.Context, page *browser.Page, timeout time.Duration) (string, string) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if token := currentToken(ctx, page); token != "" {
			return token, ""
		}
		if id := page.FindFrame("/bframe"); id != "" {
			// Give the frame a beat to paint its table.
			time.Sleep(700 * time.Millisecond)
			return "", id
		}
		select {
		case <-ctx.Done():
			return "", ""
		case <-time.After(350 * time.Millisecond):
		}
	}
	return "", ""
}

func currentToken(ctx context.Context, page *browser.Page) string {
	expr := `(() => {
	  const t = document.querySelector('textarea#g-recaptcha-response, textarea[name="g-recaptcha-response"]');
	  if (t && t.value && t.value.length > 40) return t.value;
	  if (window.__cfsolve_token && String(window.__cfsolve_token).length > 40) return String(window.__cfsolve_token);
	  try { const r = window.grecaptcha && window.grecaptcha.getResponse && window.grecaptcha.getResponse(); if (r && r.length > 40) return r; } catch (e) {}
	  return '';
	})()`
	v, err := page.Eval(ctx, page.MainFrame(), expr)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func harvest(ctx context.Context, page *browser.Page, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if token := currentToken(ctx, page); token != "" {
			return token
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(350 * time.Millisecond):
		}
	}
	return ""
}

func keyProblem(text string) string {
	low := strings.ToLower(text)
	for _, marker := range []string{"invalid key type", "invalid domain for site key", "invalid site key", "error for site owner"} {
		if strings.Contains(low, marker) {
			line := strings.SplitN(strings.TrimSpace(text), "\n", 2)[0]
			return "widget rejected the key: " + strings.TrimSpace(line)
		}
	}
	return ""
}

// gridMeta mirrors the challenge frame's own description of itself.
type gridMeta struct {
	Target   string `json:"target"`
	Text     string `json:"text"`
	Rows     int    `json:"rows"`
	Cols     int    `json:"cols"`
	Dynamic  bool   `json:"dynamic"`
	HasTable bool   `json:"has_table"`
	Error    string `json:"error"`
}

const metaJS = `(() => {
  const table = document.querySelector('table');
  const desc = document.querySelector('.rc-imageselect-desc-no-canonical, .rc-imageselect-desc');
  const strong = desc ? desc.querySelector('strong') : null;
  const text = desc ? desc.innerText : '';
  return {
    target: strong ? strong.innerText : (text ? text.split('\n')[0] : ''),
    text: text,
    rows: table ? table.rows.length : 0,
    cols: table && table.rows[0] ? table.rows[0].cells.length : 0,
    dynamic: !!document.querySelector('.rc-imageselect-dynamic-selected') || /click verify once there are none/i.test(text),
    has_table: !!table,
    error: (function () {
      const e = document.querySelector('.rc-imageselect-incorrect-response');
      if (!e) return '';
      const s = getComputedStyle(e);
      if (s.display === 'none' || s.visibility === 'hidden' || !e.offsetHeight) return '';
      return (e.innerText || '').trim();
    })(),
  };
})()`

const tilesJS = `([rows, cols]) => {
  const imgs = [...document.querySelectorAll('table img')].filter(i => /rc-image-tile/.test(i.className || ''));
  const out = [];
  for (let idx = 0; idx < imgs.length; idx++) {
    const im = imgs[idx];
    const W = im.naturalWidth || im.width;
    const H = im.naturalHeight || im.height;
    if (!W || !H) { out.push(''); continue; }
    const cw = Math.floor(W / cols);
    const chh = Math.floor(H / rows);
    const r = Math.floor(idx / cols);
    const c = idx % cols;
    try {
      const cv = document.createElement('canvas');
      cv.width = cw; cv.height = chh;
      cv.getContext('2d').drawImage(im, c * cw, r * chh, cw, chh, 0, 0, cw, chh);
      out.push(cv.toDataURL('image/png').split(',')[1] || '');
    } catch (e) { out.push(''); }
  }
  return out;
}`

const selectedJS = `(() => [...document.querySelectorAll('td[role=button], .rc-imageselect-tile')]
  .map(el => el.className.includes('selected') || el.getAttribute('aria-pressed') === 'true')
  .map(v => !!v))()`

const verifyJS = `(() => { const b = document.querySelector('#recaptcha-verify-button'); if (b) { b.click(); return true; } return false; })()`

func tileRectJS(idx int) string {
	return fmt.Sprintf(`(() => {
	  const els = [...document.querySelectorAll('td[role=button], .rc-imageselect-tile')];
	  const el = els[%d];
	  if (!el) return null;
	  const r = el.getBoundingClientRect();
	  return {x: r.left, y: r.top, width: r.width, height: r.height};
	})()`, idx)
}

// clearGrid classifies and clicks the mounted grid, then presses Verify.
func clearGrid(ctx context.Context, page *browser.Page, bframe string) (bool, error) {
	meta := readMeta(ctx, page, bframe)
	if !meta.HasTable || meta.Target == "" {
		time.Sleep(1500 * time.Millisecond)
		if id := page.FindFrame("/bframe"); id != "" {
			bframe = id
		}
		meta = readMeta(ctx, page, bframe)
	}
	if !meta.HasTable || meta.Target == "" {
		return false, errors.New("no image grid in the challenge frame")
	}
	if meta.Rows < 2 || meta.Cols < 2 {
		return false, fmt.Errorf("unreadable grid geometry %dx%d", meta.Rows, meta.Cols)
	}

	clicked := 0
	if meta.Dynamic {
		deadline := time.Now().Add(maxDynamicRounds * 4 * time.Second)
		for time.Now().Before(deadline) {
			hits, err := classifyGrid(ctx, page, bframe, meta)
			if err != nil {
				if errors.Is(err, errUnsupportedPrompt) {
					return false, err
				}
				return false, err
			}
			var selected []bool
			_ = page.EvalJSON(ctx, bframe, selectedJS, &selected)
			fresh := make([]int, 0, len(hits))
			for _, idx := range hits {
				if idx >= len(selected) || !selected[idx] {
					fresh = append(fresh, idx)
				}
			}
			if len(fresh) == 0 {
				break
			}
			for _, idx := range fresh {
				clickTile(ctx, page, bframe, idx)
				clicked++
				time.Sleep(250 * time.Millisecond)
			}
			time.Sleep(2800 * time.Millisecond)
			if id := page.FindFrame("/bframe"); id == "" {
				break
			}
			next := readMeta(ctx, page, bframe)
			if next.Target != "" && next.Target != meta.Target {
				break
			}
		}
	} else {
		hits, err := classifyGrid(ctx, page, bframe, meta)
		if err != nil {
			return false, err
		}
		if len(hits) == 0 {
			time.Sleep(1200 * time.Millisecond)
			hits, err = classifyGrid(ctx, page, bframe, meta)
			if err != nil {
				return false, err
			}
		}
		for _, idx := range hits {
			clickTile(ctx, page, bframe, idx)
			clicked++
			time.Sleep(120 * time.Millisecond)
		}
	}

	pressVerify(ctx, page, bframe)
	time.Sleep(2200 * time.Millisecond)
	return true, nil
}

func readMeta(ctx context.Context, page *browser.Page, bframe string) gridMeta {
	var meta gridMeta
	if err := page.EvalJSON(ctx, bframe, metaJS, &meta); err != nil {
		return gridMeta{}
	}
	return meta
}

// classifyGrid extracts the cells, asks the sidecar, and returns the indices to
// click. Falls back to a viewport capture when the cells are not <img> nodes.
func classifyGrid(ctx context.Context, page *browser.Page, bframe string, meta gridMeta) ([]int, error) {
	var b64 []string
	if err := page.EvalJSON(ctx, bframe, tilesJS+fmt.Sprintf("(%d,%d)", meta.Rows, meta.Cols), &b64); err != nil {
		b64 = nil
	}
	tiles := make([][]byte, 0, len(b64))
	for _, s := range b64 {
		if s == "" {
			continue
		}
		data, err := decodeB64(s)
		if err != nil {
			continue
		}
		tiles = append(tiles, data)
	}
	if len(tiles) < meta.Rows*meta.Cols {
		shot, err := captureTable(ctx, page, bframe, meta.Rows, meta.Cols)
		if err != nil {
			return nil, err
		}
		tiles = shot
	}

	res, err := vision.ClassifyGrid(ctx, meta.Target, tiles, tileThreshold)
	if err != nil {
		return nil, err
	}
	if !res.Supported {
		return nil, errUnsupportedPrompt
	}
	return res.Click, nil
}

func clickTile(ctx context.Context, page *browser.Page, bframe string, idx int) {
	rect, err := page.RectOfIndex(ctx, bframe, `td[role=button], .rc-imageselect-tile`, idx)
	if err != nil {
		_, _ = page.Eval(ctx, bframe, fmt.Sprintf(`(() => {
		  const els=[...document.querySelectorAll('td[role=button], .rc-imageselect-tile')];
		  if (els[%d]) els[%d].click();
		})()`, idx, idx))
		return
	}
	x, y := rect.X+rect.Width/2, rect.Y+rect.Height/2
	if outer, err := page.RectOf(ctx, page.MainFrame(), `iframe[src*="/bframe"]`); err == nil {
		x += outer.X
		y += outer.Y
	}
	_ = page.ClickAt(ctx, x, y)
}

func decodeB64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.TrimSpace(s))
}

func pressVerify(ctx context.Context, page *browser.Page, bframe string) {
	if rect, err := page.RectOf(ctx, bframe, "#recaptcha-verify-button"); err == nil {
		x, y := rect.X+rect.Width/2, rect.Y+rect.Height/2
		if outer, err := page.RectOf(ctx, page.MainFrame(), `iframe[src*="/bframe"]`); err == nil {
			x += outer.X
			y += outer.Y
		}
		if page.ClickAt(ctx, x, y) == nil {
			return
		}
	}
	_, _ = page.Eval(ctx, bframe, verifyJS)
}

// captureTable screenshots the grid and slices it when the cells are painted as
// backgrounds rather than <img> elements.
func captureTable(ctx context.Context, page *browser.Page, bframe string, rows, cols int) ([][]byte, error) {
	rect, err := page.RectOf(ctx, bframe, "table")
	if err != nil {
		return nil, err
	}
	if outer, err := page.RectOf(ctx, page.MainFrame(), `iframe[src*="/bframe"]`); err == nil {
		rect.X += outer.X
		rect.Y += outer.Y
	}
	raw, err := page.CaptureScreenshot(ctx, rect)
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	tw, th := bounds.Dx()/cols, bounds.Dy()/rows
	out := make([][]byte, 0, rows*cols)
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			cell := image.Rect(bounds.Min.X+c*tw, bounds.Min.Y+r*th,
				bounds.Min.X+(c+1)*tw, bounds.Min.Y+(r+1)*th)
			dst := image.NewRGBA(image.Rect(0, 0, tw, th))
			draw.Draw(dst, dst.Bounds(), img, cell.Min, draw.Src)
			var buf bytes.Buffer
			if err := png.Encode(&buf, dst); err != nil {
				continue
			}
			out = append(out, buf.Bytes())
		}
	}
	return out, nil
}
