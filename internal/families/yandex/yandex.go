// Package yandex performs the Yandex SmartCaptcha handshake and proof-of-work.
//
// check() posts the sitekey and returns the parsed reply. Two outcomes:
//
//   - status "ok" — the endpoint was satisfied and returned a token
//   - status "failed" — a challenge was issued; captcha.key addresses the image
//     at https://img.smartcaptcha.yandexcloud.net/image?key=<key>
//
// The proof-of-work in `pow` is solved locally and returned either way, because
// a caller that already holds the challenge answer will need it for the
// follow-up POST.
package yandex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"captchabypass/internal/envelope"
	"captchabypass/internal/httpx"
	"captchabypass/internal/registry"
)

var hosts = map[string]string{
	"cloud": "https://smartcaptcha.yandexcloud.net",
	"ru":    "https://captcha-api.yandex.ru",
}

const (
	imageBase   = "https://img.smartcaptcha.yandexcloud.net/image"
	defaultHost = "cloud"
	powCeiling  = 50_000_000
)

// A token is a long opaque run of base64url-ish characters.
var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_\-.]{60,}$`)

// Solver implements the registry interface.
type Solver struct{}

// Name reports the canonical family name.
func (Solver) Name() string { return "yandex" }

// Modes lists the type spellings this solver answers.
func (Solver) Modes() []string { return []string{"yandex", "yandex_smartcaptcha"} }

// Solve is the registry entry point.
func (Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	if req.SiteKey == "" {
		return envelope.Failed("yandex", "sitekey is required for Yandex SmartCaptcha").Done(start)
	}
	page := firstNonEmpty(req.URL, req.Host)
	if page == "" {
		return envelope.Failed("yandex", "url or domain is required for Yandex SmartCaptcha").Done(start)
	}
	api := firstNonEmpty(req.Get("api"), defaultHost)

	body, err := Check(ctx, req.SiteKey, page, api, req.Proxy, req.Get("user_agent"), req.Timeout)
	if err != nil {
		e := envelope.Failed("yandex", err.Error())
		e.Proxy = registry.RedactProxy(req.Proxy)
		return e.Done(start)
	}
	status, _ := body["status"].(string)

	var powOut any
	if block, ok := body["pow"].(map[string]any); ok {
		out, err := SolvePow(block, powCeiling)
		if err != nil {
			powOut = map[string]any{"error": err.Error()}
		} else {
			powOut = out
		}
	}

	if status == "ok" {
		if token := tokenFrom(body); token != "" {
			e := envelope.Solved("yandex", token)
			e.Method = "yandex-check"
			e.Proxy = registry.RedactProxy(req.Proxy)
			e.Detail = map[string]any{"status": status, "pow": powOut, "unique_key": body["unique_key"]}
			return e.Done(start)
		}
	}

	captcha, _ := body["captcha"].(map[string]any)
	key, _ := captcha["key"].(string)
	detail := map[string]any{
		"status":             status,
		"challenge_required": true,
		"captcha_type":       captcha["type"],
		"captcha_key":        key,
		"unique_key":         body["unique_key"],
		"pow":                powOut,
		"endpoint":           body["_endpoint"],
		"host":               body["_host"],
	}
	if key != "" {
		detail["image_url"] = imageBase + "?" + url.Values{"key": {key}}.Encode()
	}
	e := envelope.Staged("yandex", "a challenge was issued instead of a token", detail)
	e.Proxy = registry.RedactProxy(req.Proxy)
	return e.Done(start)
}

// Check performs one /check round trip.
func Check(ctx context.Context, sitekey, page, api, proxy, ua string, timeout int) (map[string]any, error) {
	base, ok := hosts[strings.ToLower(api)]
	if !ok {
		base = hosts[defaultHost]
	}
	href := page
	if !strings.Contains(href, "://") {
		href = "https://" + href + "/"
	}
	host := hostOf(href)
	if host == "" {
		return nil, fmt.Errorf("a page URL or host is required")
	}
	q := url.Values{}
	q.Set("host", host)
	q.Set("sitekey", sitekey)
	q.Set("href", href)
	target := base + "/check?" + q.Encode()

	client, err := httpx.Borrow(proxy, firstNonEmpty(ua, httpx.DefaultUA))
	if err != nil {
		return nil, err
	}
	form := url.Values{"sitekey": {sitekey}}
	headers := map[string]string{"Origin": "https://" + host, "Referer": href}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(max(timeout, 10))*time.Second)
	defer cancel()
	resp, err := client.PostForm(tctx, target, form, headers)
	if err != nil {
		return nil, fmt.Errorf("check request failed: %w", err)
	}
	var body map[string]any
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("check returned no JSON (status %d)", resp.Status)
	}
	body["_endpoint"] = base
	body["_host"] = host
	return body, nil
}

// SolvePow finds the counter whose digest has complexity leading zero bits.
func SolvePow(block map[string]any, ceiling int) (map[string]any, error) {
	rawPrefix, _ := block["prefix"].(string)
	if rawPrefix == "" {
		return nil, fmt.Errorf("pow block has no prefix")
	}
	prefix := rawPrefix
	if decoded, err := hex.DecodeString(rawPrefix); err == nil {
		prefix = string(decoded)
	}
	bits := toInt(block["complexity"])
	parsed := map[string]string{}
	for _, part := range strings.Split(prefix, ";") {
		if key, value, ok := strings.Cut(part, "="); ok {
			parsed[key] = value
		}
	}
	if bits == 0 {
		bits = toInt(parsed["c"])
	}
	if bits <= 0 {
		return nil, fmt.Errorf("pow complexity is not positive")
	}

	start := time.Now()
	salt := []byte(prefix)
	buf := make([]byte, 0, len(salt)+20)
	for counter := 0; counter < ceiling; counter++ {
		buf = append(buf[:0], salt...)
		buf = strconv.AppendInt(buf, int64(counter), 10)
		sum := sha256.Sum256(buf)
		if leadingZeroBits(sum[:]) >= bits {
			return map[string]any{
				"number":     counter,
				"complexity": bits,
				"digest":     hex.EncodeToString(sum[:]),
				"salt":       prefix,
				"session_id": parsed["p"],
				"issued_at":  parsed["t"],
				"target":     parsed["d"],
				"elapsed":    round3(time.Since(start)),
			}, nil
		}
	}
	return nil, fmt.Errorf("no counter under %d satisfies %d bits", ceiling, bits)
}

func leadingZeroBits(digest []byte) int {
	count := 0
	for _, b := range digest {
		if b == 0 {
			count += 8
			continue
		}
		for mask := byte(0x80); mask != 0; mask >>= 1 {
			if b&mask != 0 {
				break
			}
			count++
		}
		return count
	}
	return count
}

func tokenFrom(body map[string]any) string {
	for _, key := range []string{"token", "result", "answer", "sp"} {
		if v, ok := body[key].(string); ok && tokenRe.MatchString(v) {
			return v
		}
	}
	for _, v := range body {
		if s, ok := v.(string); ok && tokenRe.MatchString(s) {
			return s
		}
	}
	return ""
}

func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Hostname() != "" {
		return u.Hostname()
	}
	return strings.SplitN(u.Path, "/", 2)[0]
}

func toInt(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case string:
		n, _ := strconv.Atoi(t)
		return n
	default:
		return 0
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func round3(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1e6
}
