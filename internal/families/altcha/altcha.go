// Package altcha solves the ALTCHA proof-of-work.
//
// The widget asks the site for a challenge, hashes salt + counter until the
// digest equals the challenge, and posts the whole object back. Nothing about
// the browser is bound into the result, so the counter is found with a plain
// digest loop: no page, no widget, no proxy.
//
// ALTCHA ships several digest choices and the site decides which one it asked
// for, so the algorithm field is honoured rather than assumed.
package altcha

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/httpx"
	"captchabypass/internal/registry"
)

const (
	defaultMaxNumber = 1_000_000
	defaultAlgorithm = "SHA-256"
)

// Challenge is the puzzle as the page receives it.
type Challenge struct {
	Algorithm string `json:"algorithm"`
	Challenge string `json:"challenge"`
	Salt      string `json:"salt"`
	Signature string `json:"signature"`
	MaxNumber int64  `json:"maxnumber"`
}

// Payload is the object the widget submits, base64-encoded.
type Payload struct {
	Algorithm string `json:"algorithm"`
	Challenge string `json:"challenge"`
	Number    int64  `json:"number"`
	Salt      string `json:"salt"`
	Signature string `json:"signature"`
}

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "altcha" }

// Modes lists the type spellings this solver answers.
func (Solver) Modes() []string { return []string{"altcha"} }

// Parse accepts the challenge object, its JSON text, or its base64 form.
func Parse(raw string) (Challenge, error) {
	var c Challenge
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return c, fmt.Errorf("an ALTCHA challenge is required")
	}
	if !strings.HasPrefix(raw, "{") {
		padded := raw + strings.Repeat("=", (4-len(raw)%4)%4)
		if decoded, err := base64.StdEncoding.DecodeString(padded); err == nil && strings.HasPrefix(string(decoded), "{") {
			raw = string(decoded)
		}
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, fmt.Errorf("challenge is neither JSON nor a base64 JSON document")
	}
	if c.Salt == "" || c.Challenge == "" {
		return c, fmt.Errorf("challenge is missing salt or digest")
	}
	return c, nil
}

// Mine finds the counter whose digest matches the challenge.
func Mine(c Challenge, ceiling int64) (int64, time.Duration, error) {
	start := time.Now()
	want, err := toBytes(c.Challenge)
	if err != nil {
		return 0, 0, fmt.Errorf("challenge digest is not hex: %w", err)
	}
	if c.MaxNumber > 0 && (ceiling == 0 || c.MaxNumber < ceiling) {
		ceiling = c.MaxNumber
	}
	if ceiling <= 0 {
		ceiling = defaultMaxNumber
	}
	digest, err := digestFor(c.Algorithm)
	if err != nil {
		return 0, 0, err
	}
	salt := []byte(c.Salt)
	buf := make([]byte, 0, len(salt)+20)
	for n := int64(0); n <= ceiling; n++ {
		buf = append(buf[:0], salt...)
		buf = strconv.AppendInt(buf, n, 10)
		if string(digest(buf)) == string(want) {
			return n, time.Since(start), nil
		}
	}
	return 0, time.Since(start), fmt.Errorf("no counter under %d matches the challenge", ceiling)
}

func digestFor(name string) (func([]byte) []byte, error) {
	switch strings.ToUpper(strings.ReplaceAll(name, "_", "-")) {
	case "", "SHA-256", "SHA256":
		return func(b []byte) []byte { s := sha256.Sum256(b); return s[:] }, nil
	case "SHA-1", "SHA1":
		return func(b []byte) []byte { s := sha1.Sum(b); return s[:] }, nil
	case "SHA-384", "SHA384":
		return func(b []byte) []byte { s := sha512.Sum384(b); return s[:] }, nil
	case "SHA-512", "SHA512":
		return func(b []byte) []byte { s := sha512.Sum512(b); return s[:] }, nil
	default:
		return nil, fmt.Errorf("unsupported digest %q", name)
	}
}

// toBytes accepts a hex string (with or without 0x) or a raw string.
func toBytes(value string) ([]byte, error) {
	text := strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(text), "0x") {
		text = text[2:]
	}
	if decoded, err := hex.DecodeString(text); err == nil {
		return decoded, nil
	}
	return []byte(text), nil
}

