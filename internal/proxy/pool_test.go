package proxy

import "testing"

// TestParseVendorShapes is the contract the pool promises: every spelling a
// vendor list can contain arrives as one dial-ready URL.
func TestParseVendorShapes(t *testing.T) {
	cases := []struct{ in, want string }{
		{"1.2.3.4:8080", "http://1.2.3.4:8080"},
		{"1.2.3.4:8080:user:pass", "http://user:pass@1.2.3.4:8080"},
		{"user:pass@1.2.3.4:8080", "http://user:pass@1.2.3.4:8080"},
		{"http://user:pass@1.2.3.4:8080", "http://user:pass@1.2.3.4:8080"},
		{"socks5://1.2.3.4:1080", "socks5://1.2.3.4:1080"},
		{"socks5://1.2.3.4:1080:user:pass", "socks5://user:pass@1.2.3.4:1080"},
		{"198.51.100.24:8080:user:p@ss:word", "http://user:p%40ss%3Aword@198.51.100.24:8080"},
	}
	for _, c := range cases {
		got := Parse([]string{c.in})
		if len(got) != 1 {
			t.Fatalf("Parse(%q) = %v", c.in, got)
		}
		if got[0] != c.want {
			t.Errorf("Parse(%q) = %q, want %q", c.in, got[0], c.want)
		}
	}
}

// TestParseSplitsLists checks that one pasted blob becomes many entries.
func TestParseSplitsLists(t *testing.T) {
	got := Parse([]string{"a.example:1, b.example:2\nc.example:3;d.example:4"})
	if len(got) != 4 {
		t.Fatalf("Parse(list) returned %d entries: %v", len(got), got)
	}
}

// TestPoolRotates ensures consecutive calls walk the list instead of pinning
// the first exit.
func TestPoolRotates(t *testing.T) {
	p := New("1.1.1.1:80", "2.2.2.2:80")
	first := p.Next()
	second := p.Next()
	if first == second {
		t.Fatalf("pool returned the same exit twice: %q", first)
	}
	if p.Len() != 2 {
		t.Fatalf("Len = %d, want 2", p.Len())
	}
	if third := p.Next(); third != first {
		t.Fatalf("pool did not wrap: %q then %q", first, third)
	}
}

// TestRedacted strips credentials from the value echoed in a response.
func TestRedacted(t *testing.T) {
	if got := Redacted("http://user:pass@1.2.3.4:8080"); got != "http://1.2.3.4:8080" {
		t.Fatalf("Redacted = %q", got)
	}
	if got := Redacted(""); got != "" {
		t.Fatalf("Redacted(empty) = %q", got)
	}
}
