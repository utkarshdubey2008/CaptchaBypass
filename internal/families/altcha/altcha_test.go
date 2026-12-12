package altcha

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"testing"
)

func challengeFor(t *testing.T, number int64) string {
	t.Helper()
	const salt = "bench-salt"
	sum := sha256.Sum256([]byte(salt + strconv.FormatInt(number, 10)))
	doc, err := json.Marshal(Challenge{
		Algorithm: "SHA-256",
		Challenge: hex.EncodeToString(sum[:]),
		Salt:      salt,
		Signature: "sig",
		MaxNumber: 100000,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(doc)
}

func TestMineFindsCounter(t *testing.T) {
	for _, want := range []int64{0, 1, 12345} {
		c, err := Parse(challengeFor(t, want))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		got, _, err := Mine(c, 0)
		if err != nil {
			t.Fatalf("Mine: %v", err)
		}
		if got != want {
			t.Fatalf("Mine = %d, want %d", got, want)
		}
	}
}

func TestParseBase64Form(t *testing.T) {
	raw := challengeFor(t, 7)
	encoded := base64.StdEncoding.EncodeToString([]byte(raw))
	c, err := Parse(encoded)
	if err != nil {
		t.Fatalf("Parse(base64): %v", err)
	}
	if c.Salt != "bench-salt" {
		t.Fatalf("salt = %q", c.Salt)
	}
}

func TestParseRejectsJunk(t *testing.T) {
	for _, bad := range []string{"", "not json", `{"salt":""}`} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) accepted junk", bad)
		}
	}
}

func TestExpiryOf(t *testing.T) {
	if got := expiryOf("salt?expires=1700000000&x=1"); got != 1700000000 {
		t.Fatalf("expiryOf = %d", got)
	}
	if got := expiryOf("salt"); got != 0 {
		t.Fatalf("expiryOf(no query) = %d", got)
	}
}
