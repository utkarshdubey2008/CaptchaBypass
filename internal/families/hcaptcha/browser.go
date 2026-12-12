package hcaptcha

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"time"

	"captchabypass/internal/browser"
	"captchabypass/internal/vision"
)

// The canvas path. hCaptcha draws its question on a canvas or paints nine divs
// with background images; either way the answer is a set of cells, and the
// cells come from the CLIP sidecar. Input is dispatched as real mouse events at
// the picture's own coordinates, because hCaptcha ignores element-level clicks.
const (
	hcaptchaGrid  = 3
	maxPages      = 4
	clipFloorMode = "cells"
)

func embedHTML(sitekey string, invisible bool) string {
	extra := ""
	if invisible {
		extra = ` data-size="invisible"`
	}
	return `<!doctype html><html><head><meta charset="utf-8"><title>v</title>
<style>html,body{margin:0;padding:0;background:#fff}#w{padding:24px}</style>
</head><body><div id="w"><div class="h-captcha" data-sitekey="` + sitekey + `"` + extra + `></div></div>
<script src="https://js.hcaptcha.com/1/api.js" async defer></script></body></html>`
}

// browserSolve opens the widget at the caller's origin and clears the canvas.
func browserSolve(ctx context.Context, sitekey, host, proxy string, timeout time.Duration) (string, error) {
	if !browser.Available() {
		return "", errors.New("no chromium: install it or set CFSOLVE_CHROME")
	}
	if !vision.Available() {
		return "", errors.New("no cfvision: run `make rust` or set CFSOLVE_VISION_BIN")
	}
	origin := host
	if !strings.Contains(origin, "://") {
		origin = "https://" + origin
	}
	origin = strings.TrimSuffix(origin, "/")
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	b, err := browser.Launch(ctx, browser.Config{
		Headless: os.Getenv("CFSOLVE_HEADLESS") != "0",
		Timeout:  30 * time.Second,
		Proxy:    proxy,
		Locale:   "en-US",
	})
	if err != nil {
		return "", err
	}
	defer b.Close()

	page, err := browser.NewPage(ctx, b.Client(), b.UserAgent(), "en-US")
	if err != nil {
		return "", err
	}
	page.SetDocument(embedHTML(sitekey, false))
	if err := page.Navigate(ctx, origin+"/"); err != nil {
		return "", fmt.Errorf("open widget page: %w", err)
	}

	checkbox, err := page.WaitTarget(ctx, "frame=checkbox")
	if err != nil {
		return "", fmt.Errorf("hCaptcha widget did not render: %w", err)
	}
	checkboxSel := `iframe[src*="frame=checkbox"]`
	clickIn(ctx, page, checkbox, "#checkbox", checkboxSel)
	time.Sleep(1200 * time.Millisecond)

	if token := harvest(ctx, page, 8*time.Second); token != "" {
		return token, nil
	}

	for pageNo := 1; pageNo <= maxPages; pageNo++ {
		challenge := waitChallenge(ctx, page, 20*time.Second)
		if challenge == "" {
			if token := harvest(ctx, page, 6*time.Second); token != "" {
				return token, nil
			}
			return "", errors.New("hCaptcha issued no challenge and no token")
		}
		waitLiveChallenge(ctx, page, challenge, 9*time.Second)
		if err := solveChallenge(ctx, page, challenge); err != nil {
			return "", err
		}
		if token := harvest(ctx, page, 10*time.Second); token != "" {
			return token, nil
		}
	}
	return "", errors.New("no token after canvas attempts")
}

func harvest(ctx context.Context, page *browser.Page, timeout time.Duration) string {
	expr := `(() => {
	  const t = document.querySelector('textarea[name="h-captcha-response"], textarea#h-captcha-response');
	  if (t && t.value && t.value.length > 30) return t.value;
	  try { if (window.hcaptcha && hcaptcha.getResponse) { const r = hcaptcha.getResponse(); if (r && r.length > 30) return r; } } catch (e) {}
	  return '';
	})()`
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if v, err := page.Eval(ctx, page.MainFrame(), expr); err == nil {
			if v = strings.TrimSpace(v); len(v) > 30 {
				return v
			}
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(350 * time.Millisecond):
		}
	}
	return ""
}

func waitChallenge(ctx context.Context, page *browser.Page, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if id := page.FindTarget("frame=challenge"); id != "" {
			return id
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(300 * time.Millisecond):
		}
	}
	return ""
}

func waitLiveChallenge(ctx context.Context, page *browser.Page, frame string, timeout time.Duration) {
	expr := `(() => !!(document.querySelector('#prompt-question')
	  && (document.querySelector('canvas') || document.querySelectorAll('.task-grid .task').length > 0)))()`
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if v, err := page.EvalSession(ctx, frame, expr); err == nil && strings.Contains(v, "true") {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(350 * time.Millisecond):
		}
	}
}

type challengeMeta struct {
	Task      string `json:"task"`
	HasGrid   bool   `json:"hasGrid"`
	HasCanvas bool   `json:"hasCanvas"`
	Tiles     int    `json:"tiles"`
}

const challengeMetaJS = `(() => {
  const prompt = document.querySelector('#prompt-question') || document.querySelector('.challenge-prompt');
  const task = prompt ? (prompt.innerText || '').trim() : '';
  const canvas = document.querySelector('canvas');
  return {
    task: task,
    hasGrid: !!document.querySelector('.task-grid') && document.querySelectorAll('.task-grid .task').length > 0,
    hasCanvas: !!canvas,
    tiles: document.querySelectorAll('.task-grid .task').length,
  };
})()`

