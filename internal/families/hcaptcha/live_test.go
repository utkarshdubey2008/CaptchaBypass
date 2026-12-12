package hcaptcha

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestBrowserWidgetLive renders the widget, clicks the checkbox and waits for a
// token. It needs network plus Chromium, so it only runs on request.
func TestBrowserWidgetLive(t *testing.T) {
	if os.Getenv("CFSOLVE_LIVE") != "1" {
		t.Skip("set CFSOLVE_LIVE=1 to run live widget tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	token, err := browserSolve(ctx, "10000000-ffff-ffff-ffff-000000000001", "https://example.com", "", 90*time.Second)
	if err != nil {
		t.Fatalf("browserSolve: %v", err)
	}
	if len(token) < 30 {
		t.Fatalf("short token %q", token)
	}
	t.Logf("token %d chars", len(token))
}
