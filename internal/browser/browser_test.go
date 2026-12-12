package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestLaunchDocumentClick exercises the whole client: launch, document
// interception at a real origin, JS evaluation, geometry, and a real click.
// It skips when no Chromium is installed, which is the normal case in CI.
func TestLaunchDocumentClick(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	if !Available() {
		t.Skip("chromium not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	b, err := Launch(ctx, Config{Headless: true, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer b.Close()

	p, err := NewPage(ctx, b.Client(), b.UserAgent(), "en-US")
	if err != nil {
		t.Fatalf("page: %v", err)
	}
	p.SetDocument(`<!doctype html><html><body>
	  <div id="probe" style="margin:40px;width:120px;height:40px;background:#eee">hello</div>
	  <script>window.hits=0;document.getElementById('probe').onclick=()=>window.hits++;</script>
	</body></html>`)
	if err := p.Navigate(ctx, "https://example.com/"); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	text, err := p.Eval(ctx, p.MainFrame(), "document.getElementById('probe').textContent")
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	if text != "hello" {
		t.Fatalf("document not fulfilled, got %q", text)
	}
	rect, err := p.RectOf(ctx, p.MainFrame(), "#probe")
	if err != nil {
		t.Fatalf("rect: %v", err)
	}
	if rect.Width < 100 {
		t.Fatalf("unexpected geometry %+v", rect)
	}
	if err := p.ClickAt(ctx, rect.X+rect.Width/2, rect.Y+rect.Height/2); err != nil {
		t.Fatalf("click: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	hits, err := p.Eval(ctx, p.MainFrame(), "window.hits")
	if err != nil {
		t.Fatalf("eval hits: %v", err)
	}
	if strings.TrimSpace(hits) != "1" {
		t.Fatalf("click did not land, hits=%q", hits)
	}
	if !strings.Contains(p.FrameURL(p.MainFrame()), "example.com") {
		t.Fatalf("frame url %q", p.FrameURL(p.MainFrame()))
	}
}
