package mtcaptcha

import (
	"strings"
	"testing"
)

// TestBaseDomain matches the bd= parameter the API expects: the registrable
// host, not the full page URL. An empty page keeps the localhost fallback the
// API accepts, rather than sending an empty bd=.
func TestBaseDomain(t *testing.T) {
	cases := map[string]string{
		"https://www.example.com/checkout": "www.example.com",
		"http://example.com":               "example.com",
		"example.com":                      "example.com",
		"":                                 "localhost",
	}
	for in, want := range cases {
		if got := baseDomain(in); got != want {
			t.Errorf("baseDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestUUID4Shape pins the ss= session id format.
func TestUUID4Shape(t *testing.T) {
	id := uuid4()
	if len(id) != 36 {
		t.Fatalf("uuid4 length = %d: %q", len(id), id)
	}
	if id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		t.Fatalf("uuid4 hyphens wrong: %q", id)
	}
	if id[14] != '4' {
		t.Fatalf("uuid4 version nibble = %c, want 4", id[14])
	}
	if !strings.ContainsRune("89ab", rune(id[19])) {
		t.Fatalf("uuid4 variant nibble = %c", id[19])
	}
	if other := uuid4(); other == id {
		t.Fatal("uuid4 repeated a value")
	}
}

// TestCodeNames keeps the reply codes the service reports honest.
func TestCodeNames(t *testing.T) {
	if codeNames[CodeOK] != "ok" || codeNames[CodeGated] != "session_gated" {
		t.Fatalf("codeNames = %v", codeNames)
	}
}

// TestScalarReaders covers the loosely typed JSON the API returns.
func TestScalarReaders(t *testing.T) {
	if !truthy(true) || !truthy("true") || truthy("false") || truthy(nil) {
		t.Fatal("truthy disagreed with the wire")
	}
	if got := intOf(float64(1432)); got != 1432 {
		t.Fatalf("intOf(float64) = %d", got)
	}
	if got := intOf("1200"); got != 1200 {
		t.Fatalf("intOf(string) = %d", got)
	}
	if got := stringOf(nil); got != "" {
		t.Fatalf("stringOf(nil) = %q", got)
	}
}
