package recaptcha

import (
	"bytes"
	"testing"
)

// TestOriginOf normalises the shapes a caller actually sends.
func TestOriginOf(t *testing.T) {
	cases := map[string]string{
		"https://example.com":        "https://example.com:443",
		"example.com":                "https://example.com:443",
		"http://example.com":         "http://example.com:80",
		"https://example.com/page":   "https://example.com:443",
		"https://example.com:8443/x": "https://example.com:8443",
	}
	for in, want := range cases {
		got, err := originOf(in)
		if err != nil {
			t.Fatalf("originOf(%q): %v", in, err)
		}
		if got != want {
			t.Errorf("originOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestOriginOfEmpty keeps the required-parameter path honest.
func TestOriginOfEmpty(t *testing.T) {
	got, err := originOf("   ")
	if err != nil || got != "" {
		t.Fatalf("originOf(blank) = %q, %v", got, err)
	}
}

// TestEncodeCO pins the wire form: base64url, unpadded, dot terminated.
func TestEncodeCO(t *testing.T) {
	got := encodeCO("https://www.weebly.com:443")
	const want = "aHR0cHM6Ly93d3cud2VlYmx5LmNvbTo0NDM."
	if got != want {
		t.Fatalf("encodeCO = %q, want %q", got, want)
	}
}

// TestProtobufFields locks the two encodings the reload endpoint accepts.
func TestProtobufFields(t *testing.T) {
	// field 1, length 3, "abc" -> 0x0a 0x03 'a' 'b' 'c'
	got := pField(1, "abc")
	want := []byte{0x0a, 0x03, 'a', 'b', 'c'}
	if !bytes.Equal(got, want) {
		t.Fatalf("pField = %x, want %x", got, want)
	}
	// field 28, varint 20000 -> tag 0xe0 0x01, value 0xa0 0x9c 0x01
	got = pVarintField(28, 20000)
	want = []byte{0xe0, 0x01, 0xa0, 0x9c, 0x01}
	if !bytes.Equal(got, want) {
		t.Fatalf("pVarintField = %x, want %x", got, want)
	}
}

// TestVarintRoundTrip keeps the base-128 encoding correct past one byte.
func TestVarintRoundTrip(t *testing.T) {
	for _, n := range []uint64{0, 1, 127, 128, 300, 16384, 1 << 20} {
		out := pVarint(n)
		var got uint64
		for i, b := range out {
			got |= uint64(b&0x7f) << (7 * i)
		}
		if got != n {
			t.Errorf("pVarint(%d) decodes to %d", n, got)
		}
	}
}
