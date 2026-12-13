package awswaf

import (
	"context"
	"testing"

	"captchabypass/internal/envelope"
	"captchabypass/internal/registry"
)

const visualPage = `<html><head>
<script src="https://a1b2c3.edge.captcha.awswaf.com/abc/def/captcha.js"></script>
</head><body><script>
window.gokuProps = {"key":"AQIDAHjcYu/GjX+QlghicBgQ/7bFaQZ+m5FKCMDnO","iv":"CgkJ","context":"Dg0M"};
</script></body></html>`

const halfPage = `<html><body><script>
window.gokuProps = {"key":"AQIDAHjcYu/GjX+QlghicBgQ/7bFaQZ+m5FKCMDnO"};
</script></body></html>`

func TestParseVisual(t *testing.T) {
	got := ParseVisual(visualPage)
	if got.Key != "AQIDAHjcYu/GjX+QlghicBgQ/7bFaQZ+m5FKCMDnO" {
		t.Fatalf("key = %q", got.Key)
	}
	if got.IV != "CgkJ" || got.Context != "Dg0M" {
		t.Fatalf("iv/context = %q/%q", got.IV, got.Context)
	}
	if got.Script != "https://a1b2c3.edge.captcha.awswaf.com/abc/def/captcha.js" {
		t.Fatalf("script = %q", got.Script)
	}
	if got.Base != "https://a1b2c3.edge.captcha.awswaf.com/abc/def" {
		t.Fatalf("base = %q", got.Base)
	}
	if !got.Complete() {
		t.Fatalf("complete = false, missing %v", got.Missing())
	}
}

func TestParseVisualFallsBackToChallengeHost(t *testing.T) {
	got := ParseVisual(interstitial)
	if got.Script != "" {
		t.Fatalf("script = %q, want empty for a challenge-only page", got.Script)
	}
	if got.Base != "https://a1b2c3.edge.sdk.awswaf.com/abc/def" {
		t.Fatalf("base = %q", got.Base)
	}
}

func TestParseVisualIncomplete(t *testing.T) {
	got := ParseVisual(halfPage)
	if got.Complete() {
		t.Fatal("complete = true with only a key")
	}
	gaps := got.Missing()
	if len(gaps) != 2 || gaps[0] != "iv" || gaps[1] != "context" {
		t.Fatalf("missing = %v", gaps)
	}
}

func TestVisualDetailReportsLength(t *testing.T) {
	got := ParseVisual(visualPage)
	detail := got.Detail()
	if detail["key"] != got.Key {
		t.Fatalf("key not carried: %v", detail["key"])
	}
	if detail["key_len"] != len(got.Key) {
		t.Fatalf("key_len = %v, want %d", detail["key_len"], len(got.Key))
	}
	if _, ok := detail["missing"]; ok {
		t.Fatalf("complete challenge reported gaps: %v", detail["missing"])
	}
	if detail["captcha_script"] != got.Script {
		t.Fatalf("script = %v", detail["captcha_script"])
	}
}

func registryRequest(extra map[string]string) registry.Request {
	return registry.Request{Type: "awswaf", Extra: extra}
}

func TestVisualModeSpellings(t *testing.T) {
	for _, name := range []string{"visual", "captcha", "image", " VISUAL "} {
		req := registryRequest(map[string]string{"mode": name})
		if !visualMode(req) {
			t.Fatalf("mode %q not recognised", name)
		}
	}
	for _, name := range []string{"", "challenge", "token"} {
		req := registryRequest(map[string]string{"mode": name})
		if visualMode(req) {
			t.Fatalf("mode %q wrongly recognised", name)
		}
	}
}

func TestSolveVisualNeedsPage(t *testing.T) {
	e := Solver{}.Solve(context.Background(), registryRequest(map[string]string{"mode": "visual"}))
	if e.Status != envelope.StatusFailed {
		t.Fatalf("status = %q", e.Status)
	}
}
