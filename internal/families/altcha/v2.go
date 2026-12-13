package altcha

// Version 2 of the ALTCHA challenge.
//
// The wire shape changed: instead of a published digest of salt+counter, the
// page receives a parameter block (nonce, salt, cost, key length, key prefix)
// and the solver derives a key from nonce||counter through PBKDF2 until the
// derived key starts with the published prefix. The site picks its counter
// small, so the search lands in the same place the first version did: a scan
// over a bounded range, not a cryptographic break.
//
// The parameter block is echoed back byte for byte. It is signed with an HMAC
// the site computes over the canonical form of that block, so re-serialising
// it from a struct would invalidate the signature whenever key order or the
// presence of optional fields differed.

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/registry"
)

// Parameters is the v2 parameter block, as far as the solver needs to read it.
type Parameters struct {
	Algorithm    string `json:"algorithm"`
	Nonce        string `json:"nonce"`
	Salt         string `json:"salt"`
	Cost         int    `json:"cost"`
	KeyLength    int    `json:"keyLength"`
	KeyPrefix    string `json:"keyPrefix"`
	KeySignature string `json:"keySignature,omitempty"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
}

// V2 is one version-two challenge.
type V2 struct {
	// Raw is the parameter block exactly as the page received it.
	Raw        json.RawMessage
	Parameters Parameters
	Signature  string
}

// v2Envelope is the wrapper a widget or a server sample usually hands over.
type v2Envelope struct {
	Challenge struct {
		Parameters json.RawMessage `json:"parameters"`
		Signature  string          `json:"signature"`
	} `json:"challenge"`
}

// ParseV2 reads a version-two challenge. It accepts the bare challenge object,
// the {"challenge": {...}, "solution": ...} payload the widget posts back, and
// the string form of either. A version-one document is reported as not-v2 so
// the caller can fall through.
func ParseV2(raw string) (V2, bool, error) {
	var out V2
	text := strings.TrimSpace(raw)
	if text == "" {
		return out, false, nil
	}
	if !strings.HasPrefix(text, "{") {
		decoded, err := decodeBase64JSON(text)
		if err != nil {
			return out, false, nil
		}
		text = decoded
	}

	// Shape one: the challenge object itself.
	var direct struct {
		Parameters json.RawMessage `json:"parameters"`
		Signature  string          `json:"signature"`
	}
	if err := json.Unmarshal([]byte(text), &direct); err != nil {
		return out, false, nil
	}
	block := direct.Parameters
	signature := direct.Signature

	// Shape two: the user-submitted payload, which nests the challenge.
	if len(block) == 0 {
		var env v2Envelope
		if err := json.Unmarshal([]byte(text), &env); err == nil && len(env.Challenge.Parameters) > 0 {
			block = env.Challenge.Parameters
			signature = env.Challenge.Signature
		}
	}
	if len(block) == 0 {
		// Shape three: the bare parameter block, which is what the widget
		// config and most server samples hand over.
		var bare Parameters
		if err := json.Unmarshal([]byte(text), &bare); err == nil &&
			bare.Nonce != "" && bare.Salt != "" && bare.KeyPrefix != "" {
			block = json.RawMessage(text)
		}
	}
	if len(block) == 0 {
		return out, false, nil
	}
	if err := json.Unmarshal(block, &out.Parameters); err != nil {
		return out, true, fmt.Errorf("challenge parameters are not readable: %w", err)
	}
	if out.Parameters.Nonce == "" || out.Parameters.Salt == "" || out.Parameters.KeyPrefix == "" {
		return out, true, fmt.Errorf("challenge parameters are missing nonce, salt or keyPrefix")
	}
	if out.Parameters.KeyLength <= 0 {
		out.Parameters.KeyLength = 32
	}
	if out.Parameters.Cost <= 0 {
		return out, true, fmt.Errorf("challenge parameters carry no cost")
	}
	out.Raw = block
	out.Signature = signature
	return out, true, nil
}

// Expired reports whether the server stamped an expiry that has passed.
func (v V2) Expired(now time.Time) bool {
	return v.Parameters.ExpiresAt > 0 && v.Parameters.ExpiresAt < now.Unix()
}

// MineV2 scans counters until the derived key carries the published prefix.
//
// The scan is split across workers by stride for the same reason the first
// version's scan is: the counter the site picked is small, and the interesting
// part is wall clock, not the state machine. Every worker reuses its password
// buffer, so the loop allocates nothing per attempt.
func MineV2(v V2, workers, ceiling int) (int64, string, time.Duration, error) {
	start := time.Now()
	newHash, err := pbkdf2Hash(v.Parameters.Algorithm)
	if err != nil {
		return 0, "", time.Since(start), err
	}
	prefix, err := hex.DecodeString(strings.TrimSpace(v.Parameters.KeyPrefix))
	if err != nil {
		return 0, "", time.Since(start), fmt.Errorf("keyPrefix is not hex: %w", err)
	}
	nonce, err := hex.DecodeString(v.Parameters.Nonce)
	if err != nil {
		return 0, "", time.Since(start), fmt.Errorf("nonce is not hex: %w", err)
	}
	salt, err := hex.DecodeString(v.Parameters.Salt)
	if err != nil {
		return 0, "", time.Since(start), fmt.Errorf("salt is not hex: %w", err)
	}
	if ceiling <= 0 {
		ceiling = defaultMaxNumber
	}
	if workers < 1 {
		workers = 1
	}
	if workers > 16 {
		workers = 16
	}

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		found  int64 = -1
		keyHex string
	)
	stop := make(chan struct{})

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(offset int64) {
			defer wg.Done()
			// One buffer per worker: nonce followed by a big-endian counter.
			password := make([]byte, len(nonce)+4)
			copy(password, nonce)
			for n := offset; n <= int64(ceiling); n += int64(workers) {
				select {
				case <-stop:
					return
				default:
				}
				binary.BigEndian.PutUint32(password[len(nonce):], uint32(n))
				derived := pbkdf2Sum(password, salt, v.Parameters.Cost, v.Parameters.KeyLength, newHash)
				if !hasPrefix(derived, prefix) {
					continue
				}
				mu.Lock()
				if found < 0 {
					found = n
					keyHex = hex.EncodeToString(derived)
					close(stop)
				}
				mu.Unlock()
				return
			}
		}(int64(w))
	}
	wg.Wait()

	if found < 0 {
		return 0, "", time.Since(start), fmt.Errorf("no counter under %d matches the key prefix", ceiling)
	}
	return found, keyHex, time.Since(start), nil
}

// PayloadV2 builds the object the widget posts back. The challenge block is the
// original bytes, so the server's signature still covers what it signed.
func PayloadV2(v V2, counter int64, derivedKey string, took time.Duration) ([]byte, error) {
	if !json.Valid(v.Raw) {
		return nil, fmt.Errorf("challenge parameters are not valid JSON")
	}
	payload := struct {
		Challenge struct {
			Parameters json.RawMessage `json:"parameters"`
			Signature  string          `json:"signature,omitempty"`
		} `json:"challenge"`
		Solution struct {
			Counter    int64   `json:"counter"`
			DerivedKey string  `json:"derivedKey"`
			Time       float64 `json:"time"`
		} `json:"solution"`
	}{}
	payload.Challenge.Parameters = v.Raw
	payload.Challenge.Signature = v.Signature
	payload.Solution.Counter = counter
	payload.Solution.DerivedKey = derivedKey
	payload.Solution.Time = took.Seconds()
	return json.Marshal(payload)
}

// pbkdf2Hash maps the algorithm label to its hash constructor.
func pbkdf2Hash(algorithm string) (func() hash.Hash, error) {
	name := strings.ToUpper(strings.ReplaceAll(algorithm, "_", "-"))
	name = strings.TrimPrefix(name, "PBKDF2/")
	switch name {
	case "SHA-256", "SHA256", "":
		return sha256.New, nil
	case "SHA-1", "SHA1":
		return sha1.New, nil
	case "SHA-384", "SHA384":
		return func() hash.Hash { return sha512.New384() }, nil
	case "SHA-512", "SHA512":
		return sha512.New, nil
	default:
		return nil, fmt.Errorf("unsupported key derivation %q", algorithm)
	}
}

// pbkdf2Sum is PBKDF2 (RFC 8018) with the block count this key length needs.
func pbkdf2Sum(password, salt []byte, iterations, keyLen int, newHash func() hash.Hash) []byte {
	prf := hmac.New(newHash, password)
	hashLen := prf.Size()
	blocks := (keyLen + hashLen - 1) / hashLen

	out := make([]byte, 0, blocks*hashLen)
	var counter [4]byte
	u := make([]byte, hashLen)
	t := make([]byte, hashLen)
	for block := 1; block <= blocks; block++ {
		binary.BigEndian.PutUint32(counter[:], uint32(block))
		prf.Reset()
		prf.Write(salt)
		prf.Write(counter[:])
		u = prf.Sum(u[:0])
		copy(t, u)
		for i := 1; i < iterations; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

// hasPrefix reports whether the derived key starts with the requested bytes.
func hasPrefix(derived, prefix []byte) bool {
	if len(prefix) > len(derived) {
		return false
	}
	for i := range prefix {
		if derived[i] != prefix[i] {
			return false
		}
	}
	return true
}

// decodeBase64JSON unwraps a base64-encoded JSON document.
func decodeBase64JSON(text string) (string, error) {
	padded := text + strings.Repeat("=", (4-len(text)%4)%4)
	decoded, err := base64.StdEncoding.DecodeString(padded)
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(decoded)), "{") {
		return "", fmt.Errorf("not a base64 JSON document")
	}
	return string(decoded), nil
}

// solveV2 runs the version-two path end to end and shapes the answer.
func solveV2(req registry.Request, v V2, start time.Time) *envelope.Envelope {
	if v.Expired(time.Now()) {
		return envelope.Failed("altcha", "the challenge carried an expiry that has passed").Done(start)
	}
	ceiling := 0
	if raw := req.Extra["maxnumber"]; raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			ceiling = n
		}
	}
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if raw := req.Extra["workers"]; raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			workers = n
		}
	}

	counter, derivedKey, took, err := MineV2(v, workers, ceiling)
	if err != nil {
		return envelope.Failed("altcha", err.Error()).Done(start)
	}
	payload, err := PayloadV2(v, counter, derivedKey, took)
	if err != nil {
		return envelope.Failed("altcha", err.Error()).Done(start)
	}

	e := envelope.Solved("altcha", base64.StdEncoding.EncodeToString(payload))
	e.Method = "altcha-pow-v2"
	e.Detail = map[string]any{
		"version":        2,
		"counter":        counter,
		"algorithm":      v.Parameters.Algorithm,
		"cost":           v.Parameters.Cost,
		"key_length":     v.Parameters.KeyLength,
		"key_prefix":     v.Parameters.KeyPrefix,
		"derived_key":    derivedKey,
		"workers":        workers,
		"search_seconds": took.Seconds(),
		"expires":        v.Parameters.ExpiresAt,
	}
	return e.Done(start)
}
