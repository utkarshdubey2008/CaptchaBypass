package turnstile

import "testing"

// TestIsGated keeps the staging decision honest: only the engine's
// "a human is needed" errors are reported as challenge_required, never a
// transport fault.
func TestIsGated(t *testing.T) {
	cases := map[string]bool{
		"interactive challenge required":       true,
		"the widget asked for a CAPTCHA":       true,
		"cloudflare interstitial persisted":    true,
		"blocked by edge rules":                true,
		"connection reset by peer":             false,
		"bad url: relative URL without a base": false,
		"":                                     false,
	}
	for reason, want := range cases {
		if got := isGated(reason); got != want {
			t.Errorf("isGated(%q) = %v, want %v", reason, got, want)
		}
	}
}

func TestModesCoverSpellings(t *testing.T) {
	modes := Solver{}.Modes()
	want := map[string]bool{"turnstile": true, "cf_turnstile": true, "cloudflare_turnstile": true, "turnstile_token": true}
	for _, m := range modes {
		delete(want, m)
	}
	if len(want) != 0 {
		t.Fatalf("missing spellings: %v", want)
	}
}
