package recaptcha

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"

	"captchabypass/internal/browser"
	"captchabypass/internal/vision"
)

// TestClearGridSynthetic drives the grid solver against a page that imitates
// the challenge frame: a table of tile images, a description, a Verify button.
// It proves the extraction JS, the sidecar round trip and the click geometry
// without depending on Google returning a challenge.
func TestClearGridSynthetic(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	if !browser.Available() {
		t.Skip("chromium not installed")
	}
	if !vision.Available() {
		t.Skip("cfvision not built")
	}
	if os.Getenv("CFSOLVE_MODEL_DIR") == "" {
		t.Skip("set CFSOLVE_MODEL_DIR to a directory holding recaptcha_cls_s.onnx")
	}

	// One PNG carrying a 3x3 grid; the JS crops each cell out of it.
	img := image.NewRGBA(image.Rect(0, 0, 90, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 90; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 2), uint8(y * 2), 140, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())

	var cells, row string
	for i := 0; i < 3; i++ {
		cells += fmt.Sprintf(`<td role="button"><img class="rc-image-tile-33" src="%s"></td>`, src)
	}
	row = "<tr>" + cells + "</tr>"
	html := fmt.Sprintf(`<!doctype html><html><body>
	  <div class="rc-imageselect-desc"><strong>cars</strong></div>
	  <table>%s%s%s</table>
	  <button id="recaptcha-verify-button">Verify</button>
	  <script>window.verified=0;document.getElementById('recaptcha-verify-button').onclick=()=>window.verified++;</script>
	</body></html>`, row, row, row)

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	b, err := browser.Launch(ctx, browser.Config{Headless: true, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer b.Close()
	page, err := browser.NewPage(ctx, b.Client(), b.UserAgent(), "en-US")
	if err != nil {
		t.Fatalf("page: %v", err)
	}
	page.SetDocument(html)
	if err := page.Navigate(ctx, "https://example.com/"); err != nil {
		t.Fatalf("navigate: %v", err)
	}

	meta := readMeta(ctx, page, page.MainFrame())
	if meta.Rows != 3 || meta.Cols != 3 || meta.Target != "cars" {
		t.Fatalf("meta read wrong: %+v", meta)
	}

	ok, err := clearGrid(ctx, page, page.MainFrame())
	if err != nil {
		t.Fatalf("clearGrid: %v", err)
	}
	if !ok {
		t.Fatal("grid not reported clear")
	}
	verified, _ := page.Eval(ctx, page.MainFrame(), "String(window.verified)")
	if verified != "1" {
		t.Fatalf("verify not pressed, got %q", verified)
	}
}
