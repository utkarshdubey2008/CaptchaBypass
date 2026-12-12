package awswaf

import "testing"

const interstitial = `<html><head>
<script src="https://a1b2c3.edge.sdk.awswaf.com/abc/def/challenge.js"></script>
</head><body><script>
window.gokuProps = {"key":"AQID","iv":"BAUG","context":"BwgJ"};
</script></body></html>`

func TestParseInterstitial(t *testing.T) {
	got := ParseInterstitial(interstitial)
	if got.Goku["key"] != "AQID" || got.Goku["iv"] != "BAUG" || got.Goku["context"] != "BwgJ" {
		t.Fatalf("goku = %v", got.Goku)
	}
	if got.Scripts["challenge"] != "https://a1b2c3.edge.sdk.awswaf.com/abc/def/challenge.js" {
		t.Fatalf("scripts = %v", got.Scripts)
	}
	if got.TokenHost != "https://a1b2c3.edge.sdk.awswaf.com/abc/def" {
		t.Fatalf("token host = %q", got.TokenHost)
	}
}

func TestTokenBase(t *testing.T) {
	cases := map[string]string{
		"https://h.example/1/2/challenge.js": "https://h.example/1/2",
		"https://h.example/1/2/captcha.js":   "https://h.example/1/2",
		"https://h.example/1/2/jsapi.js":     "https://h.example/1/2",
		"https://h.example/1/2/":             "https://h.example/1/2",
	}
	for in, want := range cases {
		if got := TokenBase(in); got != want {
			t.Errorf("TokenBase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseInterstitialWithoutScript(t *testing.T) {
	got := ParseInterstitial("<html><body>no waf here</body></html>")
	if got.TokenHost != "" {
		t.Fatalf("token host = %q, want empty", got.TokenHost)
	}
}

// TestGokuFallback covers a page that serialises gokuProps without a trailing
// semicolon or a clean regex match.
func TestGokuFallback(t *testing.T) {
	html := `<script>var a=1; window.gokuProps={"key":"K1","context":"C1"} </script>`
	got := ParseInterstitial(html)
	if got.Goku["key"] != "K1" || got.Goku["context"] != "C1" {
		t.Fatalf("goku = %v", got.Goku)
	}
}
