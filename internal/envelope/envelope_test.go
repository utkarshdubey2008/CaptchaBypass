package envelope

import (
	"encoding/json"
	"testing"
	"time"
)

// TestHTTPStatus pins the code callers branch on. A staged answer is not a
// failure, so it must stay 200.
func TestHTTPStatus(t *testing.T) {
	cases := []struct {
		name string
		e    *Envelope
		want int
	}{
		{"solved", Solved("x", "tok"), 200},
		{"completed", Completed("x", "tok"), 200},
		{"staged", Staged("x", "challenge", nil), 200},
		{"failed", Failed("x", "boom"), 502},
	}
	for _, c := range cases {
		if got := c.e.HTTPStatus(); got != c.want {
			t.Errorf("%s: HTTPStatus = %d, want %d", c.name, got, c.want)
		}
	}
}

// TestSolvedRecordsLength keeps token_len in step with the credential.
func TestSolvedRecordsLength(t *testing.T) {
	e := Solved("recaptcha", "abcdef")
	if e.TokenLen != 6 {
		t.Fatalf("TokenLen = %d", e.TokenLen)
	}
	e.WithToken("abcdefgh")
	if e.TokenLen != 8 {
		t.Fatalf("TokenLen after WithToken = %d", e.TokenLen)
	}
}

// TestMarshalMergesExtra checks a family field lands at the top level, fills a
// key the struct left empty, and cannot overwrite a populated one.
func TestMarshalMergesExtra(t *testing.T) {
	e := Solved("altcha", "tok")
	e.Payload = "real"
	e.Put("payload", "override")
	e.Put("counter", 12345)
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out["payload"] != "real" {
		t.Fatalf("Extra shadowed the core payload: %v", out["payload"])
	}
	if out["counter"] != float64(12345) {
		t.Fatalf("counter = %v", out["counter"])
	}
	if out["ok"] != true || out["status"] != "solved" {
		t.Fatalf("core keys wrong: %v", out)
	}

	// An optional field the struct left empty is filled from Extra.
	bare := Solved("altcha", "tok")
	bare.Put("payload", "from-extra")
	raw, err = json.Marshal(bare)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out["payload"] != "from-extra" {
		t.Fatalf("Extra did not fill an empty key: %v", out["payload"])
	}
}

// TestRoundKeepsMicroseconds stops elapsed from collapsing to a whole second.
func TestRoundKeepsMicroseconds(t *testing.T) {
	if got := round(1537 * time.Microsecond); got != 0.001537 {
		t.Fatalf("round = %v", got)
	}
}
