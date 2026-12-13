package altcha

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"testing"
	"time"
)

// newSHA256 is the hash constructor the vectors in this file were built with.
func newSHA256() hash.Hash { return sha256.New() }

// liveV2 is a parameter block served by altcha.org on 2026-12-13, together
// with the counter and derived key that satisfy it. It is kept verbatim as a
// ground truth: the nonce, salt, cost and prefix were not chosen here, so a
// wrong password layout or a wrong iteration count cannot pass by accident.
const liveV2 = `{"algorithm":"PBKDF2/SHA-256","cost":10,"keyLength":32,` +
	`"keyPrefix":"5b07ac544b1480407b719358ea69b2d3",` +
	`"keySignature":"a1a142589471531c07fd35ec0651e2b02b698ab332d3b00cba49a7ab8738c56f",` +
	`"nonce":"ae1acf14f708a99373908e310deee3ab",` +
	`"salt":"6ec9171b7059aa2eb9805e6938f75c78"}`

const (
	liveV2Counter = 10
	liveV2Key     = "5b07ac544b1480407b719358ea69b2d30218d7c9ed14cae2fab97d1d335f4cbb"
)

func TestMineV2MatchesLiveVector(t *testing.T) {
	v, isV2, err := ParseV2(liveV2)
	if err != nil || !isV2 {
		t.Fatalf("ParseV2 = %v %v", isV2, err)
	}
	counter, key, _, err := MineV2(v, 4, 0)
	if err != nil {
		t.Fatalf("MineV2: %v", err)
	}
	if counter != liveV2Counter {
		t.Fatalf("counter = %d, want %d", counter, liveV2Counter)
	}
	if key != liveV2Key {
		t.Fatalf("key = %s, want %s", key, liveV2Key)
	}
}

func TestMineV2ScansPastTheFirstBlock(t *testing.T) {
	// A counter above the first worker stride, so the scan actually advances
	// instead of the answer landing in the first attempt of worker zero.
	const want = 4321
	nonce := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	salt := []byte{0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11}
	password := make([]byte, 0, len(nonce)+4)
	password = append(password, nonce...)
	var counter [4]byte
	binary.BigEndian.PutUint32(counter[:], want)
	password = append(password, counter[:]...)
	derived := pbkdf2Sum(password, salt, 3, 32, newSHA256)

	block := map[string]any{
		"algorithm": "PBKDF2/SHA-256",
		"cost":      3,
		"keyLength": 32,
		"keyPrefix": hex.EncodeToString(derived[:8]),
		"nonce":     hex.EncodeToString(nonce),
		"salt":      hex.EncodeToString(salt),
	}
	raw, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	v, isV2, err := ParseV2(string(raw))
	if err != nil || !isV2 {
		t.Fatalf("ParseV2 = %v %v", isV2, err)
	}
	got, key, _, err := MineV2(v, 3, 10000)
	if err != nil {
		t.Fatalf("MineV2: %v", err)
	}
	if got != want {
		t.Fatalf("counter = %d, want %d", got, want)
	}
	if key != hex.EncodeToString(derived) {
		t.Fatalf("key mismatch")
	}
}

func TestParseV2AcceptsWrappers(t *testing.T) {
	wrapped := `{"challenge":{"parameters":` + liveV2 + `,"signature":"abc"}}`
	v, isV2, err := ParseV2(wrapped)
	if err != nil || !isV2 {
		t.Fatalf("wrapped = %v %v", isV2, err)
	}
	if v.Signature != "abc" {
		t.Fatalf("signature = %q", v.Signature)
	}
	if v.Parameters.KeyPrefix == "" {
		t.Fatal("parameters not read")
	}

	encoded := base64.StdEncoding.EncodeToString([]byte(wrapped))
	if _, isV2, err := ParseV2(encoded); err != nil || !isV2 {
		t.Fatalf("base64 form = %v %v", isV2, err)
	}
}

func TestParseV2LeavesVersionOneAlone(t *testing.T) {
	v1 := `{"algorithm":"SHA-256","challenge":"00ff","salt":"s","signature":"x","maxnumber":100}`
	if _, isV2, err := ParseV2(v1); isV2 || err != nil {
		t.Fatalf("version one was claimed as v2 (err=%v)", err)
	}
}

