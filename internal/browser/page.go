package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Page is a page target with frame and execution-context bookkeeping.
type Page struct {
	c    *Client
	mu   sync.Mutex
	url  map[string]string // frameId -> url
	ctxs map[string]int64  // frameId -> default execution context
	html string
	main string

	// Child targets. Chrome paints a cross-origin widget in its own process,
	// so an iframe is addressed by the session it was attached under.
	targets map[string]string // sessionId -> url
	tids    map[string]string // targetId -> sessionId
	urls    map[string]string // url -> sessionId

	closed bool
}

type frameTree struct {
	Frame struct {
		ID       string `json:"id"`
		ParentID string `json:"parentId"`
		URL      string `json:"url"`
	} `json:"frame"`
	ChildFrames []frameTree `json:"childFrames"`
}

type evalResult struct {
	Result struct {
		Type        string          `json:"type"`
		Value       json.RawMessage `json:"value"`
		Description string          `json:"description"`
	} `json:"result"`
	Exception *struct {
		Text      string `json:"text"`
		Exception struct {
			Description string `json:"description"`
		} `json:"exception"`
	} `json:"exceptionDetails"`
}

// NewPage enables the domains the solvers use and returns a ready page.
func NewPage(ctx context.Context, c *Client, userAgent, locale string) (*Page, error) {
	p := &Page{
		c: c, url: map[string]string{}, ctxs: map[string]int64{},
		targets: map[string]string{}, urls: map[string]string{},
		tids: map[string]string{},
	}

	c.On("Page.frameNavigated", func(_ string, raw json.RawMessage) {
		var ev struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		p.mu.Lock()
		p.url[ev.Frame.ID] = ev.Frame.URL
		p.mu.Unlock()
	})
	c.On("Runtime.executionContextCreated", func(_ string, raw json.RawMessage) {
		var ev struct {
			Context struct {
				ID      int64  `json:"id"`
				Origin  string `json:"origin"`
				AuxData struct {
					FrameID   string `json:"frameId"`
					IsDefault bool   `json:"isDefault"`
				} `json:"auxData"`
			} `json:"context"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		if ev.Context.AuxData.IsDefault && ev.Context.AuxData.FrameID != "" {
			p.mu.Lock()
			p.ctxs[ev.Context.AuxData.FrameID] = ev.Context.ID
			p.mu.Unlock()
		}
	})
	c.On("Target.attachedToTarget", func(_ string, raw json.RawMessage) {
		var ev struct {
			SessionID  string `json:"sessionId"`
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				URL      string `json:"url"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.SessionID == "" {
			return
		}
		// The URL is usually empty here: an iframe is attached before its
		// first commit. Target.targetInfoChanged fills it in.
		p.mu.Lock()
		p.targets[ev.SessionID] = ev.TargetInfo.URL
		if ev.TargetInfo.TargetID != "" {
			p.tids[ev.TargetInfo.TargetID] = ev.SessionID
		}
		if ev.TargetInfo.URL != "" {
			p.urls[ev.TargetInfo.URL] = ev.SessionID
		}
		p.mu.Unlock()
	})
	c.On("Target.targetInfoChanged", func(_ string, raw json.RawMessage) {
		var ev struct {
			TargetInfo struct {
				TargetID string `json:"targetId"`
				URL      string `json:"url"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.TargetInfo.URL == "" {
			return
		}
		p.mu.Lock()
		if sess, ok := p.tids[ev.TargetInfo.TargetID]; ok {
			delete(p.urls, p.targets[sess])
			p.targets[sess] = ev.TargetInfo.URL
			p.urls[ev.TargetInfo.URL] = sess
		}
		p.mu.Unlock()
	})
	c.On("Target.detachedFromTarget", func(_ string, raw json.RawMessage) {
		var ev struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.SessionID == "" {
			return
		}
		p.mu.Lock()
		delete(p.urls, p.targets[ev.SessionID])
		delete(p.targets, ev.SessionID)
		p.mu.Unlock()
	})
	c.On("Runtime.executionContextsCleared", func(string, json.RawMessage) {
		p.mu.Lock()
		p.ctxs = map[string]int64{}
		p.mu.Unlock()
	})

	for _, method := range []string{"Page.enable", "Runtime.enable", "Network.enable"} {
		if _, err := c.Do(ctx, method, nil); err != nil {
			return nil, err
		}
	}

	var tree struct {
		FrameTree frameTree `json:"frameTree"`
	}
	if err := c.DoJSON(ctx, "Page.getFrameTree", nil, &tree); err != nil {
		return nil, err
	}
	p.main = tree.FrameTree.Frame.ID
	if p.main == "" {
		return nil, errors.New("page has no main frame")
	}
	p.url[p.main] = tree.FrameTree.Frame.URL

	if userAgent != "" {
		_ = p.setUA(ctx, userAgent, locale)
	}
	_ = p.hideWebdriver(ctx)
	_ = EmulationViewport(ctx, c, 1280, 900)

	// Auto-attach so cross-origin widget iframes come up as sessions.
	_ = c.DoJSON(ctx, "Target.setAutoAttach", map[string]any{
		"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true,
	}, nil)

	p.mu.Lock()
	p.html = ""
	p.mu.Unlock()
	c.On("Fetch.requestPaused", p.onPaused)
	return p, nil
}

// MainFrame is the top-level frame id.
func (p *Page) MainFrame() string { return p.main }

// SetDocument replaces the next top-level document with html. Navigate to any
// https origin afterwards and the browser renders this page at that origin.
func (p *Page) SetDocument(html string) {
	p.mu.Lock()
	p.html = html
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = p.c.Do(ctx, "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "requestStage": "Request"},
		},
	})
}

// ClearDocument stops document interception.
func (p *Page) ClearDocument() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = p.c.Do(ctx, "Fetch.disable", nil)
}

func (p *Page) onPaused(_ string, raw json.RawMessage) {
	var ev struct {
		RequestID    string `json:"requestId"`
		FrameID      string `json:"frameId"`
		ResourceType string `json:"resourceType"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		p.mu.Lock()
		html := p.html
		main := p.main
		p.mu.Unlock()

		if html != "" && ev.ResourceType == "Document" && ev.FrameID == main {
			body := base64.StdEncoding.EncodeToString([]byte(html))
			_, _ = p.c.Do(ctx, "Fetch.fulfillRequest", map[string]any{
				"requestId":      ev.RequestID,
				"responseCode":   200,
				"responsePhrase": "OK",
				"responseHeaders": []map[string]string{
					{"name": "Content-Type", "value": "text/html; charset=utf-8"},
					{"name": "Cache-Control", "value": "no-store, no-cache, must-revalidate"},
					{"name": "Referrer-Policy", "value": "no-referrer-when-downgrade"},
				},
				"body": body,
			})
			return
		}
		_, _ = p.c.Do(ctx, "Fetch.continueRequest", map[string]any{"requestId": ev.RequestID})
	}()
}

func (p *Page) setUA(ctx context.Context, ua, locale string) error {
	params := map[string]any{
		"userAgent":      ua,
		"acceptLanguage": "en-US,en",
		"platform":       "Win32",
	}
	if locale != "" {
		params["acceptLanguage"] = strings.ReplaceAll(locale, "-", ",")
	}
	return p.c.DoJSON(ctx, "Network.setUserAgentOverride", params, nil)
}

const stealthJS = `(() => {
  Object.defineProperty(Navigator.prototype, 'webdriver', { get: () => undefined, configurable: true });
  const mk = (name, filename, desc) => {
    const p = Object.create(Plugin.prototype);
    Object.defineProperty(p, 'name', { value: name });
    Object.defineProperty(p, 'filename', { value: filename });
    Object.defineProperty(p, 'description', { value: desc });
    Object.defineProperty(p, 'length', { value: 1 });
    return p;
  };
  const plugins = [mk('PDF Viewer','internal-pdf-viewer','Portable Document Format'),
                   mk('Chrome PDF Viewer','internal-pdf-viewer','Portable Document Format'),
                   mk('Chromium PDF Viewer','internal-pdf-viewer','Portable Document Format')];
  Object.defineProperty(Navigator.prototype, 'plugins', { get: () => plugins, configurable: true });
  Object.defineProperty(Navigator.prototype, 'languages', { get: () => ['en-US','en'], configurable: true });
  if (!window.chrome) {
    Object.defineProperty(window, 'chrome', {
      value: { runtime: {}, app: { isInstalled: false }, csi: () => {}, loadTimes: () => {} },
      writable: true, configurable: true,
    });
  }
  const q = window.navigator.permissions && window.navigator.permissions.query;
  if (q) {
    window.navigator.permissions.query = (params) => params && params.name === 'notifications'
      ? Promise.resolve({ state: Notification.permission, onchange: null })
      : q.call(window.navigator.permissions, params);
  }
  if (window.outerWidth === 0) {
    Object.defineProperty(window, 'outerWidth', { get: () => 1280 });
    Object.defineProperty(window, 'outerHeight', { get: () => 900 });
  }
})();`

func (p *Page) hideWebdriver(ctx context.Context) error {
	return p.c.DoJSON(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": stealthJS}, nil)
}

// EmulationViewport pins the layout viewport so input coordinates are stable.
func EmulationViewport(ctx context.Context, c *Client, width, height int) error {
	return c.DoJSON(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": width, "height": height, "deviceScaleFactor": 1, "mobile": false,
	}, nil)
}

// Navigate loads url and waits for a settled document.
func (p *Page) Navigate(ctx context.Context, url string) error {
	if _, err := p.c.Do(ctx, "Page.navigate", map[string]any{"url": url}); err != nil {
		return err
	}
	return p.WaitReady(ctx)
}

// WaitReady polls document.readyState on the main frame.
func (p *Page) WaitReady(ctx context.Context) error {
	for {
		state, err := p.Eval(ctx, p.main, "document.readyState")
		if err == nil && strings.Contains(state, "complete") {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
}

// FrameURL returns the last known URL for a frame.
func (p *Page) FrameURL(frameID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.url[frameID]
}

// FindFrame returns a frame whose URL contains substr, or "" if none.
func (p *Page) FindFrame(substr string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, u := range p.url {
		if strings.Contains(u, substr) {
			return id
		}
	}
	return ""
}

// FrameIDs lists known frames, main first.
func (p *Page) FrameIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []string{}
	if _, ok := p.url[p.main]; ok {
		out = append(out, p.main)
	}
	for id := range p.url {
		if id != p.main {
			out = append(out, id)
		}
	}
	return out
}

// WaitFrameURL polls until a frame URL contains substr.
func (p *Page) WaitFrameURL(ctx context.Context, substr string) (string, error) {
	for {
		if id := p.FindFrame(substr); id != "" {
			return id, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("frame %q did not appear: %w", substr, ctx.Err())
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// Eval runs an expression in a frame's default context and returns its value.
func (p *Page) Eval(ctx context.Context, frameID, expr string) (string, error) {
	p.mu.Lock()
	cid, ok := p.ctxs[frameID]
	p.mu.Unlock()
	if !ok {
		// A frame can be registered before its context; give it a moment.
		for i := 0; i < 40 && !ok; i++ {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
			p.mu.Lock()
			cid, ok = p.ctxs[frameID]
			p.mu.Unlock()
		}
	}
	if !ok {
		return "", fmt.Errorf("no execution context for frame %s", frameID)
	}
	params := map[string]any{
		"expression":    expr,
		"contextId":     cid,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	}
	var res evalResult
	if err := p.c.DoJSON(ctx, "Runtime.evaluate", params, &res); err != nil {
		return "", err
	}
	if res.Exception != nil {
		msg := res.Exception.Exception.Description
		if msg == "" {
			msg = res.Exception.Text
		}
		if msg == "" {
			msg = "evaluation failed"
		}
		return "", errors.New(firstLine(msg))
	}
	if res.Result.Value == nil {
		return "", nil
	}
	var s string
	if json.Unmarshal(res.Result.Value, &s) == nil {
		return s, nil
	}
	return string(res.Result.Value), nil
}

// EvalJSON evaluates an expression and decodes the value into out.
func (p *Page) EvalJSON(ctx context.Context, frameID, expr string, out any) error {
	raw, err := p.Eval(ctx, frameID, expr)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), out)
}

// ClickAt dispatches a real mouse click at viewport coordinates.
func (p *Page) ClickAt(ctx context.Context, x, y float64) error {
	base := map[string]any{
		"x": x, "y": y, "button": "left", "clickCount": 1,
		"buttons": 1, "pointerType": "mouse",
	}
	press := map[string]any{"type": "mousePressed"}
	release := map[string]any{"type": "mouseReleased", "buttons": 0}
	for k, v := range base {
		press[k] = v
		release[k] = v
	}
	if _, err := p.c.Do(ctx, "Input.dispatchMouseEvent", press); err != nil {
		return err
	}
	time.Sleep(45 * time.Millisecond)
	_, err := p.c.Do(ctx, "Input.dispatchMouseEvent", release)
	return err
}

// MoveTo dispatches a mouse move, which some widgets require before a click.
func (p *Page) MoveTo(ctx context.Context, x, y float64) error {
	_, err := p.c.Do(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": x, "y": y, "buttons": 0,
	})
	return err
}

// Drag presses at one point, moves in steps, and releases at another.
func (p *Page) Drag(ctx context.Context, x1, y1, x2, y2 float64) error {
	base := map[string]any{"button": "left", "clickCount": 1, "pointerType": "mouse"}
	press := map[string]any{"type": "mousePressed", "x": x1, "y": y1, "buttons": 1}
	for k, v := range base {
		press[k] = v
	}
	if _, err := p.c.Do(ctx, "Input.dispatchMouseEvent", press); err != nil {
		return err
	}
	const steps = 12
	for i := 1; i <= steps; i++ {
		t := float64(i) / steps
		move := map[string]any{
			"type": "mouseMoved", "buttons": 1,
			"x": x1 + (x2-x1)*t, "y": y1 + (y2-y1)*t,
		}
		if _, err := p.c.Do(ctx, "Input.dispatchMouseEvent", move); err != nil {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
	release := map[string]any{"type": "mouseReleased", "x": x2, "y": y2, "buttons": 0}
	for k, v := range base {
		release[k] = v
	}
	_, err := p.c.Do(ctx, "Input.dispatchMouseEvent", release)
	return err
}

// Rect is a CSS-pixel rectangle.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// RectOf returns the bounding box of a selector inside a frame.
func (p *Page) RectOf(ctx context.Context, frameID, selector string) (Rect, error) {
	expr := fmt.Sprintf(`(() => {
	  const el = document.querySelector(%q);
	  if (!el) return null;
	  const r = el.getBoundingClientRect();
	  return {x: r.left, y: r.top, width: r.width, height: r.height};
	})()`, selector)
	var rect *Rect
	if err := p.EvalJSON(ctx, frameID, expr, &rect); err != nil {
		return Rect{}, err
	}
	if rect == nil {
		return Rect{}, fmt.Errorf("selector %q not found", selector)
	}
	return *rect, nil
}

// ClickSelector clicks an element inside a frame, offset by the position of the
// iframe that hosts it in the parent frame.
func (p *Page) ClickSelector(ctx context.Context, frameID, selector, iframeSelector, parentFrame string) error {
	rect, err := p.RectOf(ctx, frameID, selector)
	if err != nil {
		return err
	}
	x, y := rect.X+rect.Width/2, rect.Y+rect.Height/2
	if iframeSelector != "" && parentFrame != "" {
		outer, err := p.RectOf(ctx, parentFrame, iframeSelector)
		if err != nil {
			return err
		}
		x += outer.X
		y += outer.Y
	}
	if err := p.MoveTo(ctx, x-12, y-9); err != nil {
		return err
	}
	time.Sleep(90 * time.Millisecond)
	return p.ClickAt(ctx, x, y)
}

// RectOfIndex is RectOf for the idx-th match of a selector.
func (p *Page) RectOfIndex(ctx context.Context, frameID, selector string, idx int) (Rect, error) {
	expr := fmt.Sprintf(`(() => {
	  const els = [...document.querySelectorAll(%q)];
	  const el = els[%d];
	  if (!el) return null;
	  const r = el.getBoundingClientRect();
	  return {x: r.left, y: r.top, width: r.width, height: r.height};
	})()`, selector, idx)
	var rect *Rect
	if err := p.EvalJSON(ctx, frameID, expr, &rect); err != nil {
		return Rect{}, err
	}
	if rect == nil {
		return Rect{}, fmt.Errorf("selector %q has no match %d", selector, idx)
	}
	return *rect, nil
}

// CaptureScreenshot grabs the given viewport rectangle as PNG.
func (p *Page) CaptureScreenshot(ctx context.Context, rect Rect) ([]byte, error) {
	var res struct {
		Data string `json:"data"`
	}
	err := p.c.DoJSON(ctx, "Page.captureScreenshot", map[string]any{
		"format": "png",
		"clip": map[string]any{
			"x": rect.X, "y": rect.Y, "width": rect.Width, "height": rect.Height, "scale": 1,
		},
	}, &res)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(res.Data)
}

// FindTarget returns the session whose target URL contains substr.
func (p *Page) FindTarget(substr string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for session, u := range p.targets {
		if strings.Contains(u, substr) {
			return session
		}
	}
	return ""
}

// TargetURL reports the URL a session was attached for.
func (p *Page) TargetURL(session string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.targets[session]
}

// WaitTarget polls until a child target with substr in its URL attaches.
func (p *Page) WaitTarget(ctx context.Context, substr string) (string, error) {
	for {
		if s := p.FindTarget(substr); s != "" {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("target %q did not attach: %w", substr, ctx.Err())
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// EvalSession runs an expression inside a child target.
func (p *Page) EvalSession(ctx context.Context, session, expr string) (string, error) {
	var res evalResult
	params := map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	}
	if err := p.c.DoJSONSession(ctx, session, "Runtime.evaluate", params, &res); err != nil {
		return "", err
	}
	if res.Exception != nil {
		msg := res.Exception.Exception.Description
		if msg == "" {
			msg = res.Exception.Text
		}
		if msg == "" {
			msg = "evaluation failed"
		}
		return "", errors.New(firstLine(msg))
	}
	if res.Result.Value == nil {
		return "", nil
	}
	var s string
	if json.Unmarshal(res.Result.Value, &s) == nil {
		return s, nil
	}
	return string(res.Result.Value), nil
}

// EvalJSONSession decodes an expression's value into out.
func (p *Page) EvalJSONSession(ctx context.Context, session, expr string, out any) error {
	raw, err := p.EvalSession(ctx, session, expr)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), out)
}

// RectOfSession is RectOf inside a child target.
func (p *Page) RectOfSession(ctx context.Context, session, selector string) (Rect, error) {
	expr := fmt.Sprintf(`(() => {
	  const el = document.querySelector(%q);
	  if (!el) return null;
	  const r = el.getBoundingClientRect();
	  return {x: r.left, y: r.top, width: r.width, height: r.height};
	})()`, selector)
	var rect *Rect
	if err := p.EvalJSONSession(ctx, session, expr, &rect); err != nil {
		return Rect{}, err
	}
	if rect == nil {
		return Rect{}, fmt.Errorf("selector %q not found", selector)
	}
	return *rect, nil
}

// RectOfSessionIndex is RectOfIndex inside a child target.
func (p *Page) RectOfSessionIndex(ctx context.Context, session, selector string, idx int) (Rect, error) {
	expr := fmt.Sprintf(`(() => {
	  const els = [...document.querySelectorAll(%q)];
	  const el = els[%d];
	  if (!el) return null;
	  const r = el.getBoundingClientRect();
	  return {x: r.left, y: r.top, width: r.width, height: r.height};
	})()`, selector, idx)
	var rect *Rect
	if err := p.EvalJSONSession(ctx, session, expr, &rect); err != nil {
		return Rect{}, err
	}
	if rect == nil {
		return Rect{}, fmt.Errorf("selector %q has no match %d", selector, idx)
	}
	return *rect, nil
}

// EvalAll evaluates a JS expression returning an array and decodes it.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
