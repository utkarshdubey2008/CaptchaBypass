package hcaptcha

import "testing"

// TestConfigState pins the three outcomes a caller branches on.
func TestConfigState(t *testing.T) {
	cases := []struct {
		name string
		c    Config
		want string
	}{
		{"pass", Config{Status: 200, PassGranted: true}, StatePass},
		{"challenge", Config{Status: 200, Proof: "P1_abc"}, StateChallenge},
		{"error", Config{Status: 429}, StateError},
		{"empty", Config{}, StateError},
	}
	for _, c := range cases {
		if got := c.c.State(); got != c.want {
			t.Errorf("%s: State() = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestHostOf normalises the page values callers send.
func TestHostOf(t *testing.T) {
	cases := map[string]string{
		"https://example.com/login":        "example.com",
		"http://example.com":               "example.com",
		"example.com":                      "example.com",
		"https://sub.example.com:8443/a/b": "sub.example.com",
		"":                                 "",
		"   ":                              "",
	}
	for in, want := range cases {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSortedKeys keeps the deterministic feature order used in logs.
func TestSortedKeys(t *testing.T) {
	got := sortedKeys(map[string]any{"b": 1, "a": 2, "c": 3})
	want := []string{"a", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("sortedKeys = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sortedKeys = %v, want %v", got, want)
		}
	}
}