func TestParseV2RejectsIncompleteParameters(t *testing.T) {
	bad := `{"parameters":{"algorithm":"PBKDF2/SHA-256","nonce":"aa","salt":"bb"},"signature":"x"}`
	if _, isV2, err := ParseV2(bad); !isV2 || err == nil {
		t.Fatalf("missing keyPrefix accepted (isV2=%v, err=%v)", isV2, err)
	}
}

func TestPayloadV2KeepsParametersByteForByte(t *testing.T) {
	v, _, err := ParseV2(liveV2)
	if err != nil {
		t.Fatal(err)
	}
	body, err := PayloadV2(v, liveV2Counter, liveV2Key, 3*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Challenge struct {
			Parameters json.RawMessage `json:"parameters"`
			Signature  string          `json:"signature"`
		} `json:"challenge"`
		Solution struct {
			Counter    int64   `json:"counter"`
			DerivedKey string  `json:"derivedKey"`
			Time       float64 `json:"time"`
		} `json:"solution"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if string(out.Challenge.Parameters) != liveV2 {
		t.Fatalf("parameters were re-serialised:\n got %s\nwant %s", out.Challenge.Parameters, liveV2)
	}
	if out.Solution.Counter != liveV2Counter || out.Solution.DerivedKey != liveV2Key {
		t.Fatalf("solution = %+v", out.Solution)
	}
	if out.Solution.Time <= 0 {
		t.Fatalf("time = %v", out.Solution.Time)
	}
}

func TestExpiredV2IsRefused(t *testing.T) {
	past := time.Now().Add(-time.Hour).Unix()
	block := `{"algorithm":"PBKDF2/SHA-256","cost":10,"keyLength":32,` +
		`"keyPrefix":"5b07ac544b1480407b719358ea69b2d3","nonce":"ae1acf14f708a99373908e310deee3ab",` +
		`"salt":"6ec9171b7059aa2eb9805e6938f75c78","expiresAt":` + itoa(past) + `}`
	v, isV2, err := ParseV2(block)
	if err != nil || !isV2 {
		t.Fatalf("ParseV2 = %v %v", isV2, err)
	}
	if !v.Expired(time.Now()) {
		t.Fatal("expired challenge not reported as expired")
	}
}

func TestUnsupportedDerivationIsNamed(t *testing.T) {
	block := `{"algorithm":"ARGON2ID","cost":10,"keyLength":32,"keyPrefix":"00",` +
		`"nonce":"ae1acf14f708a99373908e310deee3ab","salt":"6ec9171b7059aa2eb9805e6938f75c78"}`
	v, isV2, err := ParseV2(block)
	if err != nil || !isV2 {
		t.Fatalf("ParseV2 = %v %v", isV2, err)
	}
	if _, _, _, err := MineV2(v, 1, 10); err == nil {
		t.Fatal("argon2id was accepted")
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// BenchmarkMineV2 measures a scan that has to cross half a million counters,
// which is the shape a site hands over when it picks its own counter from a
// 1e6 range. It is here to keep the search rate honest rather than guessed.
func BenchmarkMineV2(b *testing.B) {
	const counter = 500000
	nonce := []byte("0123456789abcdef")
	salt := []byte("fedcba9876543210")
	password := make([]byte, 0, len(nonce)+4)
	password = append(password, nonce...)
	var tail [4]byte
	binary.BigEndian.PutUint32(tail[:], counter)
	password = append(password, tail[:]...)
	derived := pbkdf2Sum(password, salt, 10, 32, newSHA256)

	block, err := json.Marshal(map[string]any{
		"algorithm": "PBKDF2/SHA-256",
		"cost":      10,
		"keyLength": 32,
		"keyPrefix": hex.EncodeToString(derived[:16]),
		"nonce":     hex.EncodeToString(nonce),
		"salt":      hex.EncodeToString(salt),
	})
	if err != nil {
		b.Fatal(err)
	}
	v, _, err := ParseV2(string(block))
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, err := MineV2(v, 8, counter+1); err != nil {
			b.Fatal(err)
		}
	}
}
