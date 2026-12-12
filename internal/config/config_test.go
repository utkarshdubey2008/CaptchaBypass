package config

import "testing"

// TestAuthorised pins the two modes: no keys means open, keys mean exact match.
func TestAuthorised(t *testing.T) {
	open := Config{}
	if !open.Authorised("") || !open.Authorised("anything") {
		t.Fatal("a config with no keys must accept every caller")
	}

	locked := Config{Keys: []string{"alpha", "bravo"}}
	cases := map[string]bool{
		"alpha":   true,
		"bravo":   true,
		"":        false,
		"alpha  ": false, // no trimming on the wire value
		"charlie": false,
	}
	for presented, want := range cases {
		if got := locked.Authorised(presented); got != want {
			t.Errorf("Authorised(%q) = %v, want %v", presented, got, want)
		}
	}
}

// TestAutoWorkers is bounded below and at eight.
func TestAutoWorkers(t *testing.T) {
	if got := (Config{}).AutoWorkers(); got < 1 || got > 8 {
		t.Fatalf("auto workers = %d", got)
	}
	if got := (Config{Workers: 3}).AutoWorkers(); got != 3 {
		t.Fatalf("explicit workers = %d", got)
	}
}

// TestKeyParsing covers the separators a pasted list can contain.
func TestKeyParsing(t *testing.T) {
	got := keysFrom("a,b;c d\ne\tf,,,")
	want := []string{"a", "b", "c", "d", "e", "f"}
	if len(got) != len(want) {
		t.Fatalf("keys = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("keys = %v, want %v", got, want)
		}
	}
	if got := keysFrom("   "); got != nil {
		t.Fatalf("blank list = %v", got)
	}
}

// TestDedupe keeps one copy and drops blanks.
func TestDedupe(t *testing.T) {
	got := dedupe([]string{"a", "", "b", "a", ""})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("dedupe = %v", got)
	}
}
