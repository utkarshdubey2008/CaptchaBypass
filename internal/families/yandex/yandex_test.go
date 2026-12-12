package yandex

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
)

func TestLeadingZeroBits(t *testing.T) {
	cases := []struct {
		digest []byte
		want   int
	}{
		{[]byte{0x80}, 0},
		{[]byte{0x40}, 1},
		{[]byte{0x00, 0x80}, 8},
		{[]byte{0x00, 0x01}, 15},
		{[]byte{0xff}, 0},
	}
	for _, c := range cases {
		if got := leadingZeroBits(c.digest); got != c.want {
			t.Errorf("leadingZeroBits(%x) = %d, want %d", c.digest, got, c.want)
		}
	}
}

// TestSolvePow finds a counter that genuinely satisfies the stated complexity.
func TestSolvePow(t *testing.T) {
	const prefix = "d=5;p=session;t=1700000000;c=6"
	block := map[string]any{"prefix": hex.EncodeToString([]byte(prefix)), "complexity": float64(6)}
	out, err := SolvePow(block, 1_000_000)
	if err != nil {
		t.Fatalf("SolvePow: %v", err)
	}
	number := out["number"].(int)
	sum := sha256.Sum256([]byte(prefix + strconv.Itoa(number)))
	if bits := leadingZeroBits(sum[:]); bits < 6 {
		t.Fatalf("counter %d has %d leading zero bits, want >= 6", number, bits)
	}
	if out["session_id"] != "session" {
		t.Fatalf("session_id = %v", out["session_id"])
	}
}

func TestSolvePowRejectsEmpty(t *testing.T) {
	if _, err := SolvePow(map[string]any{}, 10); err == nil {
		t.Fatal("SolvePow accepted a block with no prefix")
	}
}