// Solve is the registry entry point.
func (Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	raw := req.Extra["challenge"]
	if raw == "" || (!strings.HasPrefix(strings.TrimSpace(raw), "{") && req.Extra["salt"] != "") {
		// The caller posted the challenge object itself rather than wrapping it
		// under "challenge"; either shape is accepted.
		raw = req.Extra["_body"]
	}
	if raw == "" {
		if target := req.Extra["challenge_url"]; target != "" {
			if req.URL != "" {
				if base, err := url.Parse(req.URL); err == nil {
					if ref, err := base.Parse(target); err == nil {
						target = ref.String()
					}
				}
			}
			fetched, err := Fetch(ctx, target, req.Proxy, req.Timeout)
			if err != nil {
				return envelope.Failed("altcha", err.Error()).Done(start)
			}
			raw = fetched
		}
	}
	if raw == "" {
		return envelope.Failed("altcha", "pass `challenge` (the JSON the page received) or `challenge_url`")
	}

	// Version two arrives as a parameter block instead of a published digest;
	// the two shapes never overlap, so trying the newer one first is safe.
	if v2, isV2, err := ParseV2(raw); isV2 {
		if err != nil {
			return envelope.Failed("altcha", err.Error()).Done(start)
		}
		return solveV2(req, v2, start)
	}

	c, err := Parse(raw)
	if err != nil {
		return envelope.Failed("altcha", err.Error()).Done(start)
	}
	ceiling := int64(0)
	if v := req.Extra["maxnumber"]; v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			ceiling = n
		}
	}
	number, took, err := Mine(c, ceiling)
	if err != nil {
		return envelope.Failed("altcha", err.Error()).Done(start)
	}

	body, err := json.Marshal(Payload{
		Algorithm: firstNonEmpty(c.Algorithm, defaultAlgorithm),
		Challenge: c.Challenge,
		Number:    number,
		Salt:      c.Salt,
		Signature: c.Signature,
	})
	if err != nil {
		return envelope.Failed("altcha", err.Error()).Done(start)
	}

	e := envelope.Solved("altcha", base64.StdEncoding.EncodeToString(body))
	e.Method = "altcha-pow"
	e.Detail = map[string]any{
		"number":         number,
		"algorithm":      firstNonEmpty(c.Algorithm, defaultAlgorithm),
		"maxnumber":      maxOr(c.MaxNumber, defaultMaxNumber),
		"search_seconds": took.Seconds(),
		"expires":        expiryOf(c.Salt),
		"payload": Payload{
			Algorithm: firstNonEmpty(c.Algorithm, defaultAlgorithm),
			Challenge: c.Challenge,
			Number:    number,
			Salt:      c.Salt,
			Signature: c.Signature,
		},
	}
	return e.Done(start)
}

// Fetch pulls a challenge from the site's own endpoint.
func Fetch(ctx context.Context, target, proxy string, timeout int) (string, error) {
	client, err := httpx.Borrow(proxy, httpx.DefaultUA)
	if err != nil {
		return "", err
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(max(timeout, 10))*time.Second)
	defer cancel()
	resp, err := client.Get(tctx, target, map[string]string{"Accept": "application/json"})
	if err != nil {
		return "", fmt.Errorf("challenge fetch failed: %w", err)
	}
	if resp.Status != http.StatusOK {
		return "", fmt.Errorf("challenge endpoint returned %d", resp.Status)
	}
	body := strings.TrimSpace(resp.Text())
	if !json.Valid([]byte(body)) {
		return "", fmt.Errorf("challenge endpoint returned no JSON")
	}
	return body, nil
}

// expiryOf reads ?expires=<unix> out of the salt when the site put it there.
func expiryOf(salt string) int64 {
	_, query, ok := strings.Cut(salt, "?")
	if !ok {
		return 0
	}
	for _, pair := range strings.Split(query, "&") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		if key == "expires" {
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				return n
			}
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func maxOr(a, b int64) int64 {
	if a > 0 {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