func solveChallenge(ctx context.Context, page *browser.Page, frame string) error {
	var meta challengeMeta
	if err := page.EvalJSONSession(ctx, frame, challengeMetaJS, &meta); err != nil {
		return fmt.Errorf("read challenge: %w", err)
	}
	if meta.Task == "" {
		time.Sleep(900 * time.Millisecond)
		if err := page.EvalJSONSession(ctx, frame, challengeMetaJS, &meta); err != nil {
			return fmt.Errorf("read challenge: %w", err)
		}
	}
	if !meta.HasGrid && !meta.HasCanvas {
		return errors.New("no canvas or tile grid in the challenge")
	}

	if meta.HasGrid {
		return solveGrid(ctx, page, frame, meta)
	}
	return solveCanvas(ctx, page, frame, meta)
}

func solveGrid(ctx context.Context, page *browser.Page, frame string, meta challengeMeta) error {
	rect, err := page.RectOfSession(ctx, frame, ".task-grid")
	if err != nil {
		return err
	}
	if outer, err := page.RectOf(ctx, page.MainFrame(), `iframe[src*="frame=challenge"]`); err == nil {
		rect.X += outer.X
		rect.Y += outer.Y
	}
	png, err := page.CaptureScreenshot(ctx, rect)
	if err != nil {
		return err
	}
	answer, err := vision.AskCanvas(ctx, png, meta.Task, hcaptchaGrid, clipFloorMode)
	if err != nil {
		return err
	}
	outer, _ := page.RectOf(ctx, page.MainFrame(), `iframe[src*="frame=challenge"]`)
	for _, idx := range answer.Cells {
		if idx < 0 || idx >= meta.Tiles {
			continue
		}
		tile, err := page.RectOfSessionIndex(ctx, frame, ".task-grid .task", idx)
		if err != nil {
			continue
		}
		_ = page.ClickAt(ctx, outer.X+tile.X+tile.Width/2, outer.Y+tile.Y+tile.Height/2)
		time.Sleep(280 * time.Millisecond)
	}
	clickSubmit(ctx, page, frame)
	time.Sleep(2200 * time.Millisecond)
	return nil
}

func solveCanvas(ctx context.Context, page *browser.Page, frame string, meta challengeMeta) error {
	canvas, err := page.RectOfSession(ctx, frame, "canvas")
	if err != nil {
		return err
	}
	outer, err := page.RectOf(ctx, page.MainFrame(), `iframe[src*="frame=challenge"]`)
	if err != nil {
		outer = browser.Rect{}
	}
	abs := canvas
	abs.X += outer.X
	abs.Y += outer.Y
	png, err := page.CaptureScreenshot(ctx, abs)
	if err != nil {
		return err
	}
	mode := "cells"
	if isDragTask(meta.Task) {
		mode = "drag"
	}
	answer, err := vision.AskCanvas(ctx, png, meta.Task, hcaptchaGrid, mode)
	if err != nil {
		return err
	}
	if mode == "drag" {
		if answer.Source == nil || answer.Target == nil {
			return errors.New("drag challenge without endpoints")
		}
		sx, sy := cellPoint(abs, *answer.Source)
		tx, ty := cellPoint(abs, *answer.Target)
		if err := page.Drag(ctx, sx, sy, tx, ty); err != nil {
			return err
		}
		time.Sleep(600 * time.Millisecond)
	} else {
		for _, idx := range answer.Cells {
			x, y := cellPoint(abs, idx)
			_ = page.ClickAt(ctx, x+jitter(), y+jitter())
			time.Sleep(280 * time.Millisecond)
		}
	}
	clickSubmit(ctx, page, frame)
	time.Sleep(2200 * time.Millisecond)
	return nil
}

func cellPoint(canvas browser.Rect, idx int) (float64, float64) {
	row, col := idx/hcaptchaGrid, idx%hcaptchaGrid
	cw, ch := canvas.Width/hcaptchaGrid, canvas.Height/hcaptchaGrid
	return canvas.X + cw*(float64(col)+0.5), canvas.Y + ch*(float64(row)+0.5)
}

func jitter() float64 { return (rand.Float64() - 0.5) * 4 }

func isDragTask(task string) bool {
	t := strings.ToLower(task)
	if strings.HasPrefix(t, "drag") {
		return true
	}
	for _, marker := range []string{"help the creature", "help the monkey", "help the robot", "help the character"} {
		if strings.Contains(t, marker) {
			return true
		}
	}
	return false
}

func clickSubmit(ctx context.Context, page *browser.Page, frame string) {
	for _, sel := range []string{".button-submit", "button[type=submit]", "#submit"} {
		if _, err := page.RectOfSession(ctx, frame, sel); err == nil {
			clickIn(ctx, page, frame, sel, `iframe[src*="frame=challenge"]`)
			return
		}
	}
	_, _ = page.EvalSession(ctx, frame, `(() => { const b=document.querySelector('.button-submit') || document.querySelector('button[type=submit]'); if (b) { b.click(); return true; } return false; })()`)
}

// clickIn clicks an element inside a child target, offset by the position of
// its iframe in the page.
func clickIn(ctx context.Context, page *browser.Page, session, selector, iframeSelector string) {
	inner, err := page.RectOfSession(ctx, session, selector)
	if err != nil {
		_, _ = page.EvalSession(ctx, session, `(() => { const el = document.querySelector(`+
			`"`+selector+`"); if (el) { el.click(); return true; } return false; })()`)
		return
	}
	outer, err := page.RectOf(ctx, page.MainFrame(), iframeSelector)
	if err != nil {
		outer = browser.Rect{}
	}
	_ = page.ClickAt(ctx, outer.X+inner.X+inner.Width/2, outer.Y+inner.Y+inner.Height/2)
}
