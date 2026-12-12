package friendly

import (
	"encoding/base64"
	"strings"
	"testing"
)

// TestThreshold pins the difficulty to threshold curve against the reference
// solver's numbers.
func TestThreshold(t *testing.T) {
	cases := map[int]uint32{8: 2147297590, 157: 5311}
	for difficulty, want := range cases {
		if got := threshold(difficulty); got != want {
			t.Errorf("threshold(%d) = %d, want %d", difficulty, got, want)
		}
	}
}

// TestSolveBlock checks that a solve returns the index it was asked for.
func TestSolveBlock(t *testing.T) {
	payload := make([]byte, challengeBytes)
	for i := 0; i < 16; i++ {
		payload[i] = byte(i * 7)
	}
	payload[difficultyAt] = 8

	block, ok := solveBlock(payload, 3, threshold(8))
	if !ok {
		t.Fatal("no counter found for an easy threshold")
	}
	if len(block) != 8 {
		t.Fatalf("block is %d bytes, want 8", len(block))
	}
	if block[0] != 3 {
		t.Fatalf("block index is %d, want 3", block[0])
	}
}

// TestParsePuzzleRejectsJunk keeps the input contract honest.
func TestParsePuzzleRejectsJunk(t *testing.T) {
	for _, bad := range []string{"", "nodot", "sig.", ".body", "sig.!!!!"} {
		if _, err := ParsePuzzle(bad); err == nil {
			t.Errorf("ParsePuzzle(%q) accepted junk", bad)
		}
	}
}

// TestSolvePuzzleShape validates the answer format the widget expects:
// signature.body.blocks.diagnostics, three parts plus signature.
func TestSolvePuzzleShape(t *testing.T) {
	payload := make([]byte, challengeBytes)
	payload[expiryOffset] = 4
	payload[countOffset] = 2
	payload[difficultyAt] = 8
	copy(payload[120:], []byte("SIGSIGSI"))
	puzzle := "abc123." + base64.StdEncoding.EncodeToString(payload)

	out, err := SolvePuzzle(puzzle, 2, 0)
	if err != nil {
		t.Fatalf("SolvePuzzle: %v", err)
	}
	parts := strings.Split(out.Token, ".")
	if len(parts) != 4 {
		t.Fatalf("token has %d parts, want 4: %q", len(parts), out.Token)
	}
	if parts[0] != "abc123" || parts[1] != puzzle[len("abc123."):] {
		t.Fatalf("signature or body was altered: %v", parts[:2])
	}
	if out.Blocks != 2 {
		t.Fatalf("blocks = %d, want 2", out.Blocks)
	}
	joined, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("block field is not base64: %v", err)
	}
	if len(joined) != 16 {
		t.Fatalf("block field is %d bytes, want 16", len(joined))
	}
	diag, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil || len(diag) != 3 {
		t.Fatalf("diagnostics is %v bytes, want 3 (%v)", diag, err)
	}
	if diag[0] != solverID {
		t.Fatalf("solver id is %d, want %d", diag[0], solverID)
	}
}
